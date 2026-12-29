package calico

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// nameTakenCandidate is one parsed entry from herdr's `agent_name_taken` error
// message (e.g. "foo is already used; candidates: terminal_id=... pane_id=...").
type nameTakenCandidate struct {
	TerminalID  string `json:"terminal_id,omitempty"`
	PaneID      string `json:"pane_id,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	TabID       string `json:"tab_id,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
	Status      string `json:"status,omitempty"`
}

// startAgentAnchor carries a worker's prior pane/workspace/session anchor into
// launch so `agent_name_taken` can distinguish a still-alive original pane
// (safe to re-bind) from a dead binding or an unrelated live agent.
type startAgentAnchor struct {
	paneID     string
	wsID       string
	sessionID  string
	resume     bool
	fresh      bool      // a user's new local terminal with no custom args (see freshNativeLaunch)
	born       bool      // its conversation is Calico's: fresh, or continuing one Calico started (Herdr.born)
	run        *agentRun // the personal launch, for its first message and Codex daemon settings
	statusLine bool      // Calico's status line though not born: the router, whose window Claude reports
}

var (
	nameTakenKeyRe  = regexp.MustCompile(`(?i)\b(terminal_id|pane_id|workspace_id|tab_id|cwd|status)=`)
	bareShellLineRe = regexp.MustCompile(`(?i)(?:^[\w.-]+@[\w.-]+:[^$%#\n]*[$%#]\s*$|^[$%#]\s*$|\bcommand not found\b|\bsuspended\s+\(tty\b)`)
	shellNamesSet   = map[string]bool{
		"sh": true, "bash": true, "zsh": true, "fish": true,
		"dash": true, "ksh": true, "tcsh": true, "csh": true,
		"login": true, "tmux": true,
	}
)

func isActiveAgentStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "working", "idle", "done", "blocked", "waiting":
		return true
	}
	return false
}

// titleLooksLikeAgent reports whether a pane's terminal title still reflects an
// active agent TUI or command (rather than a bare shell prompt title like
// "user@host:/path").
func titleLooksLikeAgent(title, workerKind string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	if hasWorkingSpinnerTitle(t) {
		return true
	}
	// Strip common static agent title prefixes (e.g. Claude's "✳ Claude Code").
	trimmed := strings.TrimSpace(strings.TrimLeft(t, "✳✻✽✢✶✺✹✸✷✦◆●• "))
	if trimmed == "" {
		return false
	}
	low := strings.ToLower(trimmed)
	for _, prefix := range []string{"claude code", "antigravity", "openai codex", "codex cli", "cursor agent"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return false
	}
	first := fields[0]
	// Standard shell titles like "user@host:/dir" are never agent commands.
	if strings.Contains(first, "@") && strings.Contains(first, ":") {
		return false
	}
	base := strings.ToLower(filepath.Base(first))
	base = strings.TrimLeft(base, "-")
	if shellNamesSet[base] {
		return false
	}
	for _, want := range agentTitleTokens(workerKind) {
		if base == want {
			return true
		}
	}
	return false
}

func agentTitleTokens(workerKind string) []string {
	canon := canonicalSessionKind(workerKind)
	raw := strings.ToLower(strings.TrimSpace(workerKind))
	var out []string
	add := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || shellNamesSet[s] {
			return
		}
		for _, prev := range out {
			if prev == s {
				return
			}
		}
		out = append(out, s)
	}
	switch canon {
	case "agy":
		add("agy")
		add("antigravity")
	case "claude":
		add("claude")
	case "codex":
		add("codex")
	case windowsCodexKind:
		add("codex")
		add("calico")
	case "cursor":
		add("cursor-agent")
		add("cursor")
		add("calico")
	case "doubao":
		add("doubao")
		add("calico")
	case "pi":
		add("pi")
	case "omp":
		add("omp")
		add("oh-my-pi")
	default:
		add(canon)
	}
	add(raw)
	return out
}

// screenHasAgentUI checks for unmistakable live agent TUI cues at the bottom of
// a pane's screen (active spinner/interrupt cue, background task/timer footer,
// approval dialog, or known agent shortcut/mode footer).
func screenHasAgentUI(screen string) (bool, string) {
	if strings.TrimSpace(screen) == "" {
		return false, ""
	}
	if screenLooksActivelyWorking(screen) {
		return true, "pane.screen:working"
	}
	if screenHasActiveWork(screen) {
		return true, "pane.screen:active"
	}
	for _, l := range bottomNonEmptyLines(screen, 8) {
		if idleFooterLineRe.MatchString(l) {
			return true, "pane.screen:footer"
		}
	}
	return false, ""
}

