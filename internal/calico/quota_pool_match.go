package calico

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	quotaFreshAgentMaxAge      = 10 * time.Minute
	quotaCrossPoolHealthyFloor = 20
)

var (
	quotaBracketTagRe = regexp.MustCompile(`\s*\[[^\]]*\]`)
	quotaBracketEffRe = regexp.MustCompile(`(?i)(?:^|[,;\s])effort\s*=\s*(off|none|minimal|low|medium|high|xhigh|max|ultra|auto|thinking)\b`)
	quotaParenEffRe   = regexp.MustCompile(`(?i)\s*\((off|none|minimal|low|medium|high|xhigh|max|ultra|auto|thinking)\)\s*$`)
	quotaTrailEffRe   = regexp.MustCompile(`(?i)[-:_](off|none|minimal|low|medium|high|xhigh|max|ultra|auto|thinking)$`)
	quotaSlugSepRe    = regexp.MustCompile(`[\s._:]+`)
	quotaSlugBadRe    = regexp.MustCompile(`[^a-z0-9-]+`)
	quotaSlugDashRe   = regexp.MustCompile(`-+`)
	quotaScopeSplitRe = regexp.MustCompile(`(?i)(?:\s*/\s*|\s*[,&+、·]\s*|\s+and\s+|\s+和\s+)`)
	quotaZhNoiseRe    = regexp.MustCompile(`(?:\d+\s*(?:分钟|小时|天)(?:窗口)?|周额度|日额度|月额度|主窗口|副窗口|周期额度|默认窗口|模型池|模型|额度|窗口|池)`)
	quotaEnNoiseRe    = regexp.MustCompile(`(?i)(?:^|[\s_-])(?:five[\s_-]?hour|seven[\s_-]?day|thirty[\s_-]?day|24[\s_-]?hours?|5[\s_-]?hours?|7[\s_-]?days?|30[\s_-]?days?|\d+[mhd]|weekly|daily|monthly|primary|secondary|window|limits?|remaining|models?|pool|quota|default|all|shared|general|overall|account)(?:$|[\s_-])`)
	quotaHasAlphaRe   = regexp.MustCompile(`[a-z]`)
	quotaOSeriesRe    = regexp.MustCompile(`^o[134]$`)

	quotaEffortTokens = map[string]bool{
		"off": true, "none": true, "minimal": true, "low": true, "medium": true,
		"high": true, "xhigh": true, "max": true, "ultra": true, "auto": true, "thinking": true,
	}

	// Older terminal clients expose the affected pool as the leading name in
	// a short quota banner. Only that prefix carries scope information.
	quotaBannerScopeRe = regexp.MustCompile(`(?i)^(?:(?:api )?error:\s*)?((?:gemini|claude|gpt|codex|opus|sonnet|haiku)(?:\s+[a-z0-9][a-z0-9._/-]*){0,2}|[a-z0-9][a-z0-9._/-]*|third party|codex spark)\s*(?: quota (?:limit )?(?:reached|exceeded|exhausted)\b|额度已(?:满|用完|耗尽))`)
	// Interactive quota menus (e.g. Antigravity) often put the model scope on a
	// second line: "You have reached your Google AI Ultra quota limit for Gemini 3.1 Pro."
	quotaForModelScopeRe = regexp.MustCompile(`(?i)(?:quota(?:\s+limit)?(?:\s+(?:reached|exceeded|exhausted))?|usage\s+limit(?:\s+(?:reached|exceeded))?)\s+for\s+(?:model\s+)?([a-z0-9][a-z0-9._/-]*(?:\s+[a-z0-9][a-z0-9._/-]*){0,3})`)
	quotaScopeStopWords  = map[string]bool{
		"your": true, "the": true, "this": true, "that": true, "a": true, "an": true,
		"resets": true, "reset": true, "in": true, "at": true, "on": true, "until": true,
		"try": true, "please": true, "today": true, "now": true, "wait": true,
		"and": true, "or": true, "with": true, "for": true, "to": true, "account": true,
	}
)

