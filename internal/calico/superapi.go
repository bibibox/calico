package calico

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *Server) superRoutes(mux *http.ServeMux) {
	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.auth(h)) }
	api("GET /api/super", s.superSnapshot)
	api("GET /api/super/events", s.superEvents)
	api("POST /api/super/say", s.superSay)
	api("POST /api/super/resend", s.superResend)
	api("POST /api/super/ask-reply", s.superAskReply)
	api("POST /api/super/reply", s.superReply)
	api("POST /api/super/react", s.superReact)
	api("POST /api/super/dismiss", s.superDismiss)
	api("POST /api/super/dismiss-all", s.superDismissAll)
	api("GET /api/super/pins", s.superPins)
	api("POST /api/super/pin", s.superPin)
	api("GET /api/super/links", s.superSavedLinks)
	api("POST /api/super/links", s.superSavedLinks)
	api("GET "+topicListPath, s.superTopicList)
	api("GET /api/super/topics/view", s.superTopicView)
	api("POST "+topicOrganizePath, s.superTopicOrganize)
	api("POST "+topicClosePath, s.superTopicClose)
	api("POST "+topicUpdatePath, s.superTopicUpdate)
	api("POST /api/super/topics/pin", s.superTopicPin)
	api("POST /api/chat/read", s.superMarkRead)
	api("POST /api/chat/delete", s.superDeleteChat)
	api("POST /api/chat/clap", s.superClap)
	api("POST /api/chat/downvote", s.superDownvote)
	api("POST /api/super/spawn", s.superSpawn)
	api("POST /api/super/send", s.superSend)
	api("POST /api/super/queue/cancel", s.superQueueCancel)
	api("POST /api/super/report", s.superReport)
	api("POST /api/super/subscribe", s.superSubscribe)
	api("POST /api/super/stop", s.superStop)
	api("POST /api/super/answer", s.superAnswer)
	api("POST /api/super/ask/answer", s.superAskAnswer)
	api("GET /api/super/show/{id}", s.superShow)
	api("GET "+sessionRefShowPattern, s.superSessionShow)
	api("GET "+sessionListPath, s.superSessionList)
	api("GET /api/super/worker/{name}", s.superWorker)
	api("GET /api/super/ref/{id}", s.superRef)
	api("POST /api/super/ref", s.superSessionID)
	api("GET /api/super/list", s.superList)
	api("GET /api/super/triggers", s.superTriggers)
	api("GET /api/super/timers", s.superTimers)
	api("POST /api/super/timers", s.superAddTimer)
	api("PATCH /api/super/timers/{id}", s.superUpdateTimer)
	api("POST /api/super/timers/{id}/delete", s.superDeleteTimer)
	api("GET /api/super/projects", s.superProjects)
	api("POST /api/super/projects", s.superSaveProject)
	api("POST /api/super/projects/{id}", s.superSaveProject)
	api("POST /api/super/projects/{id}/delete", s.superDeleteProject)
	api("GET /api/super/projects/{id}/links", s.superProjectLinks)
	api("POST /api/super/projects/{id}/links", s.superProjectLinks)
	api("GET /api/super/projects/{id}/artifacts", s.superProjectArtifacts)
	api("POST /api/super/projects/{id}/artifacts", s.superProjectArtifacts)
	api("GET /api/super/projects/{id}/reply-outputs", s.superReplyOutputs)
	api("GET /api/super/projects/{id}/artifacts/{artifact}/review", s.superProjectReview)
	api("POST /api/super/projects/{id}/artifacts/{artifact}/review", s.superProjectReview)
	api("GET /api/super/project-sessions", s.superProjectSessions)
	api("POST /api/super/project-sessions", s.superSetProjectSession)
	api("POST /api/super/project-sessions/new", s.superNewProjectSession)
	api("GET /api/super/project-sessions/launch", s.superProjectLaunch)
	api("POST /api/super/project-sessions/prewarm", s.superPrewarmProject)
	api("POST /api/super/session-pin", s.superSessionPin)
	api("POST /api/super/session-archive", s.superArchiveSession)
	api("GET /api/super/launch-prefs", s.superLaunchPrefs)
	api("GET /api/super/launch-perm", s.superLaunchPerm)
	api("GET /api/super/project-activity", s.superProjectActivity)
	api("GET /api/super/project-commit", s.superProjectCommit)
	api("POST /api/super/timers/{id}/run", s.superRunTimer)
	api("GET /api/super/settings", s.superSettings)
	api("PATCH /api/super/settings", s.superPatchSettings)
	api("POST /api/super/settings", s.superSaveSettings)
	api("POST /api/super/seen", s.superSeen)
	api("GET /api/super/session-reminder", s.superSessionReminders)
	api("POST /api/super/session-reminder", s.superSetSessionReminder)
	api("POST /api/super/typing", s.superTyping)
	api("GET /api/super/lark", s.superLark)
	api("GET /api/super/earlier", s.superEarlier)
	api("GET /api/super/search", s.superSearch)
	api("GET /api/super/notebook", s.superNotebook)
	api("GET /api/super/today", s.superToday)
	api("GET /api/super/memory", s.superMemory)
	api("GET /api/super/memory/file", s.superMemoryFile)
	api("GET /api/super/memory/done", s.superMemoryDone)
	api("GET /api/super/memory/search", s.superMemorySearch)
	api("POST /api/super/memory", s.superSaveMemory)
	api("POST /api/super/memory/task-state", s.superMemoryTaskState)
	api("GET /api/memory/export", s.memoryExport)
	api("POST /api/memory/import", s.memoryImport)
	api("POST /api/super/dream", s.superDream)
	api("POST /api/super/handover", s.superHandover)
	api("POST /api/super/router/restart", s.superRestartRouter)
	api("POST /api/super/router/nudge", s.superNudgeRouter)
	api("GET /api/super/engines", s.superRouterEngines)
	api("POST /api/super/router/engine", s.superSwitchRouterEngine)
	api("POST /api/super/router/engine/cancel", s.superCancelSwitchRouterEngine)
	api("POST /api/super/router/recover", s.superRecoverRouter)
	api("GET /api/super/onboarding", s.superOnboarding)
	api("POST /api/super/onboarding/detect", s.superOnboardingDetect)
	api("GET /api/super/integrations", s.superIntegrations)
	api("POST /api/super/integrations/{kind}", s.superSaveIntegration)
	api("POST /api/super/integrations/{kind}/test", s.superTestIntegration)
	api("POST /api/super/integrations/{kind}/sample", s.superSampleIntegration)
	api("GET /api/super/integrations/{kind}/probe", s.superProbeIntegration)
	api("POST /api/super/integrations/{kind}/probe", s.superProbeIntegration)
	api("POST /api/super/integrations/feishu/pair", s.superFeishuPair)
	api("POST /api/super/integrations/feishu/onboard", s.superFeishuOnboardStart)
	api("GET /api/super/integrations/feishu/onboard", s.superFeishuOnboardStatus)
	api("DELETE /api/super/integrations/feishu/onboard", s.superFeishuOnboardCancel)
	api("POST /api/super/integrations/feishu/reply", s.superFeishuReply)
	api("POST /api/super/integrations/wechat/onboard", s.superWeChatOnboardStart)
	api("GET /api/super/integrations/wechat/onboard", s.superWeChatOnboardStatus)
	api("DELETE /api/super/integrations/wechat/onboard", s.superWeChatOnboardCancel)
	api("POST /api/super/integrations/{kind}/comment", s.superForgeComment)
	api("POST /api/super/approvals/consume", s.superConsumeApproval)
	api("POST /api/super/notify/test", s.superTestNotify)
	s.localPluginRoutes(mux)
	mux.HandleFunc("POST /hooks/{source}", s.webhook)
}

