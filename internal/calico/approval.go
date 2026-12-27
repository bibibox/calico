package calico

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	approvalTokenPrefix = "apv_"

	approvalStatusPending  = "pending"
	approvalStatusActive   = "active"
	approvalStatusInFlight = "in_flight"
	approvalStatusUsed     = "used"
	approvalStatusRevoked  = "revoked"

	approvalActionAny          = ""
	approvalActionFeishuReply  = "feishu_reply"
	approvalActionForgeComment = "forge_comment"

	// Opt-in server-side unattended external-send allowlists. Read solely from
	// Hub startup environment variables; empty by default (strict interactive
	// one-time approval tokens for every external send).
	autoApproveFeishuChatsEnv = "CALICO_AUTO_APPROVE_FEISHU_CHATS"

	approvalPendingTTL   = 24 * time.Hour
	approvalActiveTTL    = 2 * time.Hour
	approvalRetainWindow = 7 * 24 * time.Hour
)

type approvalToken struct {
	Token         string    `json:"token"`
	EntryID       string    `json:"entry_id"`
	Thread        string    `json:"thread,omitempty"`
	Action        string    `json:"action,omitempty"`
	Target        string    `json:"target,omitempty"`
	PayloadSHA256 string    `json:"payload_sha256,omitempty"`
	Options       []string  `json:"options,omitempty"`
	ApproveOpts   []string  `json:"approve_opts,omitempty"`
	Status        string    `json:"status"`
	PickedOption  string    `json:"picked_option,omitempty"`
	TriggerID     string    `json:"trigger_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	ActivatedAt   time.Time `json:"activated_at,omitempty"`
	ExpiresAt     time.Time `json:"expires_at"`
	UsedAt        time.Time `json:"used_at,omitempty"`
	UsedAction    string    `json:"used_action,omitempty"`
	UsedTarget    string    `json:"used_target,omitempty"`
}

type approvalConsumeRequest struct {
	Token         string `json:"token"`
	Action        string `json:"action"`
	Target        string `json:"target,omitempty"`
	PayloadSHA256 string `json:"payload_sha256,omitempty"`
}

// approvalConsumeResult carries the verified, atomically consumed approval
// token metadata returned by POST /api/super/approvals/consume.
type approvalConsumeResult struct {
	Token         string    `json:"token"`
	Action        string    `json:"action"`
	Target        string    `json:"target"`
	PayloadSHA256 string    `json:"payload_sha256"`
	ConsumedAt    time.Time `json:"consumed_at"`
}

// ApprovalError carries a structured HTTP status and machine-readable code for
// deferred external-send approval token validation failures.
type ApprovalError struct {
	Code    string
	Status  int
	Message string
}

func (e *ApprovalError) Error() string { return e.Message }

func approvalHTTPStatus(err error) int {
	var ae *ApprovalError
	if errors.As(err, &ae) && ae.Status >= 400 {
		return ae.Status
	}
	return http.StatusForbidden
}

func approvalErrCode(err error) string {
	var ae *ApprovalError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

// confirmParam decodes JSON "confirm" as either a legacy boolean (true/false)
// or a direct approval token string ("apv_..."), preserving backward
// compatibility while allowing compact single-field payloads.
type confirmParam struct {
	Confirmed bool
	Token     string
}

func (c *confirmParam) UnmarshalJSON(b []byte) error {
	raw := strings.TrimSpace(string(b))
	if raw == "" || raw == "null" {
		*c = confirmParam{}
		return nil
	}
	var bv bool
	if err := json.Unmarshal(b, &bv); err == nil {
		c.Confirmed = bv
		c.Token = ""
		return nil
	}
	var sv string
	if err := json.Unmarshal(b, &sv); err == nil {
		s := strings.TrimSpace(sv)
		switch strings.ToLower(s) {
		case "", "false", "0", "no":
			c.Confirmed = false
			c.Token = ""
		case "true", "1", "yes":
			c.Confirmed = true
			c.Token = ""
		default:
			c.Confirmed = true
			c.Token = s
		}
		return nil
	}
	return fmt.Errorf("confirm must be boolean or approval token string")
}

func resolveConfirmToken(c confirmParam, explicitToken string) (confirmed bool, token string) {
	tok := strings.TrimSpace(explicitToken)
	if tok == "" {
		tok = strings.TrimSpace(c.Token)
	}
	return c.Confirmed || tok != "", tok
}

// confirmFlag implements flag.Value with IsBoolFlag() so CLI subcommands accept
// both legacy `--confirm <text>` (without consuming `<text>`) and upgraded
// `--confirm=<approval_token> <text>`.
type confirmFlag struct {
	confirmed bool
	token     string
}

func (f *confirmFlag) IsBoolFlag() bool { return true }

func (f *confirmFlag) String() string {
	if f.token != "" {
		return f.token
	}
	return strconv.FormatBool(f.confirmed)
}

func (f *confirmFlag) Set(v string) error {
	s := strings.TrimSpace(v)
	switch strings.ToLower(s) {
	case "", "true", "1", "yes":
		f.confirmed = true
	case "false", "0", "no":
		f.confirmed = false
		f.token = ""
	default:
		f.confirmed = true
		f.token = s
	}
	return nil
}

const (
	approvalTokenSelectCols = `token, entry_id, thread, action, target, payload_sha256, options_json, approve_opts, status, picked_option, trigger_id, created_at, activated_at, expires_at, used_at, used_action, used_target`

	supportedApprovalActionsDesc = "feishu_reply | forge_comment | plugin:<id>:<verb>"
)

var approvalPluginActionRe = regexp.MustCompile(`^plugin:[a-z0-9][a-z0-9_-]{0,31}:[a-z0-9][a-z0-9_-]{0,31}$`)

func isValidApprovalPayloadSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func normalizeApprovalPayloadSHA256(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", true
	}
	if !isValidApprovalPayloadSHA256(s) {
		return "", false
	}
	return s, true
}

func normalizeApprovalAction(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "":
		return approvalActionAny, true
	case "feishu", "feishu_reply", "feishu-reply":
		return approvalActionFeishuReply, true
	case "forge", "forge_comment", "forge-comment":
		return approvalActionForgeComment, true
	default:
		if approvalPluginActionRe.MatchString(s) {
			return s, true
		}
		return "", false
	}
}

func newApprovalTokenString() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return approvalTokenPrefix + hex.EncodeToString(b[:])
}

func (sp *Super) ensureApprovalTokensLoadedLocked() {
	if sp.approvalTokens == nil {
		sp.approvalTokens = map[string]*approvalToken{}
	}
	if sp.approvalLegacyCutoff.IsZero() {
		sp.approvalLegacyCutoffLocked(sp.now())
	}
	if sp.approvalLoaded || sp.db == nil {
		sp.approvalLoaded = true
		return
	}
	sp.approvalLoaded = true
	cutoff := sp.now().Add(-approvalRetainWindow).Unix()
	rows, err := sp.db.Query(`SELECT `+approvalTokenSelectCols+` FROM approval_tokens WHERE created_at >= ?`, cutoff)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		rec := scanApprovalTokenRow(rows)
		if rec != nil && rec.Token != "" {
			sp.approvalTokens[rec.Token] = rec
		}
	}
}

func cloneApprovalToken(rec *approvalToken) *approvalToken {
	if rec == nil {
		return nil
	}
	cp := *rec
	cp.Options = slices.Clone(rec.Options)
	cp.ApproveOpts = slices.Clone(rec.ApproveOpts)
	return &cp
}

func loadApprovalTokenByToken(db *sql.DB, tok string) *approvalToken {
	if db == nil || strings.TrimSpace(tok) == "" {
		return nil
	}
	row := db.QueryRow(`SELECT `+approvalTokenSelectCols+` FROM approval_tokens WHERE token = ?`, strings.TrimSpace(tok))
	return scanApprovalTokenRow(row)
}

func loadLatestApprovalTokenByEntry(db *sql.DB, entryID string) *approvalToken {
	if db == nil || strings.TrimSpace(entryID) == "" {
		return nil
	}
	row := db.QueryRow(`SELECT `+approvalTokenSelectCols+` FROM approval_tokens WHERE entry_id = ? ORDER BY created_at DESC LIMIT 1`, strings.TrimSpace(entryID))
	return scanApprovalTokenRow(row)
}

func formatApprovalScopeSummary(action, target, payloadSHA string) string {
	var parts []string
	if a := strings.TrimSpace(action); a != "" {
		parts = append(parts, "action="+a)
	}
	if tgt := strings.TrimSpace(target); tgt != "" {
		parts = append(parts, "target="+tgt)
	}
	if sha := strings.TrimSpace(payloadSHA); sha != "" {
		parts = append(parts, "payload_sha256="+sha)
	}
	return strings.Join(parts, " ")
}

func setApprovalMetaOnTrigger(t *Trigger, action, target, payloadSHA string) {
	if t == nil {
		return
	}
	a := strings.TrimSpace(action)
	tgt := strings.TrimSpace(target)
	sha := strings.TrimSpace(payloadSHA)
	if a == "" && tgt == "" && sha == "" {
		return
	}
	if t.Meta == nil {
		t.Meta = map[string]string{}
	}
	if a != "" {
		t.Meta[triggerMetaApprovalAction] = a
	}
	if tgt != "" {
		t.Meta[triggerMetaApprovalTarget] = tgt
	}
	if sha != "" {
		t.Meta[triggerMetaApprovalPayload] = sha
	}
}

func (sp *Super) attachActivatedApprovalToTriggerLocked(t *Trigger, tok string) {
	if t == nil || strings.TrimSpace(tok) == "" {
		return
	}
	t.ApprovalToken = strings.TrimSpace(tok)
	if sp == nil {
		return
	}
	if rec := sp.lookupApprovalTokenLocked(t.ApprovalToken); rec != nil {
		setApprovalMetaOnTrigger(t, rec.Action, rec.Target, rec.PayloadSHA256)
	}
}

func (sp *Super) findApprovalByEntryInMemLocked(entryID string) *approvalToken {
	if sp == nil || entryID == "" {
		return nil
	}
	var best *approvalToken
	for _, rec := range sp.approvalTokens {
		if rec != nil && rec.EntryID == entryID {
			if best == nil || rec.CreatedAt.After(best.CreatedAt) {
				best = rec
			}
		}
	}
	return best
}

func (sp *Super) approvalLegacyCutoffLocked(now time.Time) time.Time {
	if sp == nil {
		return now
	}
	if sp.approvalLegacyCutoff.IsZero() {
		if !sp.hubStartAt.IsZero() {
			sp.approvalLegacyCutoff = sp.hubStartAt
		} else {
			sp.approvalLegacyCutoff = now
		}
	}
	return sp.approvalLegacyCutoff
}

// allowLegacyEmptyActionApprovalLocked permits only pre-upgrade active
// empty-action tokens still within the <=2h active TTL transition window.
// New cards never mint or activate empty-action tokens.
func (sp *Super) allowLegacyEmptyActionApprovalLocked(rec *approvalToken, now time.Time) bool {
	if sp == nil || rec == nil || strings.TrimSpace(rec.Action) != "" || rec.Status != approvalStatusActive {
		return false
	}
	if rec.ExpiresAt.IsZero() || now.After(rec.ExpiresAt) {
		return false
	}
	if rec.ExpiresAt.Sub(now) > approvalActiveTTL {
		return false
	}
	if rec.ActivatedAt.IsZero() || rec.ExpiresAt.Sub(rec.ActivatedAt) > approvalActiveTTL {
		return false
	}
	cutoff := sp.approvalLegacyCutoffLocked(now)
	if now.After(cutoff.Add(approvalActiveTTL)) {
		return false
	}
	return rec.ActivatedAt.Before(cutoff)
}

type approvalScanner interface {
	Scan(dest ...any) error
}

func scanApprovalTokenRowErr(s approvalScanner) (*approvalToken, error) {
	var (
		rec                    approvalToken
		optsJSON, approveJSON  string
		createdAt, activatedAt int64
		expiresAt, usedAt      int64
	)
	if err := s.Scan(
		&rec.Token, &rec.EntryID, &rec.Thread, &rec.Action, &rec.Target, &rec.PayloadSHA256,
		&optsJSON, &approveJSON, &rec.Status, &rec.PickedOption, &rec.TriggerID,
		&createdAt, &activatedAt, &expiresAt, &usedAt, &rec.UsedAction, &rec.UsedTarget,
	); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(optsJSON), &rec.Options)
	_ = json.Unmarshal([]byte(approveJSON), &rec.ApproveOpts)
	if createdAt > 0 {
		rec.CreatedAt = time.Unix(createdAt, 0)
	}
	if activatedAt > 0 {
		rec.ActivatedAt = time.Unix(activatedAt, 0)
	}
	if expiresAt > 0 {
		rec.ExpiresAt = time.Unix(expiresAt, 0)
	}
	if usedAt > 0 {
		rec.UsedAt = time.Unix(usedAt, 0)
	}
	return &rec, nil
}

func scanApprovalTokenRow(s approvalScanner) *approvalToken {
	rec, _ := scanApprovalTokenRowErr(s)
	return rec
}

func (sp *Super) persistApprovalTokenLocked(rec *approvalToken) error {
	if sp.humanWrite != nil {
		sp.humanWrite.approvals[rec.Token] = rec
		return nil
	}
	if sp.db == nil || rec == nil || rec.Token == "" {
		return nil
	}
	return writeApprovalToken(sp.db, rec)
}

func writeApprovalToken(tx sqlExecer, rec *approvalToken) error {
	optsJSON, _ := json.Marshal(rec.Options)
	approveJSON, _ := json.Marshal(rec.ApproveOpts)
	var activatedUnix, usedUnix int64
	if !rec.ActivatedAt.IsZero() {
		activatedUnix = rec.ActivatedAt.Unix()
	}
	if !rec.UsedAt.IsZero() {
		usedUnix = rec.UsedAt.Unix()
	}
	_, err := tx.Exec(`
		INSERT INTO approval_tokens(
			token, entry_id, thread, action, target, payload_sha256, options_json, approve_opts,
			status, picked_option, trigger_id, created_at, activated_at, expires_at,
			used_at, used_action, used_target
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(token) DO UPDATE SET
			entry_id=excluded.entry_id,
			thread=excluded.thread,
			action=excluded.action,
			target=excluded.target,
			payload_sha256=excluded.payload_sha256,
			options_json=excluded.options_json,
			approve_opts=excluded.approve_opts,
			status=excluded.status,
			picked_option=excluded.picked_option,
			trigger_id=excluded.trigger_id,
			activated_at=excluded.activated_at,
			expires_at=excluded.expires_at,
			used_at=excluded.used_at,
			used_action=excluded.used_action,
			used_target=excluded.used_target
	`, rec.Token, rec.EntryID, rec.Thread, rec.Action, rec.Target, rec.PayloadSHA256, string(optsJSON), string(approveJSON),
		rec.Status, rec.PickedOption, rec.TriggerID, rec.CreatedAt.Unix(), activatedUnix, rec.ExpiresAt.Unix(),
		usedUnix, rec.UsedAction, rec.UsedTarget)
	return err
}

func (sp *Super) pruneApprovalTokensLocked(now time.Time) {
	cutoff := now.Add(-approvalRetainWindow)
	for tok, rec := range sp.approvalTokens {
		if rec == nil || (rec.Status != approvalStatusPending && rec.Status != approvalStatusActive && rec.Status != approvalStatusInFlight && rec.CreatedAt.Before(cutoff)) {
			delete(sp.approvalTokens, tok)
		}
	}
	if sp.db != nil {
		_, _ = sp.db.Exec(`DELETE FROM approval_tokens WHERE status IN ('used','revoked') AND created_at < ?`, cutoff.Unix())
	}
}

func (sp *Super) lookupApprovalTokenLocked(token string) *approvalToken {
	sp.ensureApprovalTokensLoadedLocked()
	if rec, ok := sp.approvalTokens[token]; ok && rec != nil {
		return rec
	}
	if sp.db == nil {
		return nil
	}
	row := sp.db.QueryRow(`SELECT `+approvalTokenSelectCols+` FROM approval_tokens WHERE token = ?`, token)
	rec := scanApprovalTokenRow(row)
	if rec != nil {
		sp.approvalTokens[rec.Token] = rec
	}
	return rec
}

func (sp *Super) findApprovalByEntryLocked(entryID string) *approvalToken {
	if entryID == "" {
		return nil
	}
	sp.ensureApprovalTokensLoadedLocked()
	var best *approvalToken
	for _, rec := range sp.approvalTokens {
		if rec != nil && rec.EntryID == entryID {
			if best == nil || rec.CreatedAt.After(best.CreatedAt) {
				best = rec
			}
		}
	}
	if best != nil || sp.db == nil {
		return best
	}
	row := sp.db.QueryRow(`SELECT `+approvalTokenSelectCols+` FROM approval_tokens WHERE entry_id = ? ORDER BY created_at DESC LIMIT 1`, entryID)
	rec := scanApprovalTokenRow(row)
	if rec != nil {
		sp.approvalTokens[rec.Token] = rec
	}
	return rec
}

type approvalScope struct {
	action, target, payloadSHA256 string
	approveOpts                   []string
	label                         string
}

func normalizeApprovalScope(action, target, payloadSHA256 string, approveOpts, options []string) (approvalScope, error) {
	normAction, ok := normalizeApprovalAction(action)
	if !ok {
		return approvalScope{}, fmt.Errorf("invalid approval_action %q (supported: %s)", action, supportedApprovalActionsDesc)
	}
	normPayload, ok := normalizeApprovalPayloadSHA256(payloadSHA256)
	if !ok {
		return approvalScope{}, errors.New("invalid approval_payload_sha256: must be 64 lowercase hex characters")
	}
	scope := approvalScope{action: normAction, target: strings.TrimSpace(target), payloadSHA256: normPayload, label: normAction}
	if scope.action == "" {
		if scope.target != "" || scope.payloadSHA256 != "" || len(approveOpts) > 0 {
			return approvalScope{}, fmt.Errorf("approval scope parameters (--approval-target / --approval-payload-sha256 / --approve-opt) require an explicit --approval-action (supported: %s)", supportedApprovalActionsDesc)
		}
		return approvalScope{}, nil
	}
	if len(options) == 0 {
		return approvalScope{}, errors.New("approval scope requires reply options")
	}
	if len(options) > 2 && len(approveOpts) == 0 {
		return approvalScope{}, errors.New("approval scope with more than 2 options requires --approve-opt")
	}
	if len(options) <= 2 && len(approveOpts) == 0 && isDeclineApprovalOption(options[0]) {
		return approvalScope{}, errors.New("approval scope with non-approving first option requires --approve-opt")
	}
	for _, raw := range approveOpts {
		label := strings.TrimSpace(raw)
		if idx, err := strconv.Atoi(label); err == nil && idx >= 1 && idx <= len(options) {
			label = options[idx-1]
		}
		matched, ok := matchApprovalOption(options, label)
		if !ok {
			return approvalScope{}, fmt.Errorf("approval option %q does not match a reply option", raw)
		}
		scope.approveOpts = append(scope.approveOpts, matched)
	}
	return scope, nil
}

// issueApprovalTokenLocked saves the entire pending scope before its card can
// be published. Caller holds sp.mu.
func (sp *Super) issueApprovalTokenLocked(e *Entry, scope approvalScope, now time.Time) error {
	sp.ensureApprovalTokensLoadedLocked()
	rec := &approvalToken{
		Token:         newApprovalTokenString(),
		EntryID:       e.ID,
		Thread:        normalizeThreadID(e.Thread),
		Action:        scope.action,
		Target:        scope.target,
		PayloadSHA256: scope.payloadSHA256,
		Options:       slices.Clone(e.Options),
		ApproveOpts:   scope.approveOpts,
		Status:        approvalStatusPending,
		CreatedAt:     now,
		ExpiresAt:     now.Add(approvalPendingTTL),
	}
	if err := sp.persistApprovalTokenLocked(rec); err != nil {
		return fmt.Errorf("persist pending approval: %w", err)
	}
	sp.approvalTokens[rec.Token] = rec
	if len(sp.approvalTokens) > 512 {
		sp.pruneApprovalTokensLocked(now)
	}
	return nil
}

const (
	defaultDelegateDecisionLabelZH = "就决定交给你了"
	defaultDelegateDecisionLabelEN = "Your call"
)

func normalizeDecisionOptionText(raw string) string {
	s := strings.NewReplacer("*", "", "_", "", "`", "", "~", "").Replace(raw)
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "「『\"'[]()（）【】.。!！?？:：;；…~～")
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func isDelegateDecisionOptionMatch(raw, customLabel string) bool {
	norm := normalizeDecisionOptionText(raw)
	if norm == "" {
		return false
	}
	if norm == normalizeDecisionOptionText(defaultDelegateDecisionLabelZH) ||
		norm == normalizeDecisionOptionText(defaultDelegateDecisionLabelEN) {
		return true
	}
	if custom := normalizeDecisionOptionText(customLabel); custom != "" && norm == custom {
		return true
	}
	return false
}

func entryHasExplicitExternalApproval(e *Entry) bool {
	if e == nil {
		return false
	}
	return strings.TrimSpace(e.ApprovalAction) != ""
}

func approvalTokenHasExplicitScope(rec *approvalToken) bool {
	if rec == nil {
		return false
	}
	return strings.TrimSpace(rec.Action) != "" ||
		strings.TrimSpace(rec.Target) != "" ||
		strings.TrimSpace(rec.PayloadSHA256) != "" ||
		len(rec.ApproveOpts) > 0
}

func (sp *Super) entryHasExternalApprovalLocked(e *Entry) bool {
	if e == nil {
		return false
	}
	if entryHasExplicitExternalApproval(e) {
		return true
	}
	if sp != nil {
		if approvalTokenHasExplicitScope(sp.findApprovalByEntryLocked(e.ID)) {
			return true
		}
		if e.Re != nil && strings.TrimSpace(e.Re.Entry) != "" {
			if ref := sp.findEntryLocked(e.Re.Entry); ref != nil {
				if entryHasExplicitExternalApproval(ref) || approvalTokenHasExplicitScope(sp.findApprovalByEntryLocked(ref.ID)) {
					return true
				}
			}
		}
	}
	return false
}

func (sp *Super) isDelegateDecisionLabelLocked(label string) bool {
	custom := ""
	if sp != nil && sp.st != nil {
		custom = sp.st.Settings.delegateDecisionLabel()
	}
	return isDelegateDecisionOptionMatch(label, custom)
}

var (
	declineExactOptions = map[string]bool{
		"no": true, "cancel": true, "skip": true, "ignore": true, "dismiss": true,
		"reject": true, "decline": true, "abort": true, "close": true, "drop": true,
		"pass": true, "nevermind": true, "never mind": true, "not now": true, "later": true,
		"don't send": true, "do not send": true, "don't reply": true, "do not reply": true,
		"don't post": true, "do not post": true, "don't comment": true, "do not comment": true,
		"view draft": true, "preview draft": true, "inspect draft": true,
		"取消": true, "拒绝": true, "驳回": true, "忽略": true, "跳过": true, "放弃": true,
		"关闭": true, "算了": true, "不用": true, "不用了": true, "停止": true, "终止": true,
		"不发": true, "不发送": true, "不回": true, "不回复": true, "不评论": true,
		"先不发": true, "先不回": true, "先不发送": true, "先不回复": true, "先不评论": true,
		"暂不": true, "暂不发": true, "暂不回": true, "暂不处理": true, "暂不发送": true, "暂不回复": true, "暂不评论": true,
		"别发": true, "不要发": true, "别回": true, "不要回": true,
		"再想想": true, "稍后": true, "查看草稿": true, "先看草稿": true,
	}
	declineLeadingENRe = regexp.MustCompile(`(?i)^(?:cancel|skip|ignore|dismiss|reject|decline|abort|view\s+draft|preview\s+draft|don't\s+(?:send|reply|post|comment)|do\s+not\s+(?:send|reply|post|comment)|no\b)(?:[\s:：,，.。!！—\-]|$)`)
	declineLeadingZH   = []string{
		"先不发", "先不回", "先不发送", "先不回复", "先不评论",
		"暂不发", "暂不回", "暂不处理", "暂不发送", "暂不回复", "暂不评论", "暂不",
		"不要发", "不要回", "别发", "别回", "不发送", "不回复", "不评论", "不发", "不回",
		"取消", "拒绝", "驳回", "忽略", "跳过", "放弃", "再想想", "查看草稿", "先看草稿",
	}
)

func isDeclineApprovalOption(label string) bool {
	s := strings.TrimSpace(stripMarkdownInline(label))
	if s == "" {
		return true
	}
	low := strings.ToLower(strings.TrimRight(s, ".。!！"))
	if declineExactOptions[low] {
		return true
	}
	if declineLeadingENRe.MatchString(low) {
		return true
	}
	for _, p := range declineLeadingZH {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

var approvalRecommendedSuffixRe = regexp.MustCompile(`(?i)\s*[（(]\s*(?:推荐|recommended)\s*[）)]\s*$`)

// stripApprovalRecommendedSuffix strips a common trailing "(Recommended)" or
// "（推荐）" annotation from an option label so `--approve-opt "确认发送"`
// matches `--opt "确认发送（推荐）"` (and vice versa) without weakening scope.
func stripApprovalRecommendedSuffix(s string) string {
	return strings.TrimSpace(approvalRecommendedSuffixRe.ReplaceAllString(strings.TrimSpace(s), ""))
}

// matchApprovalOption resolves raw against declared options, preferring an
// exact case-insensitive match and falling back to an unambiguous match after
// stripping trailing "（推荐）" / "(Recommended)" suffixes.
func matchApprovalOption(options []string, raw string) (string, bool) {
	label := strings.TrimSpace(raw)
	if label == "" {
		return "", false
	}
	for _, opt := range options {
		trimmed := strings.TrimSpace(opt)
		if trimmed != "" && strings.EqualFold(label, trimmed) {
			return trimmed, true
		}
	}
	base := stripApprovalRecommendedSuffix(label)
	if base == "" {
		return "", false
	}
	var matched string
	hits := 0
	for _, opt := range options {
		trimmed := strings.TrimSpace(opt)
		if trimmed == "" {
			continue
		}
		if optBase := stripApprovalRecommendedSuffix(trimmed); optBase != "" && strings.EqualFold(base, optBase) {
			matched = trimmed
			hits++
		}
	}
	if hits == 1 {
		return matched, true
	}
	return "", false
}

func containsApprovalOption(options []string, label string) bool {
	_, ok := matchApprovalOption(options, label)
	return ok
}

// activateApprovalOnPickLocked activates the pending approval token bound to
// entryID only when the human explicitly picks an approving option:
//   - when --approve-opt is bound, pickedLabel must match ApproveOpts;
//   - otherwise, simple 1-2 option cards allow only a non-declining first option;
//   - pre-upgrade in-flight scoped 3+ option cards without ApproveOpts remain
//     activatable on non-declining declared options (new scoped 3+ cards require
//     --approve-opt at publish time; unscoped 3+ cards always fail closed).
//
// Delegate-decision labels never activate an approval token. Any non-approving
// pick revokes the pending token. Caller holds sp.mu.
func (sp *Super) activateApprovalOnPickLocked(entryID, pickedLabel, triggerID string, now time.Time) (string, bool) {
	if sp == nil || entryID == "" {
		return "", false
	}
	rec := sp.findApprovalByEntryLocked(entryID)
	if rec == nil || rec.Status != approvalStatusPending {
		return "", false
	}
	if now.IsZero() {
		now = sp.now()
	}
	if strings.TrimSpace(rec.Action) == "" {
		// Pre-upgrade pending unscoped --opt card: never activate or inject a
		// new empty-action pseudo-token after the dual-track closure.
		rec.Status = approvalStatusRevoked
		sp.persistApprovalTokenLocked(rec)
		return "", false
	}
	if !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
		rec.Status = approvalStatusRevoked
		sp.persistApprovalTokenLocked(rec)
		return "", false
	}
	picked := strings.TrimSpace(pickedLabel)
	approved := false
	if picked != "" && !sp.isDelegateDecisionLabelLocked(picked) {
		switch {
		case len(rec.ApproveOpts) > 0:
			approved = containsApprovalOption(rec.ApproveOpts, picked)
		case len(rec.Options) == 1 || len(rec.Options) == 2:
			first := strings.TrimSpace(rec.Options[0])
			approved = first != "" && strings.EqualFold(first, picked) && !isDeclineApprovalOption(picked)
		case len(rec.Options) > 2 && approvalTokenHasExplicitScope(rec):
			approved = containsApprovalOption(rec.Options, picked) && !isDeclineApprovalOption(picked)
		}
	}
	rec.PickedOption = picked
	rec.TriggerID = strings.TrimSpace(triggerID)
	if !approved {
		rec.Status = approvalStatusRevoked
		sp.persistApprovalTokenLocked(rec)
		return "", false
	}
	rec.Status = approvalStatusActive
	rec.ActivatedAt = now
	rec.ExpiresAt = now.Add(approvalActiveTTL)
	sp.persistApprovalTokenLocked(rec)
	return rec.Token, true
}

// revokeApprovalForEntryLocked revokes any pending approval token bound to
// entryID (e.g. when the card is dismissed or superseded). Caller holds sp.mu.
func (sp *Super) revokeApprovalForEntryLocked(entryID string) {
	if sp == nil || entryID == "" {
		return
	}
	rec := sp.findApprovalByEntryLocked(entryID)
	if rec == nil || rec.Status != approvalStatusPending {
		return
	}
	rec.Status = approvalStatusRevoked
	sp.persistApprovalTokenLocked(rec)
}

func (sp *Super) validateApprovalTokenLocked(rawToken, action, target, payloadSHA string, now time.Time) (*approvalToken, error) {
	tok := strings.TrimSpace(rawToken)
	if tok == "" {
		return nil, &ApprovalError{
			Code:   "approval_required",
			Status: http.StatusForbidden,
			Message: fmt.Sprintf("外发操作缺少有效审批令牌（approval_token）：请先用 `calico reply --opt \"确认发送\" --opt \"取消\" --approval-action %s --approval-target %s` 呈报草稿，待人类点选确认后，使用触发事件中的 `--confirm=<token>` 或 `--approval-token <token>` 执行",
				orStr(action, "<action>"), orStr(target, "<target>")),
		}
	}
	rec := sp.lookupApprovalTokenLocked(tok)
	if rec == nil {
		return nil, &ApprovalError{
			Code:    "approval_invalid",
			Status:  http.StatusForbidden,
			Message: "审批令牌无效或不存在，请先通过 `--opt` 卡片呈报草稿并由人类点选确认",
		}
	}
	switch rec.Status {
	case approvalStatusPending:
		return nil, &ApprovalError{
			Code:    "approval_pending",
			Status:  http.StatusForbidden,
			Message: "审批令牌尚未激活：必须先由人类点选对应 `--opt` 选项触发确认事件后才能执行外发",
		}
	case approvalStatusRevoked:
		return nil, &ApprovalError{
			Code:    "approval_revoked",
			Status:  http.StatusForbidden,
			Message: "审批令牌已失效（对应选项已取消、被拒绝、已关闭或已被新卡片顶替），请重新呈报草稿确认",
		}
	case approvalStatusInFlight:
		return nil, &ApprovalError{
			Code:    "approval_in_flight",
			Status:  http.StatusConflict,
			Message: "审批令牌正在执行外发中（防并发双发），请勿重复提交",
		}
	case approvalStatusUsed:
		return nil, &ApprovalError{
			Code:    "approval_used",
			Status:  http.StatusForbidden,
			Message: "审批令牌已被使用（单次有效，不可重复复用），如需再次外发请重新请人类确认",
		}
	case approvalStatusActive:
		if !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
			return nil, &ApprovalError{
				Code:    "approval_expired",
				Status:  http.StatusForbidden,
				Message: "审批令牌已过期，请重新通过 `--opt` 卡片呈报草稿请人类确认",
			}
		}
	default:
		return nil, &ApprovalError{
			Code:    "approval_invalid",
			Status:  http.StatusForbidden,
			Message: "审批令牌状态异常，已拒绝外发",
		}
	}
	if strings.TrimSpace(rec.Action) == "" {
		if !sp.allowLegacyEmptyActionApprovalLocked(rec, now) {
			return nil, &ApprovalError{
				Code:    "approval_scope_mismatch",
				Status:  http.StatusForbidden,
				Message: fmt.Sprintf("审批令牌缺少显式审批动作（action），不能用于 %s，请使用带 --approval-action %s 的审批卡重新确认", orStr(action, "外发"), orStr(action, "<action>")),
			}
		}
		log.Printf("approval: accepting pre-upgrade legacy empty-action token %s for %s within transition window", rec.Token, action)
	} else if action != "" && rec.Action != action {
		return nil, &ApprovalError{
			Code:    "approval_scope_mismatch",
			Status:  http.StatusForbidden,
			Message: fmt.Sprintf("审批令牌仅限 %s 操作，不能用于 %s", rec.Action, action),
		}
	}
	if rec.Target != "" && target != "" && !strings.EqualFold(strings.TrimSpace(rec.Target), strings.TrimSpace(target)) {
		return nil, &ApprovalError{
			Code:    "approval_target_mismatch",
			Status:  http.StatusForbidden,
			Message: fmt.Sprintf("审批令牌绑定的目标（%s）与当前外发目标（%s）不一致", rec.Target, target),
		}
	}
	if rec.PayloadSHA256 != "" {
		psha := strings.TrimSpace(payloadSHA)
		if psha == "" || subtle.ConstantTimeCompare([]byte(rec.PayloadSHA256), []byte(psha)) != 1 {
			return nil, &ApprovalError{
				Code:    "approval_payload_mismatch",
				Status:  http.StatusForbidden,
				Message: "审批令牌绑定了正文哈希（payload_sha256），外发正文与已确认内容不一致或未提供正文校验",
			}
		}
	}
	return rec, nil
}

// validateApprovalToken checks whether rawToken is an active, unexpired,
// scope-matching approval token without consuming it yet (used before pre-flight
// parameter validation). Tokens bound to a payload_sha256 fail closed here;
// callers with outbound payload bytes use validateApprovalTokenWithPayload.
func (sp *Super) validateApprovalToken(rawToken, action, target string) error {
	return sp.validateApprovalTokenWithPayload(rawToken, action, target, "")
}

// validateApprovalTokenWithPayload checks whether rawToken is an active,
// unexpired, scope-matching approval token. By default tokens authorize
// action+target; byte-level payload_sha256 verification runs only when the
// card explicitly bound approval_payload_sha256.
func (sp *Super) validateApprovalTokenWithPayload(rawToken, action, target, payloadSHA string) error {
	if sp == nil {
		return nil
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	_, err := sp.validateApprovalTokenLocked(rawToken, action, target, payloadSHA, sp.now())
	return err
}

// approvalLease represents an exclusive two-phase execution lease on an active
// approval token (active -> in_flight). Callers MUST Commit() once the external
// write succeeds (in_flight -> used), or Release() if pre-flight checks or
// delivery fail before the write succeeds (in_flight -> active). Calling
// Release() after Commit() is a safe no-op, so callers can `defer lease.Release()`.
type approvalLease struct {
	sp      *Super
	token   string
	action  string
	target  string
	settled bool
}

// acquireApprovalLease atomically transitions an active approval token into
// in_flight to prevent concurrent double-sends while allowing automatic
// rollback to active if delivery fails.
func (sp *Super) acquireApprovalLease(rawToken, action, target string) (*approvalLease, error) {
	return sp.acquireApprovalLeaseWithPayload(rawToken, action, target, "")
}

func (sp *Super) acquireApprovalLeaseWithPayload(rawToken, action, target, payloadSHA string) (*approvalLease, error) {
	if sp == nil {
		return nil, nil
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	now := sp.now()
	rec, err := sp.validateApprovalTokenLocked(rawToken, action, target, payloadSHA, now)
	if err != nil {
		return nil, err
	}
	usedTarget := strings.TrimSpace(target)
	if sp.db != nil {
		nowUnix := now.Unix()
		tx, err := sp.db.Begin()
		if err != nil {
			return nil, fmt.Errorf("begin approval lease tx: %w", err)
		}
		defer tx.Rollback()
		res, err := tx.Exec(`
			UPDATE approval_tokens
			SET status = ?
			WHERE token = ? AND status = ? AND (expires_at = 0 OR expires_at >= ?)
		`, approvalStatusInFlight, rec.Token, approvalStatusActive, nowUnix)
		if err != nil {
			return nil, fmt.Errorf("acquire approval lease: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("check approval lease rows: %w", err)
		}
		if n != 1 {
			var curStatus string
			var curExpires int64
			_ = tx.QueryRow(`SELECT status, expires_at FROM approval_tokens WHERE token = ?`, rec.Token).Scan(&curStatus, &curExpires)
			delete(sp.approvalTokens, rec.Token)
			switch curStatus {
			case approvalStatusInFlight:
				return nil, &ApprovalError{
					Code:    "approval_in_flight",
					Status:  http.StatusConflict,
					Message: "审批令牌正在执行外发中（防并发双发），请勿重复提交",
				}
			case approvalStatusRevoked:
				return nil, &ApprovalError{
					Code:    "approval_revoked",
					Status:  http.StatusForbidden,
					Message: "审批令牌已失效（对应选项已取消、被拒绝、已关闭或已被新卡片顶替），请重新呈报草稿确认",
				}
			case approvalStatusActive:
				if curExpires > 0 && nowUnix > curExpires {
					return nil, &ApprovalError{
						Code:    "approval_expired",
						Status:  http.StatusForbidden,
						Message: "审批令牌已过期，请重新通过 `--opt` 卡片呈报草稿请人类确认",
					}
				}
			}
			return nil, &ApprovalError{
				Code:    "approval_used",
				Status:  http.StatusForbidden,
				Message: "审批令牌已被使用（单次有效，不可重复复用），如需再次外发请重新请人类确认",
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit approval lease tx: %w", err)
		}
	}
	rec.Status = approvalStatusInFlight
	return &approvalLease{
		sp:     sp,
		token:  rec.Token,
		action: action,
		target: usedTarget,
	}, nil
}

// Commit finalizes a leased approval token as permanently used after the
// external write has succeeded (in_flight -> used). Once external delivery has
// succeeded, Commit never rolls the token back to active.
func (l *approvalLease) Commit() error {
	if l == nil || l.sp == nil {
		return nil
	}
	sp := l.sp
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if l.settled {
		return nil
	}
	l.settled = true
	now := sp.now()
	var dbErr error
	if sp.db != nil {
		_, dbErr = sp.db.Exec(`
			UPDATE approval_tokens
			SET status = ?, used_at = ?, used_action = ?, used_target = ?
			WHERE token = ? AND status = ?
		`, approvalStatusUsed, now.Unix(), l.action, l.target, l.token, approvalStatusInFlight)
	}
	if rec := sp.approvalTokens[l.token]; rec != nil {
		rec.Status = approvalStatusUsed
		rec.UsedAt = now
		rec.UsedAction = l.action
		rec.UsedTarget = l.target
	}
	if dbErr != nil {
		return fmt.Errorf("commit approval lease: %w", dbErr)
	}
	return nil
}

// Release rolls an uncommitted in_flight lease back to active so transient
// pre-flight or delivery failures do not burn the human's approval token.
// Calling Release after Commit (or multiple times) is a safe no-op.
func (l *approvalLease) Release() error {
	if l == nil || l.sp == nil {
		return nil
	}
	sp := l.sp
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if l.settled {
		return nil
	}
	l.settled = true
	if sp.db != nil {
		if _, err := sp.db.Exec(`
			UPDATE approval_tokens
			SET status = ?
			WHERE token = ? AND status = ?
		`, approvalStatusActive, l.token, approvalStatusInFlight); err != nil {
			delete(sp.approvalTokens, l.token)
			return fmt.Errorf("release approval lease: %w", err)
		}
	}
	if rec := sp.approvalTokens[l.token]; rec != nil && rec.Status == approvalStatusInFlight {
		rec.Status = approvalStatusActive
	}
	return nil
}

// settle ends a lease after its external write: a write that went out, or may
// have (sendErr marked by outboundUnknown), spends the token; only a write
// that surely never landed rolls it back for a retry. A retry after an unknown
// outcome would send the same message twice.
func (l *approvalLease) settle(sendErr error) error {
	if sendErr == nil || isOutboundUnknown(sendErr) {
		return l.Commit()
	}
	return l.Release()
}

// outboundUnknownError marks an external write whose request may have reached
// the other side with no answer saying whether it landed: a transport error
// or timeout once the request left, a server error, a CLI killed mid-run.
type outboundUnknownError struct{ err error }

func (e *outboundUnknownError) Error() string { return e.err.Error() }
func (e *outboundUnknownError) Unwrap() error { return e.err }

func outboundUnknown(err error) error {
	if err == nil || isOutboundUnknown(err) {
		return err
	}
	return &outboundUnknownError{err}
}

func isOutboundUnknown(err error) bool {
	var u *outboundUnknownError
	return errors.As(err, &u)
}

// outboundUnknownMessage is what a caller is told when such a write fails.
const outboundUnknownMessage = "外发结果未知（请求可能已送达对方），为防重复发送，本次审批令牌已作废；请先核实对方是否已收到，需要重发时再请人类重新确认"

// consumeApprovalToken atomically validates and marks rawToken as used via the
// two-phase lease helpers so each human-approved token can authorize at most
// one external write operation.
func (sp *Super) consumeApprovalToken(rawToken, action, target string) error {
	lease, err := sp.acquireApprovalLease(rawToken, action, target)
	if err != nil {
		return err
	}
	if err := lease.Commit(); err != nil {
		return err
	}
	return nil
}

func validateStrictApprovalRecord(rec *approvalToken, action, target, payloadSHA string, now time.Time) error {
	if rec == nil {
		return &ApprovalError{
			Code:    "not_found",
			Status:  http.StatusForbidden,
			Message: "approval token not found",
		}
	}
	switch rec.Status {
	case approvalStatusPending:
		if !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
			return &ApprovalError{
				Code:    "expired",
				Status:  http.StatusForbidden,
				Message: "approval token has expired",
			}
		}
		return &ApprovalError{
			Code:    "pending",
			Status:  http.StatusForbidden,
			Message: "approval token is pending human confirmation",
		}
	case approvalStatusInFlight:
		return &ApprovalError{
			Code:    "in_flight",
			Status:  http.StatusConflict,
			Message: "approval token is currently in flight",
		}
	case approvalStatusUsed:
		return &ApprovalError{
			Code:    "already_used",
			Status:  http.StatusConflict,
			Message: "approval token has already been used",
		}
	case approvalStatusRevoked:
		return &ApprovalError{
			Code:    "revoked",
			Status:  http.StatusForbidden,
			Message: "approval token has been revoked",
		}
	case approvalStatusActive:
		if !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
			return &ApprovalError{
				Code:    "expired",
				Status:  http.StatusForbidden,
				Message: "approval token has expired",
			}
		}
	default:
		return &ApprovalError{
			Code:    "not_found",
			Status:  http.StatusForbidden,
			Message: "approval token not found",
		}
	}
	if rec.Action == "" || rec.Action != action {
		return &ApprovalError{
			Code:    "action_mismatch",
			Status:  http.StatusForbidden,
			Message: fmt.Sprintf("approval token action %q does not match requested action %q", rec.Action, action),
		}
	}
	if target != rec.Target {
		return &ApprovalError{
			Code:    "target_mismatch",
			Status:  http.StatusForbidden,
			Message: "approval token target does not match requested target",
		}
	}
	if subtle.ConstantTimeCompare([]byte(rec.PayloadSHA256), []byte(payloadSHA)) != 1 {
		return &ApprovalError{
			Code:    "payload_mismatch",
			Status:  http.StatusForbidden,
			Message: "approval token payload_sha256 does not match requested payload_sha256",
		}
	}
	return nil
}

// consumeApprovalTokenStrict verifies and atomically consumes an activated
// approval token in a single SQLite transaction (UPDATE ... WHERE token=? AND
// status='active' with RowsAffected == 1), returning structured errors for
// external plugins via POST /api/super/approvals/consume.
func (sp *Super) consumeApprovalTokenStrict(rawToken, rawAction, rawTarget, rawPayloadSHA256 string) (*approvalConsumeResult, error) {
	tok := strings.TrimSpace(rawToken)
	if tok == "" {
		return nil, &ApprovalError{
			Code:    "invalid_request",
			Status:  http.StatusBadRequest,
			Message: "token is required",
		}
	}
	action := strings.TrimSpace(rawAction)
	if action == "" {
		return nil, &ApprovalError{
			Code:    "invalid_request",
			Status:  http.StatusBadRequest,
			Message: "action is required",
		}
	}
	target := strings.TrimSpace(rawTarget)
	payloadSHA := strings.TrimSpace(rawPayloadSHA256)
	if sp == nil {
		return nil, &ApprovalError{
			Code:    "service_unavailable",
			Status:  http.StatusServiceUnavailable,
			Message: "approval store not ready",
		}
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()
	now := sp.now()
	nowUnix := now.Unix()
	consumedAt := time.Unix(nowUnix, 0).UTC()

	if sp.db != nil {
		sp.ensureApprovalTokensLoadedLocked()
		tx, err := beginWriteTx(sp.db)
		if err != nil {
			return nil, &ApprovalError{
				Code:    "internal_error",
				Status:  http.StatusInternalServerError,
				Message: "failed to begin approval consume transaction",
			}
		}
		defer tx.Rollback()

		row := tx.QueryRow(`SELECT `+approvalTokenSelectCols+` FROM approval_tokens WHERE token = ?`, tok)
		rec, err := scanApprovalTokenRowErr(row)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				rec = nil
			} else {
				return nil, &ApprovalError{
					Code:    "internal_error",
					Status:  http.StatusInternalServerError,
					Message: "failed to read approval token",
				}
			}
		}
		if err := validateStrictApprovalRecord(rec, action, target, payloadSHA, now); err != nil {
			return nil, err
		}
		res, err := tx.Exec(`
			UPDATE approval_tokens
			SET status = ?, used_at = ?, used_action = ?, used_target = ?
			WHERE token = ? AND status = ? AND (expires_at = 0 OR expires_at >= ?)
		`, approvalStatusUsed, nowUnix, action, target, rec.Token, approvalStatusActive, nowUnix)
		if err != nil {
			return nil, &ApprovalError{
				Code:    "internal_error",
				Status:  http.StatusInternalServerError,
				Message: "failed to consume approval token",
			}
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, &ApprovalError{
				Code:    "internal_error",
				Status:  http.StatusInternalServerError,
				Message: "failed to verify approval token consumption",
			}
		}
		if n != 1 {
			var curStatus string
			_ = tx.QueryRow(`SELECT status FROM approval_tokens WHERE token = ?`, rec.Token).Scan(&curStatus)
			delete(sp.approvalTokens, rec.Token)
			if curStatus == approvalStatusInFlight {
				return nil, &ApprovalError{
					Code:    "in_flight",
					Status:  http.StatusConflict,
					Message: "approval token is currently in flight",
				}
			}
			return nil, &ApprovalError{
				Code:    "already_used",
				Status:  http.StatusConflict,
				Message: "approval token has already been used",
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, &ApprovalError{
				Code:    "internal_error",
				Status:  http.StatusInternalServerError,
				Message: "failed to commit approval token consumption",
			}
		}
		rec.Status = approvalStatusUsed
		rec.UsedAt = consumedAt
		rec.UsedAction = action
		rec.UsedTarget = target
		sp.approvalTokens[rec.Token] = rec
		return &approvalConsumeResult{
			Token:         rec.Token,
			Action:        rec.Action,
			Target:        rec.Target,
			PayloadSHA256: rec.PayloadSHA256,
			ConsumedAt:    consumedAt,
		}, nil
	}

	// Pure in-memory fallback when Super runs without SQLite.
	rec := sp.lookupApprovalTokenLocked(tok)
	if err := validateStrictApprovalRecord(rec, action, target, payloadSHA, now); err != nil {
		return nil, err
	}
	rec.Status = approvalStatusUsed
	rec.UsedAt = consumedAt
	rec.UsedAction = action
	rec.UsedTarget = target
	return &approvalConsumeResult{
		Token:         rec.Token,
		Action:        rec.Action,
		Target:        rec.Target,
		PayloadSHA256: rec.PayloadSHA256,
		ConsumedAt:    consumedAt,
	}, nil
}

// approvalStatusForEntry returns the latest approval token record associated
// with entryID (primarily for diagnostics and unit tests).
func (sp *Super) approvalStatusForEntry(entryID string) (approvalToken, bool) {
	if sp == nil || entryID == "" {
		return approvalToken{}, false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	rec := sp.findApprovalByEntryLocked(entryID)
	if rec == nil {
		return approvalToken{}, false
	}
	cp := *rec
	cp.Options = append([]string(nil), rec.Options...)
	cp.ApproveOpts = append([]string(nil), rec.ApproveOpts...)
	return cp, true
}

// unattendedApprovalAllowlist holds opt-in server-side allowlists loaded solely
// from Hub startup environment variables. When empty (the default), every
// external send strictly requires an interactive one-time approval token.
type unattendedApprovalAllowlist struct {
	feishuChats map[string]struct{}
}

func parseAutoApproveList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	seen := map[string]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		v := strings.TrimSpace(part)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func loadAutoApproveAllowlistFromEnv() *unattendedApprovalAllowlist {
	al := &unattendedApprovalAllowlist{}
	if chats := parseAutoApproveList(os.Getenv(autoApproveFeishuChatsEnv)); len(chats) > 0 {
		al.feishuChats = make(map[string]struct{}, len(chats))
		for _, c := range chats {
			al.feishuChats[c] = struct{}{}
		}
	}
	return al
}

func (a *unattendedApprovalAllowlist) matchFeishuChat(chatID string) bool {
	if a == nil || len(a.feishuChats) == 0 {
		return false
	}
	id := strings.TrimSpace(chatID)
	if id == "" {
		return false
	}
	_, ok := a.feishuChats[id]
	return ok
}

func (sp *Super) autoApproveAllowlist() *unattendedApprovalAllowlist {
	if sp != nil && sp.autoApprove != nil {
		return sp.autoApprove
	}
	return loadAutoApproveAllowlistFromEnv()
}

func (sp *Super) isFeishuChatAutoApproved(chatID string) bool {
	return sp.autoApproveAllowlist().matchFeishuChat(chatID)
}
