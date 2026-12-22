package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// opID is an operation ID as the page makes one, n its random part.
func opID(n int) string { return fmt.Sprintf("%d.%032x", time.Now().UnixMilli(), n) }

// postOp posts a command as operation op ("" none): its status, -1 for none,
// and reply.
func postOp(h *testAPIHub, op, action string, target, input map[string]any) (int, map[string]any) {
	b, _ := json.Marshal(map[string]any{"target": target, "input": input})
	req, _ := http.NewRequest(http.MethodPost, h.http.URL+"/api/session/"+action, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Content-Type", "application/json")
	if op != "" {
		req.Header.Set(opHeader, op)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return -1, nil
	}
	defer resp.Body.Close()
	var v map[string]any
	json.NewDecoder(resp.Body).Decode(&v)
	return resp.StatusCode, v
}

// A delivery under an operation ID answers as it did, plus how far its
// message got; it runs once: the same again gets its answer, other content
// under its ID or an ID out of its window runs nothing, and nor does one a
// Hub before a restart ran.
func TestSessionOperation(t *testing.T) {
	r := newPaneRig(t)
	var mu sync.Mutex
	prompting := "" // how herdr takes a prompt: "refuse" refuses it, "drop" takes it and never answers
	startFakeHerdrSocket(t, filepath.Join(r.h.dir, "herdr.sock"), func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		as := prompting
		mu.Unlock()
		if method == "agent.prompt" && as == "refuse" {
			return nil, &HerdrError{Code: "agent_not_ready", Message: "agent is starting"}, false
		}
		res, herr, _ := r.herdr(method, p)
		return res, herr, method == "agent.prompt" && as == "drop"
	})
	hi, other := map[string]any{"text": "hi"}, map[string]any{"text": "other"}
	a, b, c, d, e := opID(1), opID(2), opID(3), opID(4), opID(5)
	old := fmt.Sprintf("%d.%032x", time.Now().Add(-2*opWindow).UnixMilli(), 6)
	for _, k := range []struct {
		why, op, action      string
		target, input        map[string]any
		prompting            string
		code                 int
		says, delivery, sent string
	}{
		{"no operation: as it was", "", "prompt", r.mine, hi, "", 200, "", "<nil>", "prompt w1:p1 hi"},
		{"its chat", a, "prompt", r.mine, hi, "", 200, "", "written", "prompt w1:p1 hi"},
		{"the same again: its answer, sent once", a, "prompt", r.mine, hi, "", 200, "", "written", ""},
		{"its ID on other text", a, "prompt", r.mine, other, "", 409, "operation_conflict", "rejected", ""},
		{"its ID on another session", a, "keys", r.shell, map[string]any{"keys": []string{"enter"}}, "", 409, "operation_conflict", "rejected", ""},
		{"an old run's chat", b, "prompt", with(r.mine, "binding", "old"), hi, "", 409, "target_changed", "rejected", ""},
		{"typed into a shell", c, "text", r.shell, map[string]any{"text": "ls", "enter": true}, "", 200, "", "written", "text w2:p1 ls; keys w2:p1 [enter]"},
		{"herdr refuses it", d, "prompt", r.mine, hi, "refuse", 409, "", "rejected", ""},
		{"herdr took it, its answer lost", e, "prompt", r.mine, hi, "drop", 502, "", "unknown", "prompt w1:p1 hi"},
		{"that again: not sent again", e, "prompt", r.mine, hi, "", 502, "", "unknown", ""},
		{"an ID past its window", old, "prompt", r.mine, hi, "", 409, "operation_unknown", "unknown", ""},
		{"not an ID", "1.x", "prompt", r.mine, hi, "", 400, "bad_command", "rejected", ""},
	} {
		mu.Lock()
		prompting = k.prompting
		mu.Unlock()
		n := len(r.sentNow())
		code, body := postOp(r.h, k.op, k.action, k.target, k.input)
		sent := strings.Join(r.sentNow()[n:], "; ")
		if code != k.code || !strings.Contains(fmt.Sprint(body["code"]), k.says) || fmt.Sprint(body["delivery"]) != k.delivery || sent != k.sent {
			t.Fatalf("%s: %d %v, sent %q; want %d %q %s, sent %q", k.why, code, body, sent, k.code, k.says, k.delivery, k.sent)
		}
	}

	restart := func() {
		ops := &r.h.srv.ops
		ops.mu.Lock()
		ops.m = nil // only the database remembers
		ops.mu.Unlock()
	}
	n := len(r.sentNow())
	restart()
	if code, body := postOp(r.h, a, "prompt", r.mine, other); code != 409 || body["code"] != "operation_conflict" || body["delivery"] != "rejected" {
		t.Fatalf("its ID on other text after a restart: %d %v", code, body)
	}
	if code, body := postOp(r.h, a, "prompt", r.mine, hi); code != 409 || body["code"] != "operation_unknown" || body["delivery"] != "unknown" {
		t.Fatalf("its own text after the other: %d %v", code, body)
	}
	restart()
	if code, body := postOp(r.h, a, "prompt", r.mine, other); code != 409 || body["code"] != "operation_conflict" || body["delivery"] != "rejected" {
		t.Fatalf("its ID on other text after a second restart: %d %v", code, body)
	}
	if code, body := postOp(r.h, a, "prompt", r.mine, hi); code != 409 || body["code"] != "operation_unknown" || body["delivery"] != "unknown" {
		t.Fatalf("the same again after a restart: %d %v", code, body)
	}
	// Its record failing, an ID can't be told from one run before a restart.
	if _, err := r.h.srv.sup.db.Exec(`DROP TABLE integration_dedup`); err != nil {
		t.Fatal(err)
	}
	if code, body := postOp(r.h, opID(7), "prompt", r.mine, hi); code != 503 || body["code"] != "operation_unrecorded" || body["delivery"] != "unknown" {
		t.Fatalf("its record failing: %d %v", code, body)
	}
	if sent := r.sentNow()[n:]; len(sent) != 0 {
		t.Fatalf("sent after a restart: %q", sent)
	}
}