// ---------------------------------------------------------------- shared HTTP helpers

func writeJSONETag(w http.ResponseWriter, r *http.Request, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		writeJSON(w, 200, v)
		return
	}
	etag := jsonContentETag(b)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if etagMatches(r, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write(b)
	w.Write([]byte{'\n'})
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		return true
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
		return false
	}
	return true
}

func (s *Server) hookKey() string {
	// Keep the pre-rename salt: changing it would invalidate webhook URLs already handed out.
	h := sha256.Sum256([]byte(legacyName + "-hooks:" + s.token))
	return hex.EncodeToString(h[:12])
}

// machineByName accepts a machine id or its display name ("" or "hub" = the
// hub's own machine). An id ever issued, removed or not, stays that machine's:
// it never resolves to another node by name or alias.
func (s *Server) machineByName(n string) string {
	n = strings.TrimSpace(n)
	if n == "" || n == "hub" || n == "local" {
		return ""
	}
	ms := s.herdr.Machines()
	if s.auths != nil && s.auths.knownMachineID(n) || slices.ContainsFunc(ms, func(m Machine) bool { return m.ID == n }) {
		return n
	}
	for _, m := range ms {
		if strings.EqualFold(m.Name, n) || (strings.TrimSpace(m.Alias) != "" && strings.EqualFold(strings.TrimSpace(m.Alias), n)) {
			return m.ID
		}
	}
	if strings.EqualFold(n, machineAuto) {
		return machineAuto
	}
	return n
}

// modelNameRe: model ids and effort names go onto a command line as one argument.
var modelNameRe = regexp.MustCompile(`^[A-Za-z0-9._:/@\[\]=,-]{0,120}$`)

func (sp *Super) settingsSnapshotLocked() Settings {
	st := sp.st.Settings
	st.RouterArgs = slices.Clone(st.RouterArgs)
	st.EngineOverrides = cloneEngineOverrides(st.EngineOverrides)
	st.EngineDefaultEfforts = maps.Clone(st.EngineDefaultEfforts)
	st.EngineMaxConcurrent = maps.Clone(st.EngineMaxConcurrent)
	st.MorningBrief, st.WeeklyReview, st.StaleFollow, st.ProactiveCheckin = st.effectiveRoutines()
	st.AutoUpdate = newBool(st.autoUpdateEnabled())
	st.PluginSafeAutoUpdate = newBool(st.pluginSafeAutoUpdateEnabled())
	st.DelegateDecisionEnabled = newBool(st.delegateDecisionEnabled())
	st.DelegateDecisionLabel = newString(st.delegateDecisionLabel())
	return st
}

// ---------------------------------------------------------------- snapshot

type routerView struct {
	Alive  bool   `json:"alive"`
	Status string `json:"status"`
	PaneID string `json:"pane_id,omitempty"`
	Kind   string `json:"kind"`
	// QuotaKind is the resolved /api/quota agent kind backing the active router
	// session (e.g. a standalone plugin ID or shared provider/gateway kind even
	// when Kind reflects a native detect_as process kind).
	QuotaKind string `json:"quota_kind,omitempty"`
	// How full its context is (percent), and when it rotates to a fresh session.
	Context  int `json:"context,omitempty"`
	RotateAt int `json:"rotate_at"`
	// Exact token usage behind Context, for the header popover.
	ContextUsed   int  `json:"context_used,omitempty"`
	ContextWindow int  `json:"context_window,omitempty"`
	Handover      bool `json:"handover,omitempty"`
	Dreaming      bool `json:"dreaming,omitempty"`
	// It has already replied this turn, and is only wrapping up (memory…).
	Replied bool `json:"replied,omitempty"`
	// QueuedChat is true when at least one human chat message is queued (or just
	// delivered and awaiting router pickup) independently of the active turn.
	QueuedChat bool `json:"queued_chat,omitempty"`
	// TurnKind distinguishes human-chat turns ("chat") from background worker/timer/system turns ("background").
	TurnKind string `json:"turn_kind,omitempty"`
	// ThinkingTopics names the topics (key and root entry ID) a chat turn works
	// on, or queued chat waits in. Omitted when there is neither; empty when
	// the turn belongs to no topic.
	ThinkingTopics *[]string `json:"thinking_topics,omitempty"`
	// Activity is "retrying" only while the router is silently retrying a failed
	// human chat turn; normal thinking copy rotates client-side. Never persisted
	// to Entries or pushed to Feishu.
	Activity string `json:"activity,omitempty"`
	// TurnStartedAt and LastProgressAt expose the active router turn start and
	// watchRouter's latest progressHash screen-change timestamp; Health classifies
	// the active turn into "active" | "slow" | "stuck" using StallMinutes.
	TurnStartedAt  *time.Time `json:"turn_started_at,omitempty"`
	LastProgressAt *time.Time `json:"last_progress_at,omitempty"`
	StallMinutes   int        `json:"stall_minutes,omitempty"`
	Health         string     `json:"health,omitempty"`
	Nudged         bool       `json:"nudged,omitempty"`
	// SilentAck is an ephemeral signal broadcast for ~15s after a human chat
	// turn settles cleanly without a Calico reply, letting live clients play
	// the brief in-place "Noted" transition.
	SilentAck *routerSilentAckState `json:"silent_ack,omitempty"`
	// The model and effort it runs with ("" = the agent's own default), and
	// whether the settings have changed since it started.
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	Pending bool   `json:"pending,omitempty"`
	// Error is the classified last router launch/turn failure for the Style A
	// onboarding fail state; nil once the router is healthy or a switch/restart
	// clears it.
	Error *RouterErrorView `json:"error,omitempty"`
	// FallbackActive is true while the router is temporarily running on the
	// configured fallback after deterministic quota exhaustion; PrimaryKind and
	// PrimaryModel retain the user's original preference so the header can offer
	// a one-click return once quota resets.
	FallbackActive bool   `json:"fallback_active,omitempty"`
	PrimaryKind    string `json:"primary_kind,omitempty"`
	PrimaryModel   string `json:"primary_model,omitempty"`
	// PendingSwitch is non-nil while a cross-engine switch is queued behind an
	// active router turn and will automatically hand over once the turn settles.
	PendingSwitch *PendingEngineSwitchView `json:"pending_switch,omitempty"`
}

type routerSilentAckState struct {
	Seq     uint64    `json:"seq"`
	Entries []string  `json:"entries,omitempty"`
	At      time.Time `json:"at"`
}

const routerSilentAckTTL = 15 * time.Second

