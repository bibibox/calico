package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bibibox/calico/internal/gitforge"
	"github.com/bibibox/calico/internal/integration"
	"github.com/bibibox/calico/internal/wechat"
)

// External integration configuration, probing, Feishu pairing/onboarding/reply,
// code-forge comment posting, and outbound notification testing APIs.

// hookBaseURL returns the hub's best non-loopback HTTP(S) base URL for
// external webhook callers. An explicit loopback URL keeps the hook local.
func (s *Server) hookBaseURL(r *http.Request) string {
	candidates := s.publicURLs
	if len(candidates) == 0 {
		if s.port > 0 {
			candidates = s.addresses(r)
		} else if r != nil && r.Host != "" {
			scheme := "http://"
			if r.TLS != nil {
				scheme = "https://"
			}
			candidates = []string{scheme + r.Host}
		}
	}
	for _, raw := range candidates {
		u, ok := parseHTTPBaseURL(raw, false)
		if ok && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" && isExternalHostname(u.Hostname()) {
			return normalizeParsedBaseURL(u)
		}
	}
	return ""
}

func writeApprovalError(w http.ResponseWriter, err error) {
	resp := map[string]any{"error": err.Error()}
	if code := approvalErrCode(err); code != "" {
		resp["code"] = code
	}
	writeJSON(w, approvalHTTPStatus(err), resp)
}

func (s *Server) superConsumeApproval(w http.ResponseWriter, r *http.Request) {
	if s.sup == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok":    false,
			"code":  "service_unavailable",
			"error": "approval store not ready",
		})
		return
	}
	var req approvalConsumeRequest
	if !decode(w, r, &req) {
		return
	}
	res, err := s.sup.consumeApprovalTokenStrict(req.Token, req.Action, req.Target, req.PayloadSHA256)
	if err != nil {
		resp := map[string]any{
			"ok":    false,
			"error": err.Error(),
		}
		if code := approvalErrCode(err); code != "" {
			resp["code"] = code
		}
		writeJSON(w, approvalHTTPStatus(err), resp)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"token":          res.Token,
		"action":         res.Action,
		"target":         res.Target,
		"payload_sha256": res.PayloadSHA256,
		"consumed_at":    res.ConsumedAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) superIntegrations(w http.ResponseWriter, r *http.Request) {
	sp := s.sup
	var list []IntegrationView
	var sum IntegrationsSummary
	if sp.integrations != nil {
		list = sp.integrations.ListViews()
		sum = sp.integrations.Summary()
	} else {
		list = []IntegrationView{}
	}
	sp.mu.Lock()
	st := sp.st.Settings
	sp.mu.Unlock()
	resp := map[string]any{
		"integrations": list,
		"summary":      sum,
		"hook_key":     s.hookKey(),
		"notify": map[string]any{
			"notify_webhook": st.NotifyWebhook,
			"notify_lark":    st.NotifyLark,
			"always_notify":  st.AlwaysNotify,
			"notify_level":   st.NotifyLevel,
		},
	}
	if base := s.hookBaseURL(r); base != "" {
		resp["hook_base_url"] = base
	}
	writeJSONETag(w, r, resp)
}

func (s *Server) superSaveIntegration(w http.ResponseWriter, r *http.Request) {
	if s.sup.integrations == nil {
		writeJSON(w, 503, map[string]any{"error": "integrations manager not ready"})
		return
	}
	kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	var req SaveRequest
	if !decode(w, r, &req) {
		return
	}
	view, err := s.sup.integrations.Save(kind, req)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{
		"integration": view,
		"summary":     s.sup.integrations.Summary(),
	})
}

func (s *Server) superTestIntegration(w http.ResponseWriter, r *http.Request) {
	if s.sup.integrations == nil {
		writeJSON(w, 503, map[string]any{"error": "integrations manager not ready"})
		return
	}
	kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	var req SaveRequest
	// Allow empty body or partial JSON overlay.
	raw, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			writeJSON(w, 400, map[string]any{"error": "invalid JSON body"})
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := s.sup.integrations.Test(ctx, kind, req)
	if err != nil {
		writeJSON(w, 404, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) superSampleIntegration(w http.ResponseWriter, r *http.Request) {
	if s.sup.integrations == nil {
		writeJSON(w, 503, map[string]any{"error": "integrations manager not ready"})
		return
	}
	kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	var req SaveRequest
	raw, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			writeJSON(w, 400, map[string]any{"error": "invalid JSON body"})
			return
		}
	}
	limit := gitforge.DefaultSampleLimit
	if q := strings.TrimSpace(r.URL.Query().Get("limit")); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 && n <= 10 {
			limit = n
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	samples, err := s.sup.integrations.SamplePull(ctx, kind, req, limit)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": integration.CleanAuthError(err), "samples": []SampleEvent{}})
		return
	}
	if samples == nil {
		samples = []SampleEvent{}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "samples": samples})
}

