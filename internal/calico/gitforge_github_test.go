package calico

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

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

	prov := newGitHubProvider()
	prov.baseURL = srv.URL
	prov.httpClient = srv.Client()
	prov.ghTokenFn = func(ctx context.Context) (string, error) { return "gh_tok_test_123456", nil }

	cfg := ForgeConfig{
		AuthMode:      "gh",
		WatchMentions: true,
		Repos:         []string{"octodev/calico"},
		Events:        map[string]bool{"pr": true, "issue": true, "ci": true},
		HandleMode:    forgeModeAdvise,
	}

	id, err := prov.Probe(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if id.User != "octodev" || len(id.Repos) != 1 || id.Repos[0] != "octodev/calico" {
		t.Fatalf("unexpected identity: %+v", id)
	}

	// First Poll: receives 200 OK with notification, repo event, and workflow runs, plus X-Poll-Interval 90s.
	items1, cur1, interval1, err := prov.Poll(context.Background(), cfg, ForgeCursor{})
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

func TestGitHubProviderPATSecretStore0600AndAuthCircuitBreak(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
	}))
	defer srv.Close()

	prov := newGitHubProvider()
	prov.baseURL = srv.URL
	prov.httpClient = srv.Client()

	_, mgr, _, _ := newTestForgeEnv(t, prov)

	secretPAT := "github_pat_super_secret_token_987654"
	enabled := true
	view, err := mgr.Save("github", SaveRequest{
		Enabled: &enabled,
		Config:  json.RawMessage(`{"auth_mode":"pat","watch_mentions":true,"configured":true}`),
		Secrets: map[string]string{"pat": secretPAT},
	})
	if err != nil {
		t.Fatalf("Save github PAT: %v", err)
	}
	if !view.SecretSet {
		t.Fatalf("expected secret_set=true after saving PAT")
	}

	// Verify secrets.json permission is strictly 0600 and API view never leaks PAT.
	fi, err := os.Stat(mgr.secrets.Path())
	if err != nil {
		t.Fatalf("stat secrets.json: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("secrets.json perm = %04o, want 0600", fi.Mode().Perm())
	}
	rawView, _ := json.Marshal(mgr.ListViews())
	if strings.Contains(string(rawView), secretPAT) {
		t.Fatalf("ListViews leaked PAT!")
	}

	// Probe with invalid PAT must return ErrAuthFailed so Manager circuit-breaks.
	_, err = prov.Probe(context.Background(), ForgeConfig{
		AuthMode: "pat",
		Secrets:  map[string]string{"pat": secretPAT},
	})
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed on HTTP 401, got %v", err)
	}

	// Start manager and assert it immediately transitions to HealthError without leaking PAT.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)
	defer mgr.Stop(time.Second)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h := mgr.Health("github")
		if h.State == HealthError {
			if strings.Contains(h.LastError, secretPAT) {
				t.Fatalf("health error leaked PAT: %q", h.LastError)
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected github to circuit-break into HealthError, got %+v", mgr.Health("github"))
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
			if got := errors.Is(err, ErrAuthFailed); got != tc.wantAuthFail {
				t.Fatalf("errors.Is(err, ErrAuthFailed) = %v, want %v (err=%v)", got, tc.wantAuthFail, err)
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
		writeTestExecutable(t, slowBin, "#!/bin/sh\nsleep 5\necho gho_never_reached_123456\n")
		_, err := execGHToken(context.Background(), slowBin, 150*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrAuthFailed) {
			t.Fatalf("slow gh script error = %v, want DeadlineExceeded and NOT ErrAuthFailed", err)
		}

		lockedBin := filepath.Join(dir, "gh-locked")
		writeTestExecutable(t, lockedBin, "#!/bin/sh\necho 'security: User interaction is not allowed.' >&2\nexit 1\n")
		_, err = execGHToken(context.Background(), lockedBin, 10*time.Second)
		if err == nil || errors.Is(err, ErrAuthFailed) {
			t.Fatalf("keychain-locked gh script error = %v, want non-nil transient error (NOT ErrAuthFailed)", err)
		}

		unauthBin := filepath.Join(dir, "gh-unauth")
		writeTestExecutable(t, unauthBin, "#!/bin/sh\necho 'no oauth token found for github.com' >&2\nexit 1\n")
		_, err = execGHToken(context.Background(), unauthBin, 10*time.Second)
		if !errors.Is(err, ErrAuthFailed) {
			t.Fatalf("unauthenticated gh script error = %v, want ErrAuthFailed", err)
		}

		okBin := filepath.Join(dir, "gh-ok")
		writeTestExecutable(t, okBin, "#!/bin/sh\necho 'gho_valid_test_token_123456'\n")
		tok, err := execGHToken(context.Background(), okBin, 10*time.Second)
		if err != nil || tok != "gho_valid_test_token_123456" {
			t.Fatalf("valid gh script = (%q, %v), want token", tok, err)
		}
	})
}