type quotaModelDescriptor struct {
	rawSlug       string
	baseSlug      string
	effort        string
	tokens        []string
	familyAliases map[string]bool
}

func canonicalQuotaPoolKind(kind string) string {
	wk := normalizeRouterWebKind(kind)
	if canon, ok := kinds[wk]; ok && canon != "" {
		wk = canon
	}
	return normalizeRouterLiveKind(strings.ToLower(strings.TrimSpace(wk)))
}

func stripQuotaProviderPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "/") && !strings.Contains(s, " / ") {
		parts := strings.Split(s, "/")
		for i := len(parts) - 1; i >= 0; i-- {
			if p := strings.TrimSpace(parts[i]); p != "" {
				return p
			}
		}
	}
	return s
}

func canonicalQuotaSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = quotaSlugSepRe.ReplaceAllString(s, "-")
	s = quotaSlugBadRe.ReplaceAllString(s, "-")
	s = quotaSlugDashRe.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

func parseQuotaModelDescriptor(raw string, stripProvider bool) quotaModelDescriptor {
	s := strings.TrimSpace(raw)
	if stripProvider {
		s = stripQuotaProviderPrefix(s)
	}
	if s == "" {
		return quotaModelDescriptor{}
	}

	effort := ""
	// Extract optional effort tag from bracket annotations like "[effort=high]"
	// before stripping all "[...]" context/modifier tags (e.g. "[1m]").
	for _, m := range quotaBracketTagRe.FindAllString(s, -1) {
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(m), "["), "]"))
		if em := quotaBracketEffRe.FindStringSubmatch(inner); len(em) == 2 {
			e := strings.ToLower(em[1])
			if effort == "" && e != "thinking" {
				effort = e
			}
		}
	}
	if cleaned := strings.TrimSpace(quotaBracketTagRe.ReplaceAllString(s, " ")); cleaned != "" {
		s = cleaned
	}

	working := s
	for i := 0; i < 6; i++ {
		loc := quotaParenEffRe.FindStringSubmatchIndex(working)
		if loc == nil || loc[0] <= 0 {
			break
		}
		e := strings.ToLower(working[loc[2]:loc[3]])
		if effort == "" && e != "thinking" {
			effort = e
		}
		working = strings.TrimSpace(working[:loc[0]])
	}
	rawSlug := canonicalQuotaSlug(working)

	baseWorking := working
	for i := 0; i < 6; i++ {
		prev := baseWorking
		if loc := quotaParenEffRe.FindStringSubmatchIndex(baseWorking); loc != nil && loc[0] > 0 {
			e := strings.ToLower(baseWorking[loc[2]:loc[3]])
			if effort == "" && e != "thinking" {
				effort = e
			}
			baseWorking = strings.TrimSpace(baseWorking[:loc[0]])
		}
		if loc := quotaTrailEffRe.FindStringSubmatchIndex(baseWorking); loc != nil && loc[0] > 0 {
			e := strings.ToLower(baseWorking[loc[2]:loc[3]])
			if effort == "" && e != "thinking" {
				effort = e
			}
			baseWorking = strings.TrimSpace(baseWorking[:loc[0]])
		}
		if baseWorking == prev {
			break
		}
	}
	baseSlug := canonicalQuotaSlug(baseWorking)
	if baseSlug == "" {
		baseSlug = rawSlug
	}
	var tokens []string
	if baseSlug != "" {
		for _, tok := range strings.Split(baseSlug, "-") {
			if tok != "" {
				tokens = append(tokens, tok)
			}
		}
	}
	familyAliases := map[string]bool{}
	for _, tok := range tokens {
		switch {
		case tok == "claude" || tok == "sonnet" || tok == "opus" || tok == "haiku":
			familyAliases["claude"] = true
		case tok == "gpt" || tok == "chatgpt" || tok == "codex" || tok == "openai" || quotaOSeriesRe.MatchString(tok):
			familyAliases["gpt"] = true
			familyAliases["openai"] = true
		case tok == "gemini":
			familyAliases["gemini"] = true
		}
	}
	return quotaModelDescriptor{
		rawSlug:       rawSlug,
		baseSlug:      baseSlug,
		effort:        effort,
		tokens:        tokens,
		familyAliases: familyAliases,
	}
}