type superView struct {
	ChatRevision   int        `json:"chat_revision,omitempty"`
	DeletedEntries []string   `json:"deleted_entries,omitempty"`
	Router         routerView `json:"router"`
	Earlier        bool       `json:"earlier,omitempty"` // older chat than Entries: /api/super/earlier
	// Pending: active Calico --opt and hot (<24h, unscheduled) --check messages in chat:main.
	Pending []PendingItem `json:"pending"`
	// Todos: open --check cards parked in the notebook (aged >=24h or with a future reminder).
	Todos []PendingItem `json:"todos,omitempty"`
	// PinnedTopics: topic titles/keys manually pinned by the human, preserving pin order.
	PinnedTopics []string `json:"pinned_topics"`
	// WaitingTimers: earliest next_run per topic for active one-shot main-chat timers.
	WaitingTimers []WaitingTimerView `json:"waiting_timers,omitempty"`
	// MsgStates maps entry_id -> live lifecycle state (queued | processing | missed)
	// for unclosed active human chat:main messages. Replied messages are omitted.
	MsgStates map[string]MsgStateView `json:"msg_states,omitempty"`
	chatReadView
	EndedWorkersTotal   int `json:"ended_workers_total,omitempty"`
	EndedWorkersOmitted int `json:"ended_workers_omitted,omitempty"`
	// Some ended longer than 12h ago, listed only by ?workers=all.
	EndedWorkersTruncated bool `json:"ended_workers_truncated,omitempty"`
	Queued                int  `json:"queued"`
	// QueuedRouter: those waiting for Calico itself, not for a worker.
	QueuedRouter int  `json:"queued_router"`
	Paused       bool `json:"paused"`
	// Follow: the next time Calico set itself to look at something again.
	Follow *followView `json:"follow,omitempty"`
	// TimersCount: total number of enabled scheduled timers for sidebar overview.
	TimersCount int `json:"timers_count,omitempty"`
	// IntegrationsSummary: live counts of connected/error integrations for sidebar & UI badges.
	IntegrationsSummary *IntegrationsSummary `json:"integrations_summary,omitempty"`
	// PluginsSummary: cached counts of local plugins for sidebar & UI badges.
	PluginsSummary *LocalPluginsSummary `json:"plugins_summary,omitempty"`
	// PairedBrowsers: count of paired phone/browser devices (used to suppress desktop-only mobile connect nudges).
	PairedBrowsers int `json:"paired_browsers,omitempty"`
	// NotifyConfigured: true when a legacy webhook or Lark notification channel is configured.
	NotifyConfigured bool `json:"notify_configured,omitempty"`
	// PendingUpdate surfaces an active queued/pre-downloading/restarting Hub update.
	PendingUpdate *PendingUpdateView `json:"pending_update,omitempty"`
	// UpdateError surfaces a brief failure notice when a manual queued update fails pre-download/rename.
	UpdateError *UpdateErrorView `json:"update_error,omitempty"`
	// TasksSig is a lightweight signature (count + mtime hash) of memory/tasks/*.md
	// so live clients refresh the notebook automatically on background task edits.
	TasksSig string `json:"tasks_sig,omitempty"`
	// TodaySig changes with what only GET /api/super/today shows (todaySigLocked).
	TodaySig string `json:"today_sig,omitempty"`
	// DelegateDecision carries cross-device preference for the single
	// decision-bar delegate button (enabled flag + optional custom copy).
	DelegateDecision *DelegateDecisionPrefView `json:"delegate_decision,omitempty"`
	// UIPrefs carries Hub-synced whitelisted appearance & copy preferences
	// (coat palette, thinking phrase style/custom list, delegate button copy).
	UIPrefs *UIPrefsView `json:"ui_prefs,omitempty"`
	// The slices, the long lists a stream leaves out while they stand
	// (superSlice, marshalSuperView): last, and in its order, so that their
	// JSON joins the rest's. The *Unchanged marks and patches are a stream's.
	//
	// Pinned: messages in chat:main manually pinned by the human (separate from Pending).
	Pinned                    []PinnedItem            `json:"pinned"`
	PinnedUnchanged           bool                    `json:"pinned_unchanged,omitempty"`
	Workers                   []*Worker               `json:"workers"`
	WorkersUnchanged          bool                    `json:"workers_unchanged,omitempty"`
	WorkersPatch              []*Worker               `json:"workers_patch,omitempty"`
	Entries                   mainEntries             `json:"entries"`
	EntriesUnchanged          bool                    `json:"entries_unchanged,omitempty"`
	Topics                    []SuperTopicView        `json:"topics,omitempty"`
	TopicsUnchanged           bool                    `json:"topics_unchanged,omitempty"`
	TopicsPatch               []SuperTopicView        `json:"topics_patch,omitempty"`
	Threads                   []SuperTopicView        `json:"threads,omitempty"`
	ThreadsUnchanged          bool                    `json:"threads_unchanged,omitempty"`
	EndedWorkerIndex          []EndedWorkerIndexEntry `json:"ended_worker_index,omitempty"`
	EndedWorkerIndexUnchanged bool                    `json:"ended_worker_index_unchanged,omitempty"`
}

type DelegateDecisionPrefView struct {
	Enabled bool   `json:"enabled"`
	Label   string `json:"label,omitempty"`
}

type followView struct {
	Next     time.Time `json:"next"`
	NextText string    `json:"next_text"` // what it will look at then
}

// EndedWorkerIndexEntry carries minimal metadata for ended workers within the
// 12h snapshot window that fall beyond superDefaultEndedWorkersCap, all of them:
// the sidebar tells a worker's session from a personal one by these too. Heavy
// text fields (task, last_report, last_error, note, workspace_history) and what
// the page knows by itself (that it ended, its session key) are omitted, and
// times are Unix seconds, so /api/super stays compact while sidebar session
// filtering, task search, inline worker chips, and memory crew links work as
// with the full record.
type EndedWorkerIndexEntry struct {
	Name          string `json:"name"`
	Label         string `json:"label,omitempty"`
	Kind          string `json:"kind,omitempty"`
	Machine       string `json:"machine,omitempty"`
	Status        string `json:"status"`
	DisplayStatus string `json:"display_status"`
	Stopped       bool   `json:"stopped,omitempty"`
	Aborted       bool   `json:"aborted,omitempty"`
	Session       string `json:"session,omitempty"`
	CreatedBy     string `json:"created_by,omitempty"`
	CreatedAt     int64  `json:"created_at,omitempty"`
	EndedAt       int64  `json:"ended_at,omitempty"`
	Topic         string `json:"topic,omitempty"`
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func endedWorkerIndexEntry(cp *Worker) EndedWorkerIndexEntry {
	return EndedWorkerIndexEntry{
		Name:          cp.Name,
		Label:         cp.Label,
		Kind:          cp.Kind,
		Machine:       cp.Machine,
		Status:        cp.Status,
		DisplayStatus: cp.DisplayStatus,
		Stopped:       cp.Stopped,
		Aborted:       isWorkerAborted(cp),
		Session:       cp.Session,
		CreatedBy:     cp.CreatedBy,
		CreatedAt:     unixOrZero(cp.CreatedAt),
		EndedAt:       unixOrZero(cp.EndedAt),
		Topic:         cp.Topic,
	}
}

const (
	// Ended workers stay in superView for 12h so sidebar/thread links keep their
	// short task summaries without shipping multi-kilobyte historical prompts or
	// final reports on every SSE tick. Default /api/super + SSE caps ended
	// workers to the 15 most recently active within the 12h window; callers can
	// opt in to all ended workers via GET /api/super?workers=all, and full
	// unslimmed details always remain in store and `/api/super/worker/{name}` /
	// `calico show`.
	superDefaultEndedWorkersCap   = 15
	endedWorkerTaskMaxRunes       = 400
	endedWorkerOldTaskMaxRunes    = 120
	endedWorkerOldTaskAge         = time.Hour
	endedWorkerLastReportMaxRunes = 160
	endedWorkerNoteMaxRunes       = 160
)

func clipWorkerSummaryRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return strings.TrimRight(s[:i], " \t\r\n") + "…"
		}
		n++
	}
	return s
}

