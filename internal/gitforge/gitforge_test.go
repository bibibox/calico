package gitforge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bibibox/calico/internal/integration"
)

// As the Hub sets commands up: a group of their own, to be killed whole.
var thisComputer = Computer{
	Prepare: func(cmd *exec.Cmd) {
		cmd.Env = os.Environ()
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	},
	Show: func(path string) string { return path },
}

// writeScript lets nothing fork while the script is open for writing, which the fork would hold open too: running it
// would fail with "text file busy" (golang/go#22315).
func writeScript(t *testing.T, path, body string) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func fakeCLI(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	writeScript(t, path, "#!/bin/sh\n"+body)
	return path
}

func TestGitHubProviderConditionalPollAnd304(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var notifReqs int
	var gotIfNoneMatch, gotIfModSince string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gh_tok_test_123456" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		w.Header().Set("X-RateLimit-Remaining", "4991")
		w.Header().Set("X-RateLimit-Limit", "5000")

		switch r.URL.Path {
		case "/user":
			_, _ = w.Write([]byte(`{"login":"octodev"}`))
		case "/user/repos":
			_, _ = w.Write([]byte(`[{"full_name":"octodev/calico"}]`))
		case "/notifications":
			mu.Lock()
			notifReqs++
			n := notifReqs
			gotIfNoneMatch = r.Header.Get("If-None-Match")
			gotIfModSince = r.Header.Get("If-Modified-Since")
			mu.Unlock()

			w.Header().Set("X-Poll-Interval", "90")
			w.Header().Set("ETag", `"notif-etag-1"`)
			w.Header().Set("Last-Modified", "Wed, 25 Nov 2026 12:00:00 GMT")
			if n >= 2 && r.Header.Get("If-None-Match") == `"notif-etag-1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			_, _ = w.Write([]byte(`[
				{
					"id": "notif-901",
					"reason": "review_requested",
					"updated_at": "2026-11-25T12:01:00Z",
					"repository": {"full_name": "octodev/calico"},
					"subject": {
						"title": "Add gitforge engine",
						"url": "https://api.github.com/repos/octodev/calico/pulls/214",
						"type": "PullRequest"
					}
				}
			]`))
		case "/repos/octodev/calico/events":
			w.Header().Set("ETag", `"evt-etag-1"`)
			if r.Header.Get("If-None-Match") == `"evt-etag-1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			_, _ = w.Write([]byte(`[
				{
					"id": "evt-777",
					"type": "IssueCommentEvent",
					"created_at": "2026-11-25T12:02:00Z",
					"actor": {"login": "reviewer1", "type": "User"},
					"payload": {
						"action": "created",
						"issue": {"number": 88, "title": "Need ETag caching", "html_url": "https://github.com/octodev/calico/issues/88"},
						"comment": {"body": "Looks good!", "html_url": "https://github.com/octodev/calico/issues/88#issuecomment-1"}
					}
				}
			]`))
		case "/repos/octodev/calico/actions/runs":
			w.Header().Set("ETag", `"ci-etag-1"`)
			if r.Header.Get("If-None-Match") == `"ci-etag-1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			_, _ = w.Write([]byte(`{
				"workflow_runs": [
					{
						"id": 55501,
						"run_attempt": 1,
						"name": "Go Test",
						"head_branch": "main",
						"conclusion": "failure",
						"html_url": "https://github.com/octodev/calico/actions/runs/55501",
						"updated_at": "2026-11-25T12:03:00Z",
						"pull_requests": [{"number": 214}]
					},
					{
						"id": 55502,
						"run_attempt": 1,
						"name": "Lint",
						"head_branch": "main",
						"conclusion": "success",
						"html_url": "https://github.com/octodev/calico/actions/runs/55502",
						"updated_at": "2026-11-25T12:03:30Z"
					}
				]
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	prov := NewGitHubProvider(thisComputer)
	prov.BaseURL = srv.URL
	prov.HTTPClient = srv.Client()
	prov.GHToken = func(ctx context.Context) (string, error) { return "gh_tok_test_123456", nil }

	cfg := Config{
		AuthMode:      "gh",
		WatchMentions: true,
		Repos:         []string{"octodev/calico"},
		Events:        map[string]bool{"pr": true, "issue": true, "ci": true},
		HandleMode:    ModeAdvise,
	}

	id, err := prov.Probe(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if id.User != "octodev" || len(id.Repos) != 1 || id.Repos[0] != "octodev/calico" {
		t.Fatalf("unexpected identity: %+v", id)
	}

	// First Poll: receives 200 OK with notification, repo event, and workflow runs, plus X-Poll-Interval 90s.
	items1, cur1, interval1, err := prov.Poll(context.Background(), cfg, Cursor{})
	if err != nil {
		t.Fatalf("Poll #1: %v", err)
	}
	if interval1 != 90*time.Second {
		t.Fatalf("X-Poll-Interval = %v, want 90s", interval1)
	}
	if cur1.ETag != `"notif-etag-1"` || cur1.LastModified != "Wed, 25 Nov 2026 12:00:00 GMT" {
		t.Fatalf("unexpected cursor after poll #1: %+v", cur1)
	}
	if len(items1) != 4 {
		t.Fatalf("expected 4 raw items (1 notif + 1 event + 2 runs), got %d: %+v", len(items1), items1)
	}
	if items1[0].DedupKey != "gh:notif:notif-901:2026-11-25T12:01:00Z" || items1[0].Number != 214 {
		t.Fatalf("unexpected notification item: %+v", items1[0])
	}

	// Second Poll with cursor: must send If-None-Match & If-Modified-Since and get 304 -> 0 items!
	items2, _, interval2, err := prov.Poll(context.Background(), cfg, cur1)
	if err != nil {
		t.Fatalf("Poll #2: %v", err)
	}
	if len(items2) != 0 {
		t.Fatalf("expected 0 items on 304 Not Modified, got %d", len(items2))
	}
	if interval2 != 90*time.Second {
		t.Fatalf("expected X-Poll-Interval preserved on 304, got %v", interval2)
	}
	mu.Lock()
	inm, ims := gotIfNoneMatch, gotIfModSince
	mu.Unlock()
	if inm != `"notif-etag-1"` || ims != "Wed, 25 Nov 2026 12:00:00 GMT" {
		t.Fatalf("conditional headers missing: If-None-Match=%q If-Modified-Since=%q", inm, ims)
	}
}

func TestGitHubGHTokenErrorClassification(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		parentErr    error
		cmdErr       error
		runErr       error
		stderr       string
		stdout       string
		wantAuthFail bool
		wantDeadline bool
		wantCanceled bool
	}{
		{
			name:         "cmd_context_deadline_exceeded",
			cmdErr:       context.DeadlineExceeded,
			runErr:       errors.New("signal: killed"),
			wantAuthFail: false,
			wantDeadline: true,
		},
		{
			name:         "macos_keychain_interaction_not_allowed",
			runErr:       errors.New("exit status 1"),
			stderr:       "failed to get token from keyring: security: SecKeychainSearchCopyNext: User interaction is not allowed. (-25308)",
			wantAuthFail: false,
		},
		{
			name:         "macos_keychain_locked",
			runErr:       errors.New("exit status 1"),
			stderr:       "error accessing keychain: keychain is locked",
			wantAuthFail: false,
		},
		{
			name:         "keyring_timeout",
			runErr:       errors.New("exit status 1"),
			stderr:       "timeout while trying to get secret from keyring",
			wantAuthFail: false,
		},
		{
			name:         "keychain_locked_with_fallback_no_token",
			runErr:       errors.New("exit status 1"),
			stderr:       "security: User interaction is not allowed\nno oauth token found for github.com",
			wantAuthFail: false,
		},
		{
			name:         "linux_dbus_unavailable",
			runErr:       errors.New("exit status 1"),
			stderr:       "Cannot autolaunch D-Bus without X11 $DISPLAY",
			wantAuthFail: false,
		},
		{
			name:         "genuine_no_oauth_token",
			runErr:       errors.New("exit status 1"),
			stderr:       "no oauth token found for github.com\n",
			wantAuthFail: true,
		},
		{
			name:         "genuine_not_logged_in",
			runErr:       errors.New("exit status 1"),
			stderr:       "You are not logged into any GitHub hosts. To log in, run: gh auth login",
			wantAuthFail: true,
		},
		{
			name:         "genuine_item_not_found_in_keychain",
			runErr:       errors.New("exit status 1"),
			stderr:       "The specified item could not be found in the keychain.",
			wantAuthFail: true,
		},
		{
			name:         "wrong_gh_binary",
			runErr:       errors.New("exit status 2"),
			stderr:       "unknown command \"auth\"",
			wantAuthFail: true,
		},
		{
			name:         "missing_gh_binary",
			runErr:       exec.ErrNotFound,
			wantAuthFail: true,
		},
		{
			name:         "parent_context_canceled",
			parentErr:    context.Canceled,
			cmdErr:       context.Canceled,
			runErr:       errors.New("signal: killed"),
			wantAuthFail: false,
			wantCanceled: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := classifyGHTokenError(tc.parentErr, tc.cmdErr, tc.runErr, tc.stderr, tc.stdout, 8*time.Second)
			if err == nil {
				t.Fatal("expected non-nil error")
			}
			if got := errors.Is(err, integration.ErrAuthFailed); got != tc.wantAuthFail {
				t.Fatalf("errors.Is(err, integration.ErrAuthFailed) = %v, want %v (err=%v)", got, tc.wantAuthFail, err)
			}
			if tc.wantDeadline && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected context.DeadlineExceeded, got %v", err)
			}
			if tc.wantCanceled && !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled, got %v", err)
			}
		})
	}

	if runtime.GOOS == "windows" {
		return
	}

	t.Run("execGHToken_real_scripts", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		slowBin := filepath.Join(dir, "gh-slow")
		writeScript(t, slowBin, "#!/bin/sh\nsleep 5\necho gho_never_reached_123456\n")
		_, err := execGHToken(context.Background(), thisComputer, slowBin, 150*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, integration.ErrAuthFailed) {
			t.Fatalf("slow gh script error = %v, want DeadlineExceeded and NOT integration.ErrAuthFailed", err)
		}

		lockedBin := filepath.Join(dir, "gh-locked")
		writeScript(t, lockedBin, "#!/bin/sh\necho 'security: User interaction is not allowed.' >&2\nexit 1\n")
		_, err = execGHToken(context.Background(), thisComputer, lockedBin, 10*time.Second)
		if err == nil || errors.Is(err, integration.ErrAuthFailed) {
			t.Fatalf("keychain-locked gh script error = %v, want non-nil transient error (NOT integration.ErrAuthFailed)", err)
		}

		unauthBin := filepath.Join(dir, "gh-unauth")
		writeScript(t, unauthBin, "#!/bin/sh\necho 'no oauth token found for github.com' >&2\nexit 1\n")
		_, err = execGHToken(context.Background(), thisComputer, unauthBin, 10*time.Second)
		if !errors.Is(err, integration.ErrAuthFailed) {
			t.Fatalf("unauthenticated gh script error = %v, want integration.ErrAuthFailed", err)
		}

		okBin := filepath.Join(dir, "gh-ok")
		writeScript(t, okBin, "#!/bin/sh\necho 'gho_valid_test_token_123456'\n")
		tok, err := execGHToken(context.Background(), thisComputer, okBin, 10*time.Second)
		if err != nil || tok != "gho_valid_test_token_123456" {
			t.Fatalf("valid gh script = (%q, %v), want token", tok, err)
		}
	})
}