// The same operation twice at once runs once: the second waits for the
// first and gets its answer.
func TestSessionOperationRunsOnce(t *testing.T) {
	r := newPaneRig(t)
	key := "sid " + r.sid
	unlock, err := r.h.srv.commands.lock(t.Context(), []string{key})
	if err != nil {
		t.Fatal(err)
	}
	op := opID(1)
	got := make(chan string, 2)
	for range 2 {
		go func() {
			code, body := postOp(r.h, op, "prompt", r.mine, map[string]any{"text": "hi"})
			got <- fmt.Sprint(code, body)
		}()
	}
	waitUntil(t, 5*time.Second, "both to wait their turn", func() bool { return r.users(key) == 3 })
	unlock()
	one, two := <-got, <-got
	if sent := r.sentNow(); len(sent) != 1 || one != two || !strings.Contains(one, "200 map[delivery:written ok:true]") {
		t.Fatalf("one operation twice at once: %q / %q, sent %q", one, two, sent)
	}
}

// What an answer says of its message: a launch's first NDJSON line goes out
// at once, accepted; the rest as the send went here, or, gone to a node, as
// its answer tells. The answer is kept field for field.
func TestOperationDelivery(t *testing.T) {
	w := httptest.NewRecorder()
	o := &opWriter{ResponseWriter: w, note: &opNote{}}
	o.Header().Set("Content-Type", "application/x-ndjson")
	o.WriteHeader(200)
	o.Write([]byte(`{"pane_id":"w9:p1","starting":true}` + "\n"))
	o.Flush()
	if want := `{"delivery":"accepted","pane_id":"w9:p1","starting":true}` + "\n"; !w.Flushed || w.Body.String() != want {
		t.Fatalf("first line: flushed %v %q", w.Flushed, w.Body)
	}
	o.note.at = "unsure"
	o.Write([]byte(`{"pane_id":"w9:p1","sent":false,"warning":"x"}` + "\n"))
	o.finish()
	if last := strings.SplitAfter(w.Body.String(), "\n")[1]; last != `{"delivery":"unknown","pane_id":"w9:p1","sent":false,"warning":"x"}`+"\n" {
		t.Fatalf("last line: %q", last)
	}

	for _, c := range []struct {
		action, at string
		code       int
		body, want string
	}{
		{"prompt", "", 409, `{"code":"target_changed","error":"x"}`, "rejected"},
		{"prompt", "", 503, `{"code":"machine_offline","error":"x"}`, "rejected"},
		{"prompt", "", 502, `{"error":"herdr down"}`, "rejected"},
		{"prompt", "written", 200, `{}`, "written"},
		{"prompt", "unsure", 502, `{"error":"herdr agent.prompt: EOF"}`, "unknown"},
		{"text", "unsure", 409, `{"error":"enter refused"}`, "unknown"},
		{"external-send", "confirmed", 200, `{"ok":true}`, "confirmed"},
		{"external-send", "held", 202, `{"ok":true,"note":"x"}`, "held"},
		{"external-send", "written", 202, `{"ok":true,"note":"x"}`, "written"}, // its transcript did not show it: no proof of a hold
		{"resume-send", "", 202, `{"pane_id":"w9:p1","sent":false}`, "rejected"},
		// gone to its node
		{"prompt", "sending", 200, `{"ok":true}`, "written"},
		{"prompt", "sending", 409, `{"code":"input_pending","error":"x"}`, "rejected"},
		{"prompt", "sending", 502, `{"error":"转发到 mac 失败"}`, "unknown"},
		{"external-send", "sending", 202, `{"ok":true,"note":"x"}`, "written"},                // a 202 alone proves no hold
		{"external-send", "sending", 202, `{"delivery":"held","ok":true,"note":"x"}`, "held"}, // its node's own word stands
		{"resume-send", "sending", 202, `{"pane_id":"w9:p1@mac","sent":false}`, "unknown"},
	} {
		w := httptest.NewRecorder()
		o := &opWriter{ResponseWriter: w, note: &opNote{at: c.at}}
		o.Header().Set("Content-Type", "application/json")
		o.Header().Set("Content-Length", fmt.Sprint(len(c.body)+1))
		o.WriteHeader(c.code)
		o.Write([]byte(c.body + "\n"))
		o.finish()
		var got, was map[string]any
		json.Unmarshal(w.Body.Bytes(), &got)
		json.Unmarshal([]byte(c.body), &was)
		d := got["delivery"]
		delete(got, "delivery")
		delete(was, "delivery")
		if w.Code != c.code || d != c.want || fmt.Sprint(got) != fmt.Sprint(was) || w.Header().Get("Content-Length") != "" {
			t.Fatalf("%s %s %d %s: %d %q", c.action, c.at, c.code, c.body, w.Code, w.Body)
		}
	}
}