// normalizeModelBaseKey strips provider prefixes, "[...]" tags, ":thinking",
// and trailing "(effort)" / "-effort" suffixes so thinking-effort variants of
// the same underlying model collapse to one canonical base key.
func normalizeModelBaseKey(raw string) string {
	return parseQuotaModelDescriptor(raw, true).baseSlug
}

func cleanQuotaScopeSegment(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = quotaZhNoiseRe.ReplaceAllString(s, " ")
	for i := 0; i < 4; i++ {
		next := quotaEnNoiseRe.ReplaceAllString(s, " ")
		if next == s {
			break
		}
		s = next
	}
	return strings.TrimSpace(strings.Trim(s, " \t\r\n-_.:·"))
}

func extractQuotaScopeSegments(raw string) []string {
	str := strings.TrimSpace(raw)
	if str == "" {
		return nil
	}
	var out []string
	for _, part := range quotaScopeSplitRe.Split(str, -1) {
		cleaned := cleanQuotaScopeSegment(part)
		if cleaned == "" {
			continue
		}
		desc := parseQuotaModelDescriptor(cleaned, false)
		if desc.baseSlug == "" || !quotaHasAlphaRe.MatchString(desc.baseSlug) {
			continue
		}
		if quotaEffortTokens[desc.baseSlug] {
			continue
		}
		out = append(out, cleaned)
	}
	return out
}

func groupMatchesAgentSelf(group string, ag *AgentQuota) bool {
	g := canonicalQuotaSlug(group)
	if g == "" || ag == nil {
		return false
	}
	k := canonicalQuotaPoolKind(ag.Kind)
	if g == canonicalQuotaSlug(ag.Kind) || g == canonicalQuotaSlug(ag.Name) || g == k {
		return true
	}
	switch k {
	case "agy":
		return g == "antigravity"
	case "claude":
		return g == "claude" || g == "claude-code"
	case "codex":
		return g == "codex"
	case "cursor":
		return g == "cursor" || g == "cursor-agent"
	default:
		return false
	}
}

func collectQuotaPoolScopes(ag *AgentQuota, pool QuotaPool) []string {
	var out []string
	seen := map[string]bool{}
	push := func(seg string) {
		k := canonicalQuotaSlug(seg)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, seg)
	}
	for _, m := range pool.Models {
		if t := strings.TrimSpace(m); t != "" {
			push(t)
		}
	}
	if len(pool.Models) > 0 || !groupMatchesAgentSelf(pool.Group, ag) {
		for _, seg := range extractQuotaScopeSegments(pool.Group) {
			push(seg)
		}
	}
	return out
}

func collectQuotaWindowScopes(win QuotaWindow) []string {
	var out []string
	seen := map[string]bool{}
	push := func(seg string) {
		k := canonicalQuotaSlug(seg)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, seg)
	}
	if t := strings.TrimSpace(win.Model); t != "" {
		push(t)
	}
	for _, m := range win.Models {
		if t := strings.TrimSpace(m); t != "" {
			push(t)
		}
	}
	for _, seg := range extractQuotaScopeSegments(win.ID) {
		push(seg)
	}
	for _, seg := range extractQuotaScopeSegments(win.Label) {
		push(seg)
	}
	return out
}

