package calico

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxProjectSessionTitleRunes = 40

// projectLaunchRequest is POST /api/super/project-sessions/new: a new session
// of any agent this hub can start (aliases too) on one of its machines, in cwd
// ("" = a new folder of its own there, newScratchDir; "~" its home), filed
// under project ("" = by its directory, as any session is). The new-session page adds the model, effort, permission
// mode and first message, and asks for the pane early (local Codex / Claude
// Code, see earlyLaunchReply). Older pages send none of those.
type projectLaunchRequest struct {
	Project    string `json:"project"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Machine    string `json:"machine"`
	Cwd        string `json:"cwd"`
	Model      string `json:"model"`
	Effort     string `json:"effort"`
	Permission string `json:"permission"` // launchPermissions; "" = the agent's own setting
	Prompt     string `json:"prompt"`
	Early      bool   `json:"early"`
	Warm       string `json:"warm,omitempty"` // this draft's prewarm, never required
}

// A tab supplies a random token per draft configuration. Match the project
// and checked launch options too: a directory may resolve differently, or
// the Hub's default effort change, while the person is writing.
type launchDraft struct {
	token, project string
	scratch        bool
}

func (r projectLaunchRequest) launchDraft() launchDraft {
	return launchDraft{r.Warm, r.Project, r.Cwd == ""}
}

// Prewarming never sends input, creates a scratch directory or reserves a
// session. The first send rechecks the launch, even with a matching token.
func (s *Server) superPrewarmProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		projectLaunchRequest
		Cancel bool `json:"cancel"`
	}
	if !decode(w, r, &req) {
		return
	}
	terminal := req.Kind == "claude" || req.Kind == "agy"
	if req.Machine != "" || !(terminal || req.Kind == "codex") || !opIDRe.MatchString(req.Warm) || req.Prompt != "" || req.Title != "" {
		writeJSON(w, 400, map[string]string{"error": "无效的预热请求"})
		return
	}
	if req.Cancel {
		writeJSON(w, 200, map[string]bool{"accepted": terminal && s.dropTerminal(req.Warm, nil)})
		return
	}
	st, err := s.checkProjectLaunch(r.Context(), &req.projectLaunchRequest)
	if err != nil || s.node || st.plugin != nil || s.native.ctx == nil {
		writeJSON(w, 200, map[string]bool{"accepted": false})
		return
	}
	launch := manualLaunch(st.canon, st.canon, nil, req.Model, req.Effort, st.perm, s.engineDefaultEfforts())
	accepted := false
	if terminal && !st.scratch {
		accepted = s.prewarmTerminal(agentRun{canon: st.canon, cwd: st.cwd, perm: req.Permission, launch: launch, draft: req.launchDraft()})
	} else if s.nativePersonal(st.canon, st.plugin) {
		o := nativeCodexOptions{Cwd: st.cwd, Model: launch.model, Effort: launch.effort, Permission: req.Permission, draft: req.launchDraft()}
		accepted = s.prewarmCodex(o)
	}
	writeJSON(w, 200, map[string]bool{"accepted": accepted})
}

// projectStart is a checked request: what starts where, and how it is filed.
type projectStart struct {
	canon   string           // the agent, canonical
	kind    string           // its sessions' kind, as the launch is recorded
	plugin  *AgentPluginSpec // a local standalone plugin
	cwd     string
	manual  bool     // filed under the project by hand, not by its directory
	perm    []string // the permission mode's flags
	scratch bool     // no directory: a new one of its own, made where it starts
	pref    string   // what its pick is kept under for the page's next session: a Magpie engine's id, else canon
}

// A unique name, never a reusable freeName: the record can't match another run.
func newProjectRunName() string { return "ps-" + strings.ToLower(rand.Text()[:12]) }

// superNewProjectSession starts the session, with its first message if any,
// and records which project it belongs to. The title is optional (older pages
// send one): it only names the workspace, else its unique name does; the
// session goes by its agent's own title.
// A failed start records nothing; a started session whose record or first
// message fails still answers its pane (202), so the page goes to it instead
// of starting another. With a first message, sent says whether it went in; only
// then are its model and effort kept for the page's next session.
func (s *Server) superNewProjectSession(w http.ResponseWriter, r *http.Request) {
	var req projectLaunchRequest
	if !decode(w, r, &req) {
		return
	}
	// Once asked, the launch continues even if the page goes. Waiting for
	// another copy of this request shares the same deadline.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 90*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	if op := r.Header.Get(opHeader); op != "" {
		s.projectLaunchOperation(w, r, op, req)
		return
	}
	s.launchProjectSession(w, r, req)
}

func (s *Server) launchProjectSession(w http.ResponseWriter, r *http.Request, req projectLaunchRequest) {
	ctx := r.Context()
	st, err := s.checkProjectLaunch(ctx, &req)
	if err != nil {
		var bad *projectDirError
		if errors.As(err, &bad) {
			writeJSON(w, bad.status, map[string]any{"error": bad.msg})
		} else {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}
		return
	}
	name := newProjectRunName()
	id, err := s.reserveLaunch(newSessionKey(st.kind, "", req.Machine), name)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	defer id.settle()
	sid := id.sid
	op := r.Header.Get(opHeader)
	if op != "" {
		// Even if the Hub dies after sending but before answering, the
		// page can still find this session without another launch.
		if _, err := s.sup.db.Exec("INSERT INTO project_launch_ops (op, sid) VALUES (?, ?)", op, sid); err != nil {
			writeJSON(w, 500, map[string]any{"error": "无法记录新会话，已取消启动"})
			return
		}
	}
	label := cmp.Or(req.Title, name)
	task := strings.TrimSpace(req.Prompt)
	started := func(pane string, sent bool) string {
		if sent { // the new-session page's pick, for its next session with this agent here
			if err := rememberLaunchModel(s.sup.db, req.Machine, st.pref, req.Model, req.Effort); err != nil {
				log.Printf("remember launch model: %v", err)
			}
		}
		if err := recordProjectLaunch(s.sup.db, sid, id.name, pane, st.kind, req.Machine, st.cwd, req.Title, req.Project, st.manual); err != nil {
			return "会话已启动，但没能记下它所属的项目：" + err.Error()
		}
		return ""
	}
	if req.Machine == "" {
		if st.scratch {
			if st.cwd, err = newScratchDir(s.home, task, time.Now()); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "没能新建会话目录：" + err.Error()})
				return
			}
		}
		reply := func(code int, v map[string]any) { writeJSON(w, code, v) }
		if req.Early && (st.canon == "codex" || st.canon == "claude") {
			ctx, reply = earlyLaunchReply(ctx, w, id, st.cwd)
		} else if op != "" {
			// Keep the binding before the first send for non-streaming
			// terminals too, in case the Hub stops during that send.
			ctx = withWorkspaceCreatedCallback(ctx, func(pane, _ string) { id.attach(pane) })
		}
		launch := manualLaunch(st.canon, st.canon, st.plugin, req.Model, req.Effort, nil, s.engineDefaultEfforts())
		launch.flags = append(launch.flags, st.perm...)
		run := agentRun{canon: st.canon, plugin: st.plugin, name: name, cwd: st.cwd, label: label, prompt: task, perm: req.Permission,
			launch: launch, fresh: true, born: true, id: id, userPrompt: true}
		if task != "" && opIDRe.MatchString(req.Warm) {
			run.draft = req.launchDraft()
		}
		if !s.startPersonal(ctx, run, "", reply, started) {
			s.runAgent(ctx, run, reply, started)
		}
		return
	}
	// The node launches it with its own settings and checks the mode again; the project stays on the Hub.
	paneID, _, sent, err := s.launchOnNode(ctx, req.Machine, nodeLaunch{Kind: st.canon, Name: name, Cwd: st.cwd, Label: label,
		Model: req.Model, Effort: req.Effort, Prompt: task, Permission: req.Permission, Scratch: st.scratch})
	var warnings []string
	var he *HerdrError
	if paneID != "" && errors.As(err, &he) && he.Code == "agent_not_ready" {
		warnings, err = append(warnings, he.Message), nil
	}
	if err == nil && paneID == "" {
		err = errors.New("没有拿到新会话的窗口")
	}
	if err != nil {
		res := map[string]any{"error": err.Error()}
		if paneID != "" {
			res["pane_id"] = paneID
		}
		writeJSON(w, http.StatusBadGateway, res)
		return
	}
	res, code := id.answer(map[string]any{"pane_id": paneID}), http.StatusOK // attached by the pane's hub-wide id before it is recorded
	if note := started(paneID, sent); note != "" {
		warnings = append(warnings, note)
	}
	if task != "" {
		res["sent"] = sent
	}
	if len(warnings) > 0 {
		res["warning"], code = strings.Join(warnings, "；"), http.StatusAccepted
	}
	writeJSON(w, code, res)
}

// checkProjectLaunch checks req, trimming its optional title, and says what
// to start. A directory is taken as written for its machine ("~" its home),
// as links are kept: one linked to the project must still be that very
// directory; any other must be one on that machine now, and starts as it
// resolves there. Home is always there and goes unchecked. No directory is a
// new folder of its own (scratch). An offline machine or a vanished folder
// never falls back to anywhere else. A session is filed by hand when its
// project would not follow from its directory, and when it has no directory.
// Rejections are *projectDirError with their HTTP status.
func (s *Server) checkProjectLaunch(ctx context.Context, req *projectLaunchRequest) (projectStart, error) {
	var st projectStart
	req.Title = strings.TrimSpace(req.Title)
	switch {
	case utf8.RuneCountInString(req.Title) > maxProjectSessionTitleRunes:
		return st, projectDirErr(http.StatusBadRequest, "标题最多 %d 个字符", maxProjectSessionTitleRunes)
	case strings.IndexFunc(req.Title, unicode.IsControl) >= 0:
		return st, projectDirErr(http.StatusBadRequest, "标题不能含换行或控制字符")
	case !launchModelOK(req.Model, req.Effort):
		return st, projectDirErr(http.StatusBadRequest, "模型或思考深度无效")
	}
	home, mc := s.home, (*Machine)(nil)
	if req.Machine != "" {
		var err error
		if mc, err = s.herdr.machine(req.Machine); err != nil {
			return st, projectDirErr(http.StatusConflict, "所选电脑不在线")
		}
		home = mc.Home
	}
	canon, plugin, acts, ok := s.launchKind(req.Kind, mc)
	var engine *magpieEngine // Claude Code through another Magpie here, by the model it starts with
	if !ok && mc == nil {
		if engine = s.magpieEngine(ctx, strings.ToLower(strings.TrimSpace(req.Kind))); engine != nil {
			canon, acts, ok = "claude", launchActionsOf("claude", nil, true, true), true
			req.Model = cmp.Or(req.Model, engine.models[0].ID)
			if !engine.serves(req.Model) {
				return st, projectDirErr(http.StatusBadRequest, "%s 上没有模型 %s", engine.label, req.Model)
			}
		}
	}
	if !ok {
		return st, projectDirErr(http.StatusBadRequest, "不支持新建这种 Agent")
	}
	perm, known := launchPermissionArgs(canon, req.Permission)
	if known && req.Permission != "" && mc != nil && !mc.LaunchPerm {
		return st, projectDirErr(http.StatusConflict, "这台电脑上的 Calico 版本较旧，还不能选权限模式，请先更新")
	}
	if why := launchSettingsErr(canon, acts, req.Model, req.Effort, req.Permission); why != "" {
		return st, projectDirErr(http.StatusBadRequest, "%s", why)
	}
	st.canon, st.plugin, st.kind, st.perm, st.pref = canon, plugin, canon, perm, canon
	if engine != nil {
		st.pref = engine.id
	}
	if mc == nil {
		st.kind = cmp.Or(s.resolveTranscriptKind(canon), canon)
	}
	var linkedDirs []projectDirectory
	if req.Project != "" {
		saved, err := queryHubProjects(s.sup.db, req.Project)
		if err != nil {
			return st, err
		}
		if len(saved) == 0 {
			return st, projectDirErr(http.StatusNotFound, "项目不存在")
		}
		linkedDirs = saved[0].Directories
	}
	if req.Cwd == "" {
		st.scratch, st.manual = true, true
		return st, nil
	}
	p, err := normalizeProjectDirIn(home, req.Cwd)
	if err != nil {
		return st, projectDirErr(http.StatusBadRequest, "%v", err)
	}
	linked := slices.Contains(linkedDirs, projectDirectory{req.Machine, p})
	st.manual = !linked && req.Project != ""
	if p == home {
		st.cwd = p
		return st, nil
	}
	info, err := s.inspectProjectDir(ctx, req.Machine, p)
	switch {
	case err != nil:
		return st, projectDirErr(http.StatusConflict, "无法检查目录 %s：%v", req.Cwd, err)
	case info.Status == projectDirOffline:
		return st, projectDirErr(http.StatusConflict, "目录 %s 所在的电脑不在线", req.Cwd)
	case info.Status != projectDirGit && info.Status != projectDirPlain:
		return st, projectDirErr(http.StatusConflict, "目录 %s 不存在或无法读取", req.Cwd)
	case linked && info.Path != p:
		return st, projectDirErr(http.StatusConflict, "目录 %s 已变成 %s，请重新关联", req.Cwd, info.Path)
	}
	st.cwd = info.Path
	return st, nil
}

// The model and effort the new-session page picks for an agent on a machine:
// those its last session from there whose first message went in started with,
// and when: the page starts with the agent used last. Kept on the Hub, one kv
// row each, so every browser and device sees the same; nothing else writes them.
const launchModelPrefix = "launch_model:"

type launchModel struct {
	Machine string `json:"machine"`
	Kind    string `json:"kind"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	At      string `json:"at,omitempty"` // Unix ms; "" = kept before the time was
}