// A paste whose text went in and whose enter herdr then refused went partly:
// unknown, never rejected, and no retry may paste it again (opWrote). Refused
// before anything went, it is rejected and free to retry.
func TestOperationPartlyWritten(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "herdr.sock")
	var mu sync.Mutex
	var sent []string
	startFakeHerdrSocket(t, sock, func(method string, _ map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(method, "pane.send_") {
			sent = append(sent, method)
		}
		if method == "pane.send_keys" {
			return nil, &HerdrError{Code: "agent_not_ready", Message: "enter refused"}, false
		}
		return map[string]any{}, nil, false
	})
	h := newHerdr(sock, "hub", dir)
	failed := opReply{Error: json.RawMessage(`"x"`)}

	note := &opNote{}
	ctx := context.WithValue(t.Context(), opNoteKey{}, note)
	opSending(ctx)
	err := h.sendBracketedPrompt(ctx, "w1:p1", "hi")
	opSent(ctx, err)
	mu.Lock()
	got := fmt.Sprint(sent)
	mu.Unlock()
	if d := (&opWriter{note: note, code: 409}).deliveryOf(failed); err == nil || !opWrote(ctx) || d != "unknown" || got != "[pane.send_text pane.send_keys]" {
		t.Fatalf("text in, enter refused: %v, wrote %v, %s, sent %s", err, opWrote(ctx), d, got)
	}

	note = &opNote{}
	ctx = context.WithValue(t.Context(), opNoteKey{}, note)
	opSending(ctx)
	opSent(ctx, &HerdrError{Code: "agent_not_ready", Message: "starting"})
	if d := (&opWriter{note: note, code: 409}).deliveryOf(failed); opWrote(ctx) || d != "rejected" {
		t.Fatalf("refused before anything went: wrote %v, %s", opWrote(ctx), d)
	}
}

