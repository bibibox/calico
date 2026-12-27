package calico

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// paneBoundSession remembers an explicit session ID associated with a pane
// (e.g. from --resume, --conversation, codex resume, or claude --session-id)
// so transcript lookup resolves that exact conversation without guessing.
type paneBoundSession struct {
	Kind    string
	Session string
}

// livePaneSession snapshots a live agent's explicit session reported by herdr
// on this machine so guessing panes never steal another live pane's session.
type livePaneSession struct {
	Kind    string
	Session string
	Path    string
}

// nodePaneContext is the internal hub-to-node tunnel payload used to keep a
// remote node's local transcript-guard state (launch clock, worker name,
// initial prompt fingerprint, explicit session binding, and claimed/historical
// session exclusions) synchronized with the hub.
type nodePaneContext struct {
	PaneID          string            `json:"pane_id,omitempty"`
	Name            string            `json:"name,omitempty"`
	Kind            string            `json:"kind,omitempty"`
	Cwd             string            `json:"cwd,omitempty"`
	Prompt          string            `json:"prompt,omitempty"`
	ExplicitSession string            `json:"explicit_session,omitempty"`
	MarkStarted     bool              `json:"mark_started,omitempty"`
	ExcludeSessions []string          `json:"exclude_sessions,omitempty"`
	Panes           []nodePaneContext `json:"panes,omitempty"`
}

func canonicalSessionKind(kind string) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if k := kinds[kind]; k != "" {
		return k
	}
	return kind
}

func sessionExcludeKey(kind, session string) string {
	kind = canonicalSessionKind(kind)
	session = strings.TrimSpace(session)
	if kind == "" || session == "" {
		return ""
	}
	return kind + ":" + session
}

// newUUIDv4 generates a random RFC 4122 version-4 UUID string.
func newUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Fallback should never happen with crypto/rand, but keep a valid UUID shape.
		now := uint64(time.Now().UnixNano())
		for i := 0; i < 8; i++ {
			b[i] = byte(now >> (i * 8))
		}
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// hasClaudeSessionFlag reports whether args already specify a session
// selection flag for Claude Code (--resume/-r/--continue/-c/--session-id).
func hasClaudeSessionFlag(args []string) bool {
	for _, a := range args {
		switch {
		case a == "--resume" || a == "-r" || a == "--continue" || a == "-c" || a == "--session-id":
			return true
		case strings.HasPrefix(a, "--resume=") || strings.HasPrefix(a, "-r=") || strings.HasPrefix(a, "--session-id="):
			return true
		}
	}
	return false
}

// claudeSessionArg extracts an explicit session ID passed to Claude Code via
// --session-id, --resume, or -r.
func claudeSessionArg(args []string) string {
	for i, a := range args {
		switch {
		case a == "--session-id" || a == "--resume" || a == "-r":
			if i+1 < len(args) {
				v := strings.TrimSpace(args[i+1])
				if v != "" && !strings.HasPrefix(v, "-") && !strings.ContainsAny(v, "/*?[") {
					return v
				}
			}
		case strings.HasPrefix(a, "--session-id="):
			v := strings.TrimSpace(strings.TrimPrefix(a, "--session-id="))
			if v != "" && !strings.ContainsAny(v, "/*?[") {
				return v
			}
		case strings.HasPrefix(a, "--resume="):
			v := strings.TrimSpace(strings.TrimPrefix(a, "--resume="))
			if v != "" && !strings.ContainsAny(v, "/*?[") {
				return v
			}
		case strings.HasPrefix(a, "-r="):
			v := strings.TrimSpace(strings.TrimPrefix(a, "-r="))
			if v != "" && !strings.ContainsAny(v, "/*?[") {
				return v
			}
		}
	}
	return ""
}

