package calico

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// renameDeviceView is the subset of /api/devices rows asserted by the
// device-rename tests.
type renameDeviceView struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Alias   string `json:"alias"`
	Online  bool   `json:"online"`
	Current bool   `json:"current"`
}

type renameDevicesView struct {
	Devices []renameDeviceView `json:"devices"`
	Hub     struct {
		Name  string `json:"name"`
		Alias string `json:"alias"`
	} `json:"hub"`
}

func (v renameDevicesView) find(id string) *renameDeviceView {
	for i := range v.Devices {
		if v.Devices[i].ID == id {
			return &v.Devices[i]
		}
	}
	return nil
}

// pairDeviceViaAPI mints a pairing code with the master token and redeems it
// through the public /api/pair endpoint, returning the stable device id.
func pairDeviceViaAPI(t *testing.T, h *testAPIHub, kind, name string) string {
	t.Helper()
	_, raw := h.doOwner(http.MethodPost, "/api/pair/new", map[string]any{"kind": kind})
	var nc struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(raw, &nc); err != nil || nc.Code == "" {
		t.Fatalf("pair/new kind=%s: %v body=%s", kind, err, raw)
	}
	resp, raw := h.doOwner(http.MethodPost, "/api/pair", map[string]any{
		"code": nc.Code, "kind": kind, "name": name, "want_token": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pair kind=%s name=%q status=%d body=%s", kind, name, resp.StatusCode, raw)
	}
	var pr struct {
		OK    bool   `json:"ok"`
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &pr); err != nil || !pr.OK || pr.ID == "" {
		t.Fatalf("pair response bad: %s", raw)
	}
	return pr.ID
}

func fetchRenameDevices(t *testing.T, h *testAPIHub) renameDevicesView {
	t.Helper()
	resp, raw := h.doOwner(http.MethodGet, "/api/devices", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/devices = %d: %s", resp.StatusCode, raw)
	}
	var v renameDevicesView
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode /api/devices: %v\n%s", err, raw)
	}
	return v
}

