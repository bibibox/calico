package calico

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWatchLockEndsOnlyAStuckHub(t *testing.T) {
	t.Parallel()
	sp := &Super{}
	stuck := make(chan struct{})
	go sp.watchLock(t.Context(), 20*time.Millisecond, 25, func() { close(stuck) })
	still := func(why string) {
		t.Helper()
		select {
		case <-stuck:
			t.Fatal(why)
		default:
		}
	}

	// Busy for longer than that, but let go of now and then.
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		sp.mu.Lock()
		time.Sleep(30 * time.Millisecond)
		sp.mu.Unlock()
	}
	still("a busy lock was taken for a stuck one")

	// Someone waits for the database with it while that is compacted.
	sp.dbMaintRunning.Store(true)
	sp.mu.Lock()
	time.Sleep(time.Second)
	still("a lock held through database maintenance was taken for a stuck one")
	sp.mu.Unlock()
	sp.dbMaintRunning.Store(false)

	// A panic recovered from above leaves it held.
	func() {
		defer func() { _ = recover() }()
		sp.mu.Lock()
		panic("boom")
	}()
	select {
	case <-stuck:
	case <-time.After(20 * time.Second):
		t.Fatal("a lock never let go of went unnoticed")
	}
}

func TestWatchLockEndsAHubStuckInMaintenance(t *testing.T) {
	t.Parallel()
	sp := &Super{}
	sp.dbMaintRunning.Store(true)
	sp.mu.Lock()
	stuck := false
	sp.watchLock(t.Context(), time.Millisecond, 2, func() { stuck = true })
	if !stuck {
		t.Fatal("maintenance that waits for the lock itself must not keep the Hub stuck for good")
	}
}

func TestWatchLockStopsWithTheHub(t *testing.T) {
	t.Parallel()
	sp := &Super{}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	sp.watchLock(ctx, time.Hour, 1, func() { t.Error("called stuck while shutting down") })
}

// The Hub comes back in the same process, with no service manager to see to it.
func TestRestartStuckStartsAgainInPlace(t *testing.T) {
	const life = "CALICO_TEST_STUCK_LIFE"
	switch os.Getenv(life) {
	case "1":
		os.Setenv(life, "2")
		fmt.Println("first life", os.Getpid())
		restartStuck()
		return
	case "2":
		fmt.Println("second life", os.Getpid())
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRestartStuckStartsAgainInPlace$")
	cmd.Env = append(os.Environ(), life+"=1")
	out, err := cmd.CombinedOutput()
	pid := strconv.Itoa(cmd.Process.Pid)
	for _, want := range []string{"first life " + pid, "hub stuck", "restartStuck", "second life " + pid} {
		if err != nil || !strings.Contains(string(out), want) {
			t.Fatalf("no %q (%v):\n%s", want, err, out)
		}
	}
}

func TestDebugProfileNeedsSignIn(t *testing.T) {
	s := &Server{token: "secret", herdr: newHerdr("/nonexistent.sock", "hub", t.TempDir())}
	h := s.Routes()
	get := func(path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := get("/api/debug/pprof/goroutine?debug=2", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("signed out = %d, want 401", rec.Code)
	}
	if rec := get("/api/debug/pprof/goroutine?debug=2", "secret"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "goroutine ") {
		t.Fatalf("goroutine = %d %.80q", rec.Code, rec.Body.String())
	}
	if rec := get("/api/debug/pprof/cmdline", "secret"); rec.Code != http.StatusNotFound {
		t.Fatalf("cmdline = %d, want 404: it may hold the token", rec.Code)
	}
}
