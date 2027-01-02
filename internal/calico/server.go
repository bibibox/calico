package calico

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/bibibox/calico/web"
)

type Server struct {
	personal  personalRuns
	native    nativeCodex
	terminals terminalPrewarms
	seen      seenPanes // panes you have opened here since they finished
	talk      talkCache // when sessions last talked (session_talk.go)
	herdr     *Herdr
	token     string
	home      string
	web       fs.FS
	assets    sync.Map // path and custom stylesheet presence → func() *staticAsset
	buildOnce sync.Once
	buildID   string
	sup       *Super
	auths     *Auth // hub only: paired devices and computers
	node      bool  // serving the node API inside a tunnel (no auth, no super)
	isolated  bool  // isolated/ephemeral mode (--isolated / CALICO_ISOLATED)
	adoptDB   bool  // adopt herd.db from a different CALICO_HOME or HERDR_SOCKET_PATH (--adopt / CALICO_ADOPT_DB)

	port       int               // hub only: listening port, for addresses
	listenIP   net.IP            // hub only: bound socket IP (nil or :: = dual-stack wildcard; 0.0.0.0 = IPv4-only wildcard; specific IP = bound-only)
	localAddr  string            // hub only: local host:port for CLI and loopback links
	publicURLs []string          // hub only: addresses given with -url, shown first
	lanIfaces  func() []lanIface // optional override for tests; nil uses systemLanIfaces

	startMu            sync.Mutex
	started            map[string]time.Time        // pane → when Calico started an agent there (recorded before launch)
	observedNames      map[string]string           // pane → latest agent name observed from herdr
	paneKinds          map[string]string           // pane → known launched agent kind (before herdr detection)
	panePrompts        map[string]string           // pane → expected initial prompt/task for concurrent disambiguation
	paneSessions       map[string]paneBoundSession // pane → explicit session binding (--resume/--conversation/--session-id)
	excludedSessions   map[string]bool             // "kind:session_id" retired or synced exclusions
	liveHerdrSess      map[string]livePaneSession  // local pane → explicit herdr agent_session snapshot
	customCommandPanes map[string]bool             // pane → started via shell custom command / TUI plugin override

	codexTitleMu   sync.Mutex
	codexTitles    map[string]*codexTitlePane // local pane → the Codex thread its title names (codex_title.go)
	codexTitleGen  uint64
	codexTitleBusy bool // lookupCodexTitles is running

	bindings paneBindings  // pane → the session run it has (session_bindings.go)
	queues   sessionQueues // what waits for a session's round to end (session_queue.go)
	samples  herdrSamples  // machine → its last full herdr list (session_samples.go)

	agyResuming    sync.Map // CLI history IDs currently starting in herdr
	cursorResuming sync.Map // Cursor CLI history IDs currently starting in herdr
	resuming       sync.Map // "kind:session" a web launch is reopening here

	holdMu    sync.Mutex
	holds     map[string]int // pane → sends under way, or -1 while it goes to history (holdPane)
	sendTurns sync.Map       // pane → *sync.RWMutex (sendTurn)

	commands commandLocks // the page's session commands, one at a time per session (session_command.go)
	ops      opStore      // their operations, run once each (session_command_op.go)
	asks     askLedger    // each request to the human as shown, and what came of it (interactions.go)
	typing   sync.Map     // pane → the question (*Approval) an answer is being typed into, as it was before (answerDialog)
	desk     askDesk      // the requests for leave agents hold open to Calico (agent_asks.go)
	waits    codexWaits   // the questions Codex turns wait on (codex_questions.go)
	tasks    taskDesk     // the tasks sessions proposed for sessions of their own (session_tasks.go)
	threads  codexThreads // the thread each Codex pane is known to be on (codex_asks.go)
	imgDims  imageDimCache

	writings agentWritings // what each pane's agent is writing now (agent_writing.go)

	quotaOnce sync.Once
	quota     *quotaManager
	quotaDir  string // optional override for tests; defaults to sup.dir
	dataDir   string // optional override for tests; defaults to sup.dir / calicoDir()
	// engineLookup overrides binary resolution for the header engine switcher
	// (tests inject a deterministic map); nil uses findBin against Server.home.
	engineLookup func(binName string) string
	// onbVersionProbe overrides the best-effort `<bin> --version` probe used by
	// POST /api/super/onboarding/detect (tests inject a deterministic value).
	// Signature is (binName, resolvedPath) -> clipped version line.
	onbVersionProbe func(bin, path string) string
	// onbDesktopProbe overrides the read-only macOS desktop-app bundle probe
	// used by the onboarding checklist (tests inject a deterministic result).
	// Signature is (catalogID, serverHome) -> matching desktop bundle present.
	onbDesktopProbe func(id, home string) bool

	startRetryInterval        time.Duration // optional test override (default 600ms)
	nameTakenDelay            time.Duration // optional test override (default 150ms)
	authWatchInitialDelay     time.Duration // optional test override (default 2.5s)
	authWatchPollInterval     time.Duration // optional test override (default 1.5s)
	customCommandReadyTimeout time.Duration // optional test override (default 60s)
	customCommandPollInterval time.Duration // optional test override (default 250ms)
	remoteTitleWait           time.Duration // optional test override (default 400ms)

	bcastMu  sync.Mutex
	bcast    *stateBroadcaster
	stateRev atomic.Uint64 // server-side changes a cached /api/super can't see (stateCacheKey)

	superCacheMu sync.Mutex
	superCache   [2]superHTTPCacheSlot

	extVersion     listVersion // the page's /api/external, versioned (sessions_sync.go)
	histVersion    listVersion // and its /api/history
	projectVersion listVersion // /api/super/project-sessions?sidebar=1 only
}

func (s *Server) broadcasterRunning() bool {
	if s == nil {
		return false
	}
	s.bcastMu.Lock()
	bc := s.bcast
	s.bcastMu.Unlock()
	if bc == nil {
		return false
	}
	bc.mu.Lock()
	running := bc.running
	bc.mu.Unlock()
	return running
}

// markStarted records a launch in pane, its hub-wide id: what this Server kept
// of that id's previous agent goes, another computer's pane of the same bare id
// keeps its own.
func (s *Server) markStarted(pane string) {
	_, machine := split(pane)
	s.startMu.Lock()
	if s.started == nil {
		s.started = map[string]time.Time{}
	}
	s.started[pane] = time.Now()
	delete(s.panePrompts, pane)
	delete(s.paneSessions, pane)
	delete(s.observedNames, pane)
	delete(s.customCommandPanes, pane)
	delete(s.paneKinds, pane)
	s.startMu.Unlock()
	s.forgetCodexTitle(pane) // first, so a lookup still under way can't claim for the new pane
	s.stateRev.Add(1)

	// Retire any transcript previously claimed by this pane id (herdr reuses
	// pane ids) while keeping it marked taken so a fast restart won't steal it.
	// Claims are this computer's transcripts, held by its own panes only.
	if machine == "" {
		var retired [][2]string
		claimed.Lock()
		for p, owner := range claimed.m {
			if owner != "" && owner == pane {
				claimed.m[p] = ""
				if k, sid := pathSessionIDForClaim(p); k != "" && sid != "" {
					retired = append(retired, [2]string{k, sid})
				}
			}
		}
		claimed.Unlock()
		for _, r := range retired {
			s.excludeSession(r[0], r[1])
		}
	}
	forgetAgySession(pane)
	forgetTitlePane(pane)
	if s.herdr != nil {
		s.herdr.SetBorn(pane, false)
		s.herdr.dropProbe(pane)
	}
	s.seen.forgetDuty(func(p string) bool { return p != pane })
	s.seen.forgetPanes(func(p string, _ time.Time) bool { return p != pane }) // pane ids are per computer
}

func (s *Server) startedAt(pane string) (time.Time, bool) {
	local, machine := split(pane)
	s.startMu.Lock()
	t, ok := s.started[pane]
	s.startMu.Unlock()
	if ok {
		return t, true
	}
	// Survive hub restarts: fall back to the durable worker CreatedAt recorded
	// in Super when the in-memory started map was cleared.
	if machine == "" {
		if t, ok := s.sup.localWorkerCreatedAt(pane, local); ok {
			return t, true
		}
	}
	return time.Time{}, false
}

// agentCreatedAt returns a stable creation timestamp for an agent pane: the
// exact time Calico started it when known, otherwise when it was first listed.
func (s *Server) agentCreatedAt(pane string, first time.Time) time.Time {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if t := s.started[pane]; !t.IsZero() {
		return t
	}
	return first
}

func (s *Server) markCustomCommandPane(pane string) {
	if s == nil || pane == "" {
		return
	}
	s.startMu.Lock()
	if s.customCommandPanes == nil {
		s.customCommandPanes = map[string]bool{}
	}
	s.customCommandPanes[pane] = true
	s.startMu.Unlock()
	if s.herdr != nil {
		s.herdr.MarkCustomCommand(pane)
	}
}

func (s *Server) isCustomCommandPane(pane string) bool {
	if s == nil || pane == "" {
		return false
	}
	s.startMu.Lock()
	ok := s.customCommandPanes[pane]
	s.startMu.Unlock()
	return ok
}

func (s *Server) prunePaneMeta(alive map[string]bool, listed func(machine string) bool) {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	for p := range s.customCommandPanes {
		if _, m := split(p); !alive[p] && listed(m) {
			delete(s.customCommandPanes, p)
		}
	}
	for p := range s.paneKinds {
		if _, m := split(p); !alive[p] && listed(m) {
			delete(s.paneKinds, p)
		}
	}
}

func (s *Server) rememberPaneKind(pane, kind string) {
	kind = strings.TrimSpace(kind)
	if pane == "" || kind == "" || strings.EqualFold(kind, "shell") {
		return
	}
	s.startMu.Lock()
	if s.paneKinds == nil {
		s.paneKinds = map[string]string{}
	}
	s.paneKinds[pane] = kind
	s.startMu.Unlock()
}

const launchedAgentBootGrace = 2 * time.Minute

func (s *Server) knownLaunchedPane(pane string, now time.Time) (string, string, bool) {
	if s == nil || pane == "" {
		return "", "", false
	}
	s.startMu.Lock()
	kind := s.paneKinds[pane]
	if kind == "" {
		kind = s.paneSessions[pane].Kind
	}
	started := s.started[pane]
	s.startMu.Unlock()
	kind = strings.TrimSpace(kind)
	if kind == "" || strings.EqualFold(kind, "shell") {
		return "", "", false
	}
	if s.node || (!started.IsZero() && now.Sub(started) < launchedAgentBootGrace) {
		return kind, "starting", true
	}
	return "", "", false
}

// knownAgentPane reports whether pane belongs to an active managed worker or a
// freshly launched agent pane (even before herdr detects the CLI process).
func (s *Server) knownAgentPane(pane string) (kind, status string, known bool) {
	if s == nil || pane == "" {
		return "", "", false
	}
	local, machine := split(pane)
	if k, st, ok := s.sup.knownWorkerPane(pane, local, machine); ok {
		return k, st, true
	}
	return s.knownLaunchedPane(pane, time.Now())
}

// Agent kinds Calico offers in its launcher, mapped to herdr's --kind values.
// resumeArgs open an agent on an earlier conversation of its own.
func resumeArgs(agent, session string) []string {
	if session == "" {
		return nil
	}
	switch agent {
	case "claude":
		return []string{"--resume", session}
	case "codex":
		return []string{"resume", session}
	case "agy":
		return []string{"--conversation", session}
	case "doubao", "cursor", "pi", "omp", windowsCodexKind:
		return []string{"--resume", session}
	default:
		if pluginIDRe.MatchString(agent) && !pluginReservedID[agent] {
			return []string{"--resume", session}
		}
	}
	return nil
}

var kinds = map[string]string{
	"claude":         "claude",
	"codex":          "codex",
	"antigravity":    "agy",
	"agy":            "agy",
	"doubao":         "doubao",
	"cursor":         "cursor",
	"cursor-agent":   "cursor",
	"pi":             "pi",
	"omp":            "omp",
	"oh-my-pi":       "omp",
	windowsCodexKind: windowsCodexKind,
}

// resolveTranscriptKind maps an engine/worker kind to the canonical transcript
// parser kind ("claude", "codex", "agy", windowsCodexKind, or a bridge/ACP
// kind). Built-in aliases normalize directly; standalone TUI plugins declaring
// a native detect_as ("claude", "codex", "agy") resolve to that native
// transcript parser so findTranscript, calico show, liveness checks, and
// history views share one source of truth without acquiring Super.mu.
func (s *Server) resolveTranscriptKind(kind string) string {
	kind = canonicalSessionKind(normalizeRouterLiveKind(kind))
	if kind == "" {
		return ""
	}
	if kind == "claude" || kind == "codex" || kind == "agy" || kind == windowsCodexKind {
		return kind
	}
	if s != nil {
		if p := s.localStandalonePlugin(kind); p != nil && p.Protocol == "tui" {
			if detectAs := canonicalSessionKind(p.DetectAs); detectAs == "claude" || detectAs == "codex" || detectAs == "agy" {
				return detectAs
			}
		}
	}
	return kind
}

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", s.rootHandler(s.static()))
	mux.HandleFunc("GET /custom.css", s.customCSS)
	for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		mux.Handle(m+" /api/", s.auth(http.NotFoundHandler()))
	}
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)

	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.auth(h)) }
	api("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if _, _, tok, fromCookie := s.identityWithToken(r); fromCookie && tok != "" {
			s.setTokenCookie(w, r, tok)
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	// Custom assistant nickname + avatar (#t17083, restrained edition).
	api("GET /api/identity", s.getIdentity)
	api("POST /api/identity", s.saveIdentity)
	// Whitelisted cross-device UI appearance & copy preferences.
	api("GET /api/ui-prefs", s.getUIPrefs)
	api("PATCH /api/ui-prefs", s.patchUIPrefs)
	api("GET /api/events", s.streamState)
	api("GET /api/debug/pprof/{name}", debugProfile)
	api("POST /api/off-duty", s.offDuty)                // this Hub's own clocks, never a node's
	api("POST /api/session/{action}", s.sessionCommand) // this Hub's page's commands (session_command.go)
	api("POST /api/panes/{id}/queue", s.peerQueue)      // a linked Hub's page's (session_queue.go)
	s.machineRoutes(mux, func(h http.HandlerFunc) http.Handler { return s.auth(s.routed(h)) })
	s.superRoutes(mux)
	s.hubRoutes(mux)
	return securityHeaders(cors(apiGzip(mux)))
}

