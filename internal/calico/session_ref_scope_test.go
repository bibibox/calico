package calico

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// A paired machine hands a session on by its bare ID, the same command as the
// owner's; a malformed or unknown ID and a short Codex id never read.
func TestSessionRefHandOver(t *testing.T) {
	hub := newTestAPIHub(t, "session-ref-scope")
	h := hub.srv.Routes()
	codexHome := filepath.Join(hub.dir, ".codex")
	t.Setenv("CODEX_HOME", codexHome)
	const full = "019b2a10-7c3e-7d21-9f40-12e1067bf381"
	writeSessionRefRollout(t, codexHome, full)
	code, _ := hub.srv.auths.newCode("machine")
	a, tok, err := hub.srv.auths.redeem(code, "machine", "node-a", "linux")
	if err != nil {
		t.Fatal(err)
	}
	aAuth, owner := "Bearer "+tok, "Bearer "+hub.token
	id := func(session string) string {
		r := doJSONReq(t, h, http.MethodPost, "/api/super/ref", map[string]any{"kind": "codex", "session": session, "title": "讨论"}, aAuth)
		var out struct{ ID string }
		json.Unmarshal(r.Body.Bytes(), &out)
		return out.ID
	}
	ref := id(full)
	// A short Codex id is given no ID; one given an ID before keeps it (read below).
	if r := doJSONReq(t, h, http.MethodPost, "/api/super/ref", map[string]any{"kind": "codex", "session": "e1067bf381"}, aAuth); r.Code != http.StatusBadRequest {
		t.Fatalf("short codex id given an ID: HTTP %d %s", r.Code, r.Body)
	}
	var short string
	if err := inTx(hub.sup.db, func(tx *sql.Tx) error {
		sid, err := registerSession(tx, newSessionKey("codex", "e1067bf381", ""))
		if err != nil {
			return err
		}
		return tx.QueryRow(`INSERT INTO session_ids (kind, machine, session, sid) VALUES ('codex', '', 'e1067bf381', ?) RETURNING 's' || n`, sid).Scan(&short)
	}); err != nil {
		t.Fatal(err)
	}

	hub.sup.mu.Lock()
	hub.sup.st.Workers["wk-a"] = &Worker{ID: "w_1", Name: "wk-a", Kind: "codex", Cwd: "/tmp", Thread: mainThread, Machine: a.ID, Status: "idle", CreatedAt: time.Now()}
	hub.sup.mu.Unlock()
	send := func(auth string, refs ...string) (int, string) {
		t.Helper()
		r := doJSONReq(t, h, http.MethodPost, "/api/super/send", map[string]any{"to": "w1", "text": "go", "session_refs": refs}, auth)
		var out struct{ Trigger string }
		json.Unmarshal(r.Body.Bytes(), &out)
		hub.sup.mu.Lock()
		defer hub.sup.mu.Unlock()
		if tr := hub.sup.findTriggerLocked(out.Trigger); tr != nil {
			return r.Code, tr.Text
		}
		return r.Code, r.Body.String()
	}
	for _, auth := range []string{aAuth, owner} {
		if code, got := send(auth, ref, ref); code != http.StatusAccepted ||
			got != "go\n\n[Referenced sessions, read only what you need:\n- 讨论: `calico session show "+ref+"`]" {
			t.Fatalf("send by %s must carry one bare command: HTTP %d %q", auth, code, got)
		}
	}
	for _, bad := range []string{"s999", ref + ".abcd", "e1"} {
		if code, got := send(aAuth, bad); code != http.StatusBadRequest || !strings.Contains(got, "session ref") {
			t.Fatalf("%s: HTTP %d %s", bad, code, got)
		}
	}

	show := func(handle string) *httptest.ResponseRecorder {
		return doJSONReq(t, h, http.MethodGet, "/api/super/session/"+handle+"?last=1", nil, aAuth)
	}
	if r := show(ref); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "secret three") {
		t.Fatalf("paired machine read: HTTP %d %s", r.Code, r.Body)
	}
	// A short Codex id never reaches the suffix-matching lookup.
	if r := show(short); r.Code != http.StatusBadRequest || strings.Contains(r.Body.String(), "secret") {
		t.Fatalf("short codex id: HTTP %d %s", r.Code, r.Body)
	}

	// The CLI reads it whole only when asked with --full.
	t.Setenv("CALICO_HOME", hub.dir)
	for name, v := range map[string]string{"addr": hub.http.URL, "token": hub.token} {
		if err := os.WriteFile(filepath.Join(hub.dir, name), []byte(v+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cli := func(args ...string) string {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout := os.Stdout
		os.Stdout = w
		err = cliSession(args)
		os.Stdout = stdout
		w.Close()
		out, _ := io.ReadAll(r)
		if err != nil {
			t.Fatalf("calico session %q: %v", args, err)
		}
		return string(out)
	}
	if out := cli("show", ref, "--full"); !strings.Contains(out, "\nitems 1-3 of 3 on this page") || !strings.Contains(out, "secret one") ||
		!strings.Contains(out, "secret three") {
		t.Fatalf("show --full:\n%s", out)
	}
	if out := cli("show", ref); !strings.Contains(out, "\nvisible messages 1-3 of 3 on this page") || strings.Contains(out, "items") {
		t.Fatalf("plain show changed:\n%s", out)
	}
}

// --session-ref is repeatable on spawn and send and travels as its own field.
func TestSessionRefCLIFlags(t *testing.T) {
	t.Parallel()
	sb, err := parseSpawn([]string{"--session-ref", "e5:1", "do it", "--session-ref", "e7:2"}, nil, true)
	if err != nil || !reflect.DeepEqual(sb["session_refs"], []string{"e5:1", "e7:2"}) || sb["task"] != "do it" {
		t.Fatalf("spawn: %v %+v", err, sb)
	}
	nb, err := parseSend([]string{"wk-a", "--session-ref=e5:1", "go"}, nil, true)
	if err != nil || !reflect.DeepEqual(nb["session_refs"], []string{"e5:1"}) || nb["text"] != "go" {
		t.Fatalf("send: %v %+v", err, nb)
	}
	if nb, _ := parseSend([]string{"wk-a", "go"}, nil, true); nb["session_refs"] != nil {
		t.Fatalf("no flag, no field: %+v", nb)
	}
}

func writeSessionRefRollout(t *testing.T, root, id string) {
	t.Helper()
	dir := filepath.Join(root, "sessions", "2026", "12", "16")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	line := func(v any) {
		raw, _ := json.Marshal(v)
		b.Write(raw)
		b.WriteByte('\n')
	}
	line(map[string]any{"type": "session_meta", "payload": map[string]any{"id": id, "cwd": root}})
	for i, text := range []string{"secret one", "secret two", "secret three"} {
		role, typ := "user", "input_text"
		if i == 1 {
			role, typ = "assistant", "output_text"
		}
		line(map[string]any{"type": "response_item", "payload": map[string]any{
			"type": "message", "role": role, "content": []map[string]any{{"type": typ, "text": text}},
		}})
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-12-16T00-00-00-"+id+".jsonl"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}