func normalizeWorkerViewMeta(cp *Worker) {
	if cp == nil {
		return
	}
	model, effort, run := resolveWorkerEffectiveRun(cp)
	cp.Model = model
	cp.Effort = effort
	cp.Run = run
}

func endedWorkerRefTime(cp *Worker) time.Time {
	if cp == nil {
		return time.Time{}
	}
	ref := cp.ReportAt
	if cp.EndedAt.After(ref) {
		ref = cp.EndedAt
	}
	if cp.IdleSince != nil && cp.IdleSince.After(ref) {
		ref = *cp.IdleSince
	}
	if cp.CreatedAt.After(ref) {
		ref = cp.CreatedAt
	}
	return ref
}

func isEndedWorkerView(cp *Worker) bool {
	return cp != nil && (cp.Ended || cp.Status == "gone" || cp.Status == "stopped")
}

func slimEndedWorkerView(cp *Worker, now time.Time) {
	if !isEndedWorkerView(cp) {
		return
	}
	taskMax := endedWorkerTaskMaxRunes
	if ref := endedWorkerRefTime(cp); !ref.IsZero() && now.Sub(ref) > endedWorkerOldTaskAge {
		taskMax = endedWorkerOldTaskMaxRunes
	}
	if task := clipWorkerSummaryRunes(cp.Task, taskMax); task != cp.Task {
		cp.Task = task
		cp.TaskClipped = true
	}
	if rep := clipWorkerSummaryRunes(cp.LastReport, endedWorkerLastReportMaxRunes); rep != cp.LastReport {
		cp.LastReport = rep
		cp.LastReportClipped = true
	}
	if errTxt := clipWorkerSummaryRunes(cp.LastError, endedWorkerLastReportMaxRunes); errTxt != cp.LastError {
		cp.LastError = errTxt
		cp.LastErrorClipped = true
	}
	if note := clipWorkerSummaryRunes(cp.Note, endedWorkerNoteMaxRunes); note != cp.Note {
		cp.Note = note
		cp.NoteClipped = true
	}
	cp.WorkspaceHistory = nil
}

// superSummaries is what a super view takes from stores with locks of their
// own; read before Super.mu, never under it.
type superSummaries struct {
	integrations    IntegrationsSummary
	hasIntegrations bool
	plugins         LocalPluginsSummary
	hasPlugins      bool
	pairedBrowsers  int
}

func (s *Server) superSummaries() (x superSummaries) {
	if sp := s.sup; sp.plugins != nil {
		x.plugins, x.hasPlugins = sp.plugins.Summary(), true
	}
	if sp := s.sup; sp.integrations != nil {
		x.integrations, x.hasIntegrations = sp.integrations.Summary(), true
	}
	if s.auths != nil {
		for _, d := range s.auths.list() {
			if d.Kind != "machine" {
				x.pairedBrowsers++
			}
		}
	}
	return x
}

type superStateOpts struct {
	allWorkers  bool
	hasTasksSig bool
	tasksSig    string
}

func (s *Server) superState(ctx context.Context) superView {
	return s.superStateWithOpts(ctx, superStateOpts{})
}

func (s *Server) superStateWithOpts(ctx context.Context, opts superStateOpts) superView {
	at := s.sup.now()
	live, byPane, _, _ := s.sup.liveSnapshot(ctx)
	return s.superStateFromLive(ctx, live, workerLiveSnapshot{at: at, byPane: byPane}, opts, nil)
}

func (s *Server) superStateWithLive(live map[string]liveAgent) superView {
	byPane := make(map[string]liveAgent, len(live))
	for _, a := range live {
		if a.Pane != "" {
			byPane[a.Pane] = a
		}
	}
	return s.superStateFromLive(context.Background(), live, workerLiveSnapshot{byPane: byPane}, superStateOpts{}, nil)
}