func TestGitHubGHTransientTimeoutRetriesInsteadOfCircuitBreak(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gh_tok_recovered_123456" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		switch r.URL.Path {
		case "/user":
			_, _ = w.Write([]byte(`{"login":"octodev"}`))
		case "/user/repos":
			_, _ = w.Write([]byte(`[{"full_name":"octodev/calico"}]`))
		case "/notifications":
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var attempts atomic.Int32
	prov := newGitHubProvider()
	prov.baseURL = srv.URL
	prov.httpClient = srv.Client()
	prov.ghTokenFn = func(ctx context.Context) (string, error) {
		switch attempts.Add(1) {
		case 1:
			return "", classifyGHTokenError(nil, context.DeadlineExceeded, errors.New("killed"), "", "", 8*time.Second)
		case 2:
			return "", classifyGHTokenError(nil, nil, errors.New("exit status 1"), "security: User interaction is not allowed.", "", 8*time.Second)
		default:
			return "gh_tok_recovered_123456", nil
		}
	}

	_, mgr, _, _ := newTestForgeEnv(t, prov)
	mgr.backoffSchedule = []time.Duration{20 * time.Millisecond, 40 * time.Millisecond}
	mgr.backoffJitter = 0

	enabled := true
	if _, err := mgr.Save("github", SaveRequest{
		Enabled: &enabled,
		Config:  json.RawMessage(`{"auth_mode":"gh","watch_mentions":true,"configured":true}`),
	}); err != nil {
		t.Fatalf("Save github gh mode: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)
	defer mgr.Stop(time.Second)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h := mgr.Health("github")
		if h.State == HealthError {
			t.Fatalf("transient gh timeout/keychain lock falsely circuit-broke into HealthError: %+v", h)
		}
		if h.State == HealthConnected {
			if !strings.Contains(h.Detail, "octodev") {
				t.Fatalf("unexpected connected detail: %+v", h)
			}
			if attempts.Load() < 3 {
				t.Fatalf("expected >=3 token attempts before connecting, got %d", attempts.Load())
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for github to recover via transient backoff, health=%+v attempts=%d", mgr.Health("github"), attempts.Load())
}

func TestGitHubGHAuthCircuitBreakHalfOpenAutoRecovery(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gh_tok_relogin_987654" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		switch r.URL.Path {
		case "/user":
			_, _ = w.Write([]byte(`{"login":"octodev"}`))
		case "/user/repos":
			_, _ = w.Write([]byte(`[{"full_name":"octodev/calico"}]`))
		case "/notifications":
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var attempts atomic.Int32
	prov := newGitHubProvider()
	prov.baseURL = srv.URL
	prov.httpClient = srv.Client()
	prov.ghTokenFn = func(ctx context.Context) (string, error) {
		n := attempts.Add(1)
		if n <= 2 {
			return "", classifyGHTokenError(nil, nil, errors.New("exit status 1"), "no oauth token found for github.com", "", 8*time.Second)
		}
		return "gh_tok_relogin_987654", nil
	}

	_, mgr, adapter, _ := newTestForgeEnv(t, prov)
	mgr.authHalfOpenInterval = 40 * time.Millisecond

	// Verify half-open eligibility: gh/cli -> true, pat -> false.
	if !adapter.SupportsAuthHalfOpen(IntegrationConfig{Config: json.RawMessage(`{"auth_mode":"gh"}`)}) {
		t.Fatal("expected SupportsAuthHalfOpen=true for gh auth mode")
	}
	if adapter.SupportsAuthHalfOpen(IntegrationConfig{Config: json.RawMessage(`{"auth_mode":"pat"}`)}) {
		t.Fatal("expected SupportsAuthHalfOpen=false for static pat auth mode")
	}
	cliAdapter := newGitForgeAdapter(nil, nil, &CLIProvider{spec: CLIProviderSpec{Kind: "cli-test", Name: "CLI"}})
	if !cliAdapter.SupportsAuthHalfOpen(IntegrationConfig{Config: json.RawMessage(`{}`)}) {
		t.Fatal("expected SupportsAuthHalfOpen=true for CLIProvider default cli auth mode")
	}

	enabled := true
	if _, err := mgr.Save("github", SaveRequest{
		Enabled: &enabled,
		Config:  json.RawMessage(`{"auth_mode":"gh","watch_mentions":true,"configured":true}`),
	}); err != nil {
		t.Fatalf("Save github gh mode: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)
	defer mgr.Stop(time.Second)

	// 1) Must first enter HealthError when gh is genuinely logged out.
	seenError := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h := mgr.Health("github")
		if h.State == HealthError {
			seenError = true
		}
		if seenError && h.State == HealthConnected {
			if h.LastError != "" || h.LastOKAt == nil || !strings.Contains(h.Detail, "octodev") {
				t.Fatalf("unexpected recovered health: %+v", h)
			}
			if got := attempts.Load(); got < 3 {
				t.Fatalf("expected >=3 attempts (initial + failed half-open + recovered half-open), got %d", got)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected HealthError -> half-open HealthConnected recovery (seenError=%v, health=%+v, attempts=%d)", seenError, mgr.Health("github"), attempts.Load())
}