// screenLooksLikeBareShell reports whether a pane's screen bottom has returned
// to an ordinary shell prompt (or shell fatal error) with no live agent UI.
func screenLooksLikeBareShell(screen string) bool {
	if strings.TrimSpace(screen) == "" {
		return false
	}
	if ok, _ := screenHasAgentUI(screen); ok {
		return false
	}
	lines := bottomNonEmptyLines(screen, 3)
	for _, l := range lines {
		if bareShellLineRe.MatchString(l) {
			return true
		}
		// Powerline/p10k shell prompts frequently use private-use glyphs alongside
		// shell exit markers or directory segments.
		if strings.ContainsAny(l, "\ue0b0\ue0b2\ue0b4\ue0b6") &&
			(strings.Contains(l, "✘") || strings.Contains(l, "/") || strings.Contains(l, "~")) {
			return true
		}
	}
	return false
}

func claimedTranscriptForPane(pane string) string {
	if pane == "" {
		return ""
	}
	claimed.Lock()
	var paths []string
	for p, owner := range claimed.m {
		if owner == pane {
			paths = append(paths, p)
		}
	}
	claimed.Unlock()
	for _, p := range paths {
		if isFile(p) {
			return p
		}
	}
	return ""
}

func fileModTimeWithFull(path string) (time.Time, bool) {
	var latest time.Time
	var ok bool
	check := func(p string) {
		if p == "" {
			return
		}
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			if !ok || fi.ModTime().After(latest) {
				latest = fi.ModTime()
				ok = true
			}
		}
	}
	check(path)
	if strings.HasSuffix(path, "transcript.jsonl") {
		check(strings.TrimSuffix(path, "transcript.jsonl") + "transcript_full.jsonl")
	}
	return latest, ok
}

// workerTranscriptModTime returns the latest modification time of a local
// worker's bound transcript (by explicit session ID or pane claim — never by
// guessing an unrelated conversation).
func (s *Server) workerTranscriptModTime(kind, session, paneID, machine, cwd string) (time.Time, bool) {
	if s == nil || machine != "" {
		return time.Time{}, false
	}
	localPane, _ := split(paneID)
	canon := s.resolveTranscriptKind(kind)
	var path string
	if session != "" {
		path, _ = s.findTranscriptByExplicitID(canon, session)
		if path == "" && canon != "" && canon != "claude" && canon != "codex" && canon != "agy" {
			path, _ = s.findTranscript(canon, "", session, localPane, cwd)
		}
	}
	if path == "" && localPane != "" {
		path = claimedTranscriptForPane(localPane)
	}
	if path == "" {
		return time.Time{}, false
	}
	return fileModTimeWithFull(path)
}

// checkPaneLiveness performs a lightweight cross-check before treating a
// `herdr` agent=null pane as dead/failed:
//  1. pane.list confirms the pane still exists and checks agent/status/title;
//  2. pane.read checks for active/idle agent TUI cues vs bare shell prompt;
//  3. local bound transcript mtime checks whether the session is still writing.
func (s *Server) checkPaneLiveness(ctx context.Context, paneID, kind, session, cwd, fallbackTitle string, transcriptSince time.Time) (bool, string) {
	if s == nil || s.herdr == nil || paneID == "" {
		return false, ""
	}
	machine := machineOf(paneID)
	title := strings.TrimSpace(fallbackTitle)
	if panes, err := s.herdr.PanesOnMachine(ctx, machine); err == nil {
		found := false
		for _, p := range panes {
			if p.ID != paneID {
				continue
			}
			found = true
			if ag := deref(p.Agent); ag != "" {
				return true, "pane.agent=" + ag
			}
			if dag := deref(p.DisplayAgent); dag != "" {
				return true, "pane.display_agent=" + dag
			}
			if isActiveAgentStatus(p.AgentStatus) {
				return true, "pane.status=" + p.AgentStatus
			}
			if pt := strings.TrimSpace(deref(p.Title)); pt != "" {
				title = pt
			}
			break
		}
		if !found {
			return false, ""
		}
	}
	var screen string
	if rr, err := s.herdr.Read(ctx, paneID, "detection", "text", 0); err == nil {
		screen = rr.Text
		if ok, why := screenHasAgentUI(screen); ok {
			return true, why
		}
	} else if isHerdrNotFoundErr(err) {
		return false, ""
	}
	if !transcriptSince.IsZero() {
		if mtime, ok := s.workerTranscriptModTime(kind, session, paneID, machine, cwd); ok && mtime.After(transcriptSince) {
			return true, "transcript.mtime"
		}
	}
	if titleLooksLikeAgent(title, kind) && !screenLooksLikeBareShell(screen) {
		return true, "pane.title"
	}
	return false, ""
}

