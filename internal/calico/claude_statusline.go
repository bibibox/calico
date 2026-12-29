package calico

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Claude Code's own context report, for the sessions Calico starts from the
// web. Claude hands its status line command a JSON description of the session
// after each turn; the command Calico gives it (`calico _statusline <dir>`)
// keeps the context part in <dir>/<session>.json and draws nothing, and the
// chat stream shows that beside the composer while it describes the turn the
// log last recorded.

// statusLineSnap is what a session's status line last reported: Claude's own
// share of the context in use (of a limit it doesn't name), the input tokens
// it counts, and the model's capacity.
type statusLineSnap struct {
	Used     int      `json:"used"`               // context_window.total_input_tokens
	Pct      *float64 `json:"pct"`                // context_window.used_percentage; nil: none
	Capacity int      `json:"capacity,omitempty"` // context_window.context_window_size
}

const (
	statusLineMaxInput = 256 << 10
	// statusLineWait: how long Claude's report of the previous turn may stand
	// while its report of the turn the log already has is on its way (~300ms).
	statusLineWait = 3 * time.Second
)

func (s *Server) statusLineDir() string {
	return filepath.Join(s.calicoDataDir(), "claude-context")
}

// claudeSessionHooks keep HERDR_ENV out of the session's tools (CLAUDE_ENV_FILE
// is sourced before each Bash command): herdr's SessionStart hook reports a
// session as its pane's only with it, so a `claude -p` the session runs can't
// take over the pane. The session's own hooks still see it.
var claudeSessionHooks = map[string]any{"SessionStart": []any{map[string]any{"hooks": []any{map[string]string{
	"type": "command", "command": `[ -n "$CLAUDE_ENV_FILE" ] && echo 'unset HERDR_ENV' >> "$CLAUDE_ENV_FILE" || true`,
}}}}}

// claudeSettingsArgs gives a Claude Code launch on this machine Calico's own
// settings, for this process only: claudeSessionHooks and the hooks that tell
// this Hub of its rounds and put its requests for leave to it
// (claudeHubHooks); when statusLine,
// Calico's status line, unless the user's or the project's settings draw one
// (Orca's own hook counts as none: it draws only inside Orca); and for a model
// that carries its Magpie, the model alone and that Magpie (magpieLaunch). A
// launch bringing settings of its own (--settings in args, or in fixed: a
// wrapper's own command and args ahead of them, read past an env as
// unwrapEnvArgv does) is left as it is, without the hooks too, and can't take a Magpie.
// Settings with a gateway hold its credential: they go in a file only this
// user reads, named by its content.
func (s *Server) claudeSettingsArgs(ctx context.Context, args []string, cwd string, statusLine bool, fixed ...string) ([]string, error) {
	isSettings := func(a string) bool { return a == "--settings" || strings.HasPrefix(a, "--settings=") }
	own, at := slices.ContainsFunc(unwrapEnvArgv(fixed), isSettings) || slices.ContainsFunc(args, isSettings), -1
	for i, a := range args {
		if a == "--model" && i+1 < len(args) {
			at = i + 1
		}
	}
	var env map[string]string
	if at >= 0 {
		model, magpie, err := s.magpieLaunch(ctx, args[at])
		if err != nil {
			return nil, err
		}
		if magpie != nil {
			if own {
				return nil, fmt.Errorf("模型 %s 要经 Magpie 启动，这次启动却带着自己的设置", args[at])
			}
			args, env = slices.Clone(args), magpie
			args[at] = model
		}
	}
	if own {
		return args, nil
	}
	hooks := maps.Clone(claudeSessionHooks)
	if ctx.Value(waitClaudeToolsKey{}) != nil {
		wait := map[string]any{"type": "command", "timeout": 2, "command": "exec " + shellQuote(s.calicoBinFor("")) + " _tools wait"}
		hooks["SessionStart"] = append(slices.Clone(hooks["SessionStart"].([]any)),
			map[string]any{"matcher": "startup|resume", "hooks": []any{wait}})
	}
	if !s.node { // a node's Hub reads its dialogs off their screen; one started to ask nothing (bypassArgs) has them answered there
		maps.Copy(hooks, s.claudeHubHooks(!slices.Contains(append(slices.Clone(args), fixed...), "--dangerously-skip-permissions")))
	}
	settings := map[string]any{"hooks": hooks}
	if statusLine && !s.drawsStatusLine(cwd) {
		cmd := shellQuote(s.calicoBinFor("")) + " _statusline " + shellQuote(s.statusLineDir())
		settings["statusLine"] = map[string]string{"type": "command", "command": cmd}
	}
	if env != nil {
		settings["env"] = env
	}
	b, _ := json.Marshal(settings)
	if env == nil {
		return append(args, "--settings", string(b)), nil
	}
	path := filepath.Join(s.calicoDataDir(), "claude-settings", fmt.Sprintf("%x", sha256.Sum256(b))[:16]+".json")
	if err := writeFileAtomic(path, b, 0o600); err != nil {
		return nil, fmt.Errorf("没能写下 Magpie 的启动设置：%w", err)
	}
	return append(args, "--settings", path), nil
}

