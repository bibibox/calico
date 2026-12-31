package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bibibox/calico/internal/gitforge"
)

func TestGitHubProviderPATSecretStore0600AndAuthCircuitBreak(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
	}))
	defer srv.Close()

	prov := gitforge.NewGitHubProvider(thisComputer)
	prov.BaseURL = srv.URL
	prov.HTTPClient = srv.Client()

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
	_, err = prov.Probe(context.Background(), gitforge.Config{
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
	prov := gitforge.NewGitHubProvider(thisComputer)
	prov.BaseURL = srv.URL
	prov.HTTPClient = srv.Client()
	prov.GHToken = func(ctx context.Context) (string, error) {
		switch attempts.Add(1) {
		case 1:
			return "", fmt.Errorf("获取本机 gh 令牌超时：%w", context.DeadlineExceeded)
		case 2:
			return "", errors.New("系统钥匙串锁定，稍后自动重试")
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
	prov := gitforge.NewGitHubProvider(thisComputer)
	prov.BaseURL = srv.URL
	prov.HTTPClient = srv.Client()
	prov.GHToken = func(ctx context.Context) (string, error) {
		n := attempts.Add(1)
		if n <= 2 {
			return "", fmt.Errorf("%w: 本机 gh 尚未登录 GitHub", ErrAuthFailed)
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
	cliAdapter := newForgeIntegration(nil, &gitforge.CLIProvider{})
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