func (s *Server) superStateFromLive(ctx context.Context, live map[string]liveAgent, workerLive workerLiveSnapshot, opts superStateOpts, state *workerStateSnap) superView {
	sp := s.sup
	ext := s.superSummaries()
	sp.mu.Lock()
	st := sp.st.Settings
	eff := sp.effectiveRouterSettingsLocked()
	v := superView{Router: routerView{Kind: eff.RouterKind, Status: "asleep"}, Paused: st.Paused}
	liveRouter, routerAlive := live[routerName]
	if routerAlive {
		v.Router = routerView{Alive: true, Status: s.herdr.bgHeld(liveRouter.Pane, liveRouter.Status, liveRouter.Kind), PaneID: liveRouter.Pane, Kind: liveRouter.Kind}
	} else if sp.routerLaunching {
		v.Router.Status = "starting"
	}
	activeRouterKind := sp.routerActiveAgentKindLocked(v.Router.Alive, v.Router.Kind, eff)
	effEngineOverrides := cloneEngineOverrides(eff.EngineOverrides)
	effAskPermissions := eff.AskPermissions
	v.Router.Context, v.Router.RotateAt, v.Router.Handover = sp.routerUsage.Pct(), sp.rotateAtLocked(), sp.handover != nil
	v.Router.ContextUsed, v.Router.ContextWindow = sp.routerUsage.Used, sp.routerUsage.Window
	coldRouter := v.Router.ContextWindow <= 0 && routerAlive // no handover tick yet: see below
	if coldRouter {
		if obs := sp.routerObservedWindowLocked(liveRouter.Pane, liveRouter.Session).effectiveWindow(); obs > 0 {
			v.Router.ContextWindow = obs
		}
	}
	v.Router.Dreaming = sp.dream != nil
	routerEff := sp.resolveEffortForEngine(eff.RouterKind, eff.RouterModel, eff.RouterEffort, eff.EngineDefaultEfforts)
	v.Router.Model, v.Router.Effort = eff.RouterModel, routerEff
	v.Router.Error = sp.routerErr
	if fb := sp.routerFallbackLocked(); fb != nil && fb.Active {
		v.Router.FallbackActive = true
		v.Router.PrimaryKind = normalizeRouterWebKind(sp.st.Settings.RouterKind)
		v.Router.PrimaryModel = sp.st.Settings.RouterModel
	}
	if ps := sp.pendingEngineSwitch; ps != nil {
		v.Router.PendingSwitch = ps.view()
	}
	if v.Router.Alive {
		if run := sp.routerRunLocked(); run != nil {
			v.Router.Model, v.Router.Effort = run[0], run[1]
		} else if launch := sp.routerLaunchLocked(); launch != nil {
			v.Router.Model, v.Router.Effort = launch.Model, launch.Effort
		}
		v.Router.Pending = sp.routerPendingLocked(v.Router.Kind, eff)
	}
	if sp.dream != nil {
		v.Router.Status = "dreaming"
	}
	const (
		superDefaultEntries      = 60
		superUnreadMaxEntries    = 180
		superUnreadContextBefore = 10
	)
	now := sp.now()
	messageState, cachedEntries := sp.snapshotMessagesLocked()
	topicsRevision := sp.topicRevisionLocked()
	routerMessages := sp.routerMessageViewLocked()
	retrying := sp.routerRetrying && v.Router.Alive && !v.Router.Dreaming && !v.Router.Handover && (v.Router.Status == "idle" || v.Router.Status == "done")
	effectiveRouterStatus := v.Router.Status
	if retrying {
		effectiveRouterStatus = "working"
	}
	routerHealth := sp.routerHealthLocked(v.Router.Alive, effectiveRouterStatus, retrying, now)
	v.PinnedTopics = sp.pinnedTopicsLocked()
	v.chatReadView = messageState.chatReadView()
	v.ChatRevision = sp.st.ChatRevision
	if now.Before(sp.lastChatDeleteUntil) {
		v.DeletedEntries = slices.Clone(sp.lastChatDelete)
	} else {
		sp.lastChatDelete = nil
	}
	if state != nil {
		*state = workerStateSnap{lastReadEntryID: sp.st.LastReadEntryID, generation: sp.sseGeneration()}
	}
	activity := make(map[string]string, len(sp.st.Workers))
	activeWorkers := make([]*Worker, 0, len(sp.st.Workers))
	endedWorkers := make([]*Worker, 0, len(sp.st.Workers))
	for _, w := range sp.st.Workers {
		if w == nil {
			continue
		}
		display, pane := s.workerDisplayLocked(w, workerLive, now)
		if !w.Ended && !w.Stopped && !w.Hibernating {
			activity[w.Name] = display.status
		}
		if state != nil {
			state.add(w, display, pane)
		}
		last := w.EndedAt
		if last.IsZero() {
			last = w.CreatedAt // legacy worker without an end timestamp
		}
		if !opts.allWorkers && w.Ended && now.Sub(last) >= 12*time.Hour {
			v.EndedWorkersTruncated = true
			continue
		}
		cp := cloneWorkerForDisplay(w, display, sp.workerRunLocked(w))
		if isEndedWorkerView(cp) {
			slimEndedWorkerView(cp, now)
			endedWorkers = append(endedWorkers, cp)
		} else {
			activeWorkers = append(activeWorkers, cp)
		}
	}
	v.EndedWorkersTotal = len(endedWorkers)
	if !opts.allWorkers && len(endedWorkers) > superDefaultEndedWorkersCap {
		sort.Slice(endedWorkers, func(i, j int) bool {
			ri, rj := endedWorkerRefTime(endedWorkers[i]), endedWorkerRefTime(endedWorkers[j])
			if !ri.Equal(rj) {
				return ri.After(rj)
			}
			if !endedWorkers[i].CreatedAt.Equal(endedWorkers[j].CreatedAt) {
				return endedWorkers[i].CreatedAt.After(endedWorkers[j].CreatedAt)
			}
			if endedWorkers[i].Name != endedWorkers[j].Name {
				return endedWorkers[i].Name < endedWorkers[j].Name
			}
			return endedWorkers[i].PaneID < endedWorkers[j].PaneID
		})
		v.EndedWorkersOmitted = len(endedWorkers) - superDefaultEndedWorkersCap
		omitted := endedWorkers[superDefaultEndedWorkersCap:]
		v.EndedWorkerIndex = make([]EndedWorkerIndexEntry, 0, len(omitted))
		for _, ow := range omitted {
			v.EndedWorkerIndex = append(v.EndedWorkerIndex, endedWorkerIndexEntry(ow))
		}
		endedWorkers = endedWorkers[:superDefaultEndedWorkersCap]
	}
	v.Workers = make([]*Worker, 0, len(activeWorkers)+len(endedWorkers))
	v.Workers = append(v.Workers, activeWorkers...)
	v.Workers = append(v.Workers, endedWorkers...)
	sort.Slice(v.Workers, func(i, j int) bool {
		if !v.Workers[i].CreatedAt.Equal(v.Workers[j].CreatedAt) {
			return v.Workers[i].CreatedAt.After(v.Workers[j].CreatedAt)
		}
		if v.Workers[i].Name != v.Workers[j].Name {
			return v.Workers[i].Name < v.Workers[j].Name
		}
		return v.Workers[i].PaneID < v.Workers[j].PaneID
	})
	v.Follow = sp.followLocked()
	v.WaitingTimers = sp.activeWaitingTimersViewLocked()
	for _, t := range sp.st.Timers {
		if t.Enabled {
			v.TimersCount++
		}
	}
	if ext.hasIntegrations {
		v.IntegrationsSummary = &ext.integrations
	}
	if ext.hasPlugins {
		v.PluginsSummary = &ext.plugins
	}
	if st.NotifyLark || strings.TrimSpace(st.NotifyWebhook) != "" || (sp.integrations != nil && sp.integrations.HasNoticeChannel()) {
		v.NotifyConfigured = true
	}
	v.PairedBrowsers = ext.pairedBrowsers
	var silentAck *routerSilentAckState
	if sp.routerSilentAck != nil {
		cp := *sp.routerSilentAck
		cp.Entries = slices.Clone(cp.Entries)
		silentAck = &cp
	}
	v.PendingUpdate = sp.pendingUpdateViewLocked()
	v.UpdateError = sp.lastUpdateErrorViewLocked(now)
	v.DelegateDecision = &DelegateDecisionPrefView{
		Enabled: sp.st.Settings.delegateDecisionEnabled(),
		Label:   sp.st.Settings.delegateDecisionLabel(),
	}
	v.TodaySig = sp.todaySigLocked()
	uiPrefs := sp.st.Settings.uiPrefsView()
	v.UIPrefs = &uiPrefs
	sp.mu.Unlock()
	if coldRouter { // Claude's own report wins here too, as in resolveRouterWindow
		if n := sp.routerReportedWindow(liveRouter); n > 0 {
			v.Router.ContextWindow = n
		}
	}
	s.withWorkerSIDs(v.Workers)
	s.withWorkerActions(v.Workers)

	es := messageState.Entries
	start := 0
	if len(es) > superDefaultEntries {
		start = len(es) - superDefaultEntries
		if curN := idNum(v.LastReadEntryID); curN > 0 && idNum(es[start].ID) > curN {
			minStart := max(0, len(es)-superUnreadMaxEntries)
			target := start
			for i := start - 1; i >= minStart; i-- {
				target = i
				if idNum(es[i].ID) <= curN {
					break
				}
			}
			start = max(minStart, target-superUnreadContextBefore)
		}
		if start > 0 {
			v.Earlier = true
		}
	}
	v.Entries = make([]*Entry, 0, len(es)-start)
	for _, e := range es[start:] {
		if e != nil {
			v.Entries = append(v.Entries, e)
		}
	}
	s.attachEntriesFileMeta(v.Entries)

	h := indexHistory(messageState, cachedEntries)
	// History only enriches this view. A read failure leaves the captured
	// working set available and the next refresh can fill in the missing rows.
	_ = routerMessages.loadHistory(ctx, sp.readDB(), messageState, h)
	history := h.reader(messageState.Workers)
	var entryIdx superEntryIndex
	v.Pending, v.Todos, entryIdx = pendingAndTodosForThread(messageState, mainThread, now, pendingMaxAge, history.entry)
	if v.Pending == nil {
		v.Pending = []PendingItem{}
	}
	v.Pinned = pinnedForState(messageState, entryIdx.byID, history.entry)
	hasQueuedChat := false
	queuedChatEntries := map[string]bool{}
	for _, t := range messageState.Triggers {
		if t != nil && t.Status == "queued" {
			v.Queued++
			if len(t.Targets) == 0 || slices.Contains(t.Targets, routerName) {
				v.QueuedRouter++
				if t.Source == "chat" {
					hasQueuedChat = true
					if eid := chatTriggerEntryID(t); eid != "" {
						queuedChatEntries[eid] = true
					}
				}
			}
		}
	}
	if retrying {
		v.Router.Status = "working"
	}
	v.Router.TurnStartedAt = routerHealth.TurnStartedAt
	v.Router.LastProgressAt = routerHealth.LastProgressAt
	v.Router.StallMinutes = routerHealth.StallMinutes
	v.Router.Health = routerHealth.Health
	v.Router.Nudged = routerHealth.Nudged
	replied, turnKind, pendingAckChat := routerMessages.turnState(messageState, history, v.Router.Status, retrying, hasQueuedChat, queuedChatEntries)
	v.Router.Replied = replied
	v.Router.TurnKind = turnKind
	v.Router.QueuedChat = hasQueuedChat || pendingAckChat
	if retrying && v.Router.TurnKind == "chat" && !v.Router.Replied && !v.Router.Dreaming && !v.Router.Handover {
		v.Router.Activity = routerActivityRetrying
	}
	if silentAck != nil && now.Sub(silentAck.At) <= routerSilentAckTTL && !v.Router.QueuedChat && v.Router.TurnKind != "chat" && !v.Router.Dreaming && !v.Router.Handover {
		v.Router.SilentAck = silentAck
	}
	v.MsgStates, _ = routerMessages.msgStates(messageState, history, v.Router, retrying, now)
	topicBusy := routerMessages.topicRouterBusy(messageState, history, v.Router, v.MsgStates, retrying)
	if opts.hasTasksSig {
		v.TasksSig = opts.tasksSig
	} else {
		v.TasksSig = memoryTasksDirSig(sp.memDir())
	}
	taskRefs := sp.topicTaskRefs(v.TasksSig)
	groups, pending7d := sp.topicGroupsAndPending7d(ctx, messageState, topicsRevision, h, now, taskRefs, v.TasksSig)
	if len(pending7d) > 0 && len(messageState.Dismissed) > 0 {
		pending7d = slices.DeleteFunc(slices.Clone(pending7d), func(p PendingItem) bool {
			return messageState.Dismissed[p.ID]
		})
	}
	progress := sp.topicTaskProgress(ctx, taskRefs, groups, h)
	topicPending := mergeTopicPending(v.Pending, pending7d, now)
	v.Router.ThinkingTopics = routerThinkingTopics(messageState, history, v.Router, v.MsgStates, topicBusy, groups)
	v.Topics, v.Threads = projectTopicsWithBusy(groups, now, messageState, topicPending, topicBusy, activity, progress)
	v.Topics = compactSuperTopics(v.Topics, v.Workers, v.EndedWorkerIndex)
	v.Threads = compactColdSuperThreads(v.Threads, v.Entries, v.Workers, v.EndedWorkerIndex)
	v.Router.QuotaKind = s.resolveRouterQuotaKind(activeRouterKind, effEngineOverrides)
	if v.Router.ContextWindow <= 0 {
		if cfgWin := s.resolveConfiguredRouterWindow(activeRouterKind, v.Router.Model, effEngineOverrides, effAskPermissions).effectiveWindow(); cfgWin > 0 {
			v.Router.ContextWindow = cfgWin
		}
	}
	return v
}