// drawsStatusLine: the user's or cwd's project's Claude settings draw a status line of their own.
func (s *Server) drawsStatusLine(cwd string) bool {
	for _, cfg := range []claudeSettings{
		s.readClaudeSettings(),
		readClaudeSettingsValue(filepath.Join(cwd, ".claude", "settings.json"), cwd, s.home),
		readClaudeSettingsValue(filepath.Join(cwd, ".claude", "settings.local.json"), cwd, s.home),
	} {
		if sl := cfg.StatusLine; sl != nil &&
			!(strings.Contains(sl.Command, ".orca/agent-hooks/claude-statusline.sh") && strings.Contains(sl.Command, "ORCA_PANE_KEY")) {
			return true
		}
	}
	return false
}

// runStatusLine is `calico _statusline <dir>`: it keeps the context part of
// the session Claude describes on stdin and prints nothing. Anything short of
// a usable report (an empty session, no percentage) leaves the last one.
func runStatusLine(args []string, stdin io.Reader) {
	if len(args) != 1 || !filepath.IsAbs(args[0]) {
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(stdin, statusLineMaxInput))
	var in struct {
		Session string `json:"session_id"`
		Ctx     *struct {
			Used     int      `json:"total_input_tokens"`
			Pct      *float64 `json:"used_percentage"`
			Capacity int      `json:"context_window_size"`
		} `json:"context_window"`
	}
	if json.Unmarshal(raw, &in) != nil || len(in.Session) != 36 || !uuidRe.MatchString(in.Session) ||
		in.Ctx == nil || in.Ctx.Used <= 0 || in.Ctx.Pct == nil || *in.Ctx.Pct < 0 {
		return
	}
	b, _ := json.Marshal(statusLineSnap{Used: in.Ctx.Used, Pct: in.Ctx.Pct, Capacity: max(in.Ctx.Capacity, 0)})
	_ = writeFileAtomic0600(filepath.Join(args[0], in.Session+".json"), b)
}

// statusLineCtx follows, for one chat stream, the status-line report of the
// Claude session it shows. A report counts while its input equals the log's
// latest (Claude reports a turn ~300ms after logging it, and on a resume may
// report first), only when this pane's run wrote it, not an earlier run of a
// resumed session, and only when written after the latest compaction. The
// file is looked at when the log's input changes, else once per slow poll,
// and read only when it changed: the same input may get a new share later.
type statusLineCtx struct {
	path  string
	since time.Time // the pane's birth
	mod   time.Time // the file's mtime when last read
	snap  statusLineSnap
	next  time.Time // when to look at the file again
	input int       // the log's latest input, and
	until time.Time // until when the previous turn's report may stand
}

// statusLineFor is the report of a self-built Claude pane's session, or nil.
func (s *Server) statusLineFor(pane string, tr *transcript) *statusLineCtx {
	since := s.herdr.BornAt(pane)
	sess := strings.TrimSuffix(filepath.Base(tr.path), ".jsonl")
	if s.node || tr.format != "claude" || since.IsZero() || len(sess) != 36 || !uuidRe.MatchString(sess) {
		return nil
	}
	return &statusLineCtx{path: filepath.Join(s.statusLineDir(), sess+".json"), since: since}
}

// report is c in Claude's own figures once its report matches the log's latest
// input. Until then, hold says to keep last, Claude's report of the previous
// turn, a moment longer rather than flip to the log's figure and back; never
// across a compaction.
func (sl *statusLineCtx) report(c ctxReport, input int, last ctxReport, now time.Time) (_ ctxReport, hold bool) {
	if input <= 0 {
		return c, false
	}
	if input != sl.input {
		sl.input, sl.until, sl.next = input, now.Add(statusLineWait), time.Time{}
	}
	if !now.Before(sl.next) {
		sl.next = now.Add(streamChatSlowInterval)
		sl.read()
	}
	if sl.snap.Pct != nil && sl.snap.Used == input && sl.mod.UnixMilli() >= c.CompactedAt {
		return ctxReport{Used: input, CompactedAt: c.CompactedAt, Native: true, Pct: *sl.snap.Pct, Capacity: sl.snap.Capacity}, false
	}
	return c, last.Native && last.CompactedAt == c.CompactedAt && now.Before(sl.until)
}

// read loads the report when its file changed. One missing, invalid, or
// written before this run is none.
func (sl *statusLineCtx) read() {
	fi, err := os.Stat(sl.path)
	if err != nil {
		sl.mod, sl.snap = time.Time{}, statusLineSnap{}
		return
	}
	if fi.ModTime().Equal(sl.mod) {
		return
	}
	sl.mod, sl.snap = fi.ModTime(), statusLineSnap{}
	if fi.ModTime().Before(sl.since) || fi.Size() > 4<<10 {
		return
	}
	if b, err := os.ReadFile(sl.path); err != nil || json.Unmarshal(b, &sl.snap) != nil || sl.snap.Pct == nil || *sl.snap.Pct < 0 {
		sl.snap = statusLineSnap{}
	}
}
