package calico

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The permission mode a session is in now, whoever set it, in the terms of
// launchPermissions: Claude Code shows its own under its input box, and
// Codex's rollout records each change the moment it is made. codexCustom is a
// Codex's that is none of them.

const codexCustom = "custom"

// permNow is the mode the agent v shows is in, "" when not known (yet): the
// last one seen, for a screen that shows none (a dialog).
func (s *Server) permNow(v *AgentView, titles map[string]paneSession) (perm string) {
	if v.Kind == "codex" {
		codexQuestionScanned(s.codexPaneRollout(v.PaneID, titles), func(sc *codexQuestionScan) { perm = sc.perm })
		return perm
	}
	return s.herdr.freshProbe(v.PaneID, v.Status == workerStatusWorking || v.held).perm
}

// claudePermRe is Claude Code's word for its mode, on the line under its input
// box: "⏸ plan mode on (shift+tab to cycle) · ← for agents", after its vim
// mode if that is on.
var (
	claudePermRe = regexp.MustCompile(`(?:⏸|⏵⏵)\s+(manual mode|plan mode|accept edits|auto mode|bypass permissions|don['’]t ask) on\b`)
	claudePerms  = map[string]string{"manual mode": "default", "plan mode": "plan", "accept edits": "acceptEdits",
		"auto mode": "auto", "bypass permissions": "bypassPermissions"}
)

func claudeScreenPerm(screen string) string {
	lines := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	for i := len(lines) - 1; i >= 0 && !isRuleLine(lines[i]); i-- {
		if m := claudePermRe.FindStringSubmatch(lines[i]); m != nil {
			return cmp.Or(claudePerms[m[1]], "dontAsk")
		}
	}
	return ""
}

var (
	errPermRestart = errors.New("这个会话运行中切不到这个权限模式，要重启才行")
	errPermUnsure  = errors.New("没能确认权限模式已经换好，可能停在了中途的模式上，请到终端核对")
	permKeyWait    = 2 * time.Second // for the screen to show what a key did
)

// cyclePerm has the Claude Code in pane, at rest, go on in permission mode
// want by the key that steps through its modes. Which ones those are is up to
// how it was started, so each press waits to see the mode it led to;
// errPermRestart when they went round without want, or the key would not lead
// back to the mode it is in (don't ask, or none on screen). A dialog takes the
// key for an answer (a plan's approves it), so none is pressed on one; a turn
// that starts meanwhile does not stop it at a mode nobody picked. It runs on
// though the page goes, no other send into the pane meanwhile.
func (s *Server) cyclePerm(ctx context.Context, pane, want string) error {
	done, ok := s.holdPane(pane, false)
	if !ok {
		return errors.New("这个会话正在关闭，没有切换")
	}
	defer done()
	turn := s.sendTurn(pane)
	turn.Lock()
	defer turn.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	read := func() (perm, status string, err error) {
		a, screen, err := s.queueAgent(ctx, pane)
		if err == nil && (a.Status == workerStatusBlocked || screenAsks(screen)) {
			err = errors.New("终端停在一个对话框上，先处理它再换")
		}
		return claudeScreenPerm(screen), a.Status, err
	}
	first, status, err := read()
	switch {
	case err != nil:
		return err
	case status == workerStatusWorking:
		return errors.New("这一轮还没结束，结束后再换")
	case first == want:
		return nil
	case first == "" || first == "dontAsk":
		return errPermRestart
	}
	defer func() { // the state tells the mode it is in now, not the one before
		s.herdr.forgetProbe(pane)
		s.herdr.probeScreenStatus(ctx, pane)
	}()
	now := first
	for range claudePerms {
		if s.paneKeys(ctx, pane, "shift+tab") != nil {
			return errPermUnsure
		}
		was := now
		for end := time.Now().Add(permKeyWait); now == was || now == ""; {
			if time.Now().After(end) {
				return errPermUnsure
			}
			time.Sleep(50 * time.Millisecond)
			if now, _, err = read(); err != nil && now != want { // an offer may come up with the mode, over the box (overBox)
				return errPermUnsure
			}
		}
		switch now {
		case want:
			return nil
		case first:
			return errPermRestart
		}
	}
	return errPermUnsure
}

var codexPermMark = []byte(`"permission_profile":{`)