// machineRoutes are the endpoints about one machine's panes. The hub serves
// them for its own machine and forwards the rest to the right node; a node
// serves them for itself inside the tunnel.
func (s *Server) machineRoutes(mux *http.ServeMux, wrap func(http.HandlerFunc) http.Handler) {
	mux.Handle("GET /api/state", wrap(s.getState))
	mux.Handle("GET /api/dirs", wrap(s.listDirs))
	mux.Handle("GET /api/project-dir", wrap(s.getProjectDir)) // routes to nodes itself: routed leaves it here
	mux.Handle("GET /api/file", wrap(s.readFile))
	mux.Handle("POST /api/agents", wrap(s.launchAgent))
	mux.Handle("POST /api/agents/{target}/prompt", wrap(s.personalRoute("prompt", s.promptAgent)))
	mux.Handle("GET /api/panes/{id}/stream", wrap(s.streamPane))
	mux.Handle("GET /api/panes/{id}/chat", wrap(s.streamChat))
	mux.Handle("GET /api/panes/{id}/earlier", wrap(s.paneEarlier))
	mux.Handle("GET /api/panes/{id}/work", wrap(s.paneWork))
	mux.Handle("GET /api/panes/{id}/overview", wrap(s.paneOverview))
	mux.Handle("GET /api/panes/{id}/context", wrap(s.paneContext))
	mux.Handle("GET /api/panes/{id}/subagent", wrap(s.paneSubagent))
	mux.Handle("POST /api/panes/{id}/fork", wrap(s.personalRoute("fork", s.forkPane)))
	mux.Handle("POST /api/panes/{id}/tasks/{task}", wrap(s.paneTask))
	mux.Handle("GET /api/panes/{id}/last", wrap(s.lastMessage))
	mux.Handle("GET /api/panes/{id}/ask", wrap(s.paneAsk))
	mux.Handle("POST /api/panes/{id}/questions", wrap(s.answerCodexQuestions))
	mux.Handle("POST /api/panes/{id}/text", wrap(s.sendText))
	mux.Handle("POST /api/panes/{id}/keys", wrap(s.sendKeys))
	mux.Handle("POST /api/panes/{id}/send-now", wrap(s.personalRoute("send-now", s.sendQueuedNow)))
	mux.Handle("POST /api/panes/{id}/interrupt", wrap(s.personalRoute("interrupt", s.stopPane)))
	mux.Handle("POST /api/panes/{id}/close", wrap(s.personalRoute("close", nil)))
	mux.Handle("POST /api/panes/{id}/withdraw", wrap(s.withdrawQueued))
	mux.Handle("POST /api/panes/{id}/suggestion", wrap(s.paneSuggestion))
	mux.Handle("POST /api/panes/{id}/suggestion/outcome", wrap(s.paneSuggestionOutcome))
	mux.Handle("POST /api/workspaces/{id}/close", wrap(s.closeWorkspace))
	mux.Handle("POST /api/uploads", wrap(s.upload))
	mux.Handle("GET /api/titles", wrap(s.getTitles))
	mux.Handle("GET /api/models", wrap(s.listModels))
	mux.Handle("GET /api/agent-plugins", wrap(s.listAgentPlugins))
	mux.Handle("GET /api/quota", wrap(s.getQuota))
	mux.Handle("POST /api/quota/refresh", wrap(s.refreshQuota))
	mux.Handle("POST /api/quota/magpie/refresh", wrap(s.refreshMagpieQuota))
	mux.Handle("POST /api/trust", wrap(s.trustFolder))
	mux.Handle("POST /api/update", wrap(s.selfUpdate))
	mux.Handle("GET /api/transcript", wrap(s.getTranscript))
	mux.Handle("GET /api/transcript/overview", wrap(s.transcriptOverview))
	mux.Handle("GET /api/transcript/subagent", wrap(s.transcriptSubagent))
	mux.Handle("GET /api/transcript/work", wrap(s.transcriptWork))
	mux.Handle("POST /api/seen", wrap(s.seenPane))
	mux.Handle("POST /api/viewing", wrap(s.viewingPane))
	mux.Handle("GET /api/external", wrap(s.listExternal))
	mux.Handle("GET /api/external/{id}/chat", wrap(s.streamExternal))
	mux.Handle("GET /api/external/{id}/snapshot", wrap(s.externalSnapshot))
	mux.Handle("GET /api/external/{id}/earlier", wrap(s.externalEarlier))
	mux.Handle("GET /api/external/{id}/work", wrap(s.externalWork))
	mux.Handle("GET /api/external/{id}/overview", wrap(s.externalOverview))
	mux.Handle("GET /api/external/{id}/subagent", wrap(s.externalSubagent))
	mux.Handle("POST /api/external/{id}/takeover", wrap(s.takeOverExternal))
	mux.Handle("POST /api/external/{id}/send", wrap(s.sendExternal))
	mux.Handle("POST /api/codex/interrupt", wrap(s.interruptCodex))
	mux.Handle("POST /api/external/{id}/reveal", wrap(s.revealExternal))
}

// NodeRoutes is what a node serves to its hub through the tunnel.
func (s *Server) NodeRoutes() http.Handler {
	mux := http.NewServeMux()
	s.machineRoutes(mux, func(h http.HandlerFunc) http.Handler { return h })
	mux.HandleFunc("POST /api/update/relay", s.relayUpdate)
	mux.HandleFunc("POST /api/node/pane-context", s.handleNodePaneContext)
	mux.HandleFunc("POST /api/node/ensure-dir", s.handleNodeEnsureDir)
	mux.HandleFunc("GET /api/node/memory", s.handleNodeMemory)
	mux.HandleFunc("GET "+nodeProjectGitPath, s.handleNodeProjectGit)
	mux.HandleFunc("POST "+nodeTalkPath, s.handleNodeTalk)
	return mux
}

// ---------------------------------------------------------------- auth

const cookieName = "calico_token"

// cookieNameForToken derives a hub-instance-scoped cookie name so multiple
// Calico hubs on different ports of the same host never overwrite each other's
// RFC 6265 host-scoped cookie.
func cookieNameForToken(master string) string {
	master = strings.TrimSpace(master)
	if master == "" {
		return cookieName
	}
	// Keep the pre-rename salt: changing it would alter the hash of already-issued cookie names.
	sum := sha256.Sum256([]byte(legacyName + "-cookie:" + master))
	return cookieName + "_" + hex.EncodeToString(sum[:4])
}

func (s *Server) cookieName() string {
	if s == nil {
		return cookieName
	}
	master := s.token
	if master == "" && s.auths != nil {
		master = s.auths.master
	}
	return cookieNameForToken(master)
}

// pairedDeviceAllowed lists the worker, CLI, and sync APIs available to bare
// machine credentials. Owner controls such as pairing, Hub configuration,
// plugin installation, and live terminals require the Hub owner token or a
// browser session.
func pairedDeviceAllowed(r *http.Request, d *Device) bool {
	if d == nil || d.Kind != "machine" {
		return false
	}
	switch r.Pattern {
	case "GET /api/version", "GET /api/agent-plugins", "POST /api/update",
		"GET /api/quota", "GET /api/models", "GET /api/identity",
		"GET /api/ui-prefs", "PATCH /api/ui-prefs",
		"GET /api/memory/export", "POST /api/memory/import",
		"POST /api/super/report", "POST /api/super/reply", "POST /api/super/react",
		"POST /api/super/subscribe", "POST /api/super/stop", "POST /api/super/answer",
		"POST /api/super/spawn", "POST /api/super/send", "POST /api/super/say",
		"GET /api/super/show/{id}", "GET " + sessionRefShowPattern, "GET " + sessionListPath, "GET /api/super/list", "GET /api/super/worker/{name}",
		"GET /api/super/ref/{id}", "POST /api/super/ref",
		"GET /api/super/pins", "GET " + topicListPath, "GET /api/super/engines",
		"GET /api/super/triggers", "GET /api/super/events", "GET /api/super/search",
		"GET /api/super/earlier", "GET /api/super/notebook",
		"GET /api/super/memory", "GET /api/super/memory/file", "GET /api/super/memory/done", "GET /api/super/memory/search",
		"POST /api/super/memory", "POST /api/super/memory/task-state",
		"GET /api/super/timers", "POST /api/super/timers", "PATCH /api/super/timers/{id}", "POST /api/super/timers/{id}/delete", "POST /api/super/timers/{id}/run",
		"POST /api/super/integrations/feishu/reply", "POST /api/super/integrations/{kind}/comment",
		"POST /api/super/approvals/consume":
		return true
	default:
		return false
	}
}

func (s *Server) isOwnerInteraction(r *http.Request) bool {
	return isOwnerIdentity(s.identity(r))
}

func writeOwnerInteractionRequired(w http.ResponseWriter) {
	w.Header().Set("X-Calico-Auth", "owner_required")
	writeJSON(w, http.StatusForbidden, map[string]any{
		"code": "owner_required", "error": "sign in with the Hub owner token or a paired browser",
	})
}

func (s *Server) auth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		master, d := s.identity(r)
		if !isOwnerIdentity(master, d) && !pairedDeviceAllowed(r, d) {
			w.Header().Set("X-Calico-Auth", "required")
			writeJSON(w, 401, map[string]any{"error": "unauthorized"})
			return
		}
		if !s.node {
			// Which web app the hub serves: an open page that sees it change offers to reload.
			w.Header().Set("X-Calico-Web", s.webBuild())
		}
		h.ServeHTTP(w, r)
	})
}

// The index includes the version of every web asset, including on-demand
// files. Fingerprint that one document instead of re-reading every bundle.
func (s *Server) webBuild() string {
	if s.web == nil {
		return ""
	}
	s.buildOnce.Do(func() {
		page, _ := fs.ReadFile(s.web, "index.html")
		s.buildID = web.AssetContentHash(page)[:12]
	})
	return s.buildID
}