func scoreQuotaModelMatch(modelRaw, scopeRaw string) int {
	m := parseQuotaModelDescriptor(modelRaw, true)
	s := parseQuotaModelDescriptor(scopeRaw, true)
	if m.baseSlug == "" || s.baseSlug == "" {
		return 0
	}
	if m.baseSlug == s.baseSlug {
		// Match an explicit effort across suffixes and tags. A pool that lists
		// a sibling effort still binds when there is no closer match.
		if m.effort != "" && s.effort != "" {
			if m.effort != s.effort {
				return 85
			}
			return 100
		}
		if m.effort != s.effort || m.rawSlug != s.rawSlug {
			return 90
		}
		return 100
	}
	if m.rawSlug == s.rawSlug {
		return 100
	}
	// Tier 3: token-boundary prefix match.
	// A broader scope (e.g. "gemini" or "gemini-4") always matches a narrower
	// model ("gemini-4-neon"). The reverse direction (narrower scope matching a
	// shorter model name) is only allowed when the scope's extra tokens are
	// purely version numbers or the model's own family name (e.g. "sonnet" ->
	// "claude-sonnet-4-6"), never a distinct sub-pool variant like "-spark".
	if strings.HasPrefix(m.baseSlug, s.baseSlug+"-") {
		return 70 + min(18, len(s.baseSlug))
	}
	mSet := make(map[string]bool, len(m.tokens))
	for _, t := range m.tokens {
		mSet[t] = true
	}
	sSet := make(map[string]bool, len(s.tokens))
	for _, t := range s.tokens {
		sSet[t] = true
	}
	if strings.HasPrefix(s.baseSlug, m.baseSlug+"-") && extraScopeTokensCompatible(s.tokens, mSet, m.familyAliases) {
		return 65 + min(18, len(m.baseSlug))
	}
	// Tier 4: subset token match (>=1 alpha token).
	if len(s.tokens) > 0 && hasAlphaToken(s.tokens) && allTokensIn(s.tokens, mSet) {
		return 60 + min(9, len(s.tokens)*3)
	}
	if len(m.tokens) > 0 && hasAlphaToken(m.tokens) && allTokensIn(m.tokens, sSet) && extraScopeTokensCompatible(s.tokens, mSet, m.familyAliases) {
		return 58 + min(9, len(m.tokens)*3)
	}
	// Tier 5: family alias match (e.g. sonnet -> claude, o3-mini -> gpt).
	if len(s.tokens) == 1 && m.familyAliases[s.baseSlug] {
		return 50 + min(9, len(s.baseSlug))
	}
	// Tier 5b: explicit third-party pool group (e.g. "Third-Party") matching non-Gemini families.
	if (s.baseSlug == "third-party" || strings.Contains(s.baseSlug, "third-party")) &&
		!m.familyAliases["gemini"] &&
		(m.familyAliases["claude"] || m.familyAliases["gpt"] || m.familyAliases["openai"]) {
		return 52
	}
	return 0
}

func hasAlphaToken(tokens []string) bool {
	for _, t := range tokens {
		if quotaHasAlphaRe.MatchString(t) {
			return true
		}
	}
	return false
}

func allTokensIn(tokens []string, set map[string]bool) bool {
	for _, t := range tokens {
		if !set[t] {
			return false
		}
	}
	return true
}

func extraScopeTokensCompatible(scopeTokens []string, modelTokenSet map[string]bool, modelFamilies map[string]bool) bool {
	for _, tok := range scopeTokens {
		if modelTokenSet[tok] {
			continue
		}
		if !quotaHasAlphaRe.MatchString(tok) {
			continue // pure version/date number
		}
		if modelFamilies[tok] {
			continue // e.g. "claude" prefix on "claude-sonnet-4-6" when model is "sonnet"
		}
		return false
	}
	return true
}

func isQuotaWindowExpired(w QuotaWindow, now time.Time) bool {
	if w.ResetsAt == nil {
		return false
	}
	raw := strings.TrimSpace(*w.ResetsAt)
	if raw == "" {
		return false
	}
	rt, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return false
	}
	return !rt.After(now)
}

func quotaWindowEffectivePct(w QuotaWindow) int {
	if w.Over {
		return 0
	}
	return clampPct(w.RemainingPct)
}

func poolMinActivePct(p QuotaPool, now time.Time) int {
	best := -1
	for _, w := range p.Windows {
		if isQuotaWindowExpired(w, now) {
			continue
		}
		pct := quotaWindowEffectivePct(w)
		if best < 0 || pct < best {
			best = pct
		}
	}
	return best
}

