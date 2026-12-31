package calico

import (
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// What a session's page may do with it, judged once here from the source that
// lists it: a herdr pane (the state's agents and shells), a session outside
// herdr (External), an ended one (Ended), a Calico worker run (Worker), or an
// agent the new-session page can start (launchActions). The page draws its
// controls from these and no longer guesses from a kind or a machine; what
// only it knows stays its own (a request open right now, a load under way, the
// turn picked, whether a machine or peer Hub is reachable this moment).
//
// Each source's judgment is a plain function of facts its list already holds
// (paneActions, externalActions, endedActions, workerActions, launchActionsOf),
// so a command can check itself against the same rule. Actions go on the
// lists' copies only, never on what is kept: no database write, and the same
// facts give the same JSON, so an unchanged list keeps its ETag.

// sessionActions is the "actions" object. A bool shows only when true; a page
// takes a missing one, or a missing object, as "can't".
type sessionActions struct {
	Read      bool `json:"read,omitempty"`      // its conversation reads here (chat view, transcript)
	Terminal  bool `json:"terminal,omitempty"`  // its terminal shows and takes keys and typed text
	Interrupt bool `json:"interrupt,omitempty"` // Ctrl-C into its terminal
	Answer    bool `json:"answer,omitempty"`    // a local Codex's open questions are answered here (codex_questions.go)
	Approve   bool `json:"approve,omitempty"`   // its terminal dialogs are answered here (superAskAnswer)
	Fork      bool `json:"fork,omitempty"`      // a message forks it (forkPane)
	Rename    bool `json:"rename,omitempty"`    // its title is edited (session_title.go)
	Suggest   bool `json:"suggest,omitempty"`   // the next-line suggestion (paneSuggestion)
	Queue     bool `json:"queue,omitempty"`     // a message sent at work waits in the Hub for its round to end (session_queue.go)
	Insert    bool `json:"insert,omitempty"`    // its agent takes a message into a round under way, between two steps
	Echo      bool `json:"echo,omitempty"`      // a sent message shows at once, until its transcript line lands
	Early     bool `json:"early,omitempty"`     // reopened with a first message, its pane opens first (launchEarly)
	Remind    bool `json:"remind,omitempty"`    // a session reminder can name it (session_reminders.go)
	Reveal    bool `json:"reveal,omitempty"`    // it opens in the desktop app it runs in (revealExternal)
	// Send: where the page's composer sends to it; "" none (a shell takes
	// typed text through Terminal).
	Send string `json:"send,omitempty"`
	// Via: with Send "external", where it lands (External.Via).
	Via string `json:"via,omitempty"`
	// Takeover: it continues in a herdr pane from here; takeoverStop ends
	// what runs it first, so the page asks before.
	Takeover string `json:"takeover,omitempty"`
	// Model: its model and thinking effort change (changeModel); modelReopen
	// ends its run and reopens it with them, so the page asks before.
	Model string `json:"model,omitempty"`
	// Permissions: the permission modes it changes to, as its model does, or
	// a Claude Code's alone as it runs (launchPermissions, cyclePerm).
	Permissions []string `json:"permissions,omitempty"`
	// Resume: the launch args that reopen it in a pane (resumeArgs).
	Resume []string `json:"resume,omitempty"`
	// Picks accepted with the first message only, before the session runs.
	ResumeSettings *launchActions `json:"resume_settings,omitempty"`
}

const (
	sendPrompt  = "prompt"   // into its agent's prompt, from the pane's chat (promptAgent)
	sendInPlace = "external" // where it runs, outside herdr (Server.sendExternal)
	sendResume  = "resume"   // the first message of reopening it in a pane (Resume)
	sendWorker  = "worker"   // into a worker's pane, from the Worker drawer

	takeoverStop   = "stop"   // ends what runs it (as Ctrl-C would), then continues it
	takeoverResume = "resume" // nothing runs it: just continues it

	modelLive   = "live"   // from its next turn on, as it runs
	modelReopen = "reopen" // on a new run of the same conversation
)

// ptr is a as a list's copy shows it: nil when it allows nothing.
func (a sessionActions) ptr() *sessionActions {
	if reflect.ValueOf(a).IsZero() {
		return nil
	}
	return &a
}

// launchActions is what the new-session page can start an agent with on a
// machine: GET /api/super/launch-prefs's actions[machine][kind]. The models
// and efforts on offer still come from the agent's catalog (/api/models);
// these say whether a launch takes a pick at all.
type launchActions struct {
	Early       bool     `json:"early,omitempty"`       // its pane opens before its first message goes in
	Echo        bool     `json:"echo,omitempty"`        // its first message shows at once
	Model       bool     `json:"model,omitempty"`       // a picked model starts it
	Effort      bool     `json:"effort,omitempty"`      // a picked thinking effort starts it
	Permissions []string `json:"permissions,omitempty"` // the permission modes it starts in (launchPermissions)
}

// ---------------------------------------------------------------- panes

// paneFacts are what decides a pane's actions.
type paneFacts struct {
	kind     string // its agent kind, as listed
	session  string // the session it runs, if known
	machine  string // "" this computer
	agent    bool   // an agent runs there, else a shell
	stale    bool   // the list's word on it no longer holds: read only
	owned    bool   // Calico's: a worker's pane, or the router's
	system   bool   // Calico's router or Dream (isHubSystemPane)
	born     bool   // a personal session this Hub started (Herdr.born)
	custom   bool   // started by a custom command (markCustomCommandPane)
	node     bool   // judged on a node, which forks and suggests nothing
	daemon   bool   // a Codex the shared daemon runs (codexTitleFor)
	side     bool   // a side chat, whose permission mode is always the same (sideChatArgs)
	readable bool   // its conversation reads here (readsTranscript)
}

// echoKindRe: the agents whose transcripts take the chat's echo of a send.
var echoKindRe = regexp.MustCompile(`(?i)^(?:codex|claude)(?:$|[-_])`)

// paneActions judges a pane. A shell takes keys only. An agent's pane takes
// prompts, Ctrl-C and dialog answers, and reads where Calico reads its
// conversation (else it is terminal-only). A personal session (not a worker's,
// the router's or Dream's) adds its reminder, a local Codex its questions, and
// a local Claude Code or Codex this Hub started, not by a custom command,
// forks and changes model (forkSource), and permission mode and title unless a
// side chat. A stale pane only reads.
func paneActions(f paneFacts) *sessionActions {
	if f.stale {
		return sessionActions{Read: f.agent && f.readable}.ptr()
	}
	a := sessionActions{Terminal: true, Interrupt: true}
	if !f.agent {
		return a.ptr()
	}
	local, personal := f.machine == "", !f.owned && !f.system
	native := f.kind == "claude" || f.kind == "codex"
	a.Read, a.Approve, a.Send = f.readable, true, sendPrompt
	a.Echo = !f.owned && echoKindRe.MatchString(f.kind)
	a.Queue = personal && !f.node && f.readable // it shows in the chat alone
	a.Insert = a.Queue && native
	a.Suggest = local && !f.node && !f.system && native
	a.Answer = local && personal && canonicalSessionKind(f.kind) == "codex"
	a.Fork = local && !f.node && personal && native && f.born && !f.custom && f.session != ""
	switch {
	case a.Fork && f.daemon:
		a.Model = modelLive
	case a.Fork:
		a.Model = modelReopen
	}
	if a.Rename = a.Fork && !f.side; a.Rename {
		a.Permissions = launchPermissionIDs()[f.kind]
	}
	a.Remind = personal && remindable(f.kind, f.session, f.machine)
	return a.ptr()
}

// setPaneActions gives a state view of a pane its actions; managed: a worker
// runs there (workers.byPane).
func (s *Server) setPaneActions(v *AgentView, managed bool) {
	f := paneFacts{kind: v.Kind, session: v.Session, machine: v.Machine, agent: v.IsAgent, stale: v.Stale,
		owned: managed || v.Name == routerName, system: isHubSystemPane(*v), node: s.node}
	if v.IsAgent {
		f.readable = s.readsTranscript(v.Kind, v.Machine)
		if v.Machine == "" && (v.Kind == "claude" || v.Kind == "codex") && s.herdr != nil {
			f.born, f.custom = s.herdr.Born(v.PaneID), s.isCustomCommandPane(v.PaneID)
			f.daemon = v.Kind == "codex" && s.onCodexDaemon(v.PaneID, v.Session)
			f.side = s.sideChatOrigin(v.Kind, v.Session, "") != nil
		}
	}
	v.Actions = paneActions(f)
}

// readsTranscript reports whether Calico reads kind's conversations on
// machine: by its own parsers (Claude Code, Codex, Antigravity, Windows
// Codex), its bridges, or an agent plugin installed there.
func (s *Server) readsTranscript(kind, machine string) bool {
	switch k := canonicalSessionKind(kind); {
	case k == "":
		return false
	case k == "claude" || k == "codex" || k == "agy" || k == windowsCodexKind || isBridgeKind(k):
		return true
	case machine == "":
		return slices.Contains(localPluginAgentIDs(s.calicoDataDir(), s.home), k) // cached, as Machines lists them
	case s.herdr == nil:
		return false
	default:
		mc, err := s.herdr.machine(machine)
		return err == nil && slices.Contains(mc.PluginAgents, k)
	}
}

// remindable: kind, session and machine name one session as a reminder takes
// it (superSetSessionReminder), Codex by its full id.
func remindable(kind, session, machine string) bool {
	ref := SessionRef{Kind: kind, Session: session, Machine: machine}
	if !tidySessionRef(&ref) {
		return false
	}
	k := canonicalSessionKind(kind)
	return k != "codex" && k != windowsCodexKind || len(session) == 36 && uuidRe.MatchString(session)
}

// ---------------------------------------------------------------- outside herdr

// externalActions judges a session outside herdr as its computer listed it.
// It takes messages where it runs when that computer says so (CanSend), the
// way sendVia tells. One with a record continues in a pane when its computer
// says so; one running is ended first. Only the Claude desktop app's opens
// there. A stale one only reads.
func externalActions(e *External) *sessionActions {
	a := sessionActions{Read: e.Session != "" || e.path != ""}
	if e.Stale {
		return a.ptr()
	}
	a.Remind = remindable(e.Kind, e.Session, e.Machine)
	if e.CanSend {
		a.Send, a.Via = sendInPlace, sendVia(e)
	}
	if e.CanTakeOver && e.Session != "" {
		a.Takeover = takeoverResume
		if e.Live {
			a.Takeover = takeoverStop
		}
	}
	a.Reveal = e.Kind == "claude" && strings.HasPrefix(e.ID, "cd-")
	return a.ptr()
}

// sendVia is where a sendable session takes a message: Antigravity's app as
// "agy", apart from the Codex App's "app"; else as its computer says (Via),
// or for an older node that says none, by its kind or own process, never a
// guess between the Codex App and Codex's background service.
func sendVia(e *External) string {
	switch {
	case e.Kind == "agy":
		return "agy"
	case e.Via != "":
		return e.Via
	case e.Kind == "claude":
		return "inbox"
	case e.Kind == "codex" && e.PID > 0:
		return "daemon"
	}
	return ""
}

// setExternalActions gives the hub's copy of a session outside herdr its actions.
func setExternalActions(e *External) { e.Actions = externalActions(e) }

// ---------------------------------------------------------------- ended

// endedActions judges an ended session: it reads by its record and reopens
// with its own resume args. One of a built-in agent this Hub put away off
// duty on this computer takes a message that reopens it; a plugin's reopens
// by its continue button only. A local Claude Code or Codex reopened with one
// opens its pane first. personal: not Calico's own (calicoOwned), so a
// reminder may name it.
func endedActions(h *Ended, personal bool) *sessionActions {
	a := sessionActions{Read: h.Session != "", Resume: resumeArgs(h.Kind, h.Session)}
	mine := personal && h.CalicoBorn && h.Machine == "" && (h.Kind == "claude" || h.Kind == "codex") && isForkUUID(h.Session)
	a.Fork = mine && h.Reason != "fork" && h.Cwd != ""
	a.Rename = mine && h.ForkedFrom == nil // a side chat goes by its question
	if a.Resume != nil {
		k := canonicalSessionKind(h.Kind)
		if h.Reason == "off_duty" && h.Machine == "" && slices.Contains(agentKinds, k) {
			a.Send = sendResume
			if personal {
				a.ResumeSettings = launchActionsOf(k, nil, true, h.ForkedFrom == nil)
				// A mode no longer offered on a new session is still
				// available to the session which was running in it.
				if h.ForkedFrom == nil && h.Perm != nil && *h.Perm != "" && !slices.Contains(a.ResumeSettings.Permissions, *h.Perm) {
					if mode := *offDutyPerm(k, *h.Perm); mode == *h.Perm {
						a.ResumeSettings.Permissions = append(a.ResumeSettings.Permissions, mode)
					}
				}
			}
		}
		a.Early = h.Machine == "" && (k == "claude" || k == "codex")
	}
	a.Remind = personal && remindable(h.Kind, h.Session, h.Machine)
	return a.ptr()
}

// peerResumeArgs is how a linked Hub's ended session reopens there when that
// Hub lists it with no judgment of its own (an older Calico: no actions): a
// built-in kind's resume args here (resumeArgs), "{session}" standing for its
// session. GET /api/history carries it beside this Hub's own list, so the
// page keeps no table of agents; a kind not here (a plugin of that Hub's,
// unknown here) reopens from nowhere but that Hub's own judgment.
func peerResumeArgs() map[string][]string {
	out := make(map[string][]string, len(agentKinds))
	for _, k := range agentKinds {
		out[k] = resumeArgs(k, "{session}")
	}
	return out
}

// withEndedActions gives history copies their actions.
func (s *Server) withEndedActions(list []*Ended) {
	owned, _, _ := s.calicoOwned(list)
	custom := make(map[string]bool)
	for _, h := range list {
		h.Actions = endedActions(h, !owned[h.key()])
		if h.Actions != nil && h.Actions.Fork {
			// Native fork parameters cannot be assumed to work with a custom launcher.
			if _, checked := custom[h.Kind]; !checked {
				_, _, custom[h.Kind] = s.effectiveEngineOverride(h.Kind)
			}
			h.Actions.Fork = !s.node && s.herdr != nil && !custom[h.Kind]
		}
		if h.Perm != nil && (h.Actions == nil || h.Actions.ResumeSettings == nil || !slices.Contains(h.Actions.ResumeSettings.Permissions, *h.Perm)) {
			h.Perm = nil
		}
	}
}

// ---------------------------------------------------------------- workers

// workerActions judges a worker run as the Worker drawer shows it: its live
// pane takes messages, keys and dialog answers there, unless its machine's
// last herdr read failed (herdrSamples.stale), when it only reads; a run that
// ended reads by its session.
func (s *Server) workerActions(w *Worker) *sessionActions {
	if w.Ended || w.Stopped || w.Hibernating || w.PaneID == "" {
		return sessionActions{Read: w.Session != ""}.ptr()
	}
	a := sessionActions{Read: s.readsTranscript(w.Kind, workerMachineID(w))}
	if !s.samples.stale(machineOf(w.PaneID)) {
		a.Terminal, a.Interrupt, a.Approve, a.Send = true, true, true, sendWorker
	}
	return a.ptr()
}

// withWorkerActions gives worker views, copies, their actions.
func (s *Server) withWorkerActions(list []*Worker) {
	for _, w := range list {
		w.Actions = s.workerActions(w)
	}
}

// ---------------------------------------------------------------- launches

// launchActionsOf judges starting canon, a built-in kind or a plugin by id
// (with its spec when local), on a machine: local, this computer; perm, its
// Calico starts an agent in a permission mode (Machine.LaunchPerm). Only a
// local Claude Code or Codex opens early (superNewProjectSession). A plugin
// takes what its spec passes on; another computer's, unknown here, whatever
// its catalog offers.
func launchActionsOf(canon string, plugin *AgentPluginSpec, local, perm bool) *launchActions {
	a := &launchActions{Model: true, Effort: true}
	switch {
	case plugin != nil:
		a.Model = plugin.Protocol == "acp" || plugin.ModelFlag != "" || plugin.ModelEnv != ""
		a.Effort = plugin.supportsEffort()
	case kinds[canon] == canon:
		a.Effort = effectiveEffort(canon, "", "high") != ""
		a.Early = local && (canon == "claude" || canon == "codex")
		a.Echo = a.Early
		if perm {
			a.Permissions = launchPermissionIDs()[canon]
		}
	}
	return a
}

// launchActionsFor is launch-prefs' actions: by machine ("" this one, then
// each computer online) and the kinds the page starts there, built-ins by
// canonical kind, plugins by id.
func (s *Server) launchActionsFor() map[string]map[string]*launchActions {
	out := map[string]map[string]*launchActions{}
	if s.herdr == nil {
		return out
	}
	for _, m := range s.herdr.Machines() {
		if !m.Local && !m.Online {
			continue
		}
		id, perm, specs := m.ID, m.Local || m.LaunchPerm, map[string]*AgentPluginSpec{}
		if m.Local {
			id = ""
		}
		if m.Local && len(m.PluginAgents) > 0 {
			for _, p := range s.localAgentPlugins().Plugins {
				if !p.BuiltinOverride {
					specs[p.ID] = p
				}
			}
		}
		by := map[string]*launchActions{}
		for _, canon := range kinds {
			by[canon] = launchActionsOf(canon, nil, m.Local, perm)
		}
		for _, p := range m.PluginAgents {
			if by[p] == nil {
				by[p] = launchActionsOf(p, specs[p], m.Local, perm)
			}
		}
		out[id] = by
	}
	return out
}