var authFailDelay = 400 * time.Millisecond

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var body struct{ Token string }
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	tok := strings.TrimSpace(body.Token)
	ok := false
	if tok != "" {
		if s.auths != nil {
			master, d := s.auths.who(tok)
			if master {
				ok = true
			} else if d != nil && d.Kind == "browser" {
				ok = true
				go func() { _ = s.auths.save() }()
			}
		} else {
			a, b := sha256.Sum256([]byte(tok)), sha256.Sum256([]byte(s.token))
			ok = subtle.ConstantTimeCompare(a[:], b[:]) == 1
		}
	}
	if !ok {
		if authFailDelay > 0 {
			time.Sleep(authFailDelay)
		}
		w.Header().Set("X-Calico-Auth", "revoked")
		writeJSON(w, 401, map[string]any{"error": "invalid token"})
		return
	}
	s.setTokenCookie(w, r, tok)
	resp := map[string]any{"ok": true}
	if redir := s.resolveDefaultWebPluginRedirect(r.Context()); redir != "" {
		resp["redirect"] = redir
	}
	writeJSON(w, 200, resp)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	cn := s.cookieName()
	secure := s.requestIsHTTPS(r)
	clearCookie := func(name string) {
		http.SetCookie(w, &http.Cookie{
			Name: name, Value: "", Path: "/", HttpOnly: true,
			SameSite: http.SameSiteLaxMode, MaxAge: -1, Expires: time.Unix(0, 0), Secure: secure,
		})
	}
	clearCookie(cn)
	// Clear the legacy unscoped cookie only when it belongs to this hub, so
	// signing out never disturbs an older hub running on another port.
	if cn != cookieName {
		for _, c := range r.Cookies() {
			if c.Name == cookieName && c.Value != "" {
				if m, d := s.whoToken(c.Value); m || d != nil {
					clearCookie(cookieName)
					break
				}
			}
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- state

type AgentView struct {
	ID             string        `json:"id,omitempty"` // logical address of a personal session without a pane
	Backend        string        `json:"backend,omitempty"`
	PaneID         string        `json:"pane_id"`
	WorkspaceID    string        `json:"workspace_id"`
	TerminalID     string        `json:"terminal_id,omitempty"` // herdr's terminal in the pane: a reused pane id has another
	WorkspaceLabel string        `json:"workspace_label"`
	Name           string        `json:"name"`
	Label          string        `json:"label,omitempty"`
	Kind           string        `json:"kind"`
	Status         string        `json:"status"`
	Foreground     string        `json:"foreground,omitempty"` // its own phase, a finish still done once read (session_lifecycle.go)
	Background     bool          `json:"background,omitempty"` // personal session: done or idle with background work running
	Compacting     bool          `json:"compacting,omitempty"` // its Claude compacts the idle conversation, which Status leaves out (claude_rounds.go)
	Seen           bool          `json:"seen,omitempty"`
	LastError      string        `json:"last_error,omitempty"`
	RetryCount     int           `json:"retry_count,omitempty"`
	Cwd            string        `json:"cwd"`
	Title          string        `json:"title"`
	Topic          string        `json:"topic,omitempty"`       // the session's own title
	Session        string        `json:"session,omitempty"`     // id to resume it by
	SID            string        `json:"sid,omitempty"`         // this Hub's record of the session its pane runs (session_bindings.go)
	Binding        string        `json:"binding,omitempty"`     // the run: another pane, or another session in this one, has another
	SIDAliases     []string      `json:"sid_aliases,omitempty"` // ids that record took in, a page may still hold
	IsAgent        bool          `json:"is_agent"`
	AskSilenced    bool          `json:"ask_silenced,omitempty"`
	DisplayStatus  string        `json:"display_status,omitempty"` // final user-visible status
	BlockedKind    string        `json:"blocked_kind,omitempty"`   // what it waits for: "" the human | "router" | "quota" (blockedKind…)
	ErrorKind      string        `json:"error_kind,omitempty"`     // "" | "quota"
	WorkerGroup    string        `json:"worker_group,omitempty"`   // managed worker's sidebar group: active | recent | hidden
	Duty           string        `json:"duty,omitempty"`           // personal session this Hub started (Herdr.born): on | off duty
	Updated        *time.Time    `json:"updated,omitempty"`        // with Duty: when it last stopped working
	Away           *time.Time    `json:"away,omitempty"`           // on duty and counting down: since when
	OffAt          *time.Time    `json:"off_at,omitempty"`         // and when it goes off duty
	Machine        string        `json:"machine"`
	CreatedAt      *time.Time    `json:"created_at,omitempty"`
	SentAt         *time.Time    `json:"sent_at,omitempty"`
	Model          string        `json:"model,omitempty"`  // launch model ("" = agent default)
	Effort         string        `json:"effort,omitempty"` // launch thinking effort ("" = none/default)
	Run            *[2]string    `json:"run,omitempty"`    // model, effort Calico started it with
	Perm           string        `json:"perm,omitempty"`   // permission mode picked for its launch (launchPermissions)
	Todo           *TodoProgress `json:"todo,omitempty"`   // latest structured todo progress while working
	Wrap           *wrapNote     `json:"wrap,omitempty"`   // local personal Claude Code at rest: how its last turn left things; its status is as ever
	ForkedFrom     *ForkOrigin   `json:"forked_from,omitempty"`
	Transition     string        `json:"transition,omitempty"`
	TransitionID   string        `json:"transition_id,omitempty"`
	// Questions a local personal Codex session asked without stopping (codex_questions.go), oldest first.
	Questions []codexQuestion `json:"questions,omitempty"`
	// Queue is what waits in this Hub for its round to end, nil for nothing (session_queue.go).
	Queue *queueView `json:"queue,omitempty"`
	// Working: blocked on its Questions, its turn still runs, as herdr tells;
	// Status (and its reminders, finish and alerts) stays blocked.
	Working bool `json:"working,omitempty"`
	// Stale: its machine's herdr failed this read, it shows the last full one
	// (session_samples.go); nothing is sent or changed there until it answers.
	Stale   bool            `json:"stale,omitempty"`
	Actions *sessionActions `json:"actions,omitempty"` // what it can do now (setPaneActions)
	life    *paneLife       // what this pass sampled for its clocks; nil in one built by hand
	held    bool            // Status is the rest it was in, though herdr lists it at work (claude_rounds.go)
}

func (a AgentView) sideChat() bool { return a.ForkedFrom != nil && a.ForkedFrom.Side != "" }

type PaneState struct {
	SessionPins     []sessionKey   `json:"session_pins,omitempty"`
	OK              bool           `json:"ok"`
	Error           string         `json:"error,omitempty"`
	Agents          []AgentView    `json:"agents"`
	Shells          []AgentView    `json:"shells"`
	Machines        []Machine      `json:"machines"`
	Sources         sessionSources `json:"sources,omitempty"` // each machine's samples (session_samples.go)
	LastReadEntryID string         `json:"last_read_entry_id,omitempty"`
	// Todo is what waits on the human: visible terminal dialogs and Calico's
	// open --opt/--check messages, as todoQueue orders them (the badge counts
	// TodoCount).
	Todo      []PendingItem `json:"todo"`
	TodoCount int           `json:"todo_count"`
	listing   *paneListing  // a fresh list's, for its pass (advanceLifecycle); nil for a list reused
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (s *Server) state(ctx context.Context) PaneState {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return s.stateFromSnapshot(ctx, s.fetchHerdrSnapshot(ctx))
}

func (s *Server) stateFromSnapshot(ctx context.Context, snap herdrSnapshot) PaneState {
	return s.stateFromSnapshotWithPrune(ctx, snap, true)
}

func (s *Server) stateFromSnapshotWithPrune(ctx context.Context, snap herdrSnapshot, prune bool) PaneState {
	now := time.Now()
	if s.sup != nil {
		now = s.sup.now()
	}
	return s.stateFromSnapshotWithWorkers(ctx, snap, prune, s.workerStateSnapshot(snap.workerLiveSnapshot(), now), now)
}

func (s *Server) stateFromSnapshotWithWorkers(ctx context.Context, snap herdrSnapshot, prune bool, workers workerStateSnap, pollNow time.Time) PaneState {
	machines := s.herdr.Machines()
	err := snap.wsErr
	if err == nil {
		err = snap.panesErr
	}
	listed := snap.listedBy(s.herdr, machines)
	if err != nil {
		return PaneState{Error: err.Error(), Agents: s.personalViews(pollNow), Shells: []AgentView{}, Machines: machines, Sources: sampleSources(snap, machines, listed), LastReadEntryID: workers.lastReadEntryID, SessionPins: s.seen.sessionPins()}
	}
	ws, panes, agents := snap.ws, snap.panes, snap.agents

	labels := map[string]string{}
	order := map[string]int{}
	for _, w := range ws {
		labels[w.ID] = w.Label
		order[w.ID] = w.Number
	}
	names := map[string]string{}
	told := map[string]string{} // pane → the session herdr says its agent runs
	codexOn := map[string]string{}
	for _, a := range agents {
		names[a.PaneID] = deref(a.Name)
		if a.Session != nil {
			told[a.PaneID] = sessionID(a.Session.Kind, a.Session.Value)
		}
	}
	runs := make(map[string]paneRun, len(panes))

	st := PaneState{OK: true, Agents: []AgentView{}, Shells: []AgentView{}, Machines: machines, LastReadEntryID: workers.lastReadEntryID, SessionPins: s.seen.sessionPins()}
	paneMachines := map[string]bool{}
	for _, p := range panes {
		if _, mid := split(p.ID); mid != "" {
			paneMachines[mid] = true
		}
	}
	topics := map[string]map[string]paneSession{"": s.titlesFor("", ctx)}
	for _, m := range machines {
		switch {
		case m.Local:
		case m.Online && paneMachines[m.ID]: // no panes listed there: no titles to ask for
			topics[m.ID] = s.titlesFor(m.ID, ctx)
		case snap.stale(m.ID):
			topics[m.ID] = cachedTitles(m.ID) // its node is away: what it last told
		}
	}
	st.Sources = sampleSources(snap, machines, listed)
	for _, p := range panes {
		cwd := deref(p.ForegroundCwd)
		if cwd == "" {
			cwd = deref(p.Cwd)
		}
		v := AgentView{
			PaneID: p.ID, WorkspaceID: p.WorkspaceID, TerminalID: p.TerminalID, WorkspaceLabel: labels[p.WorkspaceID],
			Kind: deref(p.Agent), Status: p.AgentStatus, Cwd: cwd, Title: deref(p.Title),
			Name: names[p.ID], IsAgent: p.Agent != nil,
		}
		wk, managed := workers.byPane[p.ID]
		if managed && wk.name == routerName {
			managed = false
		}
		if !v.IsAgent {
			if managed && wk.active && isWorkerAgentKind(wk.kind) {
				v.IsAgent, v.Kind = true, wk.kind
			} else if pk, pst, ok := s.knownLaunchedPane(p.ID, pollNow); ok {
				v.IsAgent = true
				v.Kind = pk
				v.Status = pst
			}
		}
		var local string
		local, v.Machine = split(p.ID)
		// Shown from a kept list: what it tells pairs, binds and advances nothing.
		v.Stale = snap.stale(v.Machine)
		if canonicalSessionKind(v.Kind) == "codex" && v.Machine == "" && s.herdr.Born(local) {
			// Its thread ID pairs it, the moment it shows: a first task Calico
			// sends right after the launch lists the thread in the App's index
			// before the titles' own refresh comes round (codexTitleHolds).
			if !v.Stale {
				s.noteCodexTitle(local, cwd, v.Title)
			}
			v.Title, _ = codexTitleThread(v.Title) // it's not for show
		}
		if v.IsAgent {
			ps := topics[v.Machine][local]
			v.Topic, v.Session = ps.Title, ps.Session
			if managed && wk.session != "" {
				v.Session = wk.session
			}
			if v.Machine == "" && !managed {
				v.ForkedFrom = s.forkOriginFor(local, v.Kind, v.Session)
			}
			if r, ok := s.herdr.Run(p.ID); ok && r != nil {
				cp := *r
				v.Run = &cp // started from here
			} else if ps.Run != nil {
				cp := *ps.Run
				v.Run = &cp // started by that machine's own node
			}
			v.Perm = ps.Perm
			if v.Machine == "" {
				v.Perm = s.herdr.Perm(p.ID)
			}
		}
		if managed {
			v.Name = wk.name
		}
		if v.Name == "" {
			v.Name = v.WorkspaceLabel
		}
		if v.IsAgent && managed && wk.hasRun {
			if v.Run == nil {
				run := wk.run
				v.Run = &run
			} else {
				v.Run[0] = firstNonEmpty(strings.TrimSpace(v.Run[0]), wk.run[0])
				v.Run[1] = firstNonEmpty(cleanEffortForView(v.Run[1]), wk.run[1])
			}
		}
		if v.Run != nil {
			v.Model = strings.TrimSpace(v.Run[0])
			v.Effort = cleanEffortForView(v.Run[1])
			v.Run[0], v.Run[1] = v.Model, v.Effort
		}
		// A personal session this Hub started: its persisted birth dates it and
		// starts its read watermarks, across restarts and pane id reuse.
		var bornAt time.Time
		var life *paneLife
		if v.IsAgent {
			if !managed && !isHubSystemName(v.Name) {
				bornAt = s.herdr.BornAt(p.ID)
			}
			life = &paneLife{run: bornAt, duty: !bornAt.IsZero(), side: v.sideChat(), managed: managed,
				first: v.Name != routerName, term: p.TerminalID, fresh: prune && !v.Stale}
		}
		if v.IsAgent && v.Name != routerName {
			if managed {
				v.Label = wk.label
			}
			// Every agent pane, a new session under a reused pane id too: shown,
			// kept only by the broadcaster's pass (advanceLifecycle).
			first, sent := s.seen.firstSeen(p.ID, life, pollNow)
			created := wk.createdAt
			if !bornAt.IsZero() {
				created = bornAt
			} else if !managed || created.IsZero() {
				created = s.agentCreatedAt(p.ID, first)
			}
			if !created.IsZero() {
				t := created
				v.CreatedAt = &t
			}
			if !sent.IsZero() {
				v.SentAt = &sent
			}
		}
		if v.IsAgent {
			if v.CreatedAt != nil {
				life.errRun = *v.CreatedAt
			}
			asks := s.agentAskOf(p.ID) != nil // a sub-agent's leaves the rest at work, which herdr tells of alone
			if managed {
				v.Status, v.AskSilenced, v.DisplayStatus = wk.status, wk.askSilenced, wk.display
				v.LastError, v.RetryCount, v.BlockedKind = wk.lastError, wk.retryCount, wk.blockedKind
				v.Foreground, life.fg, life.run = wk.foreground, wk.live, wk.createdAt
				if asks && !v.AskSilenced {
					v.Working = v.Status == workerStatusWorking
					v.Status, v.DisplayStatus, v.LastError = workerStatusBlocked, workerStatusBlocked, ""
				}
			} else {
				if v.Status == workerStatusWorking && !bornAt.IsZero() {
					if rest, compacting := s.seen.stillRests(p.ID, s.dutyNow()); rest != "" {
						v.Status, v.Compacting, v.held = rest, compacting, true
					}
				}
				if canonicalSessionKind(v.Kind) == "codex" && v.Machine == "" && !isHubSystemPane(v) {
					if rollout := s.codexPaneRollout(local, topics[""]); rollout != "" {
						// herdr ends a Codex turn that failed like any other; its rollout tells.
						if v.Status == workerStatusDone || v.Status == workerStatusIdle {
							if msg := codexTurnFailure(rollout); msg != "" {
								v.Status, v.LastError = workerStatusError, clip(msg, 200)
							}
						}
						// Its open questions wait on you while it works on, and
						// opening it answers none (seen only reads a finish).
						if v.Questions = s.codexQuestionsOn(p.ID, rollout); len(v.Questions) > 0 {
							v.Working = v.Status == workerStatusWorking
							v.Status, v.LastError = workerStatusBlocked, ""
						}
					}
				}
				if asks {
					v.Working = v.Working || v.Status == workerStatusWorking
					v.Status, v.LastError, v.Compacting = workerStatusBlocked, "", false
				}
				v.Foreground, life.fg = v.Status, v.Status
				if v.Stale || v.held { // its screen as it last stood
					v.Background = (v.Status == workerStatusDone || v.Status == workerStatusIdle) && s.herdr.lastProbe(p.ID).bg
				} else {
					v.Background = s.herdr.background(p.ID, v.Status)
				}
				if v.Machine == "" && !bornAt.IsZero() && (v.Status == workerStatusDone || v.Status == workerStatusIdle) {
					v.Wrap = topics[""][local].wrap
				}
			}
			v.ErrorKind = errorKind(v.Status, v.LastError)
			life.failed, v.life = v.Status == workerStatusError, life
		}
		if v.IsAgent && v.Name != routerName && (v.Status == "working" || v.Working) {
			v.Todo = topics[v.Machine][local].Todo
		}
		if prune && !v.Stale { // a fresh list: what it shows of the pane's run (syncBindings)
			run := paneRun{terminal: p.TerminalID, kind: canonicalSessionKind(v.Kind), agent: v.IsAgent && !isHubSystemPane(v)}
			if run.agent {
				var worker string
				if managed {
					worker = wk.session
					if !wk.ended {
						run.worker, run.since = wk.generation, wk.createdAt
					}
				}
				said := told[p.ID]
				if ps := topics[v.Machine][local]; said == "" && ps.Bridge != nil && !ps.hold && st.fresh(v.Machine, sourceNative) &&
					*ps.Bridge == [2]string{run.kind, p.TerminalID} {
					said = ps.Session // its own machine's live bridge wrote it, read just now, for this terminal's agent
				}
				run.native, run.told = s.paneNativeOf(p.ID, v.Kind, worker, said)
				if run.kind == "codex" && v.Machine == "" {
					if thread := s.codexThreadKnown(p.ID, said); thread != "" && (codexOn[thread] == "" || p.ID < codexOn[thread]) {
						codexOn[thread] = p.ID
					}
				}
			}
			runs[p.ID] = run
		}
		if v.IsAgent {
			v.DisplayStatus = firstNonEmpty(v.DisplayStatus, v.Status)
			st.Agents = append(st.Agents, v)
		} else {
			v.Status, v.DisplayStatus = "shell", "shell"
			st.Shells = append(st.Shells, v)
		}
	}
	less := func(list []AgentView) func(i, j int) bool {
		return func(i, j int) bool {
			if list[i].Machine != list[j].Machine {
				return list[i].Machine < list[j].Machine
			}
			if order[list[i].WorkspaceID] != order[list[j].WorkspaceID] {
				return order[list[i].WorkspaceID] < order[list[j].WorkspaceID]
			}
			return list[i].PaneID < list[j].PaneID
		}
	}
	personal := s.personalViews(pollNow)
	if prune {
		alive := map[string]bool{}
		for _, p := range panes { // shells too: an agent may not show as one yet
			alive[p.ID] = true
		}
		s.herdr.pruneRuns(alive, listed)
		st.listing = &paneListing{at: snap.at, alive: alive, listed: listed} // its pass forgets the first listings and sends of panes gone
		s.prunePaneMeta(alive, listed)
		for _, v := range personal {
			alive[v.ID] = true
		}
		s.asks.forget(alive, listed, time.Now())
		s.pruneCodexTitles()
		s.syncBindings(snap.at, runs, listed)
		if listed("") {
			s.threads.set(codexOn)
		}
	}
	s.withBindings(st.Agents)
	managed := func(pane string) bool { wk, ok := workers.byPane[pane]; return ok && wk.name != routerName }
	for i := range st.Agents {
		v := &st.Agents[i]
		for _, q := range v.Questions { // shown before this pass first bound its pane: the run it's on
			if it := q.Interaction; it.Binding == "" {
				it.SID, it.Binding = v.SID, v.Binding
			}
		}
		v.Queue = s.queueOf(v.SID)
		// On the run it has, which may not be the one its clocks hold:
		// shown, not moved: only the broadcaster's pass does (advanceLifecycle).
		s.seen.look(v, pollNow)
		if wk := workers.byPane[v.PaneID]; managed(v.PaneID) && !wk.ended {
			v.WorkerGroup = workers.workerGroup(wk, v) // on the error read look shows
		}
		s.setPaneActions(v, managed(v.PaneID))
		if v.Actions != nil && v.Actions.Permissions != nil {
			v.Perm = cmp.Or(s.permNow(v, topics[""]), v.Perm)
		}
	}
	for i := range st.Shells {
		s.setPaneActions(&st.Shells[i], managed(st.Shells[i].PaneID))
	}
	st.Agents = append(st.Agents, personal...)
	agentLess := less(st.Agents)
	sort.SliceStable(st.Agents, func(i, j int) bool {
		ti, tj := st.Agents[i].CreatedAt, st.Agents[j].CreatedAt
		switch {
		case ti != nil && tj != nil && !ti.Equal(*tj):
			return ti.After(*tj)
		case (ti != nil) != (tj != nil):
			return ti != nil
		}
		return agentLess(i, j)
	})
	sort.SliceStable(st.Shells, less(st.Shells))
	return st
}

// withTodo fills st's to-do queue: each agent's dialog as the source that
// tells it says (dialogOf), newest first, around pending (already in queue
// order; todoQueue). A pane at work, or at rest with no menu its probe saw, shows none.
func (s *Server) withTodo(ctx context.Context, st *PaneState, pending []PendingItem) {
	todo := make([]PendingItem, 0, len(pending)+1)
	for i, a := range st.Agents {
		if a.Status != "blocked" || a.AskSilenced {
			// At rest by a kept list, it may show a menu since that herdr never told of: its last probe saw it.
			rest := a.Status == workerStatusDone || a.Status == workerStatusIdle
			if a.ID == "" && !a.Stale && (a.Status == workerStatusWorking || rest && s.herdr.lastProbe(a.PaneID).approval == nil) {
				s.asks.leave(a.PaneID, askScreen, askGone, time.Now())
			}
			continue
		}
		var ask *Approval
		var read bool
		if a.ID != "" {
			ask, read = s.dialogOf(a.ID, a.Kind, func() (*Approval, bool) { return nil, true })
		} else if a.Stale { // its herdr is not asked again: the dialog its screen last showed
			c := s.herdr.lastProbe(a.PaneID)
			ask, read = s.lastDialog(a.PaneID, c.approval), c.read
		} else {
			ask, read = s.dialogOf(a.PaneID, a.Kind, func() (*Approval, bool) { return s.herdr.PendingAsk(ctx, a.PaneID) })
		}
		if read && ask == nil {
			if ask = waitingDialog(&a); ask == nil {
				continue // herdr still says blocked, but the menu is gone
			}
		}
		if ask != nil && ask.Kind != "" {
			st.Agents[i].BlockedKind = ask.Kind
		}
		it := PendingItem{ID: "ask:" + a.routeID(), Kind: "ask", PaneID: a.routeID(), Name: a.Name, Ask: ask, BlockedKind: st.Agents[i].BlockedKind}
		if a.CreatedAt != nil {
			it.At = *a.CreatedAt
		}
		todo = append(todo, it)
	}
	sort.SliceStable(todo, func(i, j int) bool {
		if !todo[i].At.Equal(todo[j].At) {
			return todo[i].At.After(todo[j].At)
		}
		return todo[i].PaneID < todo[j].PaneID
	})
	st.Todo = todoQueue(todo, pending)
	st.TodoCount = len(st.Todo)
}

// mainPending is chat:main's open --opt/--check messages, for a state read
// outside the broadcaster (which reuses its super view's list).
func (s *Server) mainPending() []PendingItem {
	sp := s.sup
	if sp == nil {
		return nil
	}
	now := sp.now()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.pendingLocked(now)
}

func (s *Server) getState(w http.ResponseWriter, r *http.Request) {
	if wantsSessions(w, r) {
		s.sessionState(w, r)
		return
	}
	st := s.state(r.Context())
	s.withTodo(r.Context(), &st, s.mainPending())
	writeJSONETag(w, r, st)
}

// streamState pushes the herdr session state and the super-agent view over one
// SSE connection using a shared snapshot broadcaster so N open tabs share a
// single periodic fan-out and JSON marshal cycle. With sessions=1 (the local
// page) the state comes versioned: a full one first on every connection, then
// state_delta while each follows the last sent, a full one otherwise. The super
// view comes whole first, then without the slices that stand (superCursor):
// with slices=1 any of them, else those a page of any version knows.
func (s *Server) streamState(w http.ResponseWriter, r *http.Request) {
	sse, ok := newSSE(w)
	if !ok {
		return
	}
	// Reconnect quickly across Hub self-exec, including once the listener
	// has reopened after a refused connection.
	if _, err := fmt.Fprint(sse.w, "retry: 500\n\n"); err != nil {
		return
	}
	sse.f.Flush()
	bc := s.broadcaster()
	ch, unsub := bc.subscribe(s)
	defer unsub()

	q := r.URL.Query()
	sessions := q.Get("sessions") == "1"
	cur := newSuperCursor(r)
	skipStateETag := ""
	if !sessions {
		skipStateETag = strings.TrimSpace(q.Get("state_etag"))
	}
	var lastStateETag, lastQuota string
	var sent *stateFrame // sessions: the last state version sent
	var lastSeq uint64
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		snap := bc.snapshot()
		if snap.seq > 0 && snap.seq != lastSeq {
			lastSeq = snap.seq
			if ev := cur.next(snap); ev != nil && sse.sendWithID(snap.superETag, "super", ev) != nil {
				return
			}
			if snap.hasQuota && string(snap.quotaJSON) != lastQuota {
				lastQuota = string(snap.quotaJSON)
				if sse.send("quota", snap.quotaJSON) != nil {
					return
				}
			}
			switch f := snap.state; {
			case f == nil:
			case sessions:
				if ev, data := stateEvent(f, sent); ev != "" {
					if sse.sendWithID(f.etag, ev, data) != nil {
						return
					}
					sent = f
				}
			case f.rawETag != lastStateETag:
				if skipStateETag != "" && matchesIfNoneMatch(skipStateETag, f.rawETag) {
					lastStateETag = f.rawETag
					skipStateETag = ""
				} else {
					skipStateETag = ""
					lastStateETag = f.rawETag
					if sse.sendWithID(f.rawETag, "state", f.raw) != nil {
						return
					}
				}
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

// streamPane mirrors one pane over SSE.
//
//	mode=screen: recent output with ANSI styling, for a scrollable terminal render.
//	mode=log:    recent output with soft wraps joined, for reading on narrow screens.
const screenLines = 500

func (s *Server) streamPane(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	mode := r.URL.Query().Get("mode")
	sse, ok := newSSE(w)
	if !ok {
		return
	}
	interval := 200 * time.Millisecond
	if mode == "log" {
		interval = 700 * time.Millisecond
	}
	var lastText string
	var lastWraps []int
	var lastRev uint64
	var wrapsKnown bool
	var lastSize Rect
	var sentSize Rect
	var sizeAt time.Time
	beat := time.Now()
	for {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		var (
			res   ReadResult
			wraps []int
			err   error
		)
		nextWrapsKnown := wrapsKnown
		if mode == "log" {
			res, err = s.herdr.Read(ctx, id, "recent_unwrapped", "text", 600)
		} else {
			if time.Since(sizeAt) > 2*time.Second {
				if sz, e := s.herdr.PaneSize(ctx, id); e == nil {
					lastSize = sz
				}
				sizeAt = time.Now()
			}
			res, err = s.herdr.Read(ctx, id, "recent", "ansi", screenLines)
			if err == nil {
				res.Text = trimScreenBlankTail(res.Text)
				textChanged := res.Text != lastText
				revChanged := lastText != "" && res.Revision != lastRev
				sizeChanged := lastText != "" && lastSize != sentSize
				if textChanged {
					wraps = nil
					nextWrapsKnown = false
				} else {
					wraps = lastWraps
				}
				if res.Text == "" || !strings.Contains(res.Text, "\n") {
					wraps = nil
					nextWrapsKnown = true
				} else if textChanged || revChanged || sizeChanged || !wrapsKnown {
					logical, e := s.herdr.Read(ctx, id, "recent_unwrapped", "ansi", screenLines)
					if e == nil && logical.Revision == res.Revision {
						wraps = screenSoftWraps(res.Text, trimScreenBlankTail(logical.Text))
						nextWrapsKnown = true
					} else {
						nextWrapsKnown = false
					}
				}
			}
		}
		cancel()
		if err != nil {
			var he *HerdrError
			if errors.As(err, &he) && strings.Contains(he.Code, "not_found") {
				b, _ := json.Marshal(map[string]any{"error": he.Message})
				sse.send("gone", b)
				return
			}
		} else {
			if mode != "log" {
				wrapsKnown = nextWrapsKnown
				if wrapsKnown {
					lastRev = res.Revision
				}
			}
			if res.Text != lastText || !slices.Equal(wraps, lastWraps) || (lastText != "" && lastSize != sentSize) {
				lastText, lastWraps, sentSize = res.Text, wraps, lastSize
				if mode != "log" {
					lastRev = res.Revision
				}
				frame := map[string]any{
					"text": res.Text, "revision": res.Revision, "truncated": res.Truncated,
					"cols": lastSize.Width, "rows": lastSize.Height,
				}
				if len(wraps) > 0 {
					frame["soft_wraps"] = wraps
				}
				b, _ := json.Marshal(frame)
				if sse.send("frame", b) != nil {
					return
				}
				beat = time.Now()
			}
		}
		if time.Since(beat) > 15*time.Second {
			sse.comment()
			beat = time.Now()
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(interval):
		}
	}
}

// screenSoftWraps returns the zero-based rows that continue a logical line.
// Compare visible characters from the bottom up because Herdr can emit
// different SGR runs around a wrap and truncated >screenLines snapshots can
// drop leading logical lines or the start of row 0. Keep the physical frame
// for rendering; if snapshots cannot be aligned, keep their row breaks intact.
func screenSoftWraps(physical, logical string) []int {
	physical = strings.ReplaceAll(stripANSI(physical), "\r\n", "\n")
	logical = strings.ReplaceAll(stripANSI(logical), "\r\n", "\n")
	if physical == logical {
		return nil
	}
	rows := strings.Split(physical, "\n")
	lines := strings.Split(logical, "\n")
	j := len(lines) - 1
	rem := lines[j]
	inWrap := false
	var wraps []int
	for i := len(rows) - 1; i >= 0; i-- {
		if j < 0 {
			return nil
		}
		row := rows[i]
		if row == "" {
			if inWrap || rem != "" {
				return nil
			}
			j--
			if j >= 0 {
				rem = lines[j]
			}
			continue
		}
		var ok bool
		rem, ok = strings.CutSuffix(rem, row)
		if !ok {
			return nil
		}
		if rem != "" {
			if i > 0 {
				wraps = append(wraps, i)
				inWrap = true
			}
		} else {
			inWrap = false
			j--
			if j >= 0 {
				rem = lines[j]
			}
		}
	}
	slices.Reverse(wraps)
	return wraps
}

// trimScreenBlankTail drops unpainted blank rows at the bottom of an ANSI
// snapshot while keeping internal blank rows and background-styled bars.
func trimScreenBlankTail(s string) string {
	for len(s) > 0 {
		i := strings.LastIndexByte(s, '\n')
		line := s[i+1:]
		if !isUnpaintedBlankRow(line) {
			break
		}
		if i < 0 {
			return ""
		}
		if i > 0 && s[i-1] == '\r' {
			i--
		}
		s = s[:i]
	}
	return s
}

func isUnpaintedBlankRow(line string) bool {
	rest := strings.ReplaceAll(line, "\x1b[0m", "")
	rest = strings.ReplaceAll(rest, "\x1b[m", "")
	for i := 0; i < len(rest); i++ {
		if rest[i] != ' ' && rest[i] != '\r' {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------- actions

func (s *Server) sendText(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text  string `json:"text"`
		Enter bool   `json:"enter"`
	}
	if !decode(w, r, &body) {
		return
	}
	id := r.PathValue("id")
	ctx := r.Context()
	done, ok := s.holdSend(w, id)
	if !ok {
		return
	}
	defer done()
	if body.Text != "" {
		opSending(ctx)
		err := s.herdr.Call(ctx, "pane.send_text", map[string]any{"pane_id": id, "text": body.Text}, nil)
		if opSent(ctx, err); err != nil {
			fail(w, err)
			return
		}
	}
	if body.Enter {
		opSending(ctx)
		err := s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": id, "keys": []string{"enter"}}, nil)
		if opSent(ctx, err); err != nil {
			fail(w, err)
			return
		}
	}
	if s.sup != nil {
		s.sup.touchPaneActivity(id)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) sendKeys(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Keys []string `json:"keys"`
	}
	if !decode(w, r, &body) {
		return
	}
	if len(body.Keys) == 0 || len(body.Keys) > 64 {
		writeJSON(w, 400, map[string]any{"error": "keys required"})
		return
	}
	id := r.PathValue("id")
	done, ok := s.holdSend(w, id)
	if !ok {
		return
	}
	defer done()
	if slices.ContainsFunc(body.Keys, func(k string) bool { return k == "right" || k == "tab" }) {
		// These take a TUI's suggestion into its input box, out of the chat view's sight.
		log.Printf("pane %s keys %v from %s", id, body.Keys, clip(r.UserAgent(), 80))
	}
	opSending(r.Context())
	err := s.herdr.Call(r.Context(), "pane.send_keys", map[string]any{"pane_id": id, "keys": body.Keys}, nil)
	if opSent(r.Context(), err); err != nil {
		fail(w, err)
		return
	}
	if s.sup != nil {
		s.sup.touchPaneActivity(id)
	}
	if stopsRound(body.Keys) {
		s.pauseQueue("", id)
		s.seen.noteStop(id, s.dutyNow()) // a round this ends is not news (session_reminders.go)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) promptAgent(w http.ResponseWriter, r *http.Request) { s.prompt(w, r, nil) }

// prompt is promptAgent; current, a command's (paneCommand), holds while the
// run it checked still does: a worker's stale-working retry then goes to that
// same pane only, and only while current holds.
func (s *Server) prompt(w http.ResponseWriter, r *http.Request, current func() bool) {
	var body struct {
		Text   string        `json:"text"`
		Clear  bool          `json:"clear"`  // empty the agent's input box first (see paneInput)
		Queued *queuedPrompt `json:"queued"` // it waited in the Hub for a round to end (session_queue.go)
	}
	if !decode(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeJSON(w, 400, map[string]any{"error": "empty prompt"})
		return
	}
	target, asked := r.PathValue("target"), time.Now()
	done, ok := s.holdSend(w, target)
	if !ok {
		return
	}
	defer done()
	if body.Queued != nil {
		if why := s.queueHolds(r.Context(), target, *body.Queued); why != "" {
			writeJSON(w, http.StatusConflict, map[string]any{"code": why, "error": "这一轮还没结束，或是被停止、出错了，排队的消息先不发送"})
			return
		}
	}
	text := body.Text
	if kind, native := s.paneSession(target); native != "" {
		text = s.sideChatText(kind, native, text)
	}
	var err error
	drv := s.driverFor(r.Context(), target, body.Text)
	if d, ok := drv.(codexDriver); ok {
		if err = d.Send(r.Context(), text); d.pane != "" && notSteerable(err) {
			opSent(r.Context(), err)
			drv = terminalDriver{d.s, d.pane}
		}
	}
	if _, ok := drv.(terminalDriver); ok {
		// The prompt would be appended to whatever is already typed into the
		// agent's input box (a suggestion taken into it), which the chat view
		// never shows: send only once the user has seen it and asked to clear
		// it. A dialog in its place is refused either way.
		var pending string
		if body.Clear {
			err = s.clearInput(r.Context(), target)
		} else {
			pending, err = s.paneInput(r.Context(), target)
		}
		if err != nil {
			fail(w, err)
			return
		}
		if pending != "" {
			writeJSON(w, 409, map[string]any{"code": "input_pending", "error": typedNote(pending)})
			return
		}
		err = drv.Send(r.Context(), text)
		var he *HerdrError
		if s.sup != nil && errors.As(err, &he) && (isAgentBlockedWorkingErr(he) || he.Code == "agent_not_ready") && !opWrote(r.Context()) {
			if pane, stale := s.sup.workerStalePane(target); stale && pane != "" && (current == nil || pane == target && current()) {
				err = s.herdr.PromptPaneDirect(r.Context(), pane, text)
			}
		}
	}
	if opSent(r.Context(), err); err != nil {
		fail(w, err)
		return
	}
	s.seen.noteSent(target, asked)
	s.noteWent(target)
	if p := s.personalByID(target); p != nil {
		if p.Label == "" {
			if err := s.updatePersonal(*p, func(v *personalRun) { v.Label = sideChatTitle(body.Text) }); err != nil {
				log.Printf("personal title: %v", err)
			}
		}
		s.wakeState()
	} else if s.sup != nil {
		s.sup.touchPaneActivity(target)
		s.sup.noteWorkerPrompted(target)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// launchAgent opens a fresh herdr workspace in cwd and starts an agent in its
// shell pane, optionally handing it a first task.
func (s *Server) launchAgent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind   string   `json:"kind"`
		Name   string   `json:"name"`
		Cwd    string   `json:"cwd"`
		Prompt string   `json:"prompt"`
		Label  string   `json:"label"`
		Args   []string `json:"args"`
		Model  string   `json:"model"`  // "" = the agent's own default
		Effort string   `json:"effort"` // likewise
		// A fresh start's or resume-send's permission mode; "" = the agent's setting.
		Permission string `json:"permission"`
		Early      bool   `json:"early"`     // local Codex / Claude Code: the pane first (earlyLaunchReply)
		Scratch    bool   `json:"scratch"`   // no cwd: a new folder of its own (newScratchDir)
		NoMemory   bool   `json:"no_memory"` // a hub's worker (withoutAutoMemory)
		Bypass     bool   `json:"bypass"`    // a hub's plugin worker: nobody is there to answer its prompts
	}
	if !decode(w, r, &body) {
		return
	}
	if !launchModelOK(body.Model, body.Effort) {
		writeJSON(w, 400, map[string]any{"error": "invalid model or effort"})
		return
	}
	if body.Kind == "shell" {
		s.openShell(w, r, body.Cwd, body.Label)
		return
	}
	kind, plugin, ok := s.canonicalAgentKind(body.Kind)
	if !ok {
		writeJSON(w, 400, map[string]any{"error": "unsupported agent kind"})
		return
	}
	// Only resumeEnded may pair a picked permission mode with resume args.
	resumed, _ := r.Context().Value(resumeSendKey{}).(resumeSend)
	perm, ok := launchPermissionArgs(kind, body.Permission)
	if !ok || (body.Permission != "" && len(body.Args) > 0 && resumed.session == "") {
		writeJSON(w, 400, map[string]any{"error": "unsupported permission mode"})
		return
	}
	if body.Name == "" {
		if s.nativePersonal(kind, plugin) && !body.NoMemory && !body.Bypass {
			body.Name = "codex-" + newBindingToken()
		} else {
			body.Name = s.freeName(r.Context(), kind)
		}
	}
	if !nameRe.MatchString(body.Name) || (isHubSystemName(body.Name) && !s.node) {
		writeJSON(w, 400, map[string]any{"error": "name must be lowercase letters, digits, - or _ (max 32), starting with a letter; 'calico' and its Dreams' names are reserved"})
		return
	}
	cwd := s.expand(body.Cwd)
	if body.Scratch && body.Cwd == "" {
		dir, err := newScratchDir(s.home, body.Prompt, time.Now())
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": "没能新建会话目录：" + err.Error()})
			return
		}
		cwd = dir
	}
	if !isDir(cwd) {
		writeJSON(w, 400, map[string]any{"error": "directory not found: " + cwd})
		return
	}
	resume, native := len(body.Args) == 2 && slices.Equal(body.Args, resumeArgs(kind, body.Args[1])), ""
	if resume {
		native = body.Args[1]
	}
	id, err := s.reserveLaunch(newSessionKey(s.resolveTranscriptKind(kind), native, ""), body.Name)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	defer id.settle()
	var panesErr error
	// Reopening a session starts it once: never while another launch reopens it
	// or a pane here already runs it (that pane's id comes back instead).
	if resume {
		key := kind + ":" + body.Args[1]
		if _, busy := s.resuming.LoadOrStore(key, true); busy {
			writeJSON(w, 409, map[string]any{"code": "session_resuming", "error": "这个会话正在启动"})
			return
		}
		defer s.resuming.Delete(key)
		if p := s.personalByID(personalID(id.sid)); p != nil {
			writeJSON(w, 409, p.alreadyRunning())
			return
		}
		pane, err := s.sessionPane(r.Context(), kind, body.Args[1])
		if err != nil {
			if !s.nativePersonal(kind, plugin) || !s.canResumeNative(id, kind, native) {
				writeJSON(w, 502, map[string]any{"error": "看不到这台电脑上正在运行的会话，没有重新打开：" + err.Error()})
				return
			}
			panesErr = err
		}
		if pane != "" {
			writeJSON(w, 409, id.answer(map[string]any{"code": "session_live", "pane_id": pane, "error": "这个会话已经在运行"}))
			return
		}
	}
	early := body.Early && !s.node && (kind == "codex" || kind == "claude")
	base := r.Context()
	if body.NoMemory {
		base = withoutAutoMemory(base)
	}
	if early {
		base = context.WithoutCancel(base) // the page may go once it has the pane: finish the launch and its first task anyway
	}
	ctx, cancel := context.WithTimeout(base, 90*time.Second)
	defer cancel()
	reply := func(code int, v map[string]any) { writeJSON(w, code, v) }
	label := body.Label
	if label == "" {
		label = body.Name
	}
	launch := manualLaunch(body.Kind, kind, plugin, body.Model, body.Effort, body.Args, s.engineDefaultEfforts())
	again, _ := r.Context().Value(reopeningKey{}).(*reopening)
	if again != nil { // only Calico's own reopening keeps a permission mode
		body.Permission = again.perm
		perm, _ = launchPermissionArgs(kind, again.perm)
	}
	side := resume && s.sideChatOrigin(kind, native, "") != nil
	if side {
		perm = sideChatArgs(kind)
		if kind == "codex" && resumed.session != "" {
			body.Permission, resumed.picked = sideCodexPermission, true
		}
		if strings.TrimSpace(body.Prompt) != "" {
			body.Prompt = s.sideChatText(kind, native, body.Prompt)
		}
	}
	if body.Bypass && plugin != nil {
		launch.bypass, perm = true, withBypassPlugin(nil, plugin, false)
	}
	launch.flags = slices.Insert(launch.flags, len(launch.flags)-len(body.Args), perm...) // a resume's args stay last
	fresh := len(body.Args) == 0 && !s.node
	run := agentRun{canon: kind, plugin: plugin, name: body.Name, cwd: cwd, label: label, prompt: body.Prompt, perm: body.Permission,
		launch: launch, fresh: fresh, born: fresh || s.continuesCalicoBorn(body.Args), id: id,
		userPrompt: !s.node && !body.NoMemory && !body.Bypass}
	if resume {
		run.resumed = resumed
	}
	if !fresh && plugin == nil {
		run.fork = s.forkBranchOf(kind, body.Args, cwd, launch.model, launch.effort)
	}
	if side {
		run.aside = sideAsideMsg
	}
	if again != nil {
		run.fork, run.aside = again.entry, reopenAsideMsg // checked as a fork's branch is: it runs and writes this session, or goes back to history
	}
	if side && kind == "codex" {
		run.perm = sideCodexPermission
	}
	if !body.NoMemory && !body.Bypass && s.startPersonal(ctx, run, native, reply, nil) {
		return
	}
	if panesErr != nil { // no fallback when no fresh list ruled out a second writer
		writeJSON(w, 502, map[string]any{"error": "Codex 后台不可用，也无法确认终端会话状态：" + panesErr.Error()})
		return
	}
	// A fork's branch answers once it is seen to run it: a refusal keeps its text where it was typed.
	if early && (run.fork == nil || again != nil) {
		ctx, reply = earlyLaunchReply(ctx, w, id, cwd)
	}
	s.runAgent(ctx, run, reply, nil)
}

// agentRun is one checked start on this machine: fresh, or reopening a
// session whose resume args launch.flags carries.
type agentRun struct {
	canon            string
	plugin           *AgentPluginSpec // a local standalone plugin
	name, cwd, label string
	prompt           string      // first task, if any
	userPrompt       bool        // direct personal input; a task proposed through MCP keeps agent.prompt
	perm             string      // permission mode picked for it, its flags in launch.flags
	draft            launchDraft // only the new-session page can offer a prepared launch
	launch           agentLaunchPlan
	fresh, born      bool
	fork             *Ended                 // a fork Calico made it reopens: it must run and write it before anything is sent (forkLaunchCheck)
	aside            func(why error) string // set where nothing else can run fork: tells why it went back to history (forkAsideMsg)
	id               *launchSID             // its sid, reserved by the caller, which settles it
	stdin            *claudeLaunchInput     // the first message goes on this pipe, never typed as well
	agyInput         bool                   // a local native launch that can use its first empty input box
	resumed          resumeSend             // the session resume-send reopens: its first task waits for resumedOn
}

// runAgent starts a and hands it its first task, answering through reply:
// 200 once it runs (sent: true with a task), 202 with the pane and a warning
// when it sat on a dialog or the task did not go in (sent: false), else the
// error, with the pane if one was made. started, when set, runs once the agent
// is up (on a dialog too) and its task settled, sent saying the task went in;
// what it returns joins the warning.
func (s *Server) runAgent(ctx context.Context, a agentRun, reply func(int, map[string]any), started func(pane string, sent bool) string) {
	if a.perm != "" {
		ctx = withoutFolderTrust(ctx)
	}
	var paneID, wsID string
	var rebound bool
	var err error
	task := strings.TrimSpace(a.prompt)
	if a.plugin != nil && a.plugin.Protocol == "tui" {
		if err = s.agentMissing("", a.canon); err == nil {
			paneID, wsID, err = s.startCustomCommandAgentWithPrompt(ctx, "", a.canon, a.launch.tuiOverride(a.plugin), a.name, a.cwd, a.label, a.launch.flags, task)
		}
	} else {
		anchor := startAgentAnchor{fresh: a.fresh, born: a.born, run: &a}
		paneID, wsID, rebound, err = s.startAgentWithAnchor(ctx, "", a.canon, a.name, a.cwd, a.label, a.launch.flags, task, anchor)
	}
	if a.stdin != nil {
		defer a.stdin.close()
	}
	// The daemon can still have this thread loaded and ignore the resume flags.
	// Record the picks only once the thread accepts them.
	updateThread := a.resumed.daemon
	rememberRun := func() {
		s.herdr.RememberRun(paneID, a.launch.model, a.launch.effort)
		s.herdr.RememberPerm(paneID, a.perm)
	}
	if paneID != "" {
		if !updateThread {
			rememberRun()
		}
		if a.born {
			// Plugins, engine overrides and bridges start without the native
			// path's early mark; their preparePaneLaunch has cleared the reused pane's.
			s.herdr.SetBorn(paneID, true)
		}
	} else if err == nil {
		err = errors.New("没有拿到新会话的窗口")
	}
	var he *HerdrError
	stuck := errors.As(err, &he) && he.Code == "agent_not_ready"
	if a.fork != nil { // on a dialog too; failed, it goes back to history with its draft
		why := err
		if err == nil || stuck {
			why = s.forkLaunchCheck(ctx, a.canon, paneID, a.fork.Session)
			if why == errForkUnsure && a.aside != nil && s.agentRunsIn(ctx, a.canon, paneID) {
				// Calico's own to reopen, nothing else runs it: up but not on it yet, it asks
				// something at its start (herdr may not say so), for the person to answer.
				why, stuck = nil, true
			}
		}
		if why != nil {
			if rebound {
				paneID = ""
			}
			aside := forkAsideMsg
			if a.aside != nil {
				aside = a.aside
			}
			reply(409, map[string]any{"code": "fork_unwritable", "error": aside(why), "history_id": s.putForkAside(paneID, wsID, a.fork)})
			return
		}
	}
	if err != nil && !stuck {
		reply(502, map[string]any{"error": err.Error(), "pane_id": paneID, "workspace_id": wsID})
		return
	}
	var warn []string
	if stuck {
		warn = append(warn, "agent 启动时停在了一个对话框上，请在页面里处理")
	} else if task != "" {
		native := a.resumed.session
		if a.stdin != nil && a.fresh {
			native = a.stdin.session // verify the fresh --session-id before writing to stdin too
		}
		// A fresh agent takes a few seconds before it takes input.
		for wait := time.Now().Add(20 * time.Second); ; {
			if native != "" {
				if why := s.resumedOn(ctx, a.canon, paneID, native, a.id, wait); why != "" {
					err = errors.New(why)
					break
				}
			}
			if a.born && !a.fresh {
				if why := s.resumedInputBlocked(ctx, paneID); why != "" {
					err = errors.New(why)
					break
				}
			}
			if updateThread {
				src := &forkSrc{session: a.resumed.session, cwd: a.cwd}
				if err = s.setCodexRun(ctx, src, a.launch.model, a.launch.effort, a.perm); err != nil {
					err = fmt.Errorf("未能应用所选的 Codex 设置：%w", err)
					break
				}
				rememberRun()
				updateThread = false
				continue // the RPC could take seconds: check the pane and its input once more
			}
			if a.stdin != nil {
				if !a.stdin.ready() {
					a.stdin = nil
					continue // nothing went into the pipe; recheck the session before agent.prompt
				}
				since := s.dutyNow()
				err = a.stdin.send(ctx, task)
				if err == nil {
					if note := s.claudeInputWarning(ctx, paneID, since); note != "" {
						opProved(ctx, "held")
						warn = append(warn, note)
					}
				}
				break
			}
			if a.agyInput {
				a.agyInput = false
				if attempted, why := s.agyStartupPrompt(ctx, paneID, task, &a); attempted {
					err = why
					opSent(ctx, err)
					break
				}
				continue // recheck the binding before falling back to agent.prompt
			}
			opSending(ctx)
			err = s.herdr.Prompt(ctx, paneID, task)
			opSent(ctx, err)
			var he *HerdrError
			if err == nil || opWrote(ctx) || !errors.As(err, &he) || (he.Code != "agent_not_ready" && he.Code != "agent_not_found") || time.Now().After(wait) || ctx.Err() != nil {
				break
			}
			time.Sleep(time.Second)
		}
		if err != nil {
			warn = append(warn, "已启动，但第一个任务发送失败："+err.Error())
		}
	}
	sent := task != "" && !stuck && err == nil
	// It runs: its sid is attached before started records the pane.
	res, code := a.id.answer(map[string]any{"pane_id": paneID, "workspace_id": wsID}), 200
	if started != nil {
		if note := started(paneID, sent); note != "" {
			warn = append(warn, note)
		}
	}
	if task != "" {
		res["sent"] = sent
	}
	if len(warn) > 0 {
		res["warning"], code = strings.Join(warn, "；"), 202
	}
	reply(code, res)
}

// resumedInputBlocked says why a reopened session's first task must not be
// typed in now, or "". herdr's agent.prompt can call the pane ready, and the
// paste lost, while a dialog (a hooks review) or Codex's lock on a thread
// another client holds stands in for the input box; screenAsks does not know
// the lock. Text already in the box would run on into the task. Only the
// user clears any of these: no key is pressed here.
func (s *Server) resumedInputBlocked(ctx context.Context, pane string) string {
	typed, err := s.paneInput(ctx, pane)
	if err != nil {
		return "终端停在一个对话框上，或读不到屏幕，请在页面里处理"
	}
	if typed != "" {
		return typedNote(typed)
	}
	rr, err := s.herdr.Read(ctx, pane, "visible", "text", 0)
	if err != nil {
		return "读不到终端屏幕：" + err.Error()
	}
	if strings.Contains(rr.Text, "open in another app") {
		return "这个会话在另一个应用里打开着，终端锁住了"
	}
	return ""
}

// sessionPane is a pane herdr lists here now that already runs kind's session,
// by its transcript or the session its launch named, or ""; an error when
// herdr can't list them, so nothing may start it.
func (s *Server) sessionPane(ctx context.Context, kind, session string) (string, error) {
	panes, err := s.herdr.PanesOnMachine(ctx, "")
	if err != nil {
		return "", err
	}
	titles := s.titlesFor("", ctx)
	for _, p := range panes {
		if titles[p.ID].Session == session || s.boundSessionFor(kind, p.ID) == session {
			return p.ID, nil
		}
	}
	// Just after a restart the title and binding caches can still be
	// empty. Check what Codex itself registered before taking a new writer.
	if len(panes) > 0 && kind == "codex" && s.native.ctx != nil {
		agents, _, err := s.herdr.listAgents(ctx, true, false)
		if err != nil {
			return "", err
		}
		for _, a := range agents {
			if canonicalSessionKind(deref(a.Agent)) == "codex" && a.Session != nil && sessionID(a.Session.Kind, a.Session.Value) == session {
				return a.PaneID, nil
			}
		}
	}
	return "", nil
}

// earlyLaunchReply lets launchAgent answer as soon as the pane exists: an
// NDJSON line {pane_id, workspace_id, cwd, starting: true, sid, binding} from
// the workspace-created callback (cwd: where it starts), id attached to the pane first, then the reply
// the plain call would have given, as a second line, once the agent is up and
// has its first task (or failed). Until the pane exists, a reply is the plain
// JSON with its own status.
func earlyLaunchReply(ctx context.Context, w http.ResponseWriter, id *launchSID, cwd string) (context.Context, func(int, map[string]any)) {
	streaming := false
	line := func(v map[string]any) {
		b, _ := json.Marshal(v)
		w.Write(append(b, '\n'))
		http.NewResponseController(w).Flush()
	}
	ctx = withWorkspaceCreatedCallback(ctx, func(paneID, wsID string) {
		if streaming { // a re-bind's pane comes in the final line; the one first answered is closed
			id.leave(paneID)
			return
		}
		streaming = true
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(200)
		line(id.tag(map[string]any{"pane_id": paneID, "workspace_id": wsID, "cwd": cwd, "starting": true}))
	})
	return ctx, func(code int, v map[string]any) {
		if !streaming {
			writeJSON(w, code, v)
			return
		}
		line(v)
	}
}

// openShell opens a plain terminal: a herdr workspace in cwd, no agent.
func (s *Server) openShell(w http.ResponseWriter, r *http.Request, dir, label string) {
	cwd := s.expand(dir)
	if !isDir(cwd) {
		writeJSON(w, 400, map[string]any{"error": "directory not found: " + cwd})
		return
	}
	if label == "" {
		label = filepath.Base(cwd)
		if cwd == s.home {
			label = "~"
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	wsID, paneID, err := s.herdr.CreateWorkspace(ctx, "", cwd, label, nil)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"pane_id": paneID, "workspace_id": wsID})
}

// preparePaneLaunch records pre-launch birth time, retires any previous claims
// for a reused pane ID, binds explicit session IDs (or initial prompt
// fingerprints), and pushes the same guard context to remote nodes BEFORE the
// agent process starts.
func (s *Server) preparePaneLaunch(ctx context.Context, machine, kind, paneID, name, cwd, initialPrompt string, args []string) string {
	kind = canonicalSessionKind(kind)
	s.markStarted(paneID)
	s.rememberPaneKind(paneID, kind)
	explicitSess := explicitSessionArg(kind, args)
	promptForMatch := ""
	if explicitSess != "" {
		s.rememberPaneSession(paneID, kind, explicitSess)
		if machine == "" && kind == "agy" {
			s.rememberAgySession(paneID, explicitSess)
		}
		if machine == "" {
			if p, _ := s.findTranscriptByExplicitID(kind, explicitSess); p != "" {
				claimTranscript(p, paneID)
			}
		}
	} else if p := strings.TrimSpace(initialPrompt); p != "" {
		promptForMatch = p
		s.rememberPanePrompt(paneID, p)
	}
	if name != "" {
		s.setObservedPaneName(paneID, name)
	}
	if machine == "" && name != "" && !isHubSystemName(name) {
		s.raiseWorkerPaneOOMScoreAdj(ctx, paneID, name)
	}
	if machine != "" {
		localPane, _ := split(paneID)
		s.syncRemotePaneContext(ctx, machine, nodePaneContext{
			PaneID:          localPane,
			Name:            name,
			Kind:            kind,
			Cwd:             cwd,
			Prompt:          promptForMatch,
			ExplicitSession: explicitSess,
			MarkStarted:     true,
			ExcludeSessions: s.collectRemoteExcludeSessions(machine),
		})
	}
	return explicitSess
}

type workspaceCreatedCtxKey struct{}

// withWorkspaceCreatedCallback attaches a hook invoked immediately after
// CreateWorkspace returns a pane and workspace ID, before readiness polling
// begins, so callers can persist IDs and react to concurrent stops right away.
func withWorkspaceCreatedCallback(ctx context.Context, fn func(paneID, wsID string)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, workspaceCreatedCtxKey{}, fn)
}

func notifyWorkspaceCreated(ctx context.Context, paneID, wsID string) {
	if ctx == nil || (paneID == "" && wsID == "") {
		return
	}
	if fn, ok := ctx.Value(workspaceCreatedCtxKey{}).(func(paneID, wsID string)); ok && fn != nil {
		fn(paneID, wsID)
	}
}

// startAgent creates a workspace in cwd and starts a herdr agent in its pane.
// An "agent_not_ready" error means the agent is up but sitting on a dialog.
func (s *Server) startAgent(ctx context.Context, machine, herdrKind, name, cwd, label string, args []string) (paneID, wsID string, err error) {
	return s.startAgentWithPrompt(ctx, machine, herdrKind, name, cwd, label, args, "")
}

func (s *Server) startAgentWithPrompt(ctx context.Context, machine, herdrKind, name, cwd, label string, args []string, initialPrompt string) (paneID, wsID string, err error) {
	paneID, wsID, _, err = s.startAgentWithAnchor(ctx, machine, herdrKind, name, cwd, label, args, initialPrompt, startAgentAnchor{})
	return paneID, wsID, err
}

const (
	claudeDisableAutoMemoryEnv = "CLAUDE_CODE_DISABLE_AUTO_MEMORY"
	routerAllowAutoCompactEnv  = "CALICO_ROUTER_ALLOW_AUTO_COMPACT"
)

type noAutoMemoryKey struct{}

// withoutAutoMemory marks a start of the main assistant's own (itself, its
// dream, its workers): Calico keeps their memory, so Claude Code's stays off.
// Sessions people open keep it.
func withoutAutoMemory(ctx context.Context) context.Context {
	return context.WithValue(ctx, noAutoMemoryKey{}, true)
}

// isClaudeFamilyLaunch reports whether kind resolves to the Claude CLI family.
func isClaudeFamilyLaunch(kind string) bool {
	return canonicalSessionKind(kind) == "claude"
}

// claudeWorkspaceEnv adds Calico's defaults to env, the environment of the
// shell a Claude-family agent starts in; what that shell or an engine
// override's own env sets wins.
//   - withoutAutoMemory: Claude Code's memory off, or as the hub's own
//     environment has it for a start on this machine.
//   - The main assistant itself: no auto-compaction. Calico hands it over
//     (handover, memory/), and a compaction in the middle stalls the turn and
//     drops context. CALICO_ROUTER_ALLOW_AUTO_COMPACT=1 leaves it on.
func claudeWorkspaceEnv(ctx context.Context, machine, kind, name string, env map[string]string) map[string]string {
	if !isClaudeFamilyLaunch(kind) {
		return env
	}
	add := map[string]string{}
	if ctx.Value(noAutoMemoryKey{}) != nil {
		add[claudeDisableAutoMemoryEnv] = "1"
		if v, set := os.LookupEnv(claudeDisableAutoMemoryEnv); set && machine == "" {
			add[claudeDisableAutoMemoryEnv] = v // herdr's shells may not have it
		}
	}
	if machine == "" && isManagedRouterName(name) && !parseTruthyEnv(os.Getenv(routerAllowAutoCompactEnv)) {
		add["DISABLE_AUTO_COMPACT"] = "1"
	}
	if len(add) == 0 {
		return env
	}
	maps.Copy(add, env)
	return add
}

func (s *Server) startAgentWithAnchor(ctx context.Context, machine, herdrKind, name, cwd, label string, args []string, initialPrompt string, anchor startAgentAnchor) (paneID, wsID string, rebound bool, err error) {
	if err := s.agentMissing(machine, herdrKind); err != nil {
		return "", "", false, err
	}
	if isBridgeKind(herdrKind) {
		paneID, wsID, err = s.startBridgeAgent(ctx, machine, herdrKind, name, cwd, label, args)
		return paneID, wsID, false, err
	}
	if machine == "" {
		if p := s.localStandalonePlugin(herdrKind); p != nil {
			if p.Protocol == "acp" {
				paneID, wsID, err = s.startBridgeAgent(ctx, "", p.ID, name, cwd, label, args)
				return paneID, wsID, false, err
			}
			paneID, wsID, err = s.startCustomCommandAgentWithPrompt(ctx, "", p.ID, p.toLaunchOverride(), name, cwd, label, args, initialPrompt)
			return paneID, wsID, false, err
		}
		if ov, _, ok := s.effectiveEngineOverride(herdrKind); ok {
			if herdrKind == "claude" { // a wrapper hands Claude Code its args: Calico's settings (claudeSettingsArgs) go along
				own := append([]string{ov.Command}, ov.Args...)
				var tools []string
				if anchor.born {
					if tools, err = s.claudeToolArgs(args, own...); err != nil {
						return "", "", false, err
					}
				}
				if args, err = s.claudeSettingsArgs(ctx, args, cwd, anchor.statusLine && !s.node, own...); err != nil {
					return "", "", false, err
				}
				args = append(args, tools...)
			}
			paneID, wsID, err = s.startCustomCommandAgentWithPrompt(ctx, "", herdrKind, ov, name, cwd, label, args, initialPrompt)
			return paneID, wsID, false, err
		}
	} else {
		if ov, src, ok := s.effectiveEngineOverride(herdrKind); ok && src == "settings" {
			paneID, wsID, err = s.startCustomCommandAgentWithPrompt(ctx, machine, herdrKind, ov, name, cwd, label, args, initialPrompt)
			return paneID, wsID, false, err
		}
	}
	if run := anchor.run; run != nil && run.draft.token != "" && (herdrKind == "claude" || herdrKind == "agy") {
		if p := s.takeTerminal(ctx, run); p != nil {
			return p.Pane, p.WorkspaceID, false, nil
		}
	}
	launchArgs := append([]string(nil), args...)
	if herdrKind == "claude" && !hasClaudeSessionFlag(launchArgs) {
		// Pin fresh Claude Code sessions to an explicit UUID so concurrent
		// sessions in the same directory never need heuristic matching.
		launchArgs = append(launchArgs, "--session-id", newUUIDv4())
	}
	var env map[string]string
	if anchor.fresh && machine == "" {
		launchArgs, env = s.freshNativeLaunch(ctx, herdrKind, launchArgs)
	} else if anchor.born && machine == "" && !s.node && herdrKind == "codex" {
		// Reopening a Codex thread Calico started: the shared daemon still holds
		// it, and a standalone `codex resume` is locked out ("open in another
		// app") while its prompt vanishes. Join the daemon as a fresh launch
		// does; its flags are global, so they go before the resume subcommand.
		if i := len(launchArgs) - 2; i >= 0 && launchArgs[i] == "resume" {
			remote, _ := s.freshNativeLaunch(ctx, herdrKind, nil)
			head := launchArgs[:i]
			if len(remote) != 0 && anchor.run != nil && anchor.run.resumed.picked {
				// Remote resume rejects permission flags and may ignore model
				// flags. runAgent applies all picks before the first prompt.
				anchor.run.resumed.daemon = true
				head = nil
			}
			launchArgs = slices.Concat(head, remote, launchArgs[i:])
		}
	}
	// Only a local personal launch with a binding of its own. Overrides
	// and plugins returned above; a fork must pass its own writer checks.
	run := anchor.run
	first := machine == "" && run != nil && run.userPrompt && run.born && run.id != nil && run.id.sid != "" &&
		(run.fresh || run.resumed.session != "") && run.fork == nil && run.aside == nil &&
		initialPrompt != "" && !terminalCommand(initialPrompt)
	if first && herdrKind == "agy" {
		run.agyInput = true
	}
	if machine == "" && herdrKind == "claude" {
		var in *claudeLaunchInput
		if first && claudeStdinPrompt(initialPrompt) {
			in = newClaudeLaunchInput()
			run.stdin = in
		}
		launchArgs, env, err = s.nativeClaudeLaunch(ctx, launchArgs, cwd, env, anchor.born, anchor.statusLine, in)
		if err != nil {
			return "", "", false, err
		}
	}
	if herdrKind == "codex" {
		launchArgs = withCodexNoUpdateCheck(launchArgs)
	}
	s.trustForStart(ctx, machine, herdrKind, cwd, launchArgs)
	wsID, paneID, err = s.herdr.CreateWorkspace(ctx, machine, cwd, label, claudeWorkspaceEnv(ctx, machine, herdrKind, name, env))
	if err != nil {
		return "", "", false, err
	}
	if name != "" && paneID != "" {
		s.herdr.Remember(paneID, name)
	}
	notifyWorkspaceCreated(ctx, paneID, wsID)
	if ctx.Err() != nil {
		return paneID, wsID, false, ctx.Err()
	}
	explicitSess := s.preparePaneLaunch(ctx, machine, herdrKind, paneID, name, cwd, initialPrompt, launchArgs)
	if anchor.born {
		s.herdr.SetBorn(paneID, true) // after preparePaneLaunch cleared the reused pane's
	}
	if run != nil && run.stdin != nil {
		run.id.attach(paneID)
		if !s.writesAlone(run.id, paneID) {
			return paneID, wsID, false, errors.New("会话已在其他窗口打开，消息没有发送")
		}
		run.stdin.session = explicitSess
		err = run.stdin.start(ctx, s, paneID, name, launchArgs)
		return paneID, wsID, false, err
	}
	if slices.Contains(launchArgs, codexThreadTitleArg) {
		s.watchCodexTitle(paneID, cwd) // before Codex starts: no guessing while its title is coming
	}
	// A brand-new shell needs a moment to reach its prompt; retry until herdr
	// accepts the pane or we run out of patience.
	params := map[string]any{"name": name, "kind": herdrKind, "pane_id": paneID, "timeout_ms": 60000}
	if len(launchArgs) > 0 {
		params["args"] = launchArgs
	}
	retryInterval := s.startRetryInterval
	if retryInterval <= 0 {
		retryInterval = 600 * time.Millisecond
	}
	startCtx, cancelStart := context.WithCancel(ctx)
	defer cancelStart()
	watchCtx, cancelWatch := context.WithCancel(ctx)
	var authMu sync.Mutex
	var detectedAuth *cliAuthWall
	var detectedQuota *WorkerQuotaExhaustedError
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		initDelay := s.authWatchInitialDelay
		if initDelay <= 0 {
			initDelay = 2500 * time.Millisecond
		}
		pollEvery := s.authWatchPollInterval
		if pollEvery <= 0 {
			pollEvery = 1500 * time.Millisecond
		}
		confirmWait := coldStartAuthWallConfirmDelay
		if s.authWatchPollInterval > 0 {
			confirmWait = pollEvery
		}
		timer := time.NewTimer(initDelay)
		defer timer.Stop()
		var firstRule string
		var firstAt time.Time
		quotaOpts := cliAuthDetectOptions{IgnoreSpans: []string{initialPrompt}}
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-timer.C:
			}
			rctx, rcancel := context.WithTimeout(watchCtx, 2*time.Second)
			rr, rerr := s.herdr.Read(rctx, paneID, "detection", "text", 0)
			rcancel()
			if rerr == nil {
				if wall, ok := detectCLIAuthWall(rr.Text); ok {
					rule := firstNonEmpty(wall.Rule, classifyCLIAuthRule(wall.Reason))
					now := time.Now()
					if firstRule == "" || firstRule != rule {
						firstRule = rule
						firstAt = now
					} else if now.Sub(firstAt) >= confirmWait {
						authMu.Lock()
						wcopy := wall
						detectedAuth = &wcopy
						authMu.Unlock()
						cancelStart()
						return
					}
				} else if qMsg, qReset, qOK := detectWorkerStartupQuotaScreen(rr.Text, quotaOpts); qOK {
					now := time.Now()
					if firstRule != workerHardQuotaRule {
						firstRule = workerHardQuotaRule
						firstAt = now
					} else if now.Sub(firstAt) >= confirmWait {
						authMu.Lock()
						detectedQuota = &WorkerQuotaExhaustedError{
							Kind:      herdrKind,
							Reason:    qMsg,
							ResetHint: qReset,
							Phase:     "init",
						}
						authMu.Unlock()
						cancelStart()
						return
					}
				} else {
					firstRule = ""
					firstAt = time.Time{}
				}
			}
			timer.Reset(pollEvery)
		}
	}()
	startLoop := func(loopCtx context.Context, limit time.Duration) error {
		deadline := time.Now().Add(limit)
		var callErr error
		for {
			var raw json.RawMessage
			raw, callErr = s.herdr.call(loopCtx, "agent.start", params)
			if callErr == nil && slices.Contains(launchArgs, codexThreadTitleArg) {
				// Codex may title its thread before the first message: note it now,
				// so the App's index can't list that thread twice meanwhile.
				var res struct {
					Agent struct {
						Title string `json:"terminal_title_stripped"`
					} `json:"agent"`
				}
				if json.Unmarshal(raw, &res) == nil {
					s.noteCodexTitle(paneID, cwd, res.Agent.Title)
				}
			}
			var he *HerdrError
			if callErr == nil || !errors.As(callErr, &he) || isNonRetryableAgentStartErrCode(he.Code) ||
				time.Now().After(deadline) || loopCtx.Err() != nil {
				return callErr
			}
			select {
			case <-loopCtx.Done():
				return loopCtx.Err()
			case <-time.After(retryInterval):
			}
		}
	}
	err = startLoop(startCtx, 10*time.Second)
	cancelWatch()
	<-watchDone
	authMu.Lock()
	foundAuth := detectedAuth
	foundQuota := detectedQuota
	authMu.Unlock()
	if foundAuth != nil {
		return paneID, wsID, false, &CLIAuthRequiredError{
			Kind:    herdrKind,
			Reason:  foundAuth.Reason,
			Rule:    foundAuth.Rule,
			Waiting: foundAuth.Waiting,
		}
	}
	if foundQuota != nil {
		return paneID, wsID, false, foundQuota
	}
	var he *HerdrError
	if err != nil && errors.As(err, &he) && he.Code == "agent_name_taken" {
		if rPane, rWS, ok, retryStart := s.resolveAgentNameTaken(ctx, machine, herdrKind, name, cwd, paneID, wsID, anchor, he); ok {
			if wsID != "" && wsID != rWS {
				closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
				if cerr := s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": wsID}, nil); cerr != nil && !isHerdrNotFoundErr(cerr) {
					log.Printf("startAgent %s: close unused workspace %s after re-bind: %v", name, wsID, cerr)
				}
				closeCancel()
			}
			if paneID != "" && paneID != rPane {
				s.herdr.ForgetPane(paneID)
			}
			s.herdr.Remember(rPane, name)
			notifyWorkspaceCreated(ctx, rPane, rWS)
			return rPane, rWS, true, nil
		} else if retryStart {
			delay := s.nameTakenDelay
			if delay <= 0 {
				delay = 150 * time.Millisecond
			}
			select {
			case <-ctx.Done():
				return paneID, wsID, false, ctx.Err()
			case <-time.After(delay):
			}
			err = startLoop(ctx, 3*time.Second)
		}
	}
	he = nil
	if err != nil && errors.As(err, &he) && he.Code == "agent_not_ready" && ctx.Err() == nil && s.sup == nil {
		rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
		rr, rerr := s.herdr.Read(rctx, paneID, "detection", "text", 0)
		rcancel()
		if rerr == nil {
			if wall, ok := detectCLIAuthWall(rr.Text); ok {
				return paneID, wsID, false, &CLIAuthRequiredError{
					Kind:    herdrKind,
					Reason:  wall.Reason,
					Rule:    wall.Rule,
					Waiting: wall.Waiting,
				}
			}
		}
	}
	he = nil
	if err == nil || (errors.As(err, &he) && he.Code == "agent_not_ready") {
		if machine == "" && explicitSess != "" {
			if p, _ := s.findTranscriptByExplicitID(herdrKind, explicitSess); p != "" {
				claimTranscript(p, paneID)
			}
		}
		s.herdr.Remember(paneID, name)
		if machine == "" && name != "" && !isHubSystemName(name) {
			s.raiseWorkerPaneOOMScoreAdj(ctx, paneID, name)
		}
	}
	return paneID, wsID, false, err
}

// isNonRetryableAgentStartErrCode reports whether a HerdrError code from
// `agent.start` is terminal (state handoff or deterministic argument/config
// error) and must fail fast instead of burning the 10s readiness retry loop.
func isNonRetryableAgentStartErrCode(code string) bool {
	switch code {
	case "agent_not_ready", "agent_name_taken",
		"invalid_agent_name", "unsupported_agent_kind", "invalid_agent_argument":
		return true
	default:
		return false
	}
}

func (s *Server) calicoBinFor(machine string) string {
	if machine != "" {
		if mc, err := s.herdr.machine(machine); err == nil && mc.Bin != "" {
			return mc.Bin
		}
		return "calico"
	}
	if bin := s.sup.executableBin(); bin != "" {
		return bin
	}
	bin, _ := os.Executable()
	if r, err := filepath.EvalSymlinks(bin); err == nil {
		bin = r
	}
	if bin == "" {
		return "calico"
	}
	return stableBin(bin, calicoDir())
}

func (s *Server) bridgeTranscriptDir(kind string) string {
	return filepath.Join(s.calicoDataDir(), "transcripts", kind)
}

// startCustomCommandAgent launches a built-in engine command override (such as
// a wrapper script) or a standalone TUI plugin inside a fresh Herdr pane via
// shell input, injecting `HERDR_AGENT=<detect_as>` so Herdr identifies the
// foreground process and applies the expected screen manifest.
func (s *Server) startCustomCommandAgent(ctx context.Context, machine, herdrKind string, ov EngineLaunchOverride, name, cwd, label string, args []string) (paneID, wsID string, err error) {
	return s.startCustomCommandAgentWithPrompt(ctx, machine, herdrKind, ov, name, cwd, label, args, "")
}

func (s *Server) startCustomCommandAgentWithPrompt(ctx context.Context, machine, herdrKind string, ov EngineLaunchOverride, name, cwd, label string, args []string, initialPrompt string) (paneID, wsID string, err error) {
	detectKind := customCommandDetectKind(ov, herdrKind)
	trustKind := herdrKind
	if !strings.EqualFold(detectKind, "none") && detectKind != "" {
		trustKind = detectKind
	}
	launchArgs := append([]string(nil), args...)
	// A command that is Claude Code itself (after env), by the test a pane's process gets, takes Calico's
	// settings unless it brings its own (a wrapper of another name may not take --settings); a claude
	// override's args carry them already.
	if cmd := append([]string{ov.Command}, ov.Args...); machine == "" && matchesNativeAgentProcess("claude", PaneProcess{Argv: cmd}) {
		if launchArgs, err = s.claudeSettingsArgs(ctx, launchArgs, cwd, false, cmd...); err != nil {
			return "", "", err
		}
	}
	isCodexTarget := (herdrKind == "codex" && !strings.EqualFold(detectKind, "none")) || strings.EqualFold(detectKind, "codex")
	if isCodexTarget && !hasCodexConfigKey(ov.Args, codexNoUpdateCheckKey) {
		launchArgs = withCodexNoUpdateCheck(launchArgs)
	}
	s.trustForStart(ctx, machine, trustKind, cwd, launchArgs)

	wsID, paneID, err = s.herdr.CreateWorkspace(ctx, machine, cwd, label, claudeWorkspaceEnv(ctx, machine, detectKind, name, nil))
	if err != nil {
		return "", "", err
	}
	if name != "" && paneID != "" {
		s.herdr.Remember(paneID, name)
	}
	notifyWorkspaceCreated(ctx, paneID, wsID)
	if ctx.Err() != nil {
		return paneID, wsID, ctx.Err()
	}
	explicitSess := s.preparePaneLaunch(ctx, machine, trustKind, paneID, name, cwd, initialPrompt, launchArgs)
	s.markCustomCommandPane(paneID)

	targetHome := s.home
	if machine != "" {
		if mc, merr := s.herdr.machine(machine); merr == nil && mc.Home != "" {
			targetHome = mc.Home
		} else {
			targetHome = ""
		}
	}
	cmdLine := buildCustomCommandLine(ov, herdrKind, launchArgs, targetHome)

	// Wait briefly for the shell PTY to initialize, then submit the launch command.
	select {
	case <-ctx.Done():
		return paneID, wsID, ctx.Err()
	case <-time.After(150 * time.Millisecond):
	}
	sendErr := s.herdr.Call(ctx, "pane.send_input", map[string]any{
		"pane_id": paneID,
		"text":    cmdLine,
		"keys":    []string{"Enter"},
	}, nil)
	if sendErr != nil {
		if e1 := s.herdr.Call(ctx, "pane.send_text", map[string]any{"pane_id": paneID, "text": cmdLine}, nil); e1 != nil {
			return paneID, wsID, e1
		}
		if e2 := s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": paneID, "keys": []string{"enter"}}, nil); e2 != nil {
			return paneID, wsID, e2
		}
	}

	expectDetect := !strings.EqualFold(detectKind, "none")
	finish := func(blocked bool) (string, string, error) {
		_ = s.herdr.Call(ctx, "agent.rename", map[string]any{"target": paneID, "name": name}, nil)
		if machine == "" && explicitSess != "" {
			if p, _ := s.findTranscriptByExplicitID(trustKind, explicitSess); p != "" {
				claimTranscript(p, paneID)
			}
		}
		s.herdr.Remember(paneID, name)
		if machine == "" && name != "" && !isHubSystemName(name) {
			s.raiseWorkerPaneOOMScoreAdj(ctx, paneID, name)
		}
		if blocked {
			return paneID, wsID, &HerdrError{Code: "agent_not_ready", Message: herdrKind + " custom command blocked on startup"}
		}
		return paneID, wsID, nil
	}

	readyTimeout := s.customCommandReadyTimeout
	if readyTimeout <= 0 {
		readyTimeout = 60 * time.Second
	}
	pollInterval := s.customCommandPollInterval
	if pollInterval <= 0 {
		pollInterval = 250 * time.Millisecond
	}
	deadline := time.Now().Add(readyTimeout)
	for poll := 0; ; poll++ {
		var info struct {
			Agent struct {
				Agent         *string `json:"agent"`
				Status        string  `json:"agent_status"`
				Ready         bool    `json:"interactive_ready"`
				LaunchPending bool    `json:"launch_pending"`
			} `json:"agent"`
		}
		if callErr := s.herdr.Call(ctx, "agent.get", map[string]any{"target": paneID}, &info); callErr == nil &&
			info.Agent.Agent != nil && *info.Agent.Agent != "" {
			got := *info.Agent.Agent
			if !expectDetect || got == detectKind || got == herdrKind {
				if info.Agent.Status == "blocked" {
					return finish(true)
				}
				if got == "codex" || detectKind == "codex" {
					if info.Agent.Ready || (!info.Agent.LaunchPending && (info.Agent.Status == "idle" || info.Agent.Status == "done")) {
						return finish(false)
					}
				} else {
					return finish(false)
				}
			}
		}
		if poll > 0 && poll%6 == 0 {
			if rr, rerr := s.herdr.Read(ctx, paneID, "recent_unwrapped", "text", 20); rerr == nil {
				if why := isCustomCommandFatalLine(rr.Text); why != "" {
					return paneID, wsID, errors.New(why)
				}
				if wall, ok := detectCLIAuthWall(rr.Text); ok {
					return paneID, wsID, &CLIAuthRequiredError{
						Kind:    herdrKind,
						Reason:  wall.Reason,
						Rule:    wall.Rule,
						Waiting: wall.Waiting,
					}
				}
				if qMsg, qReset, ok := detectWorkerStartupQuotaScreen(rr.Text, cliAuthDetectOptions{IgnoreSpans: []string{initialPrompt}}); ok {
					return paneID, wsID, &WorkerQuotaExhaustedError{
						Kind:      herdrKind,
						Reason:    qMsg,
						ResetHint: qReset,
						Phase:     "init",
					}
				}
			}
			// Standalone custom TUI without a Herdr detection hint: settle after ~1.5s if no shell error appeared.
			if !expectDetect && poll >= 6 {
				return finish(false)
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			if !time.Now().After(deadline) && errors.Is(ctx.Err(), context.Canceled) {
				return paneID, wsID, ctx.Err()
			}
			return paneID, wsID, s.customCommandTimeoutErr(ctx, paneID, herdrKind, readyTimeout)
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return paneID, wsID, s.customCommandTimeoutErr(ctx, paneID, herdrKind, readyTimeout)
			}
			return paneID, wsID, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

func (s *Server) customCommandTimeoutErr(ctx context.Context, paneID, herdrKind string, timeout time.Duration) error {
	rctx := ctx
	var cancel context.CancelFunc
	if rctx == nil || rctx.Err() != nil {
		rctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
	}
	if rr, rerr := s.herdr.Read(rctx, paneID, "recent_unwrapped", "text", 20); rerr == nil {
		if why := isCustomCommandFatalLine(rr.Text); why != "" {
			return errors.New(why)
		}
		if wall, ok := detectCLIAuthWall(rr.Text); ok {
			return &CLIAuthRequiredError{
				Kind:    herdrKind,
				Reason:  wall.Reason,
				Rule:    wall.Rule,
				Waiting: wall.Waiting,
			}
		}
		if qMsg, qReset, ok := detectWorkerStartupQuotaScreen(rr.Text, cliAuthDetectOptions{}); ok {
			return &WorkerQuotaExhaustedError{
				Kind:      herdrKind,
				Reason:    qMsg,
				ResetHint: qReset,
				Phase:     "init",
			}
		}
		if why := deathReason(rr.Text); why != "" {
			return errors.New(why)
		}
	}
	durLabel := timeout.String()
	if timeout >= time.Second && timeout%time.Second == 0 {
		durLabel = fmt.Sprintf("%ds", int(timeout/time.Second))
	}
	return fmt.Errorf("%s custom command did not become ready in time (%s)", herdrKind, durLabel)
}

// startBridgeAgent starts `calico _bridge <kind>` inside a fresh Herdr pane
// without modifying Herdr's built-in agent kinds. The bridge drives the agent's
// ACP stdio server and reports lifecycle state back to Herdr via
// `pane.report_agent`.
func (s *Server) startBridgeAgent(ctx context.Context, machine, kind, name, cwd, label string, args []string) (paneID, wsID string, err error) {
	wsID, paneID, err = s.herdr.CreateWorkspace(ctx, machine, cwd, label, nil)
	if err != nil {
		return "", "", err
	}
	if name != "" && paneID != "" {
		s.herdr.Remember(paneID, name)
	}
	notifyWorkspaceCreated(ctx, paneID, wsID)
	if ctx.Err() != nil {
		return paneID, wsID, ctx.Err()
	}
	s.preparePaneLaunch(ctx, machine, kind, paneID, name, cwd, "", args)
	cmdArgs := []string{s.calicoBinFor(machine), "_bridge", kind, "--name", name}
	if machine == "" {
		if dir := s.bridgeTranscriptDir(kind); dir != "" {
			if home := filepath.Dir(filepath.Dir(dir)); home != "" {
				cmdArgs = append(cmdArgs, "--calico-home", home)
			}
		}
	}
	cmdArgs = append(cmdArgs, args...)
	quoted := make([]string, len(cmdArgs))
	for i, a := range cmdArgs {
		quoted[i] = shellQuote(a)
	}
	cmdLine := strings.Join(quoted, " ")

	// Wait briefly for the shell PTY to initialize, then launch the bridge.
	select {
	case <-ctx.Done():
		return paneID, wsID, ctx.Err()
	case <-time.After(150 * time.Millisecond):
	}
	sendErr := s.herdr.Call(ctx, "pane.send_input", map[string]any{
		"pane_id": paneID,
		"text":    cmdLine,
		"keys":    []string{"Enter"},
	}, nil)
	if sendErr != nil {
		if e1 := s.herdr.Call(ctx, "pane.send_text", map[string]any{"pane_id": paneID, "text": cmdLine}, nil); e1 != nil {
			return paneID, wsID, e1
		}
		if e2 := s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": paneID, "keys": []string{"enter"}}, nil); e2 != nil {
			return paneID, wsID, e2
		}
	}

	fatalPrefix := "[" + kind + "-bridge] fatal:"
	deadline := time.Now().Add(45 * time.Second)
	for poll := 0; ; poll++ {
		var info struct {
			Agent struct {
				Agent  *string `json:"agent"`
				Status string  `json:"agent_status"`
			} `json:"agent"`
		}
		if callErr := s.herdr.Call(ctx, "agent.get", map[string]any{"target": paneID}, &info); callErr == nil &&
			info.Agent.Agent != nil && *info.Agent.Agent == kind {
			_ = s.herdr.Call(ctx, "agent.rename", map[string]any{"target": paneID, "name": name}, nil)
			s.herdr.Remember(paneID, name)
			if machine == "" && name != "" && !isHubSystemName(name) {
				s.raiseWorkerPaneOOMScoreAdj(ctx, paneID, name)
			}
			if info.Agent.Status == "blocked" {
				return paneID, wsID, &HerdrError{Code: "agent_not_ready", Message: kind + " agent blocked on startup"}
			}
			return paneID, wsID, nil
		}
		if poll > 0 && poll%6 == 0 {
			if rr, rerr := s.herdr.Read(ctx, paneID, "recent_unwrapped", "text", 20); rerr == nil {
				for _, l := range strings.Split(rr.Text, "\n") {
					if i := strings.Index(l, fatalPrefix); i >= 0 {
						fatalLine := strings.TrimSpace(l[i:])
						if hardQuotaLineMatches(fatalLine) && !transientRateBurstRe.MatchString(fatalLine) {
							return paneID, wsID, &WorkerQuotaExhaustedError{
								Kind:      kind,
								Reason:    clip(fatalLine, 200),
								ResetHint: extractQuotaResetHint(fatalLine),
								Phase:     "init",
							}
						}
						return paneID, wsID, errors.New(fatalLine)
					}
				}
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			if rr, rerr := s.herdr.Read(ctx, paneID, "recent_unwrapped", "text", 20); rerr == nil {
				if why := deathReason(rr.Text); why != "" {
					return paneID, wsID, errors.New(why)
				}
			}
			return paneID, wsID, errors.New(kind + " bridge did not become ready in time")
		}
		select {
		case <-ctx.Done():
			return paneID, wsID, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (s *Server) closeWorkspace(w http.ResponseWriter, r *http.Request) {
	if err := s.herdr.Call(r.Context(), "workspace.close", map[string]any{"workspace_id": r.PathValue("id")}, nil); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- helpers

func (s *Server) expand(p string) string { return expandIn(s.home, p) }

// expandIn resolves "~", "~/x" and relative paths against a home directory.
// It uses "/" so it works for paths on another (Unix) machine too.
func expandIn(home, p string) string {
	p = strings.TrimSpace(p)
	switch {
	case p == "" || p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return path.Join(home, p[2:])
	case !strings.HasPrefix(p, "/"):
		return path.Join(home, p)
	}
	return path.Clean(p)
}

func (s *Server) tilde(p string) string {
	if p == s.home {
		return "~"
	}
	if strings.HasPrefix(p, s.home+"/") {
		return "~" + p[len(s.home):]
	}
	return p
}

func isDir(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

// ensureWorkerDirLocal guarantees that a worker's target cwd exists locally by
// running mkdir -p when missing. If creation fails (e.g. permission denied,
// read-only root, or an existing regular file at that path), it falls back to
// home (~) with a clear explanation instead of failing the spawn.
func ensureWorkerDirLocal(dir, home string) (resolved string, created bool, fallbackNote string, err error) {
	dir = strings.TrimSpace(dir)
	home = strings.TrimSpace(home)
	if strings.ContainsRune(dir, 0) {
		return "", false, "", fmt.Errorf("invalid directory path")
	}
	if dir == "" {
		dir = home
	}
	if dir == "" {
		return "", false, "", errors.New("directory path is empty")
	}
	if isDir(dir) {
		return dir, false, "", nil
	}
	mkErr := os.MkdirAll(dir, 0o755)
	if mkErr == nil && isDir(dir) {
		return dir, true, "", nil
	}
	if mkErr == nil {
		mkErr = errors.New("path is not a directory")
	}
	if home != "" && dir != home && isDir(home) {
		note := fmt.Sprintf("目录 %s 不存在且无法自动创建（%v），已回退到家目录 %s", dir, mkErr, home)
		return home, false, note, nil
	}
	return "", false, "", fmt.Errorf("directory %s does not exist and could not be created: %w", dir, mkErr)
}

func isMissingDirErr(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "directory not found") ||
		strings.Contains(low, "does not exist") ||
		strings.Contains(low, "no such file or directory") ||
		strings.Contains(low, "not a directory") ||
		strings.Contains(low, "invalid cwd") ||
		strings.Contains(low, "enoent")
}

func (s *Server) handleNodeEnsureDir(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if !decode(w, r, &body) {
		return
	}
	dir := s.expand(body.Path)
	resolved, created, fallbackNote, err := ensureWorkerDirLocal(dir, s.home)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{
		"cwd":           resolved,
		"created":       created,
		"fallback":      fallbackNote != "",
		"fallback_note": fallbackNote,
	})
}

func (s *Server) ensureRemoteDir(ctx context.Context, machine, dir string) (resolved string, created bool, fallbackNote string, handled bool) {
	if s == nil || s.herdr == nil || machine == "" {
		return dir, false, "", false
	}
	client, err := s.herdr.Client(machine)
	if err != nil || client == nil {
		return dir, false, "", false
	}
	payload, err := json.Marshal(map[string]string{"path": dir})
	if err != nil {
		return dir, false, "", false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://node/api/node/ensure-dir", bytes.NewReader(payload))
	if err != nil {
		return dir, false, "", false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return dir, false, "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return dir, false, "", false
	}
	var out struct {
		Cwd          string `json:"cwd"`
		Created      bool   `json:"created"`
		Fallback     bool   `json:"fallback"`
		FallbackNote string `json:"fallback_note"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil || strings.TrimSpace(out.Cwd) == "" {
		return dir, false, "", false
	}
	return out.Cwd, out.Created, out.FallbackNote, true
}

func init() {
	_ = mime.AddExtensionType(".woff2", "font/woff2")
	_ = mime.AddExtensionType(".png", "image/png")
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

type staticAsset struct {
	body        []byte // set where it is not the embedded file as is
	size        int
	gzip, br    func() []byte // compressed once per encoding, nil where unavailable
	hash        string
	contentType string
}

// hubManifestNames returns the PWA manifest name and <=16-rune short_name.
// Without an explicit alias (or duplicating "Calico"), both remain "Calico".
func hubManifestNames(alias string) (name, shortName string) {
	a := stripControlChars(alias)
	if a == "" || strings.EqualFold(a, "Calico") {
		return "Calico", "Calico"
	}
	low := strings.ToLower(a)
	if strings.HasPrefix(low, "calico · ") || strings.HasPrefix(low, "calico·") || strings.HasPrefix(low, "calico - ") {
		name = a
	} else {
		name = "Calico · " + a
	}
	if rs := []rune(name); len(rs) > 16 {
		return name, strings.TrimRight(string(rs[:15]), " ·-") + "…"
	}
	return name, name
}

func (s *Server) serveDynamicManifest(w http.ResponseWriter, r *http.Request) bool {
	if s == nil || s.herdr == nil {
		return false
	}
	name, shortName := hubManifestNames(s.herdr.MachineAlias(""))
	if name == "Calico" && shortName == "Calico" {
		return false
	}
	baseBytes, err := fs.ReadFile(s.web, "manifest.webmanifest")
	if err != nil {
		return false
	}
	var doc map[string]any
	if err := json.Unmarshal(baseBytes, &doc); err != nil || doc == nil {
		return false
	}
	doc["name"], doc["short_name"] = name, shortName
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return false
	}
	out = append(out, '\n')
	sum := sha256.Sum256(out)
	base := hex.EncodeToString(sum[:8])
	w.Header().Add("Vary", "Accept-Encoding")
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "no-cache")
	var body []byte
	tag := `"` + base + `"`
	useGzip := r.Header.Get("Range") == "" && acceptsGzip(r)
	if useGzip {
		var buf bytes.Buffer
		if zw, zerr := gzip.NewWriterLevel(&buf, gzip.BestCompression); zerr == nil {
			if _, werr := zw.Write(out); werr == nil {
				if cerr := zw.Close(); cerr == nil && buf.Len() > 0 && buf.Len() < len(out) {
					body = buf.Bytes()
					tag = `"` + base + `-gz"`
				}
			}
		}
	}
	if len(body) == 0 {
		useGzip = false
		body = out
	}
	w.Header().Set("ETag", tag)
	if etagMatches(r, tag) {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	if useGzip {
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
	return true
}

func isCompressibleStatic(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".html", ".js", ".css", ".svg", ".webmanifest":
		return true
	}
	return false
}

func acceptsGzip(r *http.Request) bool {
	return encodingWeight(r, "gzip", 0) > 0
}

func encodingWeight(r *http.Request, coding string, absent float64) float64 {
	for _, line := range r.Header.Values("Accept-Encoding") {
		for part := range strings.SplitSeq(line, ",") {
			name, params, _ := strings.Cut(part, ";")
			if !strings.EqualFold(strings.TrimSpace(name), coding) {
				continue
			}
			for param := range strings.SplitSeq(params, ";") {
				key, value, _ := strings.Cut(param, "=")
				if strings.EqualFold(strings.TrimSpace(key), "q") {
					if q, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && q >= 0 && q <= 1 {
						return q
					}
					return 0
				}
			}
			return 1
		}
	}
	return absent
}

// A missing identity is the fallback unless *;q=0 excludes it. A range
// addresses the original bytes. Each representation has its own ETag.
func (a *staticAsset) representation(r *http.Request) (tag, coding string, data []byte) {
	star := encodingWeight(r, "*", -1)
	raw := encodingWeight(r, "identity", -1)
	if raw < 0 && star == 0 {
		raw = 0
	}
	if a.gzip != nil && r.Header.Get("Range") == "" {
		gz := encodingWeight(r, "gzip", star)
		br := encodingWeight(r, "br", star)
		if a.br != nil && br > 0 && br >= max(gz, raw) {
			if b := a.br(); len(b) > 0 && (len(b) < a.size || raw == 0) {
				return `"` + a.hash + `-br"`, "br", b
			}
		}
		if gz > 0 && gz >= raw {
			if b := a.gzip(); len(b) > 0 && (len(b) < a.size || raw == 0) {
				return `"` + a.hash + `-gz"`, "gzip", b
			}
		}
	}
	if raw == 0 {
		return "", "", nil
	}
	return `"` + a.hash + `"`, "", nil
}

func compressStatic(src []byte, coding string) func() []byte {
	return sync.OnceValue(func() []byte {
		var buf bytes.Buffer
		var z io.WriteCloser
		if coding == "br" {
			z = brotli.NewWriter(&buf)
		} else {
			z, _ = gzip.NewWriterLevel(&buf, gzip.BestCompression)
		}
		if _, err := z.Write(src); err != nil || z.Close() != nil {
			return nil
		}
		return buf.Bytes()
	})
}

// Precompute only the files a cold page waits on, off the Hub startup path.
// An arriving request and the warmup share both the read and the compression.
func (s *Server) warmStatic() {
	var wg sync.WaitGroup
	for _, p := range []string{"app.js", "app.css", "i18n.js", "cache.js", "index.html"} {
		wg.Go(func() {
			if a := s.staticAsset(p); a != nil {
				a.br()
				a.gzip()
			}
		})
	}
	wg.Wait()
}

func (s *Server) staticAsset(p string) *staticAsset {
	key := struct {
		path      string
		customCSS bool
	}{p, p == "index.html" && s.hasCustomCSS()}
	load, ok := s.assets.Load(key)
	if !ok {
		load, _ = s.assets.LoadOrStore(key, sync.OnceValue(func() *staticAsset {
			b, err := web.ReadServed(s.web, p)
			if err != nil {
				s.assets.Delete(key) // never retain arbitrary missing paths
				return nil
			}
			if key.customCSS { // last in the head: the user's rules win
				b = bytes.Replace(b, []byte("</head>"), []byte(`<link rel="stylesheet" href="/`+customCSSFileName+`">`+"\n</head>"), 1)
			}
			a := &staticAsset{size: len(b), hash: web.AssetContentHash(b), contentType: mime.TypeByExtension(path.Ext(p))}
			if a.contentType == "" {
				a.contentType = http.DetectContentType(b)
			}
			if key.customCSS || web.Minifies(p) { // not as s.web has it
				a.body = b
			}
			if isCompressibleStatic(p) {
				a.gzip = compressStatic(b, "gzip")
				if !strings.HasPrefix(p, "vendor/") { // avoid Brotli on a large, cold vendor script
					a.br = compressStatic(b, "br")
				}
			}
			return a
		}))
	}
	return load.(func() *staticAsset)()
}

func (s *Server) static() http.Handler {
	if s.web == nil {
		return http.NotFoundHandler()
	}
	files := http.FileServerFS(s.web)
	// Building the version assembles every script. Keep it off the Routes startup path.
	versions := sync.OnceValue(func() web.AssetVersions { return web.Versions(s.web) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		if p == "manifest.webmanifest" && s.serveDynamicManifest(w, r) {
			return
		}
		if a := s.staticAsset(p); a != nil {
			qv := r.URL.Query().Get("v")
			versioned := qv != "" && (qv == a.hash || qv == versions().For(p) || qv == versions().Build)
			// A page left open over an update must not run a part of itself from another build.
			if strings.HasPrefix(p, "app-") && strings.HasSuffix(p, ".js") && qv != "" && !versioned {
				w.Header().Set("Cache-Control", "no-store")
				http.NotFound(w, r)
				return
			}
			tag, coding, data := a.representation(r)
			if a.gzip != nil || tag == "" {
				w.Header().Add("Vary", "Accept-Encoding")
			}
			if tag == "" {
				w.WriteHeader(http.StatusNotAcceptable)
				return
			}
			w.Header().Set("ETag", tag)
			isVersionedImmutable := p != "index.html" && p != "manifest.webmanifest" && versioned
			if strings.HasPrefix(p, "vendor/katex/fonts/") || isVersionedImmutable {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			if etagMatches(r, tag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			if coding != "" {
				w.Header().Set("Content-Encoding", coding)
				w.Header().Set("Content-Type", a.contentType)
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = w.Write(data)
				}
				return
			}
			if a.body != nil {
				http.ServeContent(w, r, p, time.Time{}, bytes.NewReader(a.body))
				return
			}
		}
		files.ServeHTTP(w, r)
	})
}

// crossSite reports a request made by a page from another origin: another
// hub's web app showing this hub's sessions.
func crossSite(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" || o == "null" {
		return false
	}
	u, err := url.Parse(o)
	return err != nil || u.Host != r.Host
}

// cors lets another hub's page (the browser shows several hubs in one
// sidebar) call this hub's API. Such calls carry the token themselves. No
// Access-Control-Allow-Credentials: a page asking to send our cookie fails
// the preflight, so allowing any origin hands nothing to a page that doesn't
// already hold a token.
func cors(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if crossSite(r) && strings.HasPrefix(r.URL.Path, "/api/") {
			hd := w.Header()
			hd.Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
			hd.Add("Vary", "Origin")
			hd.Set("Access-Control-Expose-Headers", "X-Calico-Web, X-Calico-Auth, X-File-Kind, X-File-Size, X-File-Path, X-File-Thumb, X-Thumb-Mime, X-Image-Width, X-Image-Height, X-Calico-Resolved-Path, Content-Disposition, Content-Range, Accept-Ranges")
			if r.Method == http.MethodOptions {
				hd.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PATCH, DELETE")
				hd.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Range")
				hd.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		frame := "DENY"
		if r.URL.Path == "/" {
			q := r.URL.Query()
			if q.Get("side") == "1" || q.Get("split") == "1" {
				frame = "SAMEORIGIN" // Calico embeds its own side chats and split sessions.
			}
		}
		w.Header().Set("X-Frame-Options", frame)
		h.ServeHTTP(w, r)
	})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeJSON(w, 400, map[string]any{"error": "invalid JSON body"})
		return false
	}
	return true
}

func fail(w http.ResponseWriter, err error) {
	code := 502
	var he *HerdrError
	if errors.As(err, &he) {
		code = 409
		if strings.Contains(he.Code, "not_found") {
			code = 404
		}
	}
	writeJSON(w, code, map[string]any{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

type sseWriter struct {
	w http.ResponseWriter
	f http.Flusher
}

func newSSE(w http.ResponseWriter) (*sseWriter, bool) {
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return nil, false
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	f.Flush()
	return &sseWriter{w, f}, true
}

func (s *sseWriter) send(event string, data []byte) error {
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	s.f.Flush()
	return nil
}

func (s *sseWriter) sendWithID(id, event string, data []byte) error {
	if id == "" {
		return s.send(event, data)
	}
	if _, err := fmt.Fprintf(s.w, "id: %s\nevent: %s\ndata: %s\n\n", id, event, data); err != nil {
		return err
	}
	s.f.Flush()
	return nil
}

func (s *sseWriter) comment() { fmt.Fprint(s.w, "event: ping\ndata: {}\n\n"); s.f.Flush() }