func matchQuotaAgent(agents []AgentQuota, canonKind string) *AgentQuota {
	target := canonicalQuotaPoolKind(canonKind)
	if target == "" || len(agents) == 0 {
		return nil
	}
	for i := range agents {
		ag := &agents[i]
		if ag.Status == "ok" && len(ag.Pools) > 0 && canonicalQuotaPoolKind(ag.Kind) == target {
			return ag
		}
	}
	for i := range agents {
		ag := &agents[i]
		if ag.Status != "ok" || len(ag.Pools) == 0 {
			continue
		}
		for _, ak := range ag.AgentKinds {
			if canonicalQuotaPoolKind(ak) == target {
				return ag
			}
		}
	}
	return nil
}

func isQuotaAgentFresh(snap QuotaSnapshot, ag *AgentQuota, now time.Time) bool {
	if ag == nil || ag.Status != "ok" || ag.Stale || snap.Stale {
		return false
	}
	ts := firstNonEmpty(strings.TrimSpace(ag.UpdatedAt), strings.TrimSpace(snap.UpdatedAt))
	if ts != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			if now.Sub(parsed) >= quotaFreshAgentMaxAge {
				return false
			}
		}
	}
	return true
}

func maxActivePoolRemainingPct(snap QuotaSnapshot, canonKind string, now time.Time) int {
	if now.IsZero() {
		now = time.Now()
	}
	ag := matchQuotaAgent(snap.Agents, canonKind)
	if ag == nil {
		return -1
	}
	best := -1
	for _, p := range ag.Pools {
		if pct := poolMinActivePct(p, now); pct >= 0 && pct > best {
			best = pct
		}
	}
	return best
}

type quotaPoolEntry struct {
	poolIdx      int
	winIdx       int
	pct          int
	effectivePct int
	over         bool
	enforcing    bool
	poolIsScoped bool
	winIsScoped  bool
	allScopes    []string
}

func activeQuotaEntries(ag *AgentQuota, now time.Time) []quotaPoolEntry {
	if ag == nil || ag.Status != "ok" {
		return nil
	}
	var entries []quotaPoolEntry
	for poolIdx, pool := range ag.Pools {
		poolScopes := collectQuotaPoolScopes(ag, pool)
		for winIdx, win := range pool.Windows {
			if isQuotaWindowExpired(win, now) {
				continue
			}
			winScopes := collectQuotaWindowScopes(win)
			scopes := poolScopes
			if len(winScopes) > 0 {
				scopes = append(slices.Clone(poolScopes), winScopes...)
			}
			entries = append(entries, quotaPoolEntry{
				poolIdx:      poolIdx,
				winIdx:       winIdx,
				pct:          clampPct(win.RemainingPct),
				effectivePct: quotaWindowEffectivePct(win),
				over:         win.Over || win.RemainingPct <= 0,
				enforcing:    win.Enforcing,
				poolIsScoped: len(poolScopes) > 0,
				winIsScoped:  len(winScopes) > 0,
				allScopes:    scopes,
			})
		}
	}
	return entries
}

func quotaEntryMoreSevere(a, b quotaPoolEntry) bool {
	if a.effectivePct != b.effectivePct {
		return a.effectivePct < b.effectivePct
	}
	if a.over != b.over {
		return a.over
	}
	if a.enforcing != b.enforcing {
		return a.enforcing
	}
	if a.pct != b.pct {
		return a.pct < b.pct
	}
	if a.poolIdx != b.poolIdx {
		return a.poolIdx < b.poolIdx
	}
	return a.winIdx < b.winIdx
}

func bestQuotaEntry(entries []quotaPoolEntry) *quotaPoolEntry {
	if len(entries) == 0 {
		return nil
	}
	best := &entries[0]
	for i := 1; i < len(entries); i++ {
		if quotaEntryMoreSevere(entries[i], *best) {
			best = &entries[i]
		}
	}
	return best
}

