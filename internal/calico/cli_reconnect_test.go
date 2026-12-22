package calico

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestCLIWriteRetriesWhileHubListenerIsDown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	refused := make(chan struct{})
	refusedOnce := sync.OnceFunc(func() { close(refused) })
	dialer := &net.Dialer{}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, addr)
		if errors.Is(err, syscall.ECONNREFUSED) {
			refusedOnce()
		}
		return conn, err
	}}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Timeout: 2 * time.Second, Transport: transport}
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/api/super/report", strings.NewReader(`{"text":"ready"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	type result struct {
		status int
		err    error
	}
	resultCh := make(chan result, 1)
	go func() {
		resp, err := doCLIRequest(client, req)
		if err != nil {
			resultCh <- result{err: err}
			return
		}
		defer resp.Body.Close()
		resultCh <- result{status: resp.StatusCode}
	}()
	select {
	case <-refused:
	case <-time.After(time.Second):
		t.Fatal("client did not encounter the stopped listener")
	}

	ln, err = net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	var received atomic.Int32
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != `{"text":"ready"}` || r.Header.Get("Authorization") != "Bearer test-token" ||
			r.Method != http.MethodPost || r.URL.Path != "/api/super/report" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	select {
	case got := <-resultCh:
		if got.err != nil || got.status != http.StatusOK || received.Load() != 1 {
			t.Fatalf("request across restart: %+v, received=%d", got, received.Load())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CLI did not complete after the Hub returned")
	}
}

func TestCLIReconnectDoesNotReplayAmbiguousWrites(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if requests.Add(1) == 1 {
					// The handler has already performed the observable action,
					// but the Hub disappears before sending any response bytes.
					conn, _, err := http.NewResponseController(w).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
					return
				}
				_, _ = fmt.Fprint(w, `{"ok":true}`)
			}))
			defer server.Close()
			req, err := http.NewRequest(method, server.URL, strings.NewReader(`{"text":"message"}`))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := doCLIRequest(server.Client(), req)
			if resp != nil {
				resp.Body.Close()
			}
			if method == http.MethodGet {
				if err != nil || resp.StatusCode != http.StatusOK || requests.Load() != 2 {
					t.Fatalf("GET did not recover from EOF: response=%v err=%v requests=%d", resp, err, requests.Load())
				}
			} else if !errors.Is(err, io.EOF) || requests.Load() != 1 {
				t.Fatalf("POST outcome changed after EOF: err=%v requests=%d", err, requests.Load())
			}
		})
	}
}
