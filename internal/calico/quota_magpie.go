package calico

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Magpie quota client. Magpie is an independent quota source: its accounts are
// never merged into Agents and never affect routing, alerts or bottlenecks.
// Only subscription cards are read; account identities (user / email) are never
// decoded, so they cannot reach the API, logs or the disk cache.

const (
	magpieReadTimeout    = 7 * time.Second
	magpieRefreshTimeout = 35 * time.Second
	magpieMaxBody        = 4 << 20
)

// MagpieQuota is one Magpie source's normalized, PII-free quota view.
type MagpieQuota struct {
	SourceID           string       `json:"source_id"`
	InstanceID         string       `json:"instance_id,omitempty"`
	ViewID             string       `json:"view_id,omitempty"`
	Name               string       `json:"name"`
	Machine            string       `json:"machine,omitempty"`
	Origin             string       `json:"origin,omitempty"` // "claude" | "codex" for discovered sources
	Port               string       `json:"port,omitempty"`   // loopback port only, never the address
	FetchedAt          string       `json:"fetched_at"`
	Accounts           []AgentQuota `json:"accounts"`
	RefreshCooldownSec int          `json:"refresh_cooldown_sec,omitempty"`
	Error              string       `json:"error,omitempty"`
	Stale              bool         `json:"stale,omitempty"`
	ClaudeGateway      bool         `json:"claude_gateway,omitempty"`
}

// magpieCard deliberately omits "user" and "display": they carry the account's
// identity and Magpie's own rendered text.
type magpieCard struct {
	Provider     string          `json:"provider"`
	Kind         string          `json:"kind"`
	Name         string          `json:"name"`
	Plan         string          `json:"plan"`
	ReadAt       string          `json:"readAt"`
	AsOf         string          `json:"asOf"`
	ReadError    json.RawMessage `json:"readError"`
	Error        json.RawMessage `json:"error"`
	ReadDeferred json.RawMessage `json:"readDeferred"`
	NotReadSince json.RawMessage `json:"notReadSince"`
	Via          []string        `json:"via"`
	Windows      []magpieWindow  `json:"windows"`
}

// magpieWindow mirrors one subscription window. "text" is a bool: it marks a
// window Magpie renders as free text in "display" (e.g. remaining credits), so
// its "used" is a placeholder and must never become a percentage.
type magpieWindow struct {
	Name         string          `json:"name"`
	Used         *float64        `json:"used"`
	ResetsAt     string          `json:"resetsAt"`
	Text         bool            `json:"text"`
	Unlimited    bool            `json:"unlimited"`
	NotReadSince json.RawMessage `json:"notReadSince"`
}

// magpieErr is a user-facing hint that never embeds URLs, bodies or credentials.
type magpieErr string

func (e magpieErr) Error() string { return string(e) }

const (
	errMagpieTimeout     magpieErr = "Magpie 响应超时"
	errMagpieUnreachable magpieErr = "无法连接 Magpie"
	errMagpieRedirect    magpieErr = "Magpie 返回重定向，已拒绝"
	errMagpieAuth        magpieErr = "Magpie 拒绝了当前凭据"
	errMagpieBusy        magpieErr = "Magpie 请求过于频繁，请稍后再试"
	errMagpieUnavailable magpieErr = "Magpie 服务暂时不可用"
	errMagpieBadData     magpieErr = "Magpie 返回了无法识别的额度数据"
	errMagpieNoCards     magpieErr = "该 Magpie 版本不支持额度卡片"
	errMagpieNoRefresh   magpieErr = "该 Magpie 版本不支持主动刷新"
	errMagpieNotMagpie   magpieErr = "该地址不是 Magpie 服务"
)