// GitHub: a request that never connected surely posted nothing; a server
// error or a connection lost after the request left may have posted.
func TestGitHubCommentOutcomeClassification(t *testing.T) {
	t.Parallel()
	post := func(base string) error {
		p := NewGitHubProvider(thisComputer)
		p.BaseURL = base
		_, err := p.PostComment(context.Background(), Config{AuthMode: "pat", Secrets: map[string]string{"pat": "tok"}},
			CommentTarget{Repo: "org/app", Number: 3}, "LGTM")
		return err
	}
	status := func(code int) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close() // read the request, then gone without an answer
		}
	}))
	t.Cleanup(cut.Close)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + l.Addr().String()
	l.Close()

	for _, tc := range []struct {
		name, base string
		unknown    bool
	}{
		{"server error", status(http.StatusBadGateway), true},
		{"connection lost after sending", cut.URL, true},
		{"refused connection", closed, false},
		{"validation rejection", status(http.StatusUnprocessableEntity), false},
		{"auth rejection", status(http.StatusUnauthorized), false},
	} {
		err := post(tc.base)
		if err == nil || integration.IsOutboundUnknown(err) != tc.unknown {
			t.Errorf("%s: err %v, unknown %v, want unknown %v", tc.name, err, integration.IsOutboundUnknown(err), tc.unknown)
		}
	}
	if !integration.IsOutboundUnknown(integration.OutboundUnknown(integration.OutboundUnknown(errors.New("x")))) || integration.OutboundUnknown(nil) != nil {
		t.Fatal("integration.OutboundUnknown must wrap once and keep nil")
	}
}