func rememberLaunchModel(db *sql.DB, machine, kind, model, effort string) error {
	v, _ := json.Marshal([3]string{model, effort, strconv.FormatInt(time.Now().UnixMilli(), 10)})
	_, err := db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, launchModelPrefix+machine+"\n"+kind, string(v))
	return err
}

// The one used last comes first.
func loadLaunchModels(db *sql.DB) ([]launchModel, error) {
	rows, err := db.Query(`SELECT k, v FROM kv WHERE substr(k, 1, ?) = ?`, len(launchModelPrefix), launchModelPrefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []launchModel{}
	for rows.Next() {
		var k, v string
		var run [3]string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		machine, kind, ok := strings.Cut(strings.TrimPrefix(k, launchModelPrefix), "\n")
		if ok && json.Unmarshal([]byte(v), &run) == nil {
			out = append(out, launchModel{machine, kind, run[0], run[1], run[2]})
		}
	}
	slices.SortStableFunc(out, func(a, b launchModel) int { return cmp.Compare(b.At, a.At) })
	return out, rows.Err()
}

// newScratchDir makes the folder of a session started with none, as Codex
// does for a chat outside its projects: home/Documents/Calico/<date>/<slug>,
// new and empty, the slug from the first message's ASCII words (magpieSlug,
// else new-chat), with -2, -3… while that name is taken. A start that fails keeps
// it: herdr may have opened a workspace there all the same.
func newScratchDir(home, prompt string, now time.Time) (string, error) {
	day := filepath.Join(home, "Documents", "Calico", now.Format(time.DateOnly))
	if err := os.MkdirAll(day, 0o755); err != nil {
		return "", err
	}
	base := filepath.Join(day, cmp.Or(magpieSlug(prompt), "new-chat"))
	for n := 1; ; n++ {
		dir := base
		if n > 1 {
			dir = fmt.Sprintf("%s-%d", base, n)
		}
		if err := os.Mkdir(dir, 0o755); !errors.Is(err, fs.ErrExist) { // never one another launch just made
			return dir, err
		}
	}
}

// superLaunchPrefs is GET /api/super/launch-prefs: what the new-session page
// starts from, what each agent on each computer starts with, its permission
// modes too (launchActionsFor), and this computer's Magpie engines.
func (s *Server) superLaunchPrefs(w http.ResponseWriter, r *http.Request) {
	models, err := loadLaunchModels(s.sup.db)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	// This computer's Magpie engines start as its Claude Code does.
	actions, listed := s.launchActionsFor(), []map[string]string{}
	// Include the last local agent's catalog when already available. A draft
	// may pick a different computer, so never start a probe on its behalf.
	var last string
	if len(models) > 0 && models[0].At != "" && models[0].Machine == "" {
		last = models[0].Kind
	}
	reply := map[string]any{"models": models, "actions": actions}
	if actions[""][last] != nil {
		if info := cachedModelInfo(last); info != nil {
			reply["info"] = s.withModelDefaults(last, info, nil)
		}
	}
	if by := actions[""]; by["claude"] != nil {
		for _, e := range s.magpieEngines(r.Context()) {
			by[e.id] = by["claude"]
			listed = append(listed, map[string]string{"id": e.id, "label": e.label})
			if e.id == last {
				reply["info"] = e.info()
			}
		}
	}
	reply["engines"] = listed
	writeJSON(w, http.StatusOK, reply)
}