func matchingQuotaEntries(entries []quotaPoolEntry, modelID, modelLabel string) []quotaPoolEntry {
	if modelID == "" && modelLabel == "" {
		return nil
	}
	var matched []quotaPoolEntry
	maxScore := 0
	for _, entry := range entries {
		score := 0
		for _, scope := range entry.allScopes {
			score = max(score, scoreQuotaModelMatch(modelID, scope))
			if modelLabel != "" {
				score = max(score, scoreQuotaModelMatch(modelLabel, scope))
			}
		}
		if score == 0 || score < maxScore {
			continue
		}
		if score > maxScore {
			matched = matched[:0]
			maxScore = score
		}
		matched = append(matched, entry)
	}
	// A window scoped to one model can share a pool with account-wide windows.
	sharedPools := map[int]bool{}
	for _, entry := range matched {
		if !entry.poolIsScoped {
			sharedPools[entry.poolIdx] = true
		}
	}
	if len(sharedPools) > 0 {
		for _, entry := range entries {
			if len(entry.allScopes) == 0 && sharedPools[entry.poolIdx] {
				matched = append(matched, entry)
			}
		}
	}
	return matched
}

func unscopedQuotaEntries(entries []quotaPoolEntry) []quotaPoolEntry {
	var unscoped []quotaPoolEntry
	for _, entry := range entries {
		if len(entry.allScopes) == 0 {
			unscoped = append(unscoped, entry)
		}
	}
	return unscoped
}

func bindingQuotaEntry(entries []quotaPoolEntry, modelID, modelLabel string) (*quotaPoolEntry, bool) {
	if best := bestQuotaEntry(matchingQuotaEntries(entries, modelID, modelLabel)); best != nil {
		return best, true
	}
	return bestQuotaEntry(unscopedQuotaEntries(entries)), false
}

func structuralModelQuotaPool(canonKind, modelID, modelLabel string) string {
	kind := canonicalQuotaPoolKind(canonKind)
	if kind == "" {
		return ""
	}
	baseKey := normalizeModelBaseKey(firstNonEmpty(strings.TrimSpace(modelID), strings.TrimSpace(modelLabel)))
	hintText := strings.ToLower(strings.TrimSpace(modelID + " " + modelLabel))
	switch kind {
	case "agy":
		switch {
		case strings.Contains(hintText, "gemini"):
			return "struct:agy:gemini"
		case isThirdPartyModelHint(hintText):
			return "struct:agy:third-party"
		case baseKey != "":
			return "struct:agy:base:" + baseKey
		default:
			return ""
		}
	case "claude":
		return "struct:claude:account"
	case "cursor":
		return "struct:cursor:account"
	case "codex":
		return "struct:codex:default"
	default:
		if baseKey != "" {
			return "struct:" + kind + ":base:" + baseKey
		}
		return ""
	}
}

func isThirdPartyModelHint(s string) bool {
	fam := modelFamilyHint(s)
	return fam == "claude" || fam == "gpt" ||
		strings.Contains(s, "third-party") || strings.Contains(s, "third party") ||
		strings.Contains(s, "anthropic") || strings.Contains(s, "openai")
}

// resolveModelQuotaPool returns the binding quota pool key, remaining percentage
// (-1 if unknown), and whether a model scope matched. Without a matching or
// account-wide window, routing uses the structural pool key.
func resolveModelQuotaPool(
	snap QuotaSnapshot,
	hasQuota bool,
	canonKind, modelID, modelLabel string,
	now time.Time,
) (poolKey string, remainingPct int, scoped bool) {
	kind := canonicalQuotaPoolKind(canonKind)
	if kind == "" {
		return "", -1, false
	}
	if now.IsZero() {
		now = time.Now()
	}
	if hasQuota {
		ag := matchQuotaAgent(snap.Agents, kind)
		if best, scoped := bindingQuotaEntry(activeQuotaEntries(ag, now), modelID, modelLabel); best != nil {
			return fmt.Sprintf("snap:%s:#%d", kind, best.poolIdx), best.effectivePct, scoped
		}
	}
	return structuralModelQuotaPool(kind, modelID, modelLabel), -1, false
}