// explicitSessionArg extracts any explicit session/conversation ID from CLI
// arguments for claude, codex, or agy.
func explicitSessionArg(kind string, args []string) string {
	switch canonicalSessionKind(kind) {
	case "claude":
		return claudeSessionArg(args)
	case "codex":
		if id := codexResumeID(args); id != "" {
			return id
		}
		// Fallback for non-UUID resume ids in unit tests (e.g. "resume sess-1").
		for i := 0; i < len(args); i++ {
			if args[i] == "resume" && i+1 < len(args) {
				v := strings.TrimSpace(args[i+1])
				if v != "" && !strings.HasPrefix(v, "-") && !strings.ContainsAny(v, "/*?[") {
					return v
				}
			}
		}
		return ""
	case windowsCodexKind:
		return claudeSessionArg(args) // same --resume form, separate kind/store
	case "agy":
		return agyConversationArg(args)
	}
	return ""
}

// launchedSession recovers the session a local pane this Hub started was
// launched with (claude --session-id / --resume, `codex resume <id>`) from its
// live argv, once a Hub restart lost the binding and herdr reports no
// agent_session. Missing, non-UUID or conflicting values give "".
func (s *Server) launchedSession(kind, pane string) string {
	local, machine := split(pane)
	if machine != "" || s.node || s.herdr == nil || !s.herdr.Born(local) {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	pi, err := s.herdr.ProcessInfo(ctx, local)
	if err != nil {
		return ""
	}
	sess := ""
	for _, p := range pi.ForegroundProcesses {
		if !matchesNativeAgentProcess(kind, p) {
			continue
		}
		var id string
		if kind == "codex" {
			id = codexResumeID(processArgv(p))
		} else {
			id = claudeSessionArg(processArgv(p))
		}
		if isForkUUID(id) {
			if sess != "" && sess != id {
				return ""
			}
			sess = id
		}
	}
	return sess
}

// bornBeforeStart reports whether a candidate transcript's creation timestamp
// predates a fresh (non-resume) pane's launch timestamp.
//
// Whole-second timestamps (such as Antigravity's RFC3339 created_at or coarse
// filesystem timestamps) truncate sub-second precision, so they compare at
// whole-second granularity; sub-second timestamps compare strictly.
func bornBeforeStart(born, since time.Time) bool {
	if born.IsZero() || since.IsZero() {
		return true
	}
	if born.Nanosecond() == 0 {
		return born.Before(since.Truncate(time.Second))
	}
	return born.Before(since)
}

// normalizePromptForMatch strips agent transcript wrappers and the Calico
// worker collaboration footer, then collapses whitespace so an expected task
// brief can be compared reliably against a transcript's first user message.
func normalizePromptForMatch(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if m := agyRequestRe.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	s = unwrapPastedContent(s)
	if body, ok := calicoBody(s); ok {
		s = body
	}
	if idx := strings.Index(s, workerBriefFooterHeading); idx >= 0 {
		s = s[:idx]
	}
	if strings.HasPrefix(strings.TrimSpace(s), `You are worker "`) {
		if idx := strings.Index(s, "Your task:"); idx >= 0 {
			s = s[idx+len("Your task:"):]
		}
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return strings.Join(fields, " ")
}

// promptMatch scores how well a transcript's first user prompt matches the
// expected initial prompt recorded when launching a pane/worker:
//
//	+2: exact normalized match
//	+1: prefix or middle-truncated match
//	 0: indeterminate (either side missing)
//	-1: clear mismatch
func promptMatch(expected, actual string) int {
	exp := normalizePromptForMatch(expected)
	act := normalizePromptForMatch(actual)
	if exp == "" || act == "" {
		return 0
	}
	if exp == act {
		return 2
	}
	expRunes := []rune(exp)
	actRunes := []rune(act)
	// Handle middle-truncated logs (e.g. Antigravity "<truncated N bytes>").
	if strings.Contains(act, "<truncated ") {
		const edge = 32
		if len(expRunes) >= edge && len(actRunes) >= edge &&
			string(expRunes[:edge]) == string(actRunes[:edge]) {
			return 1
		}
	}
	minLen := len(expRunes)
	if len(actRunes) < minLen {
		minLen = len(actRunes)
	}
	if minLen >= 16 && string(expRunes[:minLen]) == string(actRunes[:minLen]) {
		return 1
	}
	return -1
}

func (s *Server) rememberPaneSession(pane, kind, session string) {
	if s == nil || pane == "" || session == "" {
		return
	}
	kind = canonicalSessionKind(kind)
	if kind == "" {
		return
	}
	s.startMu.Lock()
	if s.paneSessions == nil {
		s.paneSessions = map[string]paneBoundSession{}
	}
	s.paneSessions[pane] = paneBoundSession{Kind: kind, Session: session}
	if _, machine := split(pane); machine == "" {
		// Exclusions are this computer's; another's pane leaves them alone.
		delete(s.excludedSessions, sessionExcludeKey(kind, session))
	}
	s.startMu.Unlock()
}

func (s *Server) forgetPaneSession(pane string) {
	if s == nil || pane == "" {
		return
	}
	s.startMu.Lock()
	delete(s.paneSessions, pane)
	s.startMu.Unlock()
}

// namedSession is the session of kind that pane's launch named, as kept from
// it, "" for none.
func (s *Server) namedSession(kind, pane string) string {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if b := s.paneSessions[pane]; b.Kind == kind {
		return b.Session
	}
	return ""
}

// boundSessionFor is the session pane, its hub-wide id, was launched or bound
// to; another computer's pane is told by its own binding alone, never by a
// worker or Antigravity conversation of this one.
func (s *Server) boundSessionFor(kind, pane string) string {
	if s == nil || pane == "" {
		return ""
	}
	kind = canonicalSessionKind(kind)
	if sess := s.namedSession(kind, pane); sess != "" {
		return sess
	}
	if local, machine := split(pane); machine == "" {
		if kind == "agy" {
			if id := agySessionForPane(pane); id != "" {
				return id
			}
		}
		return s.sup.localWorkerSessionForPane(pane, local, kind)
	}
	return ""
}

func (s *Server) rememberPanePrompt(pane, prompt string) {
	if s == nil || pane == "" {
		return
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return
	}
	s.startMu.Lock()
	if s.panePrompts == nil {
		s.panePrompts = map[string]string{}
	}
	s.panePrompts[pane] = prompt
	s.startMu.Unlock()
}

func (s *Server) expectedPromptFor(pane, wantName string) string {
	if s == nil || pane == "" {
		return ""
	}
	local, machine := split(pane)
	s.startMu.Lock()
	p := s.panePrompts[pane]
	s.startMu.Unlock()
	if p != "" {
		return p
	}
	if machine == "" {
		if task := s.sup.localWorkerInitialTask(pane, local, wantName); task != "" {
			return task
		}
	}
	return ""
}

func (s *Server) excludeSession(kind, session string) {
	if s == nil {
		return
	}
	key := sessionExcludeKey(kind, session)
	if key == "" {
		return
	}
	s.startMu.Lock()
	if s.excludedSessions == nil {
		s.excludedSessions = map[string]bool{}
	}
	s.excludedSessions[key] = true
	s.startMu.Unlock()
}

func (s *Server) unexcludeSession(kind, session string) {
	if s == nil {
		return
	}
	key := sessionExcludeKey(kind, session)
	if key == "" {
		return
	}
	s.startMu.Lock()
	if s.excludedSessions != nil {
		delete(s.excludedSessions, key)
	}
	s.startMu.Unlock()
}

func (s *Server) setObservedPaneName(pane, name string) {
	if s == nil || pane == "" || name == "" {
		return
	}
	s.startMu.Lock()
	if s.observedNames == nil {
		s.observedNames = map[string]string{}
	}
	s.observedNames[pane] = name
	s.startMu.Unlock()
}

// observePaneName records the live agent name reported by herdr for pane. If
// herdr reused a pane ID for a different agent name (e.g. on a remote node),
// it retires any stale transcript claim from the previous agent.
func (s *Server) observePaneName(pane, name string) {
	if s == nil || pane == "" || name == "" {
		return
	}
	herdrPrev := ""
	if s.herdr != nil {
		herdrPrev = s.herdr.Name(pane)
	}
	s.startMu.Lock()
	if s.observedNames == nil {
		s.observedNames = map[string]string{}
	}
	prev := s.observedNames[pane]
	if prev == "" {
		prev = herdrPrev
	}
	// Promoting an overlapped replacement router pane between temporary
	// calico-next-<n> and canonical "calico" is the same logical router
	// process, never a recycled pane; never wipe paneSessions/paneKinds/
	// customCommandPanes or exclude its active transcript.
	reused := prev != "" && prev != name && !(isManagedRouterName(prev) && isManagedRouterName(name))
	s.observedNames[pane] = name
	s.startMu.Unlock()
	if reused {
		s.markStarted(pane)
		s.setObservedPaneName(pane, name)
	}
}

// recordLiveHerdrSessions refreshes this server's snapshot of explicit
// agent_session bindings reported by herdr for local panes and claims their
// resolved transcript paths so guessing panes cannot steal them.
func (s *Server) recordLiveHerdrSessions(agents []Agent) {
	s.recordLiveSessionIDs(agents, true)
}

// recordLiveSessionIDs can publish the explicit bindings without opening any
// Worker transcript. The Router needs those exclusions when it pairs its own
// transcript on the first tick after a Hub restart.
func (s *Server) recordLiveSessionIDs(agents []Agent, claimPaths bool) {
	if s == nil {
		return
	}
	snap := make(map[string]livePaneSession)
	for _, a := range agents {
		local, machine := split(a.PaneID)
		if machine != "" || local == "" {
			continue
		}
		if nm := deref(a.Name); nm != "" {
			s.observePaneName(local, nm)
		}
		if a.Session == nil {
			if canonicalSessionKind(deref(a.Agent)) == "codex" {
				s.noteCodexTitle(local, deref(a.Cwd), a.TerminalTitle)
			}
			continue
		}
		kind := canonicalSessionKind(deref(a.Agent))
		sid := sessionID(a.Session.Kind, a.Session.Value)
		if strings.ContainsAny(sid, "/") {
			sid = ""
		}
		if kind == "" && sid == "" {
			continue
		}
		var path string
		if claimPaths {
			if a.Session.Kind == "path" && isFile(a.Session.Value) {
				path = a.Session.Value
			} else if sid != "" && kind != "" {
				path, _ = s.findTranscriptByExplicitID(kind, sid)
			}
			if path != "" {
				claimTranscript(path, local)
			}
		}
		if sid != "" || path != "" {
			snap[local] = livePaneSession{Kind: kind, Session: sid, Path: path}
		}
	}
	s.startMu.Lock()
	s.liveHerdrSess = snap
	s.startMu.Unlock()
}

// collectExcludedSessions gathers all session IDs of kind on this machine that
// are already owned by another active/ended worker, another live pane, another
// explicit pane binding, or archived session history.
//
// Must be called BEFORE acquiring claimed.Lock() so lock ordering stays acyclic.
func (s *Server) collectExcludedSessions(kind, pane string) map[string]bool {
	return s.excludedSessionsBut(kind, pane, "")
}

// excludedSessionsBut is collectExcludedSessions less reopened's own row in
// this computer's history as a conversation Calico started: a pane shown to
// resume it (codexPaneResumes) runs it before watchEndings forgets that row.
func (s *Server) excludedSessionsBut(kind, pane, reopened string) map[string]bool {
	kind = canonicalSessionKind(kind)
	local, _ := split(pane)
	out := map[string]bool{}
	if s == nil || kind == "" {
		return out
	}
	prefix := kind + ":"

	s.startMu.Lock()
	for k := range s.excludedSessions {
		if strings.HasPrefix(k, prefix) {
			if sid := strings.TrimPrefix(k, prefix); sid != "" {
				out[sid] = true
			}
		}
	}
	// Pane keys are hub-wide; only this computer's other panes hold its sessions.
	for p, b := range s.paneSessions {
		if _, machine := split(p); machine == "" && p != pane && b.Kind == kind && b.Session != "" {
			out[b.Session] = true
		}
	}
	for p, ls := range s.liveHerdrSess {
		if p != pane && ls.Session != "" && (ls.Kind == "" || ls.Kind == kind) {
			out[ls.Session] = true
		}
	}
	s.startMu.Unlock()

	if kind == "agy" {
		agyPaneSessions.Lock()
		for p, sid := range agyPaneSessions.m {
			if _, machine := split(p); machine == "" && p != pane && sid != "" {
				out[sid] = true
			}
		}
		agyPaneSessions.Unlock()
	}

	if s.sup != nil {
		s.sup.appendLocalWorkerClaimedSessions(out, kind, pane, local)

		history.Lock()
		s.loadHistory()
		for _, e := range history.list {
			if e == nil || e.Session == "" || e.Machine != "" || e.CalicoBorn && e.Session == reopened {
				continue
			}
			if canonicalSessionKind(e.Kind) == kind {
				out[e.Session] = true
			}
		}
		history.Unlock()
	}

	return out
}

func pathSessionIDForClaim(path string) (kind, sid string) {
	base := filepath.Base(path)
	switch {
	case strings.HasPrefix(base, "rollout-") && strings.HasSuffix(base, ".jsonl"):
		return "codex", sessionID("path", path)
	case base == "transcript.jsonl" || base == "transcript_full.jsonl":
		dir := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
		if conversationRe.MatchString(dir) {
			return "agy", dir
		}
	case isClaudeTranscriptPath(path):
		return "claude", claudeSessionID(path)
	}
	return "", ""
}

// claimedSnapshot holds a point-in-time copy of claimed.m taken under a short
// lock so transcript scanning and symlink normalization execute completely
// outside claimed.Lock().
type claimedSnapshot struct {
	pane       string
	owned      []string        // paths currently owned by pane matching predicate
	deadOwned  map[string]bool // owned paths already verified missing on disk
	otherExact map[string]bool // exact paths owned by other panes or retired ("")
	otherCanon map[string]bool // lazily computed normPath() of otherExact
	canonReady bool
}

func takeClaimedSnapshot(pane string, matchKind func(string) bool) *claimedSnapshot {
	snap := &claimedSnapshot{
		pane:       pane,
		otherExact: map[string]bool{},
	}
	claimed.Lock()
	for p, owner := range claimed.m {
		if owner == pane {
			if matchKind == nil || matchKind(p) {
				snap.owned = append(snap.owned, p)
			}
		} else {
			snap.otherExact[p] = true
		}
	}
	claimed.Unlock()
	if len(snap.owned) > 1 {
		sort.Strings(snap.owned)
	}
	return snap
}

func (cs *claimedSnapshot) existingOwnedFile() string {
	for _, p := range cs.owned {
		if tccPermGuard.isFile(p) {
			return p
		}
		if cs.deadOwned == nil {
			cs.deadOwned = map[string]bool{}
		}
		cs.deadOwned[p] = true
	}
	return ""
}

func (cs *claimedSnapshot) ensureCanon() {
	if cs.canonReady {
		return
	}
	cs.canonReady = true
	if len(cs.otherExact) == 0 {
		return
	}
	cs.otherCanon = make(map[string]bool, len(cs.otherExact))
	for p := range cs.otherExact {
		if c := normPath(p); c != "" {
			cs.otherCanon[c] = true
		}
	}
}

func (cs *claimedSnapshot) isClaimedByOther(path string) bool {
	if path == "" {
		return false
	}
	if cs.otherExact[path] {
		return true
	}
	if len(cs.otherExact) == 0 {
		return false
	}
	cs.ensureCanon()
	if c := normPath(path); c != "" && cs.otherCanon[c] {
		return true
	}
	return false
}

// claimBestCandidate atomically validates and claims the highest-ranked
// candidate path for pane under a short claimed.Lock() with zero disk I/O
// inside the lock. If a concurrent goroutine claimed candidates[0] first, it
// falls through to the next available candidate (or returns an existing valid
// claim for the same pane).
func claimBestCandidate(pane string, matchKind func(string) bool, candidates []string, snap *claimedSnapshot) string {
	if pane == "" || len(candidates) == 0 {
		return ""
	}
	if snap == nil {
		snap = &claimedSnapshot{pane: pane, otherExact: map[string]bool{}}
	}
	candCanon := make([]string, len(candidates))
	for i, p := range candidates {
		candCanon[i] = normPath(p)
	}
	if len(snap.otherExact) > 0 {
		snap.ensureCanon()
	}

	const maxAttempts = 8
	for attempt := 0; attempt < maxAttempts; attempt++ {
		var ownedCheck []string
		var newOthers []string

		claimed.Lock()
		for p, owner := range claimed.m {
			if owner == pane {
				if (matchKind == nil || matchKind(p)) && !snap.deadOwned[p] {
					ownedCheck = append(ownedCheck, p)
				}
			} else if !snap.otherExact[p] {
				newOthers = append(newOthers, p)
			}
		}
		if len(ownedCheck) == 0 && len(newOthers) == 0 {
			for i, p := range candidates {
				if owner, taken := claimed.m[p]; taken && owner != pane {
					continue
				}
				if c := candCanon[i]; c != "" && snap.otherCanon[c] {
					continue
				}
				claimed.m[p] = pane
				claimed.Unlock()
				return p
			}
			claimed.Unlock()
			return ""
		}
		claimed.Unlock()

		if len(ownedCheck) > 0 {
			sort.Strings(ownedCheck)
			for _, p := range ownedCheck {
				if tccPermGuard.isFile(p) {
					return p
				}
				if snap.deadOwned == nil {
					snap.deadOwned = map[string]bool{}
				}
				snap.deadOwned[p] = true
			}
		}
		if len(newOthers) > 0 {
			if snap.otherCanon == nil {
				snap.otherCanon = make(map[string]bool, len(newOthers))
			}
			for _, p := range newOthers {
				snap.otherExact[p] = true
				if c := normPath(p); c != "" {
					snap.otherCanon[c] = true
				}
			}
			snap.canonReady = true
		}
	}
	return ""
}

// isPathClaimedByOther reports whether path (or its symlink-resolved
// equivalent) is already claimed by another pane or retired (owner == ""),
// performing all filesystem normalization strictly outside claimed.Lock().
func isPathClaimedByOther(path, pane string) bool {
	if path == "" {
		return false
	}
	claimed.Lock()
	if owner, taken := claimed.m[path]; taken && owner != pane {
		claimed.Unlock()
		return true
	}
	var others []string
	for p, owner := range claimed.m {
		if owner != pane {
			others = append(others, p)
		}
	}
	claimed.Unlock()
	if len(others) == 0 {
		return false
	}
	canon := normPath(path)
	if canon == "" {
		return false
	}
	for _, p := range others {
		if normPath(p) == canon {
			return true
		}
	}
	return false
}

// findTranscriptByExplicitID resolves a known session ID directly without
// invoking any guess* fallback.
func (s *Server) findTranscriptByExplicitID(kind, id string) (path, format string) {
	if s == nil || id == "" || strings.ContainsAny(id, "/*?[") {
		return "", ""
	}
	kind = s.resolveTranscriptKind(kind)
	switch kind {
	case "claude":
		root := s.claudeConfigDir()
		if p := findClaudeSessionByID(root, id, ""); p != "" {
			return p, "claude"
		}
	case "codex":
		root := envOr("CODEX_HOME", filepath.Join(s.home, ".codex"))
		if p := findCodexRolloutByID(root, id); p != "" {
			return p, "codex"
		}
	case windowsCodexKind:
		if p := filepath.Join(s.bridgeTranscriptDir(kind), id+".jsonl"); isFile(p) {
			return p, "codex"
		}
	case "agy":
		brain := filepath.Join(s.agyCLIHome(), "brain")
		if p := s.agyTranscriptByID(brain, id); p != "" {
			return p, "agy"
		}
	}
	return "", ""
}

// collectRemoteExcludeSessions gathers all "kind:session" pairs known by the
// hub for machine (active workers, ended workers, and history) so a remote
// calico node can enforce the same exclusive claimed set locally.
func (s *Server) collectRemoteExcludeSessions(machine string) []string {
	if s == nil || machine == "" {
		return nil
	}
	seen := map[string]bool{}
	add := func(kind, sid string) {
		if k := sessionExcludeKey(kind, sid); k != "" {
			seen[k] = true
		}
	}
	if s.sup != nil {
		for _, ref := range s.sup.workerSessionsForMachine(machine) {
			add(ref.Kind, ref.Session)
		}

		history.Lock()
		s.loadHistory()
		for _, e := range history.list {
			if e != nil && e.Machine == machine && e.Session != "" {
				add(e.Kind, e.Session)
			}
		}
		history.Unlock()
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	return out
}

// syncRemotePaneContext pushes launch/session/exclusion metadata to a remote
// node over its yamux tunnel. Best-effort: older nodes that do not implement
// POST /api/node/pane-context return 404 and are ignored cleanly.
func (s *Server) syncRemotePaneContext(ctx context.Context, machine string, payload nodePaneContext) {
	if s == nil || machine == "" || s.herdr == nil {
		return
	}
	client, err := s.herdr.Client(machine)
	if err != nil {
		return
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodPost, "http://node/api/node/pane-context", bytes.NewReader(b))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	resp.Body.Close()
}

// syncRemoteMachineSessions pushes the hub's known active panes and excluded
// sessions for machine whenever that node connects or reconnects.
func (s *Server) syncRemoteMachineSessions(machine string) {
	if s == nil || machine == "" || s.sup == nil {
		return
	}
	payload := nodePaneContext{
		ExcludeSessions: s.collectRemoteExcludeSessions(machine),
		Panes:           s.sup.activeWorkerPaneContexts(machine),
	}
	if len(payload.ExcludeSessions) == 0 && len(payload.Panes) == 0 {
		return
	}
	s.syncRemotePaneContext(context.Background(), machine, payload)
}

func (s *Server) applyNodePaneContext(pc nodePaneContext) {
	for _, entry := range pc.ExcludeSessions {
		if k, sid, ok := strings.Cut(entry, ":"); ok {
			s.excludeSession(k, sid)
		}
	}
	if pc.PaneID != "" {
		local, _ := split(pc.PaneID)
		if pc.MarkStarted {
			s.markStarted(local)
			if s.node && pc.Name != "" && !isHubSystemName(pc.Name) && memGuardGOOS == "linux" {
				go s.raiseWorkerPaneOOMScoreAdj(context.Background(), local, pc.Name)
			}
		}
		if pc.Kind != "" {
			s.rememberPaneKind(local, canonicalSessionKind(pc.Kind))
		}
		if pc.Name != "" {
			s.observePaneName(local, pc.Name)
			if s.herdr != nil {
				s.herdr.Remember(local, pc.Name)
			}
		}
		if pc.ExplicitSession != "" && pc.Kind != "" {
			kind := canonicalSessionKind(pc.Kind)
			s.rememberPaneSession(local, kind, pc.ExplicitSession)
			if kind == "agy" {
				s.rememberAgySession(local, pc.ExplicitSession)
			}
			if p, _ := s.findTranscriptByExplicitID(kind, pc.ExplicitSession); p != "" {
				claimTranscript(p, local)
			}
		} else if pc.Prompt != "" {
			s.rememberPanePrompt(local, pc.Prompt)
		}
	}
	for _, sub := range pc.Panes {
		s.applyNodePaneContext(sub)
	}
}

// handleNodePaneContext is served only on NodeRoutes() inside the authenticated
// hub-to-node tunnel.
func (s *Server) handleNodePaneContext(w http.ResponseWriter, r *http.Request) {
	var pc nodePaneContext
	if !decode(w, r, &pc) {
		return
	}
	s.applyNodePaneContext(pc)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// sessionOwnedByOtherWorkerLocked reports whether session on machine/kind is
// already assigned to another worker or archived in ended history. Caller must
// hold sp.mu.
func (sp *Super) sessionOwnedByOtherWorkerLocked(machine, kind, session, selfName string) bool {
	k := newSessionKey(kind, session, machine)
	if k[0] == "" || session == "" {
		return false
	}
	for _, other := range sp.st.Workers {
		if other == nil || other.Name == selfName || other.Session == "" {
			continue
		}
		if workerNativeKey(other) == k {
			return true
		}
	}
	if sp.s != nil {
		history.Lock()
		sp.s.loadHistory()
		for _, e := range history.list {
			if e != nil && e.key() == k {
				history.Unlock()
				return true
			}
		}
		history.Unlock()
	}
	return false
}
