package calico

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// A session ID locates one session for every caller of the hub: the web gets
// it before sending, a paired machine reads and hands it on as is, and a
// message from before IDs still reads by `eID:N`.
func TestSessionIDsLocateSessions(t *testing.T) {
	hub := newTestAPIHub(t, "sessref")
	cfg := filepath.Join(hub.dir, "claude-cfg")
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	const sid = "11111111-2222-3333-4444-555555555555"
	proj := filepath.Join(cfg, "projects", "-Users-dev-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"user","message":{"content":"先设计 A 方案"}}`,
		`{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"A 方案：两种会话合并"}]}}`,
		`{"type":"assistant","message":{"id":"m2","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"echo TOOL-NOISE"}}]}}`,
		`{"type":"user","message":{"content":"不合并，保留独立会话"}}`,
		`{"type":"assistant","message":{"id":"m3","content":[{"type":"text","text":"最终：保留独立会话，用 @ 引用"}]}}`,
	}
	if err := os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _ := hub.srv.auths.newCode("machine")
	_, machineTok, err := hub.srv.auths.redeem(code, "machine", "node1", "linux")
	if err != nil {
		t.Fatal(err)
	}
	h := hub.srv.Routes()
	owner, machine := "Bearer "+hub.token, "Bearer "+machineTok
	idOf := func(auth string, body map[string]any) string {
		t.Helper()
		r := doJSONReq(t, h, http.MethodPost, "/api/super/ref", body, auth)
		var out struct{ ID string }
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &out) != nil {
			t.Fatalf("session id: HTTP %d %s", r.Code, r.Body)
		}
		return out.ID
	}
	show := func(auth, ref string) (int, string) {
		r := doJSONReq(t, h, http.MethodGet, "/api/super/session/"+ref, nil, auth)
		return r.Code, r.Body.String()
	}

	// One ID per kind + native id + machine, for whoever asks, before any message.
	s1 := idOf(machine, map[string]any{"kind": "claude", "session": sid, "title": "方案讨论", "cwd": "~/proj"})
	if s1 == "" || idOf(owner, map[string]any{"kind": "claude", "session": sid}) != s1 ||
		idOf(owner, map[string]any{"kind": "codex", "session": sid}) == s1 ||
		idOf(owner, map[string]any{"kind": "claude", "session": sid, "machine": "ghost"}) == s1 {
		t.Fatalf("session ids must be stable per kind+session+machine, distinct otherwise")
	}
	if r := doJSONReq(t, h, http.MethodPost, "/api/super/ref", map[string]any{"kind": "claude", "session": "../x"}, owner); r.Code != http.StatusBadRequest {
		t.Fatalf("a malformed session must not get an ID: HTTP %d", r.Code)
	}
	want := "[user]\n先设计 A 方案\n\n[assistant]\nA 方案：两种会话合并\n\n[user]\n不合并，保留独立会话\n\n[assistant]\n最终：保留独立会话，用 @ 引用\n\n(start of session)"
	if code, body := show(machine, s1); code != http.StatusOK || !strings.HasPrefix(body, "session "+s1+" · 方案讨论 · claude") ||
		!strings.Contains(body, want) || strings.Contains(body, "TOOL-NOISE") {
		t.Fatalf("paired machine reads an ID directly: HTTP %d\n%s", code, body)
	}
	// Tool inputs and results, --full, are the owner's alone.
	for auth, want := range map[string]int{"": http.StatusUnauthorized, machine: http.StatusForbidden} {
		if code, body := show(auth, s1+"?full=1"); code != want || strings.Contains(body, "TOOL-NOISE") {
			t.Fatalf("--full without the owner: HTTP %d, want %d\n%s", code, want, body)
		}
	}
	if code, body := show(owner, s1+"?full=1"); code != http.StatusOK || !strings.Contains(body, "TOOL-NOISE") {
		t.Fatalf("owner --full: HTTP %d\n%s", code, body)
	}
	if code, body := show(owner, s1+"?last=1"); code != http.StatusOK || !strings.Contains(body, "最终") ||
		strings.Contains(body, "不合并") || !strings.Contains(body, "older: calico session show "+s1+" --skip 1") {
		t.Fatalf("last=1 page: HTTP %d\n%s", code, body)
	}

	// A message keeps the IDs; an older long link is rewritten to its ID; an
	// unknown #sN stays text. The router hint names IDs only, never content.
	r := doJSONReq(t, h, http.MethodPost, "/api/super/say", map[string]any{
		"text": "帮我实现 [方案讨论](#" + s1 + ") 和 [旧链](#/s/claude/" + sid + "?cwd=~/proj) 和 [远端](#/s/claude/gone-1@ghost) 和 [瞎写](#s999)",
	}, machine)
	var said struct{ Entry, Trigger string }
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &said) != nil {
		t.Fatalf("say: HTTP %d %s", r.Code, r.Body)
	}
	hub.sup.mu.Lock()
	e, trig := hub.sup.findEntryLocked(said.Entry), hub.sup.findTriggerLocked(said.Trigger)
	hub.sup.mu.Unlock()
	s2 := idOf(owner, map[string]any{"kind": "claude", "session": "gone-1", "machine": "ghost"})
	wantText := "帮我实现 [方案讨论](#" + s1 + ") 和 [旧链](#" + s1 + ") 和 [远端](#" + s2 + ") 和 [瞎写](#s999)"
	if e.Text != wantText || len(e.SessionRefs) != 2 ||
		!strings.HasPrefix(trig.Text, "[Referenced sessions: "+s1+" 方案讨论 · "+s2+" 远端. ") ||
		!strings.Contains(trig.Text, "`calico session show <id>`") || strings.Contains(trig.Text, "A 方案") {
		t.Fatalf("message refs:\n%q\n%+v\n%s", e.Text, e.SessionRefs, trig.Text)
	}

	// An entry from before IDs reads by eID:N, the same session as its ID.
	hub.sup.mu.Lock()
	legacy := hub.sup.addEntryLocked("user", mainThread, "旧消息", "", "")
	legacy.SessionRefs = []SessionRef{{Title: "方案讨论", Kind: "claude", Session: sid}}
	hub.sup.mu.Unlock()
	if code, body := show(machine, legacy.ID+":1"); code != http.StatusOK || !strings.Contains(body, want) {
		t.Fatalf("legacy eID:N read: HTTP %d %s", code, body)
	}
	if code, body := show(owner, s2); code != http.StatusServiceUnavailable || !strings.Contains(body, "machine ghost is offline") {
		t.Fatalf("offline machine: HTTP %d %s", code, body)
	}
	for ref, want := range map[string]int{"s999": http.StatusNotFound, legacy.ID + ":2": http.StatusNotFound, sid: http.StatusBadRequest, "e1": http.StatusBadRequest} {
		if code, body := show(owner, ref); code != want {
			t.Fatalf("show %s: HTTP %d %s, want %d", ref, code, body, want)
		}
	}
	if r := doJSONReq(t, h, http.MethodGet, "/api/super/ref/"+s1, nil, machine); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"session":"`+sid+`"`) {
		t.Fatalf("ref lookup: HTTP %d %s", r.Code, r.Body)
	}
}

// `calico session list` names the human's own sidebar sessions by the IDs the
// web's @ gives: live panes, other terminals and ended ones on any machine,
// newest first, one each. Calico's router and workers, and Codex sessions
// without a full id, are left out; only printed rows get an ID.
func TestSessionListNamesPersonalSessions(t *testing.T) {
	hub := newTestAPIHub(t, "sesslist")
	hub.sup.mu.Lock()
	hub.sup.st.Workers["fix-ci"] = &Worker{Name: "fix-ci", Kind: "claude", Session: "w-sess"}
	hub.sup.mu.Unlock()
	now := time.Now()
	ago := func(h int) *time.Time { t := now.Add(-time.Duration(h) * time.Hour); return &t }
	const cx = "019a0000-1111-2222-3333-444444444444"
	panes := []AgentView{
		{Name: "claude-1", Kind: "claude", Session: "pane-1", Cwd: filepath.Join(hub.dir, "app"), IsAgent: true, CreatedAt: ago(5), Updated: ago(1)},
		{Name: "fix-ci", Kind: "claude", Session: "w-sess", IsAgent: true, CreatedAt: ago(0)},
		{Name: routerLabel, WorkspaceLabel: routerLabel, Kind: "claude", Session: "router-sess", IsAgent: true, CreatedAt: ago(0)},
		{Name: "codex-1", Kind: "codex", Session: "rollout-short", IsAgent: true, CreatedAt: ago(0)},
		{Name: "codex-2", Kind: "Codex", Session: cx, Machine: "mbp", Topic: "接口评审", IsAgent: true, CreatedAt: ago(3)},
	}
	ext := []*External{
		{ID: "claude-7", Kind: "claude", Session: "pane-1", Title: "stale copy", Started: now.Add(-9 * time.Hour)},
		{ID: "agy-8", Kind: "agy", Session: "ext-1", Title: "调研", Started: now.Add(-2 * time.Hour)},
	}
	ended := []*Ended{
		{Kind: "claude", Session: "hist-1", Name: "notes", Cwd: "/srv/中文 项目/docs", Ended: now.Add(-48 * time.Hour)},
		{Kind: "claude", Session: "made", Name: "old-worker", CreatedBy: "calico", Ended: now},
	}
	var got []string
	for _, l := range hub.srv.personalSessions(panes, ext, ended) {
		got = append(got, strings.Join([]string{l.Session, l.Title, l.Kind, l.Machine, l.Cwd}, "|"))
	}
	want := []string{"pane-1|app|claude||~/app", "ext-1|调研|agy||", cx + "|接口评审|codex|mbp|", "hist-1|notes|claude||/srv/中文 项目/docs"}
	if !slices.Equal(got, want) {
		t.Fatalf("personal sessions:\n%q\nwant\n%q", got, want)
	}

	// The endpoint reads the sidebar's own lists (no herdr here, so no panes).
	history.Lock()
	origHist, origLoaded := history.list, history.loaded
	history.list, history.loaded = ended, true
	history.Unlock()
	t.Cleanup(func() {
		history.Lock()
		history.list, history.loaded = origHist, origLoaded
		history.Unlock()
	})
	externalCache.Lock()
	externalCache.snapshot.Store(&externalSnapshot{at: time.Now(), list: ext})
	externalCache.Unlock()
	t.Cleanup(forgetExternalSessions)

	code, _ := hub.srv.auths.newCode("machine")
	_, machineTok, err := hub.srv.auths.redeem(code, "machine", "node1", "linux")
	if err != nil {
		t.Fatal(err)
	}
	h := hub.srv.Routes()
	list := func(q string) string {
		t.Helper()
		r := doJSONReq(t, h, http.MethodGet, sessionListPath+"?q="+url.QueryEscape(q), nil, "Bearer "+machineTok)
		if r.Code != http.StatusOK {
			t.Fatalf("session list %q: HTTP %d %s", q, r.Code, r.Body)
		}
		return r.Body.String()
	}
	for _, q := range []string{"DOCS", "中文 项目"} {
		if out := list(q); !strings.Contains(out, "\ns1 · notes · claude · /srv/中文 项目/docs · 2d ago\n") ||
			strings.Contains(out, "调研") || !strings.Contains(out, "`calico session show <ID>`") {
			t.Fatalf("keyword list %q:\n%s", q, out)
		}
	}
	// It reads the sidebar's facts undecorated: no record for a row it did not print.
	var made int
	if err := hub.sup.db.QueryRow(`SELECT count(*) FROM sessions WHERE native IN ('ext-1', 'pane-1')`).Scan(&made); err != nil || made != 0 {
		t.Fatalf("records for unprinted rows: %d %v", made, err)
	}
	all := list("")
	i1, i2, i3 := strings.Index(all, "\ns2 · 调研 · agy"), strings.Index(all, "\ns3 · stale copy · claude"), strings.Index(all, "\ns1 · notes")
	if i1 < 0 || i2 < i1 || i3 < i2 || strings.Contains(all, "old-worker") || list("") != all {
		t.Fatalf("listing must be newest first, Calico's own left out, and stable:\n%s", all)
	}
	// The same IDs as the web's @, with none spent on rows that were not printed.
	r := doJSONReq(t, h, http.MethodPost, "/api/super/ref", map[string]any{"kind": "claude", "session": "hist-1"}, "Bearer "+hub.token)
	r2 := doJSONReq(t, h, http.MethodPost, "/api/super/ref", map[string]any{"kind": "claude", "session": "brand-new"}, "Bearer "+hub.token)
	if !strings.Contains(r.Body.String(), `"id":"s1"`) || !strings.Contains(r2.Body.String(), `"id":"s4"`) {
		t.Fatalf("@ ids: %s %s", r.Body, r2.Body)
	}
	if out := list("nothing-like-it"); out != "no personal session matches \"nothing-like-it\"\n" {
		t.Fatalf("no match: %q", out)
	}
}

// The removed project Dream's sessions stay Calico's own: a pane or ended
// record by its slots' exact names or labels keeps them, and the same session
// its app lists, off the list; a name or label only starting alike is the
// user's.
func TestOldProjectDreamSessionsStayHidden(t *testing.T) {
	hub := newTestAPIHub(t, "olddream")
	now := time.Now()
	ago := now.Add(-time.Hour)
	panes := []AgentView{
		{Name: "claude-2", WorkspaceLabel: "calico · project dream 3", Kind: "claude", Session: "pd-live", IsAgent: true, CreatedAt: &now},
		{Name: "claude-3", WorkspaceLabel: "calico · project dream notes", Kind: "claude", Session: "pane-mine", IsAgent: true, CreatedAt: &now},
	}
	ext := []*External{{ID: "claude-9", Kind: "claude", Session: "pd-old", Title: "Offline project memory maintenance", Started: now}}
	ended := []*Ended{
		{Kind: "claude", Session: "pd-old", Name: "calico-project-dream-2", Ended: now},
		{Kind: "claude", Session: "pd-first", Name: "calico-project-dream", Ended: now},
		{Kind: "claude", Session: "mine", Name: "calico-project-dream-demo", Ended: ago},
	}
	var got []string
	for _, l := range hub.srv.personalSessions(panes, ext, ended) {
		got = append(got, l.Session)
	}
	if !slices.Equal(got, []string{"pane-mine", "mine"}) {
		t.Fatalf("personal sessions %q, want only the user's own", got)
	}
}

// The same sessions through every entry that names one (`calico session list`,
// a project's candidates, the web's @, the link an ID opens and a message's
// references) agree on each one's identity, kind + machine + native id, and
// order. Which sessions are listed follows the current rules: an unmarked pane
// with a worker's name is hidden and only the marked personal pane of that
// name is kept. This test is about the entries agreeing, not those rules.
func TestPersonalSessionsOneIdentityAcrossEntries(t *testing.T) {
	hub := newTestAPIHub(t, "xentry")
	h, owner, sp := hub.srv.Routes(), "Bearer "+hub.token, hub.sup
	now := time.Date(2026, 12, 19, 4, 0, 0, 0, time.UTC)
	at := func(d time.Duration) time.Time { return now.Add(-d) }
	atp := func(d time.Duration) *time.Time { t := at(d); return &t }
	sp.mu.Lock()
	run := &Worker{Name: "fix", Kind: "claude", Thread: mainThread, Session: "w-1", Status: workerStatusWorking, CreatedAt: at(time.Minute)}
	sp.installWorkerGenerationLocked(run)
	runID := workerShortID(run.ID)
	sp.mu.Unlock()
	app := filepath.Join(hub.dir, "app")
	panes := []AgentView{
		{Name: "claude-1", Kind: "Claude", Session: "same-1", Status: "working", Cwd: app, IsAgent: true, CreatedAt: atp(3 * time.Hour), Updated: atp(2 * time.Hour)},
		{Name: "fix", Kind: "claude", Session: "mine-1", Topic: "我的修复", Duty: "on", Status: "idle", IsAgent: true, CreatedAt: atp(4 * time.Hour)},
		{Name: "fix", Kind: "claude", Session: "w-1", Status: "working", IsAgent: true, CreatedAt: atp(0)},    // the worker's own
		{Name: "fix", Kind: "claude", Session: "lookalike", Status: "idle", IsAgent: true, CreatedAt: atp(0)}, // its handle, unmarked
	}
	ext := []*External{
		{ID: "claude-7@mbp", Kind: "claude", Session: "same-1", Machine: "mbp", Title: "远端同号", Status: "idle", Cwd: "/home/u/app", Started: at(time.Hour), Updated: at(time.Hour)},
		{ID: "claude-8", Kind: "claude", Session: "same-1", Title: "旧副本", Status: "idle", Started: at(5 * time.Hour), Updated: at(5 * time.Hour)},
		{ID: "claude-9@mbp", Kind: "claude", Session: "w-1", Machine: "mbp", Title: "别处的 w-1", Status: "idle", Started: at(90 * time.Minute), Updated: at(90 * time.Minute)},
	}
	ended := []*Ended{
		{Kind: "claude", Session: "same-1", Name: "claude-1", Cwd: "/old", Ended: at(10 * time.Hour)},
		{Kind: "claude", Session: "w-1", Name: "fix", Ended: at(30 * time.Minute)},
		{Kind: "claude", Session: "born-1", Name: "fix", Title: "接手的会话", CalicoBorn: true, Ended: at(20 * time.Hour)},
		{Kind: "claude", Session: "arch-1", Name: "old", Title: "已归档", Ended: at(6 * time.Hour)},
		{Kind: "claude", Session: "hist-1", Name: "notes", Cwd: "/srv/notes", Ended: at(48 * time.Hour)},
	}
	archived := map[[3]string]bool{{"claude", "", "arch-1"}: true}
	key := func(r SessionRef) string { return r.Kind + "|" + r.Machine + "|" + r.Session }

	personal := hub.srv.personalSessions(panes, ext, ended)
	var listed, claimable []string
	for _, l := range personal {
		listed = append(listed, key(l.SessionRef)+"|"+l.Title)
		if !archived[[3]string{l.Kind, l.Machine, l.Session}] {
			claimable = append(claimable, key(l.SessionRef))
		}
	}
	want := []string{"claude|mbp|same-1|远端同号", "claude|mbp|w-1|别处的 w-1", "claude||same-1|app", "claude||mine-1|我的修复",
		"claude||arch-1|已归档", "claude||born-1|接手的会话", "claude||hist-1|notes"}
	if !slices.Equal(listed, want) {
		t.Fatalf("session list:\n%q\nwant\n%q", listed, want)
	}
	// The project's candidates are the listed sessions in the list's order, less
	// the archived one; the hub's same-1 keeps its pane's status and full cwd.
	cands := hub.srv.collectProjectCandidates(panes, ext, nil, ended, archived)
	var claimed []string
	for _, c := range cands {
		claimed = append(claimed, key(c.SessionRef))
	}
	if !slices.Equal(claimed, claimable) || cands[2].Session != "same-1" || cands[2].Status != candidateWork || cands[2].Cwd != app {
		t.Fatalf("project candidates:\n%q\nwant\n%q\n%+v", claimed, claimable, cands)
	}

	// The ID the list prints for a session is the one the web's @ gets for the
	// project's row of it, one per session, and it opens exactly that session.
	ids, seen := map[string]string{}, map[string]bool{}
	for _, l := range personal {
		id, err := sp.sessionID(l.SessionRef)
		if err != nil || seen[id] {
			t.Fatalf("%s: ID %q, err %v", key(l.SessionRef), id, err)
		}
		ids[key(l.SessionRef)], seen[id] = id, true
	}
	for _, c := range cands {
		r := doJSONReq(t, h, http.MethodPost, "/api/super/ref", map[string]any{"kind": c.Kind, "session": c.Session, "machine": c.Machine}, owner)
		var got struct{ ID string }
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &got) != nil || got.ID != ids[key(c.SessionRef)] {
			t.Fatalf("@ on the project's %s: HTTP %d %s, want %s", key(c.SessionRef), r.Code, r.Body, ids[key(c.SessionRef)])
		}
	}
	for k, id := range ids {
		r := doJSONReq(t, h, http.MethodGet, "/api/super/ref/"+id, nil, owner)
		var ref SessionRef
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &ref) != nil || key(ref) != k {
			t.Fatalf("%s must open %s: HTTP %d %s", id, k, r.Code, r.Body)
		}
	}
	// A message naming both same-1s keeps both, once each.
	here, there := ids["claude||same-1"], ids["claude|mbp|same-1"]
	text := "[本机](#" + here + ") [远端](#" + there + ") [再提](#" + here + ")"
	if got, refs := sp.sessionRefsIn(text); got != text || len(refs) != 2 || key(refs[0]) != "claude||same-1" || key(refs[1]) != "claude|mbp|same-1" {
		t.Fatalf("message refs: %q %+v", got, refs)
	}
	// The run's ID names the worker run, not the personal sessions under its handle or its native id.
	r := doJSONReq(t, h, http.MethodGet, "/api/super/ref/"+runID, nil, owner)
	var opened map[string]string
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &opened) != nil || len(opened) != 1 || opened["worker"] != "fix" {
		t.Fatalf("%s: HTTP %d %s", runID, r.Code, r.Body)
	}
}

func TestFormatSessionRefPageBudget(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("长", sessionShowBudgetRunes+5)
	out := formatSessionRefPage("s1", SessionRef{Title: "t", Kind: "codex"}, []*Message{{Kind: "assistant", Text: long}}, 0, 0, 0, 10, false)
	if !strings.Contains(out, "[truncated 5 more chars of this message]") || strings.Count(out, "长") != sessionShowBudgetRunes {
		t.Fatalf("oversized message must be clipped with a marker")
	}
	half := strings.Repeat("半", sessionShowBudgetRunes/2+1)
	msgs := []*Message{{Kind: "user", Text: "first"}, {Kind: "assistant", Text: half}, {Kind: "assistant", Text: half}}
	out = formatSessionRefPage("s1", SessionRef{Title: "t", Kind: "codex"}, msgs, 900, 450, 0, 10, false)
	if strings.Count(out, "半") != len([]rune(half)) || !strings.Contains(out, "older: calico session show s1 --before 900 --skip 1") {
		t.Fatalf("page over budget must stop and point at the rest:\n%s", out[len(out)-200:])
	}
	out = formatSessionRefPage("s1", SessionRef{Title: "t", Kind: "codex"}, msgs[:1], 900, 450, 0, 10, false)
	if !strings.Contains(out, "older: calico session show s1 --before 450\n") {
		t.Fatalf("page start must point at the earlier page:\n%s", out)
	}
}

// --full prints every message whole, one too long in parts that are items of
// their own (Chinese and code intact), with tool calls and their results,
// saying what the transcript reader cut, never thinking. Paging goes by
// items and keeps --full; without it the page is as before.
func TestFormatSessionRefPageFull(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("长句子。\n```go\nx := \"中文\"\n```\n", 2000) + "END"
	msgs := []*Message{
		{Kind: "user", Text: "问"},
		{Kind: "thought", Text: "SECRET-THINKING"},
		{Kind: "tool", Name: "Bash", Detail: "command: go test", Output: clip(strings.Repeat("o", maxOutput+50), maxOutput), Status: "done"},
		{Kind: "assistant", Text: "先看看", Phase: "interim"},
		{Kind: "assistant", Text: long},
	}
	ref := SessionRef{Title: "t", Kind: "claude"}
	plain := formatSessionRefPage("s1", ref, msgs, 0, 0, 0, 10, false)
	if !strings.Contains(plain, "[truncated ") || !strings.HasSuffix(plain, "older: calico session show s1 --skip 1\n") ||
		strings.Contains(plain, "--full") || strings.Contains(plain, "SECRET") || strings.Contains(plain, "go test") {
		t.Fatalf("default page changed:\n%s", plain[len(plain)-300:])
	}

	itemRe := regexp.MustCompile(`\n\[((?:user|assistant|tool|ask)[^\]\n]*)\]\n`)
	skipRe := regexp.MustCompile(`\nolder: calico session show s1 --full --before 900 --skip (\d+)\n$`)
	var labels, texts []string
	for skip, page := 0, 1; ; page++ {
		out := formatSessionRefPage("s1", ref, msgs, 900, 450, skip, 40, true)
		foot := strings.LastIndex(out, "\nolder: ")
		if page > 8 || foot < 0 || strings.Contains(out, "SECRET") || strings.Contains(out, "[truncated ") || !strings.Contains(out, "thinking omitted") {
			t.Fatalf("page %d:\n%s", page, out)
		}
		var ls, ts []string
		idx := itemRe.FindAllStringSubmatchIndex(out, -1)
		for j, at := range idx {
			end := foot
			if j+1 < len(idx) {
				end = idx[j+1][0]
			}
			ls, ts = append(ls, out[at[2]:at[3]]), append(ts, strings.TrimSuffix(out[at[1]:end], "\n"))
		}
		labels, texts = append(ls, labels...), append(ts, texts...)
		m := skipRe.FindStringSubmatch(out)
		if m == nil {
			if !strings.HasSuffix(out, "\nolder: calico session show s1 --full --before 450\n") {
				t.Fatalf("page %d must end at the earlier page:\n%s", page, out[foot:])
			}
			break
		}
		skip, _ = strconv.Atoi(m[1])
	}
	n := len(labels) - 3
	if n < 3 || labels[0] != "user" || labels[1] != "tool Bash" || labels[2] != "assistant · interim" ||
		!strings.Contains(texts[1], "command: go test") || !strings.HasSuffix(texts[1], "[cut upstream: Calico keeps only the first 1600 bytes of a tool's result]") {
		t.Fatalf("items %q\nfirst texts %q", labels, texts[:3])
	}
	var whole strings.Builder
	for i, text := range texts[3:] {
		if labels[3+i] != fmt.Sprintf("assistant · part %d/%d", i+1, n) || utf8.RuneCountInString(text) > sessionShowBudgetRunes {
			t.Fatalf("part %d: %q, %d runes", i+1, labels[3+i], utf8.RuneCountInString(text))
		}
		whole.WriteString(text)
	}
	if whole.String() != long {
		t.Fatalf("parts make %d runes, want the message whole (%d)", utf8.RuneCountInString(whole.String()), utf8.RuneCountInString(long))
	}
}
