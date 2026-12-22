package calico

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// An approved send whose outcome is unknown spends its token: a retry could
// post the same comment twice. A definite rejection keeps it for a retry
// (TestApprovalTwoPhaseLeaseForgeRollbackConcurrencyAndPayload).
func TestApprovalLeaseSpentWhenSendOutcomeUnknown(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "lease-unknown")
	var posts atomic.Int32
	prov := &stubForgeCommenter{
		stubForgeProvider: stubForgeProvider{name: "mockforge"},
		onComment: func(target ForgeCommentTarget, body string) (ForgeCommentResult, error) {
			posts.Add(1)
			return ForgeCommentResult{}, outboundUnknown(errors.New("connection reset after the request was written"))
		},
	}
	hub.sup.integrations.Register(newGitForgeAdapter(hub.sup, hub.sup.integrations, prov))
	en := true
	if _, err := hub.sup.integrations.Save("mockforge", SaveRequest{Enabled: &en, Config: json.RawMessage(`{"handle_mode":"advise"}`)}); err != nil {
		t.Fatalf("enable mockforge: %v", err)
	}
	entry, _ := createReplyApprovalCard(t, hub, map[string]any{
		"text":            "Post PR #11 comment?",
		"options":         []string{"Post", "Cancel"},
		"approval_action": approvalActionForgeComment,
		"approval_target": "mockforge:org/app#11",
	})
	tok := activateReplyApprovalCard(t, hub, entry, "Post").Token
	send := func() (*http.Response, []byte) {
		return hub.doOwner(http.MethodPost, "/api/super/integrations/mockforge/comment", map[string]any{
			"thread": "mockforge:org/app#11", "body": "LGTM", "confirm": tok,
		})
	}

	r, b := send()
	if r.StatusCode != http.StatusBadGateway || !strings.Contains(string(b), `"code":"outbound_result_unknown"`) || !strings.Contains(string(b), "核实") {
		t.Fatalf("unknown outcome = %d %s, want 502 outbound_result_unknown asking to check first", r.StatusCode, b)
	}
	if rec, _ := hub.sup.approvalStatusForEntry(entry); rec.Status != approvalStatusUsed {
		t.Fatalf("token after unknown outcome = %+v, want used", rec)
	}
	if r, b := send(); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"approval_used"`) {
		t.Fatalf("retry after unknown outcome = %d %s, want 403 approval_used", r.StatusCode, b)
	}
	if n := posts.Load(); n != 1 {
		t.Fatalf("comment attempts = %d, want 1 (no resend)", n)
	}
}

// GitHub: a request that never connected surely posted nothing; a server
// error or a connection lost after the request left may have posted.
func TestGitHubCommentOutcomeClassification(t *testing.T) {
	t.Parallel()
	post := func(base string) error {
		p := newGitHubProvider()
		p.baseURL = base
		_, err := p.PostComment(context.Background(), ForgeConfig{AuthMode: "pat", Secrets: map[string]string{"pat": "tok"}},
			ForgeCommentTarget{Repo: "org/app", Number: 3}, "LGTM")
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
		if err == nil || isOutboundUnknown(err) != tc.unknown {
			t.Errorf("%s: err %v, unknown %v, want unknown %v", tc.name, err, isOutboundUnknown(err), tc.unknown)
		}
	}
	if !isOutboundUnknown(outboundUnknown(outboundUnknown(errors.New("x")))) || outboundUnknown(nil) != nil {
		t.Fatal("outboundUnknown must wrap once and keep nil")
	}
}
