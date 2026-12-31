package calico

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bibibox/calico/internal/gitforge"
	"github.com/bibibox/calico/internal/integration"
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
		onComment: func(target gitforge.CommentTarget, body string) (gitforge.CommentResult, error) {
			posts.Add(1)
			return gitforge.CommentResult{}, integration.OutboundUnknown(errors.New("connection reset after the request was written"))
		},
	}
	hub.sup.integrations.Register(newForgeIntegration(hub.sup.integrations, prov))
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