// codexLinePerm is the mode a rollout line puts its thread in, "" for a line
// that sets none: what a turn runs with, or a change to it between turns.
func codexLinePerm(line []byte) string {
	if !bytes.Contains(line, codexPermMark) {
		return ""
	}
	type settings struct {
		Approval any    `json:"approval_policy"`
		Reviewer string `json:"approvals_reviewer"`
		Profile  struct {
			Type string `json:"type"`
			FS   struct {
				Type    string `json:"type"`
				Entries []struct {
					Access string `json:"access"`
				} `json:"entries"`
			} `json:"file_system"`
		} `json:"permission_profile"`
		Named *struct {
			ID string `json:"id"`
		} `json:"active_permission_profile"`
	}
	var e struct {
		Type    string `json:"type"`
		Payload struct {
			Type string `json:"type"`
			settings
			Thread settings `json:"thread_settings"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &e) != nil {
		return ""
	}
	in := e.Payload.settings
	if e.Payload.Type == "thread_settings_applied" {
		in = e.Payload.Thread
	} else if e.Type != "turn_context" {
		return ""
	}
	sandbox := ""
	switch p := in.Profile; {
	case in.Named != nil && !strings.HasPrefix(in.Named.ID, ":"): // the user's own profile
	case p.Type == "disabled":
		sandbox = "danger-full-access"
	case p.Type == "managed" && p.FS.Type == "restricted":
		sandbox = "read-only"
		for _, x := range p.FS.Entries {
			if x.Access == "write" {
				sandbox = "workspace-write"
			}
		}
	}
	return codexPerm(sandbox, in.Approval, in.Reviewer)
}

// codexPerm is the mode whose flags say sandbox and approval; reviewer, who
// answers what it asks, tells the two that write in the workspace apart.
func codexPerm(sandbox string, approval any, reviewer string) string {
	for _, p := range launchPermissions["codex"] {
		if p.args[1] == sandbox && p.args[3] == approval {
			if p.id == "auto" && reviewer != "" && reviewer != "user" { // auto_review, or its old name
				return "auto-review"
			}
			return p.id
		}
	}
	return codexCustom
}

// codexPermParams is mode perm as thread/settings/update takes it. The flags
// leave what else a writable workspace takes in to the user's settings, as
// Codex reads them in cwd (config/read); the call needs it spelled out.
func codexPermParams(c *codexRPC, cwd, perm string) (map[string]any, error) {
	args, _ := launchPermissionArgs("codex", perm)
	params := map[string]any{"approvalPolicy": args[3]}
	if len(args) > 5 {
		params["approvalsReviewer"] = strings.TrimPrefix(args[5], "approvals_reviewer=")
	}
	switch args[1] {
	case "read-only":
		params["sandboxPolicy"] = map[string]any{"type": "readOnly"}
		return params, nil
	case "danger-full-access":
		params["sandboxPolicy"] = map[string]any{"type": "dangerFullAccess"}
		return params, nil
	}
	var r struct {
		Config struct {
			Workspace struct {
				Roots     []string `json:"writable_roots"`
				Network   bool     `json:"network_access"`
				NoTmpdir  bool     `json:"exclude_tmpdir_env_var"`
				NoSlashTP bool     `json:"exclude_slash_tmp"`
			} `json:"sandbox_workspace_write"`
		} `json:"config"`
	}
	in := map[string]any{"includeLayers": false}
	if cwd != "" {
		in["cwd"] = cwd
	}
	err := c.call("config/read", in, &r)
	ws := r.Config.Workspace
	params["sandboxPolicy"] = map[string]any{"type": "workspaceWrite", "writableRoots": append([]string{}, ws.Roots...), "networkAccess": ws.Network,
		"excludeTmpdirEnvVar": ws.NoTmpdir, "excludeSlashTmp": ws.NoSlashTP}
	return params, err
}

// superLaunchPerm is GET /api/super/launch-perm?kind=&cwd=: {mode}, the
// permission mode kind starts in there on this computer when none is picked.
func (s *Server) superLaunchPerm(w http.ResponseWriter, r *http.Request) {
	kind, _, _ := s.canonicalAgentKind(r.URL.Query().Get("kind"))
	cwd := r.URL.Query().Get("cwd")
	if cwd != "" { // else a new folder of its own
		cwd = s.expand(cwd)
	}
	writeJSON(w, http.StatusOK, map[string]any{"mode": s.ownPerm(kind, cwd)})
}

// ownPerm is the mode Claude Code's own settings start it in at cwd, "" when
// they don't say, for another kind, or when a launch override's flags may say
// otherwise.
// ponytail: Claude Code's managed settings, and an account or model without
// auto mode, which starts in manual, are not looked at; its page shows the
// mode it is in once it runs.
func (s *Server) ownPerm(kind, cwd string) string {
	if _, _, over := s.effectiveEngineOverride(kind); over || kind != "claude" {
		return ""
	}
	own := s.readClaudeSettings().Permissions
	mode, noAuto := own.DefaultMode, own.DisableAutoMode == "disable"
	for _, name := range []string{"settings.json", "settings.local.json"} {
		if cwd == "" {
			break
		}
		p := readClaudeSettingsValue(filepath.Join(cwd, ".claude", name), cwd, s.home).Permissions
		if p.DefaultMode != "" && p.DefaultMode != "auto" && p.DefaultMode != "bypassPermissions" { // a project can't set these
			mode = p.DefaultMode
		}
		noAuto = noAuto || p.DisableAutoMode == "disable"
	}
	if mode == "manual" || mode == "auto" && noAuto { // manual: its other name
		mode = "default"
	}
	return mode
}