const (
	superETagCacheMaxAge = 30 * time.Second
	superLiveFastMaxAge  = 3 * time.Second
)

// superStateRev is what a super view was built from: equal revisions, equal
// views. State the view never shows stays out (whether SQLite has the newest
// yet, screen sample counts, pane titles), or it would age every cached view.
type superStateRev struct {
	allWorkers           bool
	sseGen               uint64
	dirtyGen             uint64
	chatRev              int
	seq                  int
	topicsRev            topicRevision
	workerGen            uint64
	lastReadEntryID      string
	entriesLen           int
	firstEntryID         string
	lastEntryID          string
	triggersLen          int
	workersLen           int
	timersLen            int
	pinnedLen            int
	pinnedTopicsLen      int
	closedTopicsLen      int
	dismissedLen         int
	pendingIDsLen        int
	paused               bool
	notifyConfigured     bool
	handover             bool
	dream                bool
	routerLaunching      bool
	routerRetrying       bool
	routerHealth         string
	routerNudged         bool
	routerStaleWorking   bool
	routerAskedAt        time.Time
	routerWorkingSince   time.Time
	routerScreenSince    time.Time
	routerScreenFlag     bool
	routerScreenSampled  bool // enough samples to judge its health
	stallMinutes         int
	routerUsage          ctxUsage
	routerErrPtr         *RouterErrorView
	silentAckSeq         uint64
	pendingSwitchSeq     uint64
	pendingUpdateState   string
	pendingUpdateDLState string
	pendingUpdateVersion string
	hasUpdateErr         bool
	hasDeleteHold        bool
	superSummaries
	tasksSig   string
	liveDigest [16]byte
}

type superHTTPCacheSlot struct {
	valid    bool
	rev      superStateRev
	etag     string
	cachedAt time.Time
	hasTTL   bool
}

func superCacheIndex(allWorkers bool) int {
	if allWorkers {
		return 1
	}
	return 0
}

func superViewHasVolatileTTL(v *superView) bool {
	return superViewHasEphemeralTTL(v) || (v != nil && len(v.DeletedEntries) > 0)
}