// waitKVContains polls the kv table until key's value contains want, covering
// the asynchronous Auth.save() goroutine spawned by the rename/delete handlers.
func waitKVContains(t *testing.T, db *sql.DB, key, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var raw string
		if err := db.QueryRow(`SELECT v FROM kv WHERE k=?`, key).Scan(&raw); err == nil && strings.Contains(raw, want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	var raw string
	_ = db.QueryRow(`SELECT v FROM kv WHERE k=?`, key).Scan(&raw)
	t.Fatalf("kv %q never contained %q; raw=%s", key, want, raw)
}

func kvRaw(t *testing.T, db *sql.DB, key string) string {
	t.Helper()
	var raw string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k=?`, key).Scan(&raw); err != nil {
		t.Fatalf("read kv %q: %v", key, err)
	}
	return raw
}

// TestNormalizeDeviceAlias locks the trim / rune-length / empty-clears rules
// shared by both rename endpoints.
func TestNormalizeDeviceAlias(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"  我的主机  ", "我的主机", true},
		{"\t构建机-01\n", "构建机-01", true},
		{"   ", "", true}, // blank is a valid "clear to default" request
		{"", "", true},
		{strings.Repeat("字", MaxDeviceAliasRunes), strings.Repeat("字", MaxDeviceAliasRunes), true},
		{strings.Repeat("字", MaxDeviceAliasRunes+1), "", false}, // CJK counts per rune
		{strings.Repeat("a", MaxDeviceAliasRunes), strings.Repeat("a", MaxDeviceAliasRunes), true},
		{strings.Repeat("a", MaxDeviceAliasRunes+1), "", false},
		{"  Hello 🐶  ", "Hello 🐶", true},
	}
	for _, c := range cases {
		got, ok := NormalizeDeviceAlias(c.raw)
		if ok != c.ok || got != c.want {
			t.Errorf("NormalizeDeviceAlias(%q) = (%q, %v), want (%q, %v)", c.raw, got, ok, c.want, c.ok)
		}
	}
}

// TestDeviceRenameBrowserAPI covers the browser/phone rename endpoint on the
// in-memory auth server: set (trimmed, CJK), raw name untouched, clear with
// empty/whitespace, the `name` field alias, over-length 400, unknown 404 and
// auth requirements (master + the device's own token).
func TestDeviceRenameBrowserAPI(t *testing.T) {
	t.Parallel()
	const master = "rename-browser-master-token-0123"
	_, _, h := newTestAuthServer(t, master)
	masterAuth := "Bearer " + master

	rec := doJSONReq(t, h, http.MethodPost, "/api/pair/new", map[string]any{"kind": "browser"}, masterAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair/new = %d: %s", rec.Code, rec.Body.String())
	}
	var nc struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &nc); err != nil || len(nc.Code) != 8 {
		t.Fatalf("bad pair/new body: %s", rec.Body.String())
	}
	rec = doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{
		"code": nc.Code, "kind": "browser", "name": "Mac · Chrome",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("pair = %d: %s", rec.Code, rec.Body.String())
	}
	var pr struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pr); err != nil || pr.ID == "" || pr.Token == "" {
		t.Fatalf("bad pair response: %s", rec.Body.String())
	}
	bid := pr.ID // slug of "Mac · Chrome" -> "mac-chrome"

	rename := func(auth string, body map[string]any) *httptest.ResponseRecorder {
		return doJSONReq(t, h, http.MethodPost, "/api/devices/"+bid+"/rename", body, auth)
	}

	// Happy path: surrounding whitespace trimmed, CJK + emoji preserved.
	rec = rename(masterAuth, map[string]any{"alias": "  寰宇的 Chrome 🐶  "})
	if rec.Code != http.StatusOK {
		t.Fatalf("rename browser = %d: %s", rec.Code, rec.Body.String())
	}
	var rr struct {
		OK    bool   `json:"ok"`
		ID    string `json:"id"`
		Kind  string `json:"kind"`
		Alias string `json:"alias"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rr); err != nil || !rr.OK || rr.ID != bid || rr.Kind != "browser" || rr.Alias != "寰宇的 Chrome 🐶" {
		t.Fatalf("rename response unexpected: %s", rec.Body.String())
	}

	// The list view exposes the additive alias while the raw default name is
	// still reported unchanged (tooltips / secondary display).
	rec = doJSONReq(t, h, http.MethodGet, "/api/devices", nil, masterAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET devices = %d: %s", rec.Code, rec.Body.String())
	}
	var dv renameDevicesView
	if err := json.Unmarshal(rec.Body.Bytes(), &dv); err != nil {
		t.Fatalf("decode devices: %v", err)
	}
	d := dv.find(bid)
	if d == nil {
		t.Fatalf("browser row %q missing from %s", bid, rec.Body.String())
	}
	if d.Alias != "寰宇的 Chrome 🐶" || d.Name != "Mac · Chrome" {
		t.Fatalf("browser row alias=%q name=%q; want alias=%q raw name %q", d.Alias, d.Name, "寰宇的 Chrome 🐶", "Mac · Chrome")
	}

	// The paired browser's own token is authorized to call the rename API
	// (the SPA uses the ?t= device token on the current browser).
	rec = rename("Bearer "+pr.Token, map[string]any{"alias": "设备令牌改名"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "设备令牌改名") {
		t.Fatalf("device-token rename = %d: %s", rec.Code, rec.Body.String())
	}

	// Whitespace-only input clears the alias back to the default.
	rec = rename(masterAuth, map[string]any{"alias": "   "})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"alias":""`) {
		t.Fatalf("clear rename = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doJSONReq(t, h, http.MethodGet, "/api/devices", nil, masterAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET devices after clear = %d: %s", rec.Code, rec.Body.String())
	}
	var cleared renameDevicesView
	if err := json.Unmarshal(rec.Body.Bytes(), &cleared); err != nil {
		t.Fatalf("decode devices after clear: %v", err)
	}
	if d := cleared.find(bid); d == nil || d.Alias != "" {
		alias := "<missing>"
		if d != nil {
			alias = d.Alias
		}
		t.Fatalf("after clear alias=%q, want empty", alias)
	}

	// The `name` field is accepted as an alias phrasing when alias is absent.
	rec = rename(masterAuth, map[string]any{"name": "备用字段名"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "备用字段名") {
		t.Fatalf("name-field rename = %d: %s", rec.Code, rec.Body.String())
	}

	// Over-length (41 runes) -> 400 with the machine-readable code + max.
	rec = rename(masterAuth, map[string]any{"alias": strings.Repeat("名", MaxDeviceAliasRunes+1)})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("over-long rename status=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
	var eb struct {
		Error string `json:"error"`
		Max   int    `json:"max"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &eb); err != nil || eb.Error != "alias_too_long" || eb.Max != MaxDeviceAliasRunes {
		t.Fatalf("over-long error body unexpected: %s", rec.Body.String())
	}

	// Unknown id -> 404.
	rec = doJSONReq(t, h, http.MethodPost, "/api/devices/no-such-device/rename", map[string]any{"alias": "x"}, masterAuth)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown id rename status=%d, want 404 body=%s", rec.Code, rec.Body.String())
	}

	// No credentials -> 401.
	rec = rename("", map[string]any{"alias": "x"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated rename status=%d, want 401", rec.Code)
	}
}