// Several Antigravity instances, none owning the conversation: one whose send
// failed in transport may have taken it, so an operation's message goes to no
// other; only not_found moves on. Without an operation it moves on as it did.
func TestOperationAgyGoesOnce(t *testing.T) {
	home := t.TempDir()
	daemonDir := filepath.Join(home, ".gemini", "antigravity", "daemon")
	if err := os.MkdirAll(daemonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		forgetAgyServer()
		forgetDesktopRows()
	})
	var mu sync.Mutex
	dropped := 0
	drop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == agyService+"SendUserCascadeMessage" {
			mu.Lock()
			dropped++
			mu.Unlock()
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close() // it may have taken it; its answer is lost
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(404)
		json.NewEncoder(w).Encode(map[string]string{"code": "not_found", "message": "cascade not found"})
	}))
	t.Cleanup(drop.Close)
	next, sent, smu := mockAgyConnectServer(t, false, "csrf", map[string]bool{}, true)
	for name, port := range map[string]int{"hub_1.json": portOfURL(t, drop.URL), "ls_ws1.json": portOfURL(t, next.URL)} {
		b, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "httpPort": port, "csrfToken": "csrf"})
		if err := os.WriteFile(filepath.Join(daemonDir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	srv := &Server{home: home}
	count := func() (int, int) {
		mu.Lock()
		smu.Lock()
		defer mu.Unlock()
		defer smu.Unlock()
		return dropped, len(*sent)
	}

	forgetAgyServer()
	err := srv.agyAppSend(context.WithValue(t.Context(), opNoteKey{}, &opNote{}), "conv-x", "hi")
	if d, n := count(); err == nil || d != 1 || n != 0 {
		t.Fatalf("an operation's: %v, dropped %d, sent on %d", err, d, n)
	}
	forgetAgyServer()
	err = srv.agyAppSend(t.Context(), "conv-x", "hi")
	if d, n := count(); err != nil || d != 2 || n != 1 {
		t.Fatalf("without an operation: %v, dropped %d, sent on %d", err, d, n)
	}
}

// Only a transcript line carrying all of the message proves the session took
// this one: its first 40 characters may be another's.
func TestPeerTakenWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	head := strings.Repeat("请", 40)
	queue := func(text string) string {
		return string(jsonNoEscape(map[string]any{"type": "queue-operation", "content": peerEnvelope(text)})) + "\n"
	}
	peer := func(text string) string {
		return string(jsonNoEscape(map[string]any{"origin": "peer", "message": map[string]any{"content": peerEnvelope(text)}})) + "\n"
	}
	for _, c := range []struct {
		why, log, text string
		taken, whole   bool
	}{
		{"all of it queued", queue(head + "甲"), head + "甲", true, true},
		{"all of it as a peer line", peer("a \"quoted\"\nline"), "a \"quoted\"\nline", true, true},
		{"only its first words", queue(head + "乙"), head + "甲", true, false},
		{"another, then it", queue(head+"乙") + peer(head+"甲"), head + "甲", true, true},
		{"not there", queue("别的"), head + "甲", false, false},
	} {
		if err := os.WriteFile(path, []byte(c.log), 0o600); err != nil {
			t.Fatal(err)
		}
		if taken, whole := peerTaken(path, 0, c.text, 50*time.Millisecond); taken != c.taken || whole != c.whole {
			t.Fatalf("%s: taken %v whole %v", c.why, taken, whole)
		}
	}
}
