package calico

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bibibox/calico/internal/gitforge"
)

func writeFakeCLIScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := writeExecFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCLIProviderDiscoverAndDeclarativeSources(t *testing.T) {
	t.Parallel()
	calicoHome := t.TempDir()
	provDir := filepath.Join(calicoHome, "providers")
	if err := os.MkdirAll(provDir, 0o700); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	fakeCLI := writeFakeCLIScript(t, binDir, "fake-forge", `
case "$1" in
  auth)
    echo '{"status":"success","data":{"authenticated":true,"identity":{"username":"alice"}}}'
    ;;
  repos)
    echo '{"status":"success","data":{"Repositories":[{"Path":"team/core-api"},{"Path":"team/web-ui"}]}}'
    ;;
  search-mr)
    echo '{"status":"success","data":{"merge_requests":[{"Id":"m1","Number":321,"Title":"Fix dedup race","URL":"https://git.example.test/team/core-api/merge_requests/321","UpdatedAt":"2026-11-25T10:15:00Z","CreatedBy":{"Username":"bob","Type":"personal"}}]}}'
    ;;
  comments)
    echo '{"status":"success","data":{"threads":[{"Comments":[{"Id":"c1","Content":"@alice could you double-check WAL locking?","UpdatedAt":"2026-11-25T10:20:00Z","CreatedBy":{"Username":"carol","Type":"personal"}},{"Id":"c2","Content":"@alice auto report","UpdatedAt":"2026-11-25T10:21:00Z","CreatedBy":{"Username":"scanner","Type":"app"}},{"Id":"c3","Content":"unrelated note","UpdatedAt":"2026-11-25T10:22:00Z","CreatedBy":{"Username":"dave","Type":"personal"}}]}]}}'
    ;;
  checks)
    echo '{"status":"success","data":{"check_runs":[{"Id":"chk1","Name":"unit-test","Description":"2 tests failed","Conclusion":"failed","DetailsURL":"https://git.example.test/team/core-api/jobs/1","UpdatedAt":"2026-11-25T10:25:00Z"},{"Id":"chk2","Name":"lint","Description":"ok","Conclusion":"succeeded","UpdatedAt":"2026-11-25T10:26:00Z"}]}}'
    ;;
  *)
    echo '{"status":"error","error":"unknown subcommand"}' >&2
    exit 1
    ;;
esac
`)

	spec := gitforge.CLIProviderSpec{
		Kind:         "myforge",
		Name:         "MyForge",
		Subtitle:     "MR 评审 · 评论 @我 · CI 失败",
		TermPR:       "MR",
		CLILabel:     "fake-forge",
		TimeoutSec:   15,
		PollInterval: 60,
		Probe: gitforge.CLIProbeSpec{
			Cmd:      []string{fakeCLI, "auth"},
			OKPath:   "data.authenticated",
			UserPath: "data.identity.username",
		},
		ReposCmd: &gitforge.CLIReposSpec{
			Cmd:       []string{fakeCLI, "repos"},
			ItemsPath: "data.Repositories",
			RepoField: "Path",
		},
		Sources: []gitforge.CLISourceSpec{
			{
				ID:        "mr_review",
				Scope:     "global",
				EventKind: "mr",
				Tag:       "指派给我评审",
				Cmd:       []string{fakeCLI, "search-mr"},
				ItemsPath: "data.merge_requests",
				Map: gitforge.CLIFieldMap{
					ID:               "Id",
					Number:           "Number",
					RepoFromURLRegex: `https?://[^/]+/(.+?)/merge_requests/\d+`,
					Title:            "Title",
					Author:           "CreatedBy.Username",
					AuthorType:       "CreatedBy.Type",
					BotTypes:         []string{"app", "bot"},
					URL:              "URL",
					At:               "UpdatedAt",
					DedupTemplate:    "mf:mr:{{repo}}#{{number}}:{{at}}",
				},
			},
			{
				ID:            "mr_comments",
				Scope:         "item",
				EventKind:     "mention",
				Tag:           "评论 @我",
				FilterMention: true,
				Cmd:           []string{fakeCLI, "comments", "{{repo}}", "{{mr}}"},
				ItemsPath:     "data.threads[].Comments",
				Map: gitforge.CLIFieldMap{
					ID:            "Id",
					Body:          "Content",
					Author:        "CreatedBy.Username",
					AuthorType:    "CreatedBy.Type",
					BotTypes:      []string{"app", "bot"},
					At:            "UpdatedAt",
					DedupTemplate: "mf:comment:{{repo}}#{{number}}:{{id}}",
				},
			},
			{
				ID:           "mr_checks",
				Scope:        "item",
				EventKind:    "ci",
				Tag:          "CI 失败",
				FilterFailed: true,
				Cmd:          []string{fakeCLI, "checks", "{{repo}}", "{{mr}}"},
				ItemsPath:    "data.check_runs",
				Map: gitforge.CLIFieldMap{
					ID:            "Id",
					Title:         "Name",
					Body:          "Description",
					Conclusion:    "Conclusion",
					URL:           "DetailsURL",
					At:            "UpdatedAt",
					DedupTemplate: "mf:check:{{repo}}:{{id}}:{{conclusion}}",
				},
			},
		},
	}
	rawSpec, _ := json.MarshalIndent(spec, "", "  ")
	if err := os.WriteFile(filepath.Join(provDir, "myforge.json"), rawSpec, 0o600); err != nil {
		t.Fatal(err)
	}
	// Also place a malformed JSON and a reserved-kind ("github") JSON that must be skipped cleanly.
	_ = os.WriteFile(filepath.Join(provDir, "broken.json"), []byte("{not json"), 0o600)
	_ = os.WriteFile(filepath.Join(provDir, "dup.json"), []byte(`{"kind":"github","probe":{"cmd":["echo"]},"poll_cmd":["echo"]}`), 0o600)

	provs := DiscoverCLIProviders(calicoHome)
	if len(provs) != 1 || provs[0].Name() != "myforge" {
		t.Fatalf("DiscoverCLIProviders = %d items, want 1 (myforge)", len(provs))
	}
	p := provs[0]

	id, err := p.Probe(context.Background(), gitforge.Config{})
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if id.User != "alice" || len(id.Repos) != 2 || id.Repos[0] != "team/core-api" {
		t.Fatalf("unexpected probe identity: %+v", id)
	}

	_, _, adapter, _ := newTestForgeEnv(t, p)
	samples, err := adapter.SamplePull(context.Background(), IntegrationConfig{
		Kind:   "myforge",
		Config: json.RawMessage(`{"configured":true,"watch_mentions":true,"handle_mode":"advise"}`),
	}, 5)
	if err != nil {
		t.Fatalf("SamplePull: %v", err)
	}
	// Expect 3 items: failing check (chk1), human @alice comment (c1), MR review (321).
	// Bot comment (c2), non-mention comment (c3), and passing check (chk2) must all be filtered out!
	if len(samples) != 3 {
		t.Fatalf("expected 3 filtered samples (ci + mention + mr), got %d: %+v", len(samples), samples)
	}
	if samples[0].Kind != "ci" || samples[1].Kind != "mention" || samples[2].Kind != "mr" {
		t.Fatalf("unexpected sample kinds order (newest first): %+v", samples)
	}
	if !strings.Contains(samples[2].Repo, "team/core-api !321") {
		t.Fatalf("expected MR repo label with !321, got %q", samples[2].Repo)
	}
}