// parseNameTakenCandidates parses candidate metadata from herdr's
// `agent_name_taken` error text. Remote IDs are suffixed with "@machine".
func parseNameTakenCandidates(msg, machine string) []nameTakenCandidate {
	if msg == "" {
		return nil
	}
	sub := msg
	if idx := strings.Index(strings.ToLower(sub), "candidates:"); idx >= 0 {
		sub = sub[idx+len("candidates:"):]
	}
	locs := nameTakenKeyRe.FindAllStringSubmatchIndex(sub, -1)
	if len(locs) == 0 {
		return nil
	}
	var out []nameTakenCandidate
	seenKeys := map[string]bool{}
	var cur nameTakenCandidate
	hasField := false
	flush := func() {
		if !hasField {
			return
		}
		if cur.PaneID != "" && machine != "" && !strings.Contains(cur.PaneID, "@") {
			cur.PaneID = join(cur.PaneID, machine)
		}
		if cur.WorkspaceID != "" && machine != "" && !strings.Contains(cur.WorkspaceID, "@") {
			cur.WorkspaceID = join(cur.WorkspaceID, machine)
		}
		if cur.TabID != "" && machine != "" && !strings.Contains(cur.TabID, "@") {
			cur.TabID = join(cur.TabID, machine)
		}
		dup := false
		for _, prev := range out {
			if prev.PaneID == cur.PaneID && prev.WorkspaceID == cur.WorkspaceID && prev.TerminalID == cur.TerminalID {
				dup = true
				break
			}
		}
		if !dup && (cur.PaneID != "" || cur.WorkspaceID != "" || cur.TerminalID != "") {
			out = append(out, cur)
		}
		cur = nameTakenCandidate{}
		seenKeys = map[string]bool{}
		hasField = false
	}
	for i, loc := range locs {
		key := strings.ToLower(sub[loc[2]:loc[3]])
		valStart := loc[1]
		valEnd := len(sub)
		if i+1 < len(locs) {
			valEnd = locs[i+1][0]
		}
		val := strings.TrimSpace(sub[valStart:valEnd])
		val = strings.TrimRight(val, ",;| \t\r\n")
		val = strings.TrimSpace(val)
		if seenKeys[key] {
			flush()
		}
		seenKeys[key] = true
		hasField = true
		switch key {
		case "terminal_id":
			cur.TerminalID = val
		case "pane_id":
			cur.PaneID = val
		case "workspace_id":
			cur.WorkspaceID = val
		case "tab_id":
			cur.TabID = val
		case "cwd":
			cur.Cwd = val
		case "status":
			cur.Status = val
		}
	}
	flush()
	return out
}

func appendUniqueWorkspace(list []string, wsIDs ...string) []string {
	out := append([]string(nil), list...)
	for _, ws := range wsIDs {
		ws = strings.TrimSpace(ws)
		if ws == "" {
			continue
		}
		exists := false
		for _, prev := range out {
			if prev == ws {
				exists = true
				break
			}
		}
		if !exists {
			out = append(out, ws)
		}
	}
	return out
}