func (s *Server) computeSuperStateRev(allWorkers bool, tasksSig string, liveDigest [16]byte, routerAlive bool, routerStatus string, now time.Time) superStateRev {
	rev := superStateRev{
		allWorkers: allWorkers,
		tasksSig:   tasksSig,
		liveDigest: liveDigest,
	}
	sp := s.sup
	if sp == nil {
		return rev
	}
	rev.superSummaries = s.superSummaries()
	sp.mu.Lock()
	rev.sseGen = sp.sseGeneration()
	rev.dirtyGen = sp.dirtyGen
	rev.workerGen = sp.workerGeneration
	rev.handover = sp.handover != nil
	rev.dream = sp.dream != nil
	rev.routerLaunching = sp.routerLaunching
	rev.routerRetrying = sp.routerRetrying
	rev.routerNudged = sp.routerNudged
	rev.routerStaleWorking = sp.routerStaleWorking
	rev.routerAskedAt = sp.routerAskedAt
	rev.routerWorkingSince = sp.routerWorkingSince
	rev.routerScreenSampled = sp.routerScreenSamples >= routerMinScreenSamples
	if sp.lastScreen != nil {
		if m, ok := sp.lastScreen[routerName]; ok {
			rev.routerScreenSince = m.since
			rev.routerScreenFlag = m.flag
		}
	}
	effStatus := "asleep"
	if routerAlive {
		effStatus = routerStatus
	} else if sp.routerLaunching {
		effStatus = "starting"
	}
	if sp.dream != nil {
		effStatus = "dreaming"
	}
	retrying := sp.routerRetrying && routerAlive && sp.dream == nil && sp.handover == nil && (effStatus == "idle" || effStatus == "done")
	if retrying {
		effStatus = "working"
	}
	rev.routerHealth = sp.routerHealthLocked(routerAlive, effStatus, retrying, now).Health
	rev.routerUsage = sp.routerUsage
	rev.routerErrPtr = sp.routerErr
	rev.silentAckSeq = sp.routerSilentAckSeq
	rev.pendingSwitchSeq = sp.pendingEngineSwitchSeq
	if sp.pendingUpdate != nil {
		rev.pendingUpdateState = sp.pendingUpdate.state
		rev.pendingUpdateDLState = sp.pendingUpdate.dlState
		rev.pendingUpdateVersion = sp.pendingUpdate.version
	}
	rev.hasUpdateErr = sp.lastUpdateErrorViewLocked(now) != nil
	rev.hasDeleteHold = now.Before(sp.lastChatDeleteUntil)
	if sp.st != nil {
		rev.chatRev = sp.st.ChatRevision
		rev.seq = sp.st.Seq
		rev.topicsRev = sp.topicRevisionLocked()
		rev.lastReadEntryID = sp.st.LastReadEntryID
		rev.entriesLen = len(sp.st.Entries)
		if rev.entriesLen > 0 {
			if e := sp.st.Entries[0]; e != nil {
				rev.firstEntryID = e.ID
			}
			if e := sp.st.Entries[rev.entriesLen-1]; e != nil {
				rev.lastEntryID = e.ID
			}
		}
		rev.triggersLen = len(sp.st.Triggers)
		rev.workersLen = len(sp.st.Workers)
		rev.timersLen = len(sp.st.Timers)
		rev.pinnedLen = len(sp.st.Pinned)
		rev.pinnedTopicsLen = len(sp.st.PinnedTopics)
		rev.closedTopicsLen = len(sp.st.ClosedTopics)
		rev.dismissedLen = len(sp.st.Dismissed)
		rev.pendingIDsLen = len(sp.st.PendingIDs)
		rev.paused = sp.st.Settings.Paused
		rev.stallMinutes = sp.st.Settings.StallMinutes
		rev.notifyConfigured = sp.st.Settings.NotifyLark || strings.TrimSpace(sp.st.Settings.NotifyWebhook) != ""
	}
	sp.mu.Unlock()
	return rev
}

func (s *Server) matchSuperETagCache(allWorkers bool, rev superStateRev, inm string, now time.Time) (string, bool) {
	if s == nil || inm == "" {
		return "", false
	}
	idx := superCacheIndex(allWorkers)
	s.superCacheMu.Lock()
	slot := s.superCache[idx]
	s.superCacheMu.Unlock()
	if !slot.valid || slot.hasTTL || slot.etag == "" {
		return "", false
	}
	if now.Sub(slot.cachedAt) >= superETagCacheMaxAge || now.Before(slot.cachedAt) {
		return "", false
	}
	if slot.rev != rev {
		return "", false
	}
	if !matchesIfNoneMatch(inm, slot.etag) {
		return "", false
	}
	return slot.etag, true
}

func (s *Server) storeSuperETagCache(allWorkers bool, rev superStateRev, etag string, hasTTL bool, now time.Time) {
	if s == nil || etag == "" {
		return
	}
	idx := superCacheIndex(allWorkers)
	s.superCacheMu.Lock()
	if hasTTL {
		s.superCache[idx] = superHTTPCacheSlot{}
	} else {
		s.superCache[idx] = superHTTPCacheSlot{
			valid:    true,
			rev:      rev,
			etag:     etag,
			cachedAt: now,
			hasTTL:   false,
		}
	}
	s.superCacheMu.Unlock()
}

func writePrecheckedJSONETag(w http.ResponseWriter, r *http.Request, b []byte, etag string) {
	writePrecheckedJSONETagGzip(w, r, b, etag, nil)
}