// readMagpie reads one source: GET cards normally, or POST refresh then cards
// when refresh is true. Discovered sources are first confirmed via GET /v1
// (name=magpie); explicit ones are read directly, and every POST is preceded by
// that confirmation. The bool reports whether the source is a confirmed Magpie
// or explicitly configured. For discovered sources it is false either with an
// empty Error (definitely not Magpie) or with a safe Error (identity unknown,
// e.g. network failure). Failures never carry accounts; the manager keeps the
// previous values.
func (qm *quotaManager) readMagpie(ctx context.Context, src magpieSource, refresh bool) (MagpieQuota, bool) {
	timeout := magpieReadTimeout
	if refresh {
		timeout = magpieRefreshTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &http.Client{
		Transport:     qm.magpieTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	out := MagpieQuota{SourceID: src.id, Name: src.name, Accounts: []AgentQuota{}}
	finish := func(err error, ok bool) (MagpieQuota, bool) {
		out.FetchedAt = qm.nowTime().UTC().Format(time.RFC3339Nano)
		if err != nil {
			out.Error = err.Error()
		}
		out.ClaudeGateway = ok && src.claudeGateway && err != errMagpieNotMagpie
		return out, ok
	}

	if !src.explicit || refresh {
		isMagpie, err := magpieProbe(ctx, client, src)
		switch {
		case err != nil:
			return finish(err, src.explicit)
		case !isMagpie && src.explicit:
			return finish(errMagpieNotMagpie, true)
		case !isMagpie:
			return finish(nil, false)
		}
	}

	var (
		cards []magpieCard
		have  bool
		hint  error
	)
	if refresh {
		cards, have, hint = magpieRefresh(ctx, client, src)
	}
	if !have {
		var err error
		if cards, err = magpieFetchCards(ctx, client, src); err != nil {
			return finish(err, true)
		}
	}
	out.InstanceID = magpieInstanceID(cards)
	out.ViewID = magpieViewID(out.InstanceID, src.key)
	out.Accounts = magpieAccounts(cards)
	if hint != nil {
		hint = magpieErr(hint.Error() + "；已显示 Magpie 缓存数据")
	}
	return finish(hint, true)
}

func magpieDo(ctx context.Context, client *http.Client, src magpieSource, method, path string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, src.baseURL+path, nil)
	if err != nil {
		return 0, nil, errMagpieUnreachable
	}
	req.Header.Set("Accept", "application/json")
	if src.key != "" {
		// Bearer only: Magpie accepts it on every route, so the credential is
		// never duplicated into a second header.
		req.Header.Set("Authorization", "Bearer "+src.key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, magpieNetErr(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, magpieMaxBody+1))
	switch {
	case err != nil:
		return 0, nil, magpieNetErr(err)
	case len(body) > magpieMaxBody:
		return 0, nil, errMagpieBadData
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return resp.StatusCode, nil, errMagpieRedirect
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return resp.StatusCode, nil, errMagpieAuth
	case resp.StatusCode == http.StatusTooManyRequests:
		return resp.StatusCode, nil, errMagpieBusy
	case resp.StatusCode >= 500:
		return resp.StatusCode, nil, errMagpieUnavailable
	}
	return resp.StatusCode, body, nil
}

func magpieNetErr(err error) error {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return errMagpieTimeout
	}
	return errMagpieUnreachable
}

// magpieProbe reports whether GET /v1 identifies the endpoint as Magpie. A nil
// error with false means the endpoint answered but is something else.
func magpieProbe(ctx context.Context, client *http.Client, src magpieSource) (bool, error) {
	code, body, err := magpieDo(ctx, client, src, http.MethodGet, "/v1")
	if err != nil || code != http.StatusOK {
		return false, err
	}
	var info struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(body, &info) != nil {
		return false, nil
	}
	return strings.EqualFold(strings.TrimSpace(info.Name), "magpie"), nil
}

func magpieFetchCards(ctx context.Context, client *http.Client, src magpieSource) ([]magpieCard, error) {
	code, body, err := magpieDo(ctx, client, src, http.MethodGet, "/v1/magpie/quotas/cards")
	switch {
	case err != nil:
		return nil, err
	case code == http.StatusNotFound:
		return nil, errMagpieNoCards
	case code != http.StatusOK:
		return nil, errMagpieBadData
	}
	cards, ok := decodeMagpieCards(body)
	if !ok {
		return nil, errMagpieBadData
	}
	return cards, nil
}

// magpieRefresh asks Magpie to resample (no parameters). A 2xx answer that
// already carries the card list is used directly (have); otherwise the caller
// reads cards. The returned error is only a hint: cached cards are still shown.
func magpieRefresh(ctx context.Context, client *http.Client, src magpieSource) (cards []magpieCard, have bool, hint error) {
	code, body, err := magpieDo(ctx, client, src, http.MethodPost, "/v1/magpie/quotas/refresh")
	switch {
	case err != nil:
		return nil, false, err
	case code == http.StatusNotFound || code == http.StatusMethodNotAllowed:
		return nil, false, errMagpieNoRefresh
	case code < 200 || code >= 300:
		return nil, false, errMagpieUnavailable
	}
	cards, have = decodeMagpieCards(body)
	return cards, have, nil
}

// decodeMagpieCards requires Magpie's envelope {"object":"list","data":[...]}.
// An empty list is valid, and so is the null Go emits for an empty slice. A
// missing or non-array "data", or any card field of an unexpected type, is
// rejected: the caller then reports an error and keeps the cached reading
// instead of replacing it with an empty, falsely healthy one.
func decodeMagpieCards(body []byte) ([]magpieCard, bool) {
	var env struct {
		Object string          `json:"object"`
		Data   json.RawMessage `json:"data"`
	}
	if json.Unmarshal(body, &env) != nil || env.Object != "list" {
		return nil, false
	}
	switch raw := strings.TrimSpace(string(env.Data)); {
	case raw == "null":
		return []magpieCard{}, true
	case raw == "" || raw[0] != '[':
		return nil, false
	}
	var cards []magpieCard
	if json.Unmarshal(env.Data, &cards) != nil {
		return nil, false
	}
	return cards, true
}

var magpieIDRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// magpieInstanceID is the last via hop shared by every card; it identifies the
// serving Magpie process (it changes on restart). Empty when ambiguous.
func magpieInstanceID(cards []magpieCard) string {
	id := ""
	for i, c := range cards {
		if len(c.Via) == 0 {
			return ""
		}
		last := strings.TrimSpace(c.Via[len(c.Via)-1])
		if last == "" || (i > 0 && last != id) {
			return ""
		}
		id = last
	}
	if !magpieIDRe.MatchString(id) {
		return ""
	}
	return id
}

// magpieNativeKeyRe matches a Magpie-issued key: "sk-magpie-key-" plus 48 hex
// characters (24 random bytes).
var magpieNativeKeyRe = regexp.MustCompile(`^sk-magpie-key-[0-9a-f]{48}$`)

// magpieViewID scopes a reading to the credential that produced it, so cards
// read with different permissions are never merged. It is derived only from a
// Magpie-issued key, salted with the instance, and left empty for anonymous or
// unrecognized credentials: a guessable key must not leave a digest in the API.
func magpieViewID(instanceID, key string) string {
	if instanceID == "" || !magpieNativeKeyRe.MatchString(key) {
		return ""
	}
	sum := sha256.Sum256([]byte("calico/magpie/view/v1\x00" + instanceID + "\x00" + key))
	return "k" + hex.EncodeToString(sum[:12])
}

// magpieAccounts maps subscription cards to AgentQuota entries with anonymous
// per-source kinds (claude, claude-2, codex, agy...). Other card kinds (API
// keys, OAuth apps...) are not periodic quotas and are skipped.
func magpieAccounts(cards []magpieCard) []AgentQuota {
	accounts := []AgentQuota{}
	kinds, names := map[string]int{}, map[string]int{}
	for _, c := range cards {
		if !strings.EqualFold(strings.TrimSpace(c.Kind), "subscription") {
			continue
		}
		prov := magpieProviderKind(c.Provider)
		kinds[prov]++
		kind := prov
		if n := kinds[prov]; n > 1 {
			kind += "-" + strconv.Itoa(n)
		}
		name := orStr(magpieSafeText(c.Name, 32), magpieProviderName(prov))
		if plan := formatPlanName(magpieSafeText(c.Plan, 24)); plan != "" {
			name += " · " + plan
		}
		names[name]++
		if n := names[name]; n > 1 {
			name += " #" + strconv.Itoa(n)
		}
		accounts = append(accounts, magpieAccount(c, kind, name))
	}
	return accounts
}

func magpieAccount(c magpieCard, kind, name string) AgentQuota {
	ag := AgentQuota{Kind: kind, Name: name, Source: "magpie"}
	readISO, readAt := magpieTime(c.ReadAt)
	asOfISO, asOf := magpieTime(c.AsOf)
	failed := magpieTruthy(c.ReadError) || magpieTruthy(c.Error)
	var notes []string
	switch {
	case !asOf.IsZero():
		// asOf marks values carried over from an earlier successful read.
		ag.UpdatedAt = asOfISO
		ag.Stale = readAt.IsZero() || asOf.Before(readAt)
	case !readAt.IsZero():
		ag.UpdatedAt = readISO
	}
	pools, windowNotes := magpiePools(c.Windows)
	ag.Pools = pools
	if failed {
		ag.Stale = true
		if len(pools) > 0 {
			notes = append(notes, "最近一次读取失败，显示上次数据")
		} else {
			notes = append(notes, "Magpie 暂未读到该账号额度")
		}
	}
	if magpieTruthy(c.ReadDeferred) {
		// Magpie postponed the upstream read: these are earlier numbers.
		ag.Stale = true
		notes = append(notes, "采样已推迟，显示最近数据")
	}
	if magpieTruthy(c.NotReadSince) {
		ag.Stale = true
		notes = append(notes, "尚未重新采样")
	}
	notes = append(notes, windowNotes...)
	switch {
	case len(pools) > 0:
		ag.Status = "ok"
	case failed:
		ag.Status = "error"
	default:
		ag.Status = "degraded"
		if len(notes) == 0 {
			notes = append(notes, "暂无周期额度数据")
		}
	}
	ag.Note = strings.Join(notes, " · ")
	return ag
}

// magpiePools groups windows by their "<duration> · <scope>" name: unscoped
// windows first, then one pool per scope (e.g. "7 days · Fable" → pool Fable).
// Windows without a percentage reading (text, unlimited, not yet read) are
// never shown as 100% remaining; they become notes instead. Magpie's own
// rendered text is not repeated: only the window's own label is shown.
func magpiePools(raw []magpieWindow) ([]QuotaPool, []string) {
	var (
		order  []string
		byName = map[string][]QuotaWindow{}
		notes  []string
		unread bool
	)
	for i, w := range raw {
		mins, label, group := parseMagpieWindowName(w.Name)
		id, label := codexWindowLabel(mins, "w"+strconv.Itoa(i+1), orStr(label, "周期额度"))
		display := label
		if group != "" {
			display += " · " + group
		}
		switch {
		case w.Unlimited:
			notes = append(notes, display+" 不限量")
			continue
		case magpieTruthy(w.NotReadSince):
			unread = true
			continue
		case w.Text:
			// Text windows carry a rendered string, not a percentage; their
			// "used" is a placeholder (often 0) and must not read as 100%.
			// Saying only that they are not a percentage tells the reader
			// nothing, so they are left out.
			continue
		case w.Used == nil:
			continue
		}
		if _, ok := byName[group]; !ok {
			order = append(order, group)
		}
		for _, prev := range byName[group] {
			if prev.ID == id {
				id += "-" + strconv.Itoa(i+1)
				break
			}
		}
		byName[group] = append(byName[group], QuotaWindow{
			ID:           id,
			Label:        label,
			RemainingPct: clampPct(100 - int(math.Round(*w.Used))),
			ResetsAt:     normalizeResetISO(w.ResetsAt),
			DurationMins: mins,
		})
	}
	if unread {
		notes = append(notes, "部分窗口暂未读取")
	}
	var pools []QuotaPool
	if wins, ok := byName[""]; ok {
		pools = append(pools, QuotaPool{Windows: wins})
	}
	for _, g := range order {
		if g != "" {
			pools = append(pools, QuotaPool{Group: g, Windows: byName[g]})
		}
	}
	for i := range pools {
		sortQuotaWindows(pools[i].Windows)
	}
	markCompactFullPools(pools)
	return pools, notes
}

var magpieDurationRe = regexp.MustCompile(`^(\d+)\s*([a-z]+)$`)

// parseMagpieWindowName splits "7 days · Fable" into its duration in minutes,
// a fallback label (the raw name when the duration is unknown) and the scope.
func parseMagpieWindowName(name string) (mins int, label, group string) {
	head, tail, _ := strings.Cut(name, "·")
	head, tail = strings.TrimSpace(head), magpieSafeText(tail, 32)
	if mins = magpieWindowMinutes(head); mins == 0 {
		if m := magpieWindowMinutes(tail); m > 0 {
			return m, "", magpieSafeText(head, 32)
		}
		return 0, magpieSafeText(name, 40), ""
	}
	return mins, "", tail
}

func magpieWindowMinutes(s string) int {
	low := strings.ToLower(strings.TrimSpace(s))
	switch low {
	case "hourly":
		return 60
	case "daily":
		return 1440
	case "weekly":
		return 7 * 1440
	case "monthly":
		return 30 * 1440
	}
	m := magpieDurationRe.FindStringSubmatch(low)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 || n > 1000 {
		return 0
	}
	switch u := m[2]; {
	case u == "mo" || strings.HasPrefix(u, "month"):
		return n * 30 * 1440
	case u == "m" || strings.HasPrefix(u, "min"):
		return n
	case u == "h" || u == "hr" || u == "hrs" || strings.HasPrefix(u, "hour"):
		return n * 60
	case u == "d" || strings.HasPrefix(u, "day"):
		return n * 1440
	case u == "w" || strings.HasPrefix(u, "week"):
		return n * 7 * 1440
	}
	return 0
}

// magpieKindRe bounds an unknown provider slug to a short plain word, so a
// provider carrying an address or a credential can never become a kind.
var magpieKindRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,15}$`)

func magpieProviderKind(provider string) string {
	switch p := magpieSlug(magpieSafeText(provider, 24)); p {
	case "anthropic", "claude-code", "claude":
		return "claude"
	case "openai", "chatgpt", "codex":
		return "codex"
	case "antigravity":
		return "agy"
	default:
		if magpieKindRe.MatchString(p) {
			return p
		}
		return "account"
	}
}

func magpieProviderName(kind string) string {
	switch kind {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "agy":
		return "Antigravity"
	case "account":
		return "账号"
	}
	return strings.ToUpper(kind[:1]) + kind[1:]
}

// magpieSecretRe matches credential-shaped text: an sk-/pk- style prefix or a
// long unbroken alphanumeric run.
var magpieSecretRe = regexp.MustCompile(`(?i)(^|[^0-9a-z])(sk|pk)[-_]|[0-9A-Za-z]{20,}`)

// magpieSafeText keeps short display labels (including Chinese window names)
// and drops anything that looks like an identity, URL, local path or key.
func magpieSafeText(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" || strings.ContainsAny(s, "@\\~") || strings.Contains(s, "://") ||
		strings.HasPrefix(s, "/") || magpieSecretRe.MatchString(s) {
		return ""
	}
	if r := []rune(s); len(r) > maxRunes {
		s = string(r[:maxRunes])
	}
	return s
}

// magpieTime normalizes a card timestamp to UTC RFC3339 plus its instant.
func magpieTime(raw string) (string, time.Time) {
	iso := normalizeResetISO(raw)
	if iso == nil {
		return "", time.Time{}
	}
	t, err := time.Parse(time.RFC3339, *iso)
	if err != nil {
		return "", time.Time{}
	}
	return *iso, t
}

// magpieTruthy reports whether an optional flag / message / timestamp is set.
func magpieTruthy(raw json.RawMessage) bool {
	switch strings.TrimSpace(string(raw)) {
	case "", "null", "false", `""`, "0", "{}", "[]":
		return false
	}
	return true
}