// TestDeviceRenameMachinePersistenceAndReconnect covers the computer side:
// hub-self (id "") and paired remote nodes via /api/machine/rename and the
// unified /api/devices/{id}/rename entry, validation/404s, additive overlay in
// /api/devices and /api/state, real-sqlite restart persistence for both stores,
// alias retention across a node reconnect that reports a new hostname, and
// alias cleanup when the machine device is deleted.
func TestDeviceRenameMachinePersistenceAndReconnect(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "RenamePersistHub")
	// Mirror internal/calico/main.go startup wiring so SetMachineAlias persists.
	loadMachineAliases(hub.sup.db, hub.srv.herdr)

	browserID := pairDeviceViaAPI(t, hub, "browser", "iPhone · Safari")
	nodeID := pairDeviceViaAPI(t, hub, "machine", "build-node-1")
	if nodeID != "build-node-1" {
		t.Fatalf("machine id slug = %q, want build-node-1", nodeID)
	}

	// Hub's own computer (id "").
	resp, raw := hub.doOwner(http.MethodPost, "/api/machine/rename", map[string]any{
		"id": "", "alias": "  寰宇的主力机  ",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hub rename status=%d body=%s", resp.StatusCode, raw)
	}
	var mr struct {
		OK    bool   `json:"ok"`
		ID    string `json:"id"`
		Alias string `json:"alias"`
	}
	if err := json.Unmarshal(raw, &mr); err != nil || !mr.OK || mr.ID != "" || mr.Alias != "寰宇的主力机" {
		t.Fatalf("hub rename response unexpected: %s", raw)
	}
	if got := hub.srv.herdr.MachineAlias(""); got != "寰宇的主力机" {
		t.Fatalf("herdr hub alias = %q", got)
	}

	// A paired remote node.
	resp, raw = hub.doOwner(http.MethodPost, "/api/machine/rename", map[string]any{
		"id": nodeID, "alias": "构建机-01",
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "构建机-01") {
		t.Fatalf("node rename status=%d body=%s", resp.StatusCode, raw)
	}

	// Validation and routing guards on /api/machine/rename.
	resp, raw = hub.doOwner(http.MethodPost, "/api/machine/rename", map[string]any{
		"id": nodeID, "alias": strings.Repeat("机", MaxDeviceAliasRunes+1),
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "alias_too_long") {
		t.Fatalf("machine over-long status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = hub.doOwner(http.MethodPost, "/api/machine/rename", map[string]any{
		"id": "ghost-node", "alias": "x",
	})
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(raw), "machine not found") {
		t.Fatalf("unknown machine status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = hub.doOwner(http.MethodPost, "/api/machine/rename", map[string]any{
		"id": browserID, "alias": "not a machine",
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("browser id on machine endpoint status=%d body=%s, want 404", resp.StatusCode, raw)
	}

	// The unified device endpoint routes a machine-kind id into the fleet store.
	resp, raw = hub.doOwner(http.MethodPost, "/api/devices/"+nodeID+"/rename", map[string]any{
		"alias": "统一入口别名",
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"kind":"machine"`) || !strings.Contains(string(raw), "统一入口别名") {
		t.Fatalf("unified machine rename status=%d body=%s", resp.StatusCode, raw)
	}
	if got := hub.srv.herdr.MachineAlias(nodeID); got != "统一入口别名" {
		t.Fatalf("fleet alias after unified rename = %q", got)
	}

	// /api/devices overlays computer aliases even while the node is offline,
	// and keeps the raw pairing name.
	dv := fetchRenameDevices(t, hub)
	if dv.Hub.Alias != "寰宇的主力机" || dv.Hub.Name != "RenamePersistHub" {
		t.Fatalf("hub view name=%q alias=%q", dv.Hub.Name, dv.Hub.Alias)
	}
	nd := dv.find(nodeID)
	if nd == nil || nd.Kind != "machine" || nd.Alias != "统一入口别名" || nd.Name != "build-node-1" {
		t.Fatalf("node view unexpected: %+v", nd)
	}
	if bd := dv.find(browserID); bd == nil || bd.Alias != "" {
		t.Fatalf("browser should still have no alias: %+v", bd)
	}

	// /api/state carries the additive alias on the hub machine chokepoint.
	resp, raw = hub.doOwner(http.MethodGet, "/api/state", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/state = %d: %s", resp.StatusCode, raw)
	}
	var st struct {
		Machines []Machine `json:"machines"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	var hubMachine *Machine
	for i := range st.Machines {
		if st.Machines[i].ID == "" {
			hubMachine = &st.Machines[i]
		}
	}
	if hubMachine == nil || hubMachine.Alias != "寰宇的主力机" {
		t.Fatalf("state hub machine alias missing: %+v", st.Machines)
	}

	// Browser alias persists through the async Auth.save path.
	resp, raw = hub.doOwner(http.MethodPost, "/api/devices/"+browserID+"/rename", map[string]any{
		"alias": "手机别名 🐶",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("browser rename on peer hub = %d: %s", resp.StatusCode, raw)
	}
	waitKVContains(t, hub.sup.db, "devices", "手机别名 🐶")

	// ── Restart persistence: reload both stores from the same sqlite DB. ──
	auths2 := newAuth(hub.sup.db, hub.token)
	bd := auths2.get(browserID)
	if bd == nil || bd.Alias != "手机别名 🐶" || bd.Name != "iPhone · Safari" {
		t.Fatalf("browser alias did not survive restart: %+v", bd)
	}

	h2 := newHerdr(filepath.Join(hub.dir, "herdr-restart.sock"), "RenamePersistHub", hub.dir)
	loadMachineAliases(hub.sup.db, h2)
	if got := h2.MachineAlias(""); got != "寰宇的主力机" {
		t.Fatalf("hub alias after restart = %q", got)
	}
	if got := h2.MachineAlias(nodeID); got != "统一入口别名" {
		t.Fatalf("node alias after restart = %q", got)
	}
	aliasesKV := kvRaw(t, hub.sup.db, "machine_aliases")
	if !strings.Contains(aliasesKV, "寰宇的主力机") || !strings.Contains(aliasesKV, nodeID) {
		t.Fatalf("machine_aliases kv missing entries: %s", aliasesKV)
	}

	// A node reconnects with a fresh Machine carrying a (possibly changed)
	// reported hostname; the alias is keyed by stable pairing id and survives.
	h2.attach(&Machine{ID: nodeID, Name: "build-node-1", Online: true})
	h2.attach(&Machine{ID: nodeID, Name: "build-node-renamed-host", Online: true})
	var reconnected *Machine
	for _, m := range h2.Machines() {
		if m.ID == nodeID {
			mm := m
			reconnected = &mm
		}
	}
	if reconnected == nil {
		t.Fatal("reconnected node missing from Machines()")
	}
	if reconnected.Alias != "统一入口别名" {
		t.Fatalf("alias lost on reconnect: %q", reconnected.Alias)
	}
	if reconnected.Name != "build-node-renamed-host" {
		t.Fatalf("raw hostname must track the new X-Calico-Name report, got %q", reconnected.Name)
	}

	// ── Deleting a paired machine clears its alias (no stale slug reuse). ──
	doomedID := pairDeviceViaAPI(t, hub, "machine", "doomed-node")
	resp, raw = hub.doOwner(http.MethodPost, "/api/machine/rename", map[string]any{
		"id": doomedID, "alias": "待删除别名",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("doomed rename = %d: %s", resp.StatusCode, raw)
	}
	resp, raw = hub.doOwner(http.MethodPost, "/api/devices/"+doomedID+"/delete", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete machine = %d: %s", resp.StatusCode, raw)
	}
	if hub.srv.auths.get(doomedID) != nil {
		t.Fatal("machine device still present after delete")
	}
	if got := hub.srv.herdr.MachineAlias(doomedID); got != "" {
		t.Fatalf("alias not cleared on delete: %q", got)
	}
	if raw := kvRaw(t, hub.sup.db, "machine_aliases"); strings.Contains(raw, doomedID) {
		t.Fatalf("machine_aliases kv still contains deleted id %q: %s", doomedID, raw)
	}
	// Re-pairing the same name gets a fresh id, never the removed one.
	if againID := pairDeviceViaAPI(t, hub, "machine", "doomed-node"); againID != "doomed-node-2" {
		t.Fatalf("re-paired machine id = %q, want doomed-node-2 (never %q)", againID, doomedID)
	} else if got := hub.srv.herdr.MachineAlias(againID); got != "" {
		t.Fatalf("re-paired machine inherited alias %q", got)
	}
}

// TestMachineAliasStoreUnit exercises the Herdr alias store directly: the
// persistence callback receives a copied map, replacement attach (reconnect)
// keeps the alias and closes the old tunnel, and clearing drops the key.
func TestMachineAliasStoreUnit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := newHerdr(filepath.Join(dir, "missing.sock"), "hub-host", dir)

	var saved map[string]string
	h.LoadMachineAliases(map[string]string{"node-1": "持久别名"}, func(m map[string]string) {
		cp := make(map[string]string, len(m))
		for k, v := range m {
			cp[k] = v
		}
		saved = cp
	})
	if got := h.MachineAlias("node-1"); got != "持久别名" {
		t.Fatalf("loaded alias = %q", got)
	}

	h.SetMachineAlias("", "本机别名")
	h.SetMachineAlias("node-2", "第二台")
	if saved[""] != "本机别名" || saved["node-1"] != "持久别名" || saved["node-2"] != "第二台" {
		t.Fatalf("save callback map = %+v", saved)
	}
	if ms := h.Machines(); ms[0].ID != "" || ms[0].Alias != "本机别名" || ms[0].Name != "hub-host" {
		t.Fatalf("hub machine overlay wrong: %+v", ms[0])
	}

	closed := false
	h.attach(&Machine{ID: "node-1", Name: "old-host", Online: true, close: func() { closed = true }})
	h.attach(&Machine{ID: "node-1", Name: "new-host", Online: true})
	if !closed {
		t.Error("re-attach must close the previous node tunnel")
	}
	var got *Machine
	for _, m := range h.Machines() {
		if m.ID == "node-1" {
			mm := m
			got = &mm
		}
	}
	if got == nil || got.Alias != "持久别名" || got.Name != "new-host" {
		t.Fatalf("reconnect overlay wrong: got=%+v", got)
	}

	h.SetMachineAlias("node-1", "")
	if h.MachineAlias("node-1") != "" {
		t.Fatal("cleared alias still readable")
	}
	if _, ok := saved["node-1"]; ok {
		t.Fatalf("persisted copy must drop cleared key: %+v", saved)
	}
	for _, m := range h.Machines() {
		if m.ID == "node-1" && m.Alias != "" {
			t.Fatalf("Machines overlay still carries cleared alias: %+v", m)
		}
	}
}