// probeLocalLarkOpenID reads the signed-in user's open_id from a local lark-cli
// installation so the Feishu WebSocket setup dialog can autofill AllowOpenIDs.
func probeLocalLarkOpenID() (openID, who, problem string) {
	home, _ := os.UserHomeDir()
	bin := findBin("lark-cli", home)
	if bin == "" {
		return "", "", "hub 上没有 lark-cli"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "auth", "status")
	if d := darwinSafeSubprocessDir(home); d != "" {
		cmd.Dir = d
	}
	out, err := cmd.Output()
	var st struct {
		Identities struct {
			User struct {
				OpenID   string `json:"openId"`
				UserName string `json:"userName"`
			} `json:"user"`
		} `json:"identities"`
	}
	if err != nil || json.Unmarshal(out, &st) != nil {
		return "", "", "lark-cli 读不到登录状态"
	}
	if st.Identities.User.OpenID == "" {
		return "", "", "lark-cli 没有登录用户（lark-cli auth login）"
	}
	return st.Identities.User.OpenID, st.Identities.User.UserName, ""
}

func (s *Server) superProbeIntegration(w http.ResponseWriter, r *http.Request) {
	kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	switch kind {
	case feishuKind:
		openID, who, problem := probeLocalLarkOpenID()
		writeJSON(w, 200, map[string]any{
			"ready":   problem == "" && openID != "",
			"open_id": openID,
			"who":     who,
			"problem": problem,
		})
	default:
		if s.sup.integrations == nil {
			writeJSON(w, 503, map[string]any{"error": "integrations manager not ready"})
			return
		}
		var req SaveRequest
		if r.Body != nil {
			raw, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
			if len(strings.TrimSpace(string(raw))) > 0 {
				_ = json.Unmarshal(raw, &req)
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		res, err := s.sup.integrations.Probe(ctx, kind, req)
		if err != nil {
			writeJSON(w, 404, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, res)
	}
}

func (s *Server) superFeishuPair(w http.ResponseWriter, r *http.Request) {
	if s.sup.feishu == nil {
		writeJSON(w, 503, map[string]any{"error": "feishu integration not available"})
		return
	}
	var body struct {
		Cancel bool `json:"cancel"`
	}
	raw, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if len(strings.TrimSpace(string(raw))) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	if body.Cancel {
		s.sup.feishu.StopPairing()
		writeJSON(w, 200, map[string]any{"ok": true, "active": false})
		return
	}
	exp, err := s.sup.feishu.StartPairing(feishuDefaultPairWindow)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":         true,
		"active":     true,
		"expires_at": exp,
		"message":    "请在 2 分钟内用飞书给机器人发任意一条私信，系统将自动锁定你的 OpenID。",
	})
}

func (s *Server) superFeishuOnboardStart(w http.ResponseWriter, r *http.Request) {
	if s.sup == nil || s.sup.feishuOnboard == nil {
		writeJSON(w, 503, map[string]any{"error": "feishu onboard not available"})
		return
	}
	var req FeishuOnboardStartRequest
	raw, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			writeJSON(w, 400, map[string]any{"error": "invalid JSON body"})
			return
		}
	}
	view, err := s.sup.feishuOnboard.Start(r.Context(), req)
	if err != nil {
		var bad *feishuOnboardBadRequestError
		if errors.As(err, &bad) {
			writeJSON(w, 400, map[string]any{"error": bad.Error()})
			return
		}
		writeJSON(w, 502, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, view)
}

func (s *Server) superFeishuOnboardStatus(w http.ResponseWriter, r *http.Request) {
	if s.sup == nil || s.sup.feishuOnboard == nil {
		writeJSON(w, 503, map[string]any{"error": "feishu onboard not available"})
		return
	}
	writeJSON(w, 200, s.sup.feishuOnboard.Status())
}

func (s *Server) superFeishuOnboardCancel(w http.ResponseWriter, r *http.Request) {
	if s.sup == nil || s.sup.feishuOnboard == nil {
		writeJSON(w, 503, map[string]any{"error": "feishu onboard not available"})
		return
	}
	s.sup.feishuOnboard.Cancel()
	writeJSON(w, 200, map[string]any{"ok": true, "state": feishuOnboardStateIdle})
}