// sameQuotaPool enforces the hard invariant that within the same canonical
// engine, two models sharing either the same normalized base key or the same
// resolved quota pool key share one quota pool.
func sameQuotaPool(
	snap QuotaSnapshot,
	hasQuota bool,
	canonKind, modelA, labelA, modelB, labelB string,
	now time.Time,
) bool {
	kind := canonicalQuotaPoolKind(canonKind)
	if kind == "" {
		return false
	}
	baseA := normalizeModelBaseKey(firstNonEmpty(strings.TrimSpace(modelA), strings.TrimSpace(labelA)))
	baseB := normalizeModelBaseKey(firstNonEmpty(strings.TrimSpace(modelB), strings.TrimSpace(labelB)))
	if baseA != "" && baseA == baseB {
		return true
	}
	poolA, _, _ := resolveModelQuotaPool(snap, hasQuota, kind, modelA, labelA, now)
	poolB, _, _ := resolveModelQuotaPool(snap, hasQuota, kind, modelB, labelB, now)
	return poolA != "" && poolA == poolB
}

func parseRouterTargetKey(key string) (canonKind, model string) {
	parts := strings.SplitN(strings.TrimSpace(key), "|", 2)
	if len(parts) == 0 {
		return "", ""
	}
	canon := canonicalQuotaPoolKind(parts[0])
	if len(parts) == 2 {
		model = strings.TrimSpace(parts[1])
	}
	return canon, model
}

func deriveExhaustedQuotaSets(
	exhaustedSet map[string]bool,
	snap QuotaSnapshot,
	hasQuota bool,
	defaultModelFn func(canonKind string) string,
	now time.Time,
) (exhaustedPools map[string]bool, exhaustedBases map[string]bool) {
	exhaustedPools = map[string]bool{}
	exhaustedBases = map[string]bool{}
	for k := range exhaustedSet {
		canon, model := parseRouterTargetKey(k)
		if canon == "" {
			continue
		}
		effModel := model
		if effModel == "" && defaultModelFn != nil {
			effModel = strings.TrimSpace(defaultModelFn(canon))
		}
		if base := normalizeModelBaseKey(effModel); base != "" {
			exhaustedBases[canon+"|"+base] = true
		}
		if poolKey, _, _ := resolveModelQuotaPool(snap, hasQuota, canon, effModel, "", now); poolKey != "" {
			exhaustedPools[poolKey] = true
		}
	}
	return exhaustedPools, exhaustedBases
}