func sameCleanPath(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func candidateMatchesAnchor(cand nameTakenCandidate, candKind, candSession, wantKind, wantCwd string, anchor startAgentAnchor) bool {
	if cand.PaneID == "" {
		return false
	}
	if anchor.sessionID != "" && candSession != "" && anchor.sessionID != candSession {
		return false
	}
	if candKind != "" && wantKind != "" && canonicalSessionKind(candKind) != canonicalSessionKind(wantKind) {
		return false
	}
	if anchor.paneID != "" && cand.PaneID == anchor.paneID {
		return true
	}
	if anchor.sessionID != "" && candSession != "" && candSession == anchor.sessionID {
		return true
	}
	if anchor.resume && (cand.Cwd == "" || wantCwd == "" || sameCleanPath(cand.Cwd, wantCwd)) {
		return true
	}
	return false
}

// resolveAgentNameTaken inspects `agent_name_taken` candidates returned by
// herdr. If a candidate points to the still-alive original pane / same session,
// it signals a lossless re-bind (skipping duplicate agent.start). If all
// candidates are dead stale bindings (e.g. status=Unknown after process exit),
// it closes those workspaces to release the name so the caller can retry once.
// Unrelated live agents are never hijacked or killed.
func (s *Server) resolveAgentNameTaken(ctx context.Context, machine, herdrKind, name, cwd, newPaneID, newWSID string, anchor startAgentAnchor, he *HerdrError) (rebindPane, rebindWS string, rebound bool, retryStart bool) {
	if s == nil || s.herdr == nil || he == nil {
		return "", "", false, false
	}
	candidates := parseNameTakenCandidates(he.Message, machine)
	agents, _ := s.herdr.Agents(ctx)
	agentByPane := make(map[string]Agent, len(agents))
	for _, a := range agents {
		if a.PaneID != "" {
			agentByPane[a.PaneID] = a
		}
		if len(candidates) == 0 && a.Name != nil && *a.Name == name && machineOf(a.PaneID) == machine {
			if a.PaneID == newPaneID || a.WorkspaceID == newWSID {
				continue
			}
			candidates = append(candidates, nameTakenCandidate{
				PaneID:      a.PaneID,
				WorkspaceID: a.WorkspaceID,
				Cwd:         deref(a.Cwd),
				Status:      a.AgentStatus,
			})
		}
	}
	if len(candidates) == 0 {
		return "", "", false, false
	}

	paneByID := map[string]Pane{}
	panesListed := false
	if panes, err := s.herdr.PanesOnMachine(ctx, machine); err == nil {
		panesListed = true
		for _, p := range panes {
			paneByID[p.ID] = p
		}
	}

	now := time.Now()
	var deadWS []string
	var hasUnrelatedLive bool
	for _, c := range candidates {
		if (c.PaneID != "" && c.PaneID == newPaneID) || (c.WorkspaceID != "" && c.WorkspaceID == newWSID) {
			continue
		}
		var candKind, candSession, candTitle string
		if ag, ok := agentByPane[c.PaneID]; ok {
			if c.WorkspaceID == "" {
				c.WorkspaceID = ag.WorkspaceID
			}
			if c.Cwd == "" {
				c.Cwd = deref(ag.Cwd)
			}
			candKind = deref(ag.Agent)
			if ag.Session != nil {
				candSession = sessionID(ag.Session.Kind, ag.Session.Value)
			}
			candTitle = ag.TerminalTitle
		}
		paneExists := true
		if panesListed && c.PaneID == "" && c.WorkspaceID != "" {
			for _, p := range paneByID {
				if p.WorkspaceID == c.WorkspaceID {
					c.PaneID = p.ID
					break
				}
			}
		}
		if panesListed && c.PaneID != "" {
			if p, ok := paneByID[c.PaneID]; ok {
				if c.WorkspaceID == "" {
					c.WorkspaceID = p.WorkspaceID
				}
				if c.Cwd == "" {
					c.Cwd = deref(p.Cwd)
				}
				if candKind == "" {
					candKind = deref(p.Agent)
				}
				if pt := strings.TrimSpace(deref(p.Title)); pt != "" {
					candTitle = pt
				}
			} else {
				paneExists = false
			}
		}

		alive := false
		if paneExists && c.PaneID != "" {
			if isActiveAgentStatus(c.Status) && candKind != "" {
				alive = true
			} else {
				checkSess := candSession
				if checkSess == "" && (anchor.paneID == "" || c.PaneID == anchor.paneID) {
					checkSess = anchor.sessionID
				}
				alive, _ = s.checkPaneLiveness(ctx, c.PaneID, firstNonEmpty(candKind, herdrKind), checkSess, firstNonEmpty(c.Cwd, cwd), candTitle, now.Add(-60*time.Second))
			}
		}
		if alive {
			if candidateMatchesAnchor(c, candKind, candSession, herdrKind, cwd, anchor) {
				return c.PaneID, c.WorkspaceID, true, false
			}
			hasUnrelatedLive = true
			continue
		}
		if c.WorkspaceID != "" && c.WorkspaceID != newWSID {
			deadWS = appendUniqueWorkspace(deadWS, c.WorkspaceID)
		}
	}
	if hasUnrelatedLive || len(deadWS) == 0 {
		return "", "", false, false
	}

	closedAny := false
	for _, ws := range deadWS {
		closeCtx, closeCancel := context.WithTimeout(ctx, 5*time.Second)
		cerr := s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": ws}, nil)
		closeCancel()
		if cerr == nil || isHerdrNotFoundErr(cerr) {
			closedAny = true
			log.Printf("startAgent %s: closed stale agent_name_taken workspace %s", name, ws)
		} else {
			log.Printf("startAgent %s: failed to close stale workspace %s: %v", name, ws, cerr)
		}
	}
	if closedAny {
		s.herdr.ForgetName(name)
	}
	return "", "", false, closedAny
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