func (s *Server) superWeChatOnboardStart(w http.ResponseWriter, r *http.Request) {
	if s.sup == nil || s.sup.wechatOnboard == nil {
		writeJSON(w, 503, map[string]any{"error": "wechat onboard not available"})
		return
	}
	view, err := s.sup.wechatOnboard.Start(r.Context())
	if err != nil {
		writeJSON(w, 502, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, view)
}

func (s *Server) superWeChatOnboardStatus(w http.ResponseWriter, r *http.Request) {
	if s.sup == nil || s.sup.wechatOnboard == nil {
		writeJSON(w, 503, map[string]any{"error": "wechat onboard not available"})
		return
	}
	writeJSON(w, 200, s.sup.wechatOnboard.Status())
}

func (s *Server) superWeChatOnboardCancel(w http.ResponseWriter, r *http.Request) {
	if s.sup == nil || s.sup.wechatOnboard == nil {
		writeJSON(w, 503, map[string]any{"error": "wechat onboard not available"})
		return
	}
	s.sup.wechatOnboard.Cancel()
	writeJSON(w, 200, map[string]any{"ok": true, "state": wechat.OnboardIdle})
}

func (s *Server) superFeishuReply(w http.ResponseWriter, r *http.Request) {
	if s.sup == nil || s.sup.feishu == nil {
		writeJSON(w, 503, map[string]any{"error": "feishu integration not available"})
		return
	}
	var body struct {
		ChatID           string       `json:"chat_id"`
		ReplyToMessageID string       `json:"reply_to_message_id"`
		Text             string       `json:"text"`
		Confirm          confirmParam `json:"confirm"`
		ApprovalToken    string       `json:"approval_token"`
		NoMention        bool         `json:"no_mention"`
	}
	if !decode(w, r, &body) {
		return
	}
	confirmed, token := resolveConfirmToken(body.Confirm, body.ApprovalToken)
	if !confirmed {
		writeJSON(w, 400, map[string]any{"error": "必须先获主人明确确认并传入有效审批令牌（confirm / approval_token）才能向飞书群回复"})
		return
	}
	targetKey := strings.TrimSpace(body.ChatID) + ":" + strings.TrimSpace(body.ReplyToMessageID)
	payloadSHA := sha256HexString(strings.TrimSpace(body.Text))
	autoApproved := token == "" && s.sup.isFeishuChatAutoApproved(body.ChatID)
	if !autoApproved {
		if err := s.sup.validateApprovalTokenWithPayload(token, approvalActionFeishuReply, targetKey, payloadSHA); err != nil {
			writeApprovalError(w, err)
			return
		}
	}
	var lease *approvalLease
	defer func() { _ = lease.Release() }() // a no-op once settled
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	receipt, err := s.sup.feishu.ReplyFeedbackGroup(ctx, body.ChatID, body.ReplyToMessageID, body.Text, FeishuFeedbackReplyOptions{
		NoMention: body.NoMention,
		BeforeSend: func() error {
			if autoApproved {
				return nil
			}
			var leaseErr error
			lease, leaseErr = s.sup.acquireApprovalLeaseWithPayload(token, approvalActionFeishuReply, targetKey, payloadSHA)
			return leaseErr
		},
	})
	if err != nil {
		if approvalErrCode(err) != "" {
			writeApprovalError(w, err)
			return
		}
		if serr := lease.settle(err); serr != nil {
			log.Printf("feishu-ws: settle approval lease after failed send: %v", serr)
		}
		msg := err.Error()
		if s.sup.integrations != nil {
			msg = s.sup.integrations.redact(msg)
		}
		status := http.StatusBadRequest
		if strings.Contains(msg, "feishu feedback reply failed") {
			status = http.StatusBadGateway
		}
		if integration.IsOutboundUnknown(err) {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": outboundUnknownMessage + "（" + msg + "）", "code": "outbound_result_unknown"})
			return
		}
		writeJSON(w, status, map[string]any{"error": msg})
		return
	}
	if err := lease.Commit(); err != nil {
		log.Printf("feishu-ws: commit approval lease after send: %v", err)
	}
	writeJSON(w, 200, map[string]any{
		"ok":                  true,
		"kind":                feishuKind,
		"chat_id":             receipt.ChatID,
		"reply_to_message_id": strings.TrimSpace(body.ReplyToMessageID),
		"message_id":          receipt.ExternalID,
	})
}

func (s *Server) superForgeComment(w http.ResponseWriter, r *http.Request) {
	if s.sup == nil || s.sup.integrations == nil {
		writeJSON(w, 503, map[string]any{"error": "integrations manager not ready"})
		return
	}
	kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	var req struct {
		Thread        string       `json:"thread"`
		Repo          string       `json:"repo"`
		Number        int          `json:"number"`
		Kind          string       `json:"kind"`
		Body          string       `json:"body"`
		Text          string       `json:"text"`
		Confirm       confirmParam `json:"confirm"`
		ApprovalToken string       `json:"approval_token"`
	}
	if !decode(w, r, &req) {
		return
	}
	confirmed, token := resolveConfirmToken(req.Confirm, req.ApprovalToken)
	if !confirmed {
		writeJSON(w, 400, map[string]any{"error": "必须先获主人明确确认并传入有效审批令牌（confirm / approval_token）才能在远端发表评论"})
		return
	}
	commentBody := strings.TrimSpace(req.Body)
	if commentBody == "" {
		commentBody = strings.TrimSpace(req.Text)
	}
	payloadSHA := sha256HexString(commentBody)
	preTarget := strings.TrimSpace(req.Thread)
	if preTarget == "" && strings.TrimSpace(req.Repo) != "" && req.Number > 0 {
		preTarget = fmt.Sprintf("%s:%s#%d", kind, gitforge.NormalizeRepo(req.Repo), req.Number)
	}
	if err := s.sup.validateApprovalTokenWithPayload(token, approvalActionForgeComment, preTarget, payloadSHA); err != nil {
		writeApprovalError(w, err)
		return
	}
	repo := strings.TrimSpace(req.Repo)
	number := req.Number
	if strings.TrimSpace(req.Thread) != "" {
		prov, trRepo, trNum, ok := gitforge.ParseThread(req.Thread)
		if !ok {
			writeJSON(w, 400, map[string]any{"error": "无效的 thread 格式，应为 <provider>:<owner>/<repo>#<number>"})
			return
		}
		if prov != kind {
			writeJSON(w, 400, map[string]any{"error": fmt.Sprintf("thread 所属平台 %q 与目标接入 %q 不一致", prov, kind)})
			return
		}
		if repo != "" && gitforge.NormalizeRepo(repo) != trRepo {
			writeJSON(w, 400, map[string]any{"error": "repo 与 thread 中的仓库不一致"})
			return
		}
		if number > 0 && number != trNum {
			writeJSON(w, 400, map[string]any{"error": "number 与 thread 中的编号不一致"})
			return
		}
		repo = trRepo
		number = trNum
	}
	if commentBody == "" {
		writeJSON(w, 400, map[string]any{"error": "评论内容不能为空"})
		return
	}

	adapter := s.sup.integrations.Adapter(kind)
	if adapter == nil {
		writeJSON(w, 404, map[string]any{"error": fmt.Sprintf("未找到代码托管接入：%s", kind)})
		return
	}
	ga, ok := adapter.(forgeIntegration)
	if !ok {
		writeJSON(w, 400, map[string]any{"error": fmt.Sprintf("接入 %s 不支持发表代码托管评论", kind)})
		return
	}

	finalTarget := fmt.Sprintf("%s:%s#%d", kind, gitforge.NormalizeRepo(repo), number)
	lease, err := s.sup.acquireApprovalLeaseWithPayload(token, approvalActionForgeComment, finalTarget, payloadSHA)
	if err != nil {
		writeApprovalError(w, err)
		return
	}
	defer func() { _ = lease.Release() }()

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := ga.PostComment(ctx, gitforge.CommentTarget{
		Repo:   repo,
		Number: number,
		Kind:   strings.TrimSpace(req.Kind),
	}, commentBody)
	if err != nil {
		if serr := lease.settle(err); serr != nil {
			log.Printf("gitforge %s: settle approval lease after failed comment: %v", kind, serr)
		}
		if integration.IsOutboundUnknown(err) {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": outboundUnknownMessage + "（" + err.Error() + "）", "code": "outbound_result_unknown"})
			return
		}
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	if err := lease.Commit(); err != nil {
		log.Printf("gitforge %s: commit approval lease after comment: %v", kind, err)
	}
	writeJSON(w, 200, map[string]any{
		"ok":         true,
		"provider":   res.Provider,
		"repo":       res.Repo,
		"number":     res.Number,
		"comment_id": res.CommentID,
		"url":        res.URL,
	})
}

func (s *Server) superTestNotify(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	raw, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
	if len(strings.TrimSpace(string(raw))) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	targetURL := strings.TrimSpace(body.URL)
	if targetURL == "" {
		s.sup.mu.Lock()
		targetURL = strings.TrimSpace(s.sup.st.Settings.NotifyWebhook)
		s.sup.mu.Unlock()
	}
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		writeJSON(w, 400, map[string]any{"error": "请填写以 http:// 或 https:// 开头的推送地址"})
		return
	}
	msg := "Calico · 测试提醒：通用单向推送通路正常。"
	payload, _ := json.Marshal(map[string]any{
		"msg_type": "text", "content": map[string]string{"text": msg},
		"text": msg,
	})
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, strings.NewReader(string(payload)))
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": "推送地址格式无效"})
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		writeJSON(w, 502, map[string]any{"error": "发送失败：" + err.Error()})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		writeJSON(w, 502, map[string]any{"error": fmt.Sprintf("目标地址返回 HTTP %d", resp.StatusCode)})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message": fmt.Sprintf("测试提醒已发送（HTTP %d）", resp.StatusCode)})
}