// quotaErrorScope accepts a model field from a structured quota error or the
// leading scope in a legacy CLI quota banner. The router classifies exhaustion
// before calling this guard, so a bare HTTP 429 still follows ordinary retry.
func quotaErrorScope(msg string) string {
	if start := strings.IndexByte(msg, '{'); start >= 0 {
		var payload struct {
			Model string `json:"model"`
			Error struct {
				Code   json.RawMessage `json:"code"`
				Status string          `json:"status"`
				Type   string          `json:"type"`
				Model  string          `json:"model"`
			} `json:"error"`
		}
		if json.NewDecoder(strings.NewReader(msg[start:])).Decode(&payload) == nil {
			for _, signal := range []string{strings.Trim(string(payload.Error.Code), `"`), payload.Error.Status, payload.Error.Type} {
				switch strings.ToLower(signal) {
				case "429", "resource_exhausted", "insufficient_quota", "usage_limit_reached", "quota_exceeded", "quota_exhausted":
					return firstNonEmpty(strings.TrimSpace(payload.Error.Model), strings.TrimSpace(payload.Model))
				}
			}
		}
	}
	for _, rawLine := range strings.Split(strings.ReplaceAll(msg, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if match := quotaBannerScopeRe.FindStringSubmatch(line); len(match) > 0 {
			return strings.TrimSpace(match[1])
		}
		if match := quotaForModelScopeRe.FindStringSubmatch(line); len(match) > 0 {
			var kept []string
			for _, tok := range strings.Fields(match[1]) {
				cleanTok := strings.TrimRight(tok, ".,;:!?")
				if cleanTok == "" || quotaScopeStopWords[strings.ToLower(cleanTok)] {
					break
				}
				kept = append(kept, cleanTok)
			}
			cand := strings.Join(kept, " ")
			low := strings.ToLower(cand)
			if cand != "" && (modelFamilyHint(low) != "" || strings.Contains(low, "third") || strings.Contains(low, "spark") ||
				strings.Contains(low, "deepseek") || strings.Contains(low, "qwen") || strings.Contains(low, "kimi") ||
				strings.Contains(low, "glm") || strings.Contains(low, "minimax") || strings.Contains(low, "doubao") ||
				strings.Contains(low, "composer")) {
				return cand
			}
		}
	}
	return ""
}

func (sp *Super) confirmRouterQuotaErrorMatchesActivePool(curKind, curModel, msg string) bool {
	var qSnap QuotaSnapshot
	hasQuota := false
	if sp != nil && sp.s != nil && sp.s.quota != nil {
		qSnap, hasQuota = sp.s.quota.CachedSnapshot()
	}
	now := time.Now()
	if sp != nil {
		now = sp.now()
	}
	return quotaErrorMatchesActivePool(qSnap, hasQuota, curKind, curModel, msg, now)
}

func quotaErrorMatchesActivePool(
	qSnap QuotaSnapshot,
	hasQuota bool,
	curKind, curModel, msg string,
	now time.Time,
) bool {
	canon := canonicalQuotaPoolKind(curKind)
	if canon == "" {
		return true
	}
	if now.IsZero() {
		now = time.Now()
	}
	var ag *AgentQuota
	if hasQuota {
		ag = matchQuotaAgent(qSnap.Agents, canon)
	}
	entries := activeQuotaEntries(ag, now)
	active, _ := bindingQuotaEntry(entries, curModel, "")

	if scope := quotaErrorScope(msg); scope != "" && strings.TrimSpace(curModel) != "" {
		if active != nil {
			if reported := bestQuotaEntry(matchingQuotaEntries(entries, scope, "")); reported != nil {
				return reported.poolIdx == active.poolIdx
			}
		}
		if normalizeModelBaseKey(scope) == normalizeModelBaseKey(curModel) {
			return true
		}
		// Native CLI banners can identify a known sub-pool before there is a snapshot.
		switch canon {
		case "agy":
			activePool := structuralModelQuotaPool(canon, curModel, "")
			reportedPool := structuralModelQuotaPool(canon, scope, "")
			if activePool != "" && reportedPool != "" && !strings.Contains(activePool, ":base:") && !strings.Contains(reportedPool, ":base:") {
				return activePool == reportedPool
			}
		case "codex":
			reported := normalizeModelBaseKey(scope)
			if reported == "spark" || strings.HasSuffix(reported, "-spark") {
				current := normalizeModelBaseKey(curModel)
				return current == "spark" || strings.HasSuffix(current, "-spark")
			}
		}
	}

	// A generic quota error is ambiguous if a fresh snapshot already identifies
	// a different exhausted pool and the active binding still has headroom.
	if active != nil && active.effectivePct >= quotaCrossPoolHealthyFloor && isQuotaAgentFresh(qSnap, ag, now) {
		for _, entry := range entries {
			if entry.poolIdx != active.poolIdx && entry.effectivePct == 0 {
				return false
			}
		}
	}
	return true
}

func modelFamilyHint(s string) string {
	switch {
	case strings.Contains(s, "gemini"):
		return "gemini"
	case strings.Contains(s, "claude") || strings.Contains(s, "opus") || strings.Contains(s, "sonnet") || strings.Contains(s, "haiku"):
		return "claude"
	case strings.Contains(s, "gpt") || strings.Contains(s, "o1") || strings.Contains(s, "o3") || strings.Contains(s, "o4") || strings.Contains(s, "codex"):
		return "gpt"
	default:
		return ""
	}
}