func writePrecheckedJSONETagGzip(w http.ResponseWriter, r *http.Request, b []byte, etag string, gzFn func(string, []byte) []byte) {
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if etagMatches(r, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if gzFn != nil &&
		r.Method != http.MethodHead &&
		r.Header.Get("Range") == "" &&
		r.Header.Get("If-Range") == "" &&
		len(b) >= apiMinGzipBytes &&
		acceptsGzip(r) {
		if gz := gzFn(etag, b); len(gz) > 0 {
			weakenStrongETag(w.Header())
			ensureVaryAcceptEncoding(w.Header())
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", strconv.Itoa(len(gz)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(gz)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write(b)
	w.Write([]byte{'\n'})
}

func (s *Server) superSnapshot(w http.ResponseWriter, r *http.Request) {
	allWorkers := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("workers")), "all")
	sp := s.sup
	now := sp.now()
	tasksSig := memoryTasksDirSig(sp.memDir())
	inm := strings.TrimSpace(r.Header.Get("If-None-Match"))

	// Fast broadcaster snapshot path: when the shared SSE broadcaster holds a
	// fresh (<=2s) non-TTL super snapshot whose state key, live agent digest,
	// and full superStateRev match, serve 200 or 304 directly without another
	// cross-machine herdr RPC or 280 KiB JSON rebuild.
	if !allWorkers {
		if snap, ok := s.freshBroadcasterSuper(tasksSig, now); ok {
			writePrecheckedJSONETagGzip(w, r, snap.superJSON, snap.superETag, s.broadcaster().cachedSuperGzip)
			return
		}
	}

	// Fast ETag pre-check: when If-None-Match matches the cached content ETag
	// and our lightweight in-memory state revision + live agent digest are
	// unchanged, return 304 immediately without building superView or marshaling
	// ~260 KiB of JSON.
	if inm != "" {
		var (
			liveDigest   [16]byte
			routerAlive  bool
			routerStatus string
			liveFresh    bool
		)
		if s.herdr == nil {
			liveFresh = true
		} else if sp.liveLoopRunning.Load() || s.broadcasterRunning() {
			liveDigest, routerAlive, routerStatus, liveFresh = sp.freshLiveDigestWithRouter(now, superLiveFastMaxAge)
		}
		if liveFresh {
			rev := s.computeSuperStateRev(allWorkers, tasksSig, liveDigest, routerAlive, routerStatus, now)
			if etag, ok := s.matchSuperETagCache(allWorkers, rev, inm, now); ok {
				w.Header().Set("ETag", etag)
				w.Header().Set("Cache-Control", "no-cache")
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}

	ctx := r.Context()
	live, byPane, _, _ := sp.liveSnapshot(ctx)
	liveDigest := computeAllLiveDigest(live, byPane)
	lr, routerAlive := live[routerName]
	revBefore := s.computeSuperStateRev(allWorkers, tasksSig, liveDigest, routerAlive, lr.Status, now)
	if inm != "" {
		if etag, ok := s.matchSuperETagCache(allWorkers, revBefore, inm, now); ok {
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	sv := s.superStateFromLive(ctx, live, workerLiveSnapshot{at: now, byPane: byPane}, superStateOpts{
		allWorkers:  allWorkers,
		hasTasksSig: true,
		tasksSig:    tasksSig,
	}, nil)
	b, err := json.Marshal(sv)
	if err != nil {
		writeJSON(w, http.StatusOK, sv)
		return
	}
	etag := jsonContentETag(b)
	revAfter := s.computeSuperStateRev(allWorkers, tasksSig, liveDigest, routerAlive, lr.Status, now)
	if revAfter == revBefore {
		s.storeSuperETagCache(allWorkers, revAfter, etag, superViewHasVolatileTTL(&sv), now)
	}
	writePrecheckedJSONETag(w, r, b, etag)
}

func (s *Server) superEvents(w http.ResponseWriter, r *http.Request) {
	sse, ok := newSSE(w)
	if !ok {
		return
	}
	bc := s.broadcaster()
	ch, unsub := bc.subscribe(s)
	defer unsub()

	cur := newSuperCursor(r)
	var lastSeq uint64
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		if snap := bc.snapshot(); snap.seq > 0 && snap.seq != lastSeq {
			lastSeq = snap.seq
			if ev := cur.next(snap); ev != nil && sse.sendWithID(snap.superETag, "super", ev) != nil {
				return
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			sse.comment()
		case <-ch:
		}
	}
}

// ---------------------------------------------------------------- router control

type recoverRouterRequest struct {
	EntryID        string `json:"entry_id,omitempty"`
	OptionIndex    *int   `json:"option_index,omitempty"`
	RestorePrimary bool   `json:"restore_primary,omitempty"`
}

// superRecoverRouter handles one-click router recovery from a quota-switch card
// (entry_id + option_index) as well as restoring the user's primary model from
// an active temporary fallback override (restore_primary: true).
func (s *Server) superRecoverRouter(w http.ResponseWriter, r *http.Request) {
	var body recoverRouterRequest
	if !decode(w, r, &body) {
		return
	}
	sp := s.sup
	ctx := r.Context()
	if body.RestorePrimary {
		kind, model, mode, err := sp.RestorePrimaryRouter(ctx)
		if err != nil {
			if errors.Is(err, ErrHandoverInProgress) || errors.Is(err, ErrHandoverRouterBusy) ||
				errors.Is(err, ErrHandoverHubUpdating) || errors.Is(err, ErrHandoverRouterDown) {
				writeHandoverError(w, err)
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "code": "restore_failed"})
			return
		}
		sp.mu.Lock()
		sp.pendingEngineSwitch = nil
		respSettings := sp.settingsSnapshotLocked()
		sp.mu.Unlock()
		writeJSON(w, http.StatusAccepted, map[string]any{
			"ok":       true,
			"mode":     mode,
			"kind":     kind,
			"model":    model,
			"label":    sp.formatRouterTargetLabel(kind, model),
			"settings": respSettings,
		})
		return
	}
	if strings.TrimSpace(body.EntryID) == "" || body.OptionIndex == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "entry_id and option_index are required", "code": "invalid_request"})
		return
	}
	opt, requeued, err := sp.ApplyQuotaSwitchRecovery(ctx, body.EntryID, *body.OptionIndex)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "code": "recover_failed"})
		return
	}
	sp.mu.Lock()
	respSettings := sp.settingsSnapshotLocked()
	sp.mu.Unlock()
	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok":       true,
		"mode":     "restart",
		"kind":     opt.Kind,
		"model":    opt.Model,
		"effort":   opt.Effort,
		"label":    opt.Label,
		"target":   sp.formatRouterTargetLabel(opt.Kind, opt.Model),
		"requeued": requeued,
		"settings": respSettings,
	})
}

type restartRouterRequest struct {
	Handover bool `json:"handover,omitempty"`
	Resume   bool `json:"resume,omitempty"` // on the conversation it had (RetryRouter)
}

func (s *Server) superNudgeRouter(w http.ResponseWriter, r *http.Request) {
	if err := s.sup.NudgeRouter(r.Context()); err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, errRouterNotLive) || errors.Is(err, errRouterNotWorking) ||
			errors.Is(err, errRouterNudgeBusy) || errors.Is(err, errRouterNudgeBlocked) {
			code = http.StatusConflict
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "nudge"})
}

func (s *Server) superRestartRouter(w http.ResponseWriter, r *http.Request) {
	var body restartRouterRequest
	if !decodeOptionalJSON(w, r, &body) {
		return
	}
	ctx := r.Context()
	if !body.Handover {
		restart := s.sup.RestartRouter
		if body.Resume {
			restart = s.sup.RetryRouter
		}
		restart(ctx)
		writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "mode": "restart"})
		return
	}
	// Applying pending settings (e.g. same-engine model switch) prefers a
	// memory handover first so finishHandover relaunches the new model without
	// losing in-session context. Direct RestartRouter remains the fallback when
	// no live router can accept a handover prompt (and remains the sole path
	// when handover is omitted for fault-recovery/force restarts).
	preflightErr := s.sup.handoverPreflight(ctx)
	switch {
	case errors.Is(preflightErr, ErrHandoverInProgress),
		errors.Is(preflightErr, ErrHandoverRouterBusy),
		errors.Is(preflightErr, ErrHandoverHubUpdating):
		writeHandoverError(w, preflightErr)
		return
	case errors.Is(preflightErr, ErrHandoverRouterDown):
		s.sup.RestartRouter(ctx)
		writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "mode": "restart"})
		return
	}
	pct, err := s.sup.RequestHandover(ctx)
	if err != nil {
		if errors.Is(err, ErrHandoverRouterDown) {
			s.sup.RestartRouter(ctx)
			writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "mode": "restart"})
			return
		}
		writeHandoverError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "mode": "handover", "pct": pct})
}

// superHandover starts a human-requested memory handover immediately. The
// guards in RequestHandover map to 409 (state conflict) or 503 (dependency
// unavailable); the prompt delivery failure maps to 502.
func (s *Server) superHandover(w http.ResponseWriter, r *http.Request) {
	pct, err := s.sup.RequestHandover(r.Context())
	if err != nil {
		writeHandoverError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "pct": pct})
}