func TestCLIProviderTimeoutConcurrencyAndAuthCircuitBreak(t *testing.T) {
	t.Parallel()
	binDir := t.TempDir()

	// 1) Timeout protection: script sleeps 2s while provider timeout is 120ms.
	slowCLI := fakeCLI(t, binDir, "slow-cli", `sleep 2; echo '{"user":"alice"}'`)
	slowProv := &CLIProvider{
		on: thisComputer,
		spec: CLIProviderSpec{
			Kind:  "slowforge",
			Name:  "SlowForge",
			Probe: CLIProbeSpec{Cmd: []string{slowCLI}},
		},
		timeout: 120 * time.Millisecond,
		sem:     make(chan struct{}, 2),
	}
	start := time.Now()
	_, err := slowProv.Probe(context.Background(), Config{})
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}

	// 2) Auth failure circuit-break: non-zero exit with "not logged in" -> integration.ErrAuthFailed.
	unauthCLI := fakeCLI(t, binDir, "unauth-cli", `echo "error: not logged in, run login first" >&2; exit 1`)
	unauthProv := &CLIProvider{
		on: thisComputer,
		spec: CLIProviderSpec{
			Kind:    "unauthforge",
			Name:    "UnauthForge",
			Probe:   CLIProbeSpec{Cmd: []string{unauthCLI}},
			PollCmd: []string{unauthCLI},
		},
		timeout: 5 * time.Second,
		sem:     make(chan struct{}, 2),
	}
	_, err = unauthProv.Probe(context.Background(), Config{})
	if !errors.Is(err, integration.ErrAuthFailed) {
		t.Fatalf("expected integration.ErrAuthFailed on unauthenticated CLI stderr, got %v", err)
	}

	// 3) Max concurrency cap (<= 2 concurrent subprocesses across 6 watched repos).
	lockDir := t.TempDir()
	maxFile := filepath.Join(lockDir, "max.log")
	concCLI := fakeCLI(t, binDir, "conc-cli", fmt.Sprintf(`
f="%s/run.$$"
touch "$f"
cnt=$(ls "%s"/run.* 2>/dev/null | wc -l)
echo "$cnt" >> "%s"
sleep 0.08
rm -f "$f"
echo '{"items":[]}'
`, lockDir, lockDir, maxFile))

	concProv := &CLIProvider{
		on: thisComputer,
		spec: CLIProviderSpec{
			Kind:  "concforge",
			Name:  "ConcForge",
			Probe: CLIProbeSpec{Cmd: []string{concCLI}},
			Sources: []CLISourceSpec{
				{
					ID:        "repo_ev",
					Scope:     "repo",
					EventKind: "mr",
					Cmd:       []string{concCLI, "{{repo}}"},
				},
			},
		},
		timeout: 5 * time.Second,
		sem:     make(chan struct{}, 2),
	}
	_, err = concProv.Sample(context.Background(), Config{
		Repos:  []string{"o/r1", "o/r2", "o/r3", "o/r4", "o/r5", "o/r6"},
		Events: map[string]bool{"mr": true},
	}, 3)
	if err != nil {
		t.Fatalf("concurrent Sample: %v", err)
	}
	rawCounts, err := os.ReadFile(maxFile)
	if err != nil {
		t.Fatalf("read concurrency log: %v", err)
	}
	for _, line := range strings.Fields(string(rawCounts)) {
		if line != "1" && line != "2" {
			t.Fatalf("concurrency exceeded max 2! observed active count %q (log: %q)", line, string(rawCounts))
		}
	}
}
