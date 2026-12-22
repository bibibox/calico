package calico

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// encodeVarint encodes an unsigned integer as protobuf base-128 varint.
func testEncodeVarint(v uint64) []byte {
	var out []byte
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}

// buildTestCursorRootBlob builds a protobuf blob matching Cursor store.db's
// root layout: repeated field 1 (32-byte raw SHA-256 blob IDs) and optional
// field 26 (updatedAt Unix-ms timestamp).
func buildTestCursorRootBlob(t *testing.T, blobIDs []string, updatedAtMs int64) []byte {
	t.Helper()
	var buf []byte
	for _, id := range blobIDs {
		raw, err := hex.DecodeString(id)
		if err != nil || len(raw) != 32 {
			t.Fatalf("invalid 32-byte hex blob id %q", id)
		}
		buf = append(buf, 0x0a, 0x20) // field 1, wire type 2, len 32
		buf = append(buf, raw...)
	}
	if updatedAtMs > 0 {
		buf = append(buf, testEncodeVarint((26<<3)|0)...) // field 26, wire type 0
		buf = append(buf, testEncodeVarint(uint64(updatedAtMs))...)
	}
	return buf
}

// writeTestCursorStore creates a synthetic Cursor SQLite store.db with the given
// JSON message blobs in order. When keepWAL is true, the last message is written
// in WAL mode without checkpointing so a live -wal file stays on disk.
func writeTestCursorStore(t *testing.T, chatDir, agentID, name string, createdAtMs, updatedAtMs int64, messages []map[string]any, keepWAL bool) string {
	t.Helper()
	if err := os.MkdirAll(chatDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(chatDir, "store.db")
	db, err := sql.Open("sqlite", sqliteFileURI(dbPath, "_pragma=busy_timeout(2000)"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if db != nil {
			_ = db.Close()
		}
	}()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE IF NOT EXISTS blobs (id TEXT PRIMARY KEY, data BLOB); CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT);`); err != nil {
		t.Fatal(err)
	}

	writeBlobs := func(msgs []map[string]any) {
		var ids []string
		for _, m := range msgs {
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(b)
			bid := hex.EncodeToString(sum[:])
			if _, err := db.Exec(`INSERT OR REPLACE INTO blobs (id, data) VALUES (?, ?)`, bid, b); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, bid)
		}
		root := buildTestCursorRootBlob(t, ids, updatedAtMs)
		rootSum := sha256.Sum256(root)
		rootID := hex.EncodeToString(rootSum[:])
		if _, err := db.Exec(`INSERT OR REPLACE INTO blobs (id, data) VALUES (?, ?)`, rootID, root); err != nil {
			t.Fatal(err)
		}
		metaJSON, err := json.Marshal(map[string]any{
			"agentId":          agentID,
			"latestRootBlobId": rootID,
			"name":             name,
			"mode":             "default",
			"createdAt":        createdAtMs,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES ('0', ?)`, hex.EncodeToString(metaJSON)); err != nil {
			t.Fatal(err)
		}
	}

	if keepWAL && len(messages) > 1 {
		writeBlobs(messages[:len(messages)-1])
		_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		// Hold a read transaction on a second connection so closing the writer
		// leaves uncommitted WAL frames in store.db-wal for testing live WAL reads.
		reader, err := sql.Open("sqlite", sqliteFileURI(dbPath, "_pragma=busy_timeout(2000)"))
		if err != nil {
			t.Fatal(err)
		}
		tx, err := reader.Begin()
		if err != nil {
			reader.Close()
			t.Fatal(err)
		}
		var dummy int
		_ = tx.QueryRow(`SELECT count(*) FROM meta`).Scan(&dummy)
		writeBlobs(messages)
		_ = db.Close()
		db = nil
		t.Cleanup(func() {
			_ = tx.Rollback()
			_ = reader.Close()
		})
	} else {
		writeBlobs(messages)
		if !keepWAL {
			_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
			_ = db.Close()
			db = nil
			_ = os.Remove(dbPath + "-wal")
			_ = os.Remove(dbPath + "-shm")
		}
	}
	return dbPath
}

func writeTestCursorSidecar(t *testing.T, chatDir string, meta map[string]any) {
	t.Helper()
	b, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chatDir, "meta.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestParseCursorRootBlobIDs(t *testing.T) {
	t.Parallel()
	id1 := strings.Repeat("aa", 32)
	id2 := strings.Repeat("bb", 32)
	const ts int64 = 1796790276383

	// Mix valid field 1 refs, non-32-byte field 1 (ignored), other wire types, and field 26 timestamp.
	var data []byte
	data = append(data, buildTestCursorRootBlob(t, []string{id1}, 0)...)
	data = append(data, 0x0a, 0x03, 'a', 'b', 'c')        // field 1 len 3 (skip)
	data = append(data, (5<<3)|2, 0x02, 0x01, 0x02)       // field 5 bytes
	data = append(data, (6<<3)|1, 1, 2, 3, 4, 5, 6, 7, 8) // field 6 fixed64
	data = append(data, (7<<3)|5, 1, 2, 3, 4)             // field 7 fixed32
	data = append(data, buildTestCursorRootBlob(t, []string{id2}, ts)...)

	ids, gotTS := parseCursorRootBlobIDs(data)
	if !slices.Equal(ids, []string{id1, id2}) {
		t.Fatalf("ids = %v, want [%s %s]", ids, id1, id2)
	}
	if gotTS != ts {
		t.Fatalf("updatedAtMs = %d, want %d", gotTS, ts)
	}

	// Corrupt / truncated / empty inputs must never panic.
	for _, bad := range [][]byte{nil, {}, {0x0a, 0x20, 0x01, 0x02}, {0xff, 0xff, 0xff}, {0x0e}} {
		gotIDs, _ := parseCursorRootBlobIDs(bad)
		if len(gotIDs) != 0 {
			t.Errorf("corrupt input %x yielded unexpected ids %v", bad, gotIDs)
		}
	}
}

func TestCursorStoreTranscriptParsingAndPaging(t *testing.T) {
	setupTCCGuardTest(t)
	forgetCursorCaches()
	t.Cleanup(forgetCursorCaches)

	tmp := t.TempDir()
	wsDir := filepath.Join(tmp, "demo-repo")
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	nowMs := time.Now().UnixMilli()
	msgs := []map[string]any{
		{"role": "system", "content": "You are an assistant."},
		{"role": "user", "content": "<user_info>\nOS Version: darwin\n\nWorkspace Path: " + wsDir + "\n</user_info>"},
		{"role": "user", "content": []map[string]any{
			{"type": "text", "text": "<timestamp>Wednesday, Dec 9, 2026</timestamp>\n<user_query>\nInspect main.go and run tests\n</user_query>"},
		}},
		{"role": "assistant", "content": []map[string]any{
			{"type": "reasoning", "text": "Let me inspect main.go first."},
			{"type": "text", "text": "Checking main.go now."},
			{"type": "tool-call", "toolCallId": "tc-1", "toolName": "Read", "args": map[string]any{"path": "main.go"}},
		}},
		{"role": "tool", "content": []map[string]any{
			// Source file containing "Exit code: 1" must NOT falsely mark a Read tool as errored.
			{"type": "tool-result", "toolCallId": "tc-1", "toolName": "Read", "result": "package main\nExit code: 1\n"},
		}},
		{"role": "assistant", "content": []map[string]any{
			{"type": "tool-call", "toolCallId": "tc-2", "toolName": "Shell", "args": map[string]any{"command": "go test ./..."}},
		}},
		{"role": "tool", "content": []map[string]any{
			{"type": "tool-result", "toolCallId": "tc-2", "toolName": "Shell", "result": "Exit code: 1\nFAIL"},
		}},
		{"role": "assistant", "content": []map[string]any{
			{"type": "tool-call", "toolCallId": "tc-3", "toolName": "Shell", "args": map[string]any{"command": "echo ok"}},
		}},
		{"role": "tool", "content": []map[string]any{
			{"type": "tool-result", "toolCallId": "tc-3", "toolName": "Shell", "result": "printed literal Exit code: 1 mid-line\nExit code: 0\n"},
		}},
		{"role": "assistant", "content": []map[string]any{
			{"type": "text", "text": "Tests failed in main_test.go."},
		}},
	}

	// Cleanly closed WAL database (no -wal/-shm files on disk).
	storePath := writeTestCursorStore(t, filepath.Join(tmp, "chat-closed"), "11111111-1111-1111-1111-111111111111", "New Agent", nowMs-5000, nowMs, msgs, false)

	sum, ok := inspectCursorStore(storePath)
	if !ok {
		t.Fatal("inspectCursorStore failed on cleanly closed store.db")
	}
	if sum.cwd != wsDir {
		t.Fatalf("cwd = %q, want %q", sum.cwd, wsDir)
	}
	if sum.title != "Inspect main.go and run tests" {
		t.Fatalf("title = %q, want first user query", sum.title)
	}

	tr := newTranscript(storePath, "cursor-store")
	tr.openTail()
	if len(tr.msgs) != 7 {
		t.Fatalf("got %d messages, want 7: %+v", len(tr.msgs), tr.msgs)
	}
	if tr.msgs[0].Kind != "user" || tr.msgs[0].Text != "Inspect main.go and run tests" {
		t.Fatalf("msg[0] = %+v", tr.msgs[0])
	}
	if tr.msgs[1].Kind != "thought" || !strings.Contains(tr.msgs[1].Text, "inspect main.go") {
		t.Fatalf("msg[1] = %+v", tr.msgs[1])
	}
	if tr.msgs[2].Kind != "assistant" || tr.msgs[2].Phase != "interim" {
		t.Fatalf("msg[2] = %+v (want interim assistant)", tr.msgs[2])
	}
	if tr.msgs[3].Kind != "tool" || tr.msgs[3].Error || tr.msgs[3].Status != "done" || !strings.Contains(tr.msgs[3].Output, "package main") {
		t.Fatalf("msg[3] = %+v (want non-errored completed Read tool)", tr.msgs[3])
	}
	if tr.msgs[4].Kind != "tool" || !tr.msgs[4].Error || tr.msgs[4].Status != "error" {
		t.Fatalf("msg[4] = %+v (want failed Shell tool)", tr.msgs[4])
	}
	if tr.msgs[5].Kind != "tool" || tr.msgs[5].Error || tr.msgs[5].Status != "done" {
		t.Fatalf("msg[5] = %+v (want succeeded Shell tool despite mid-line text)", tr.msgs[5])
	}
	if tr.msgs[6].Kind != "assistant" || tr.msgs[6].Phase != "" || tr.msgs[6].Text != "Tests failed in main_test.go." {
		t.Fatalf("msg[6] = %+v", tr.msgs[6])
	}
	if tr.update() {
		t.Fatal("unchanged store.db should report update() == false")
	}

	// Active WAL database with uncommitted WAL frames must read latest messages too.
	walStore := writeTestCursorStore(t, filepath.Join(tmp, "chat-wal"), "22222222-2222-2222-2222-222222222222", "WAL Chat", nowMs-5000, nowMs, msgs, true)
	trWAL := newTranscript(walStore, "cursor-store")
	trWAL.openTail()
	if len(trWAL.msgs) != 7 || trWAL.msgs[6].Text != "Tests failed in main_test.go." {
		t.Fatalf("WAL store read %d msgs (last=%+v), want all 7 including WAL tail", len(trWAL.msgs), trWAL.msgs[len(trWAL.msgs)-1])
	}

	// Long conversation pagination via openTail + earlierMessages.
	var longMsgs []map[string]any
	for i := 1; i <= 40; i++ {
		longMsgs = append(longMsgs,
			map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nQuestion " + strconvFormatInt(int64(i)) + "\n</user_query>"}}},
			map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "Answer " + strconvFormatInt(int64(i))}}},
		)
	}
	longStore := writeTestCursorStore(t, filepath.Join(tmp, "chat-long"), "33333333-3333-3333-3333-333333333333", "Long", nowMs-5000, nowMs, longMsgs, false)
	trLong := newTranscript(longStore, "cursor-store")
	trLong.openTail()
	if len(trLong.msgs) != maxMessages {
		t.Fatalf("tail len = %d, want %d", len(trLong.msgs), maxMessages)
	}
	cur := trLong.earlierCursor()
	if cur <= 1 {
		t.Fatalf("earlierCursor = %d, want > 1", cur)
	}
	// Pages are whole turns: 15 back falls in Question 3's.
	older, nextCur := earlierMessages(longStore, "cursor-store", 0, cur, 15)
	if len(older) != 16 || nextCur <= 1 || older[0].Text != "Question 3" || older[1].Phase != "final" {
		t.Fatalf("first earlier page: len=%d nextCur=%d, want Question 3 to Answer 10 and a cursor", len(older), nextCur)
	}
	oldest, topCur := earlierMessages(longStore, "cursor-store", 0, nextCur, 15)
	if len(oldest) != 4 || topCur != 0 || oldest[0].Text != "Question 1" || !oldest[0].First {
		t.Fatalf("top earlier page: len=%d topCur=%d first=%+v", len(oldest), topCur, oldest)
	}

	// Corrupt / empty / missing store.db tolerance.
	corrupt := filepath.Join(tmp, "corrupt", "store.db")
	_ = os.MkdirAll(filepath.Dir(corrupt), 0o700)
	_ = os.WriteFile(corrupt, []byte("not-a-sqlite-file"), 0o600)
	if _, ok := inspectCursorStore(corrupt); ok {
		t.Fatal("corrupt store.db must not validate")
	}
	trBad := newTranscript(corrupt, "cursor-store")
	trBad.openTail()
	if len(trBad.msgs) != 0 {
		t.Fatalf("corrupt store.db returned %d msgs", len(trBad.msgs))
	}
}

func TestCursorTranscriptJSONLParsing(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	p := filepath.Join(tmp, "transcript.jsonl")
	lines := strings.Join([]string{
		`{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>Today</timestamp>\n<user_query>\nRefactor parser\n</user_query>"}]}}`,
		`{"role":"assistant","message":{"content":[{"type":"text","text":"Reading file now."},{"type":"tool_use","name":"Read","input":{"path":"parser.go"}}]}}`,
		`not valid json at all`,
		`{"role":"assistant","message":{"content":[{"type":"text","text":"Done refactoring."}]}}`,
		`{"type":"turn_ended","status":"success"}`,
		`{"role":"user","message":{"content":[{"type":"text","text":"Run check"}]}}`,
		`{"type":"turn_ended","status":"error","error":"Rate limit reached"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(p, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := firstUserLine(p, "cursor-transcript"); got != "Refactor parser" {
		t.Fatalf("firstUserLine = %q, want %q", got, "Refactor parser")
	}
	tr := newTranscript(p, "cursor-transcript")
	tr.openTail()
	if len(tr.msgs) != 6 {
		t.Fatalf("got %d msgs, want 6: %+v", len(tr.msgs), tr.msgs)
	}
	if tr.msgs[0].Kind != "user" || tr.msgs[0].Text != "Refactor parser" {
		t.Fatalf("msg[0] = %+v", tr.msgs[0])
	}
	if tr.msgs[1].Kind != "assistant" || tr.msgs[1].Phase != "interim" {
		t.Fatalf("msg[1] = %+v", tr.msgs[1])
	}
	if tr.msgs[2].Kind != "tool" || tr.msgs[2].Name != "Read" || tr.msgs[2].Status != "done" {
		t.Fatalf("msg[2] = %+v", tr.msgs[2])
	}
	if tr.msgs[3].Kind != "assistant" || tr.msgs[3].Text != "Done refactoring." {
		t.Fatalf("msg[3] = %+v", tr.msgs[3])
	}
	if tr.msgs[4].Kind != "user" || tr.msgs[4].Text != "Run check" {
		t.Fatalf("msg[4] = %+v", tr.msgs[4])
	}
	if tr.msgs[5].Kind != "assistant" || !tr.msgs[5].Error || !strings.Contains(tr.msgs[5].Text, "Rate limit reached") {
		t.Fatalf("msg[5] = %+v", tr.msgs[5])
	}
}

func writeTestCursorIDEStorage(t *testing.T, userDir string, workspaces map[string]string, headers []struct {
	id, wsID, title      string
	created, updated     int64
	archived, sub, draft bool
}) {
	t.Helper()
	for wsID, folder := range workspaces {
		wsDir := filepath.Join(userDir, "workspaceStorage", wsID)
		if err := os.MkdirAll(wsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(map[string]string{"folder": "file://" + folder})
		if err := os.WriteFile(filepath.Join(wsDir, "workspace.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gdir := filepath.Join(userDir, "globalStorage")
	if err := os.MkdirAll(gdir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(gdir, "state.vscdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE composerHeaders (composerId TEXT PRIMARY KEY, workspaceId TEXT, createdAt INTEGER, lastUpdatedAt INTEGER, isArchived INTEGER, isSubagent INTEGER, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	for _, h := range headers {
		val, _ := json.Marshal(map[string]any{"name": h.title, "isDraft": h.draft})
		arch, sub := 0, 0
		if h.archived {
			arch = 1
		}
		if h.sub {
			sub = 1
		}
		if _, err := db.Exec(`INSERT INTO composerHeaders VALUES (?, ?, ?, ?, ?, ?, ?)`, h.id, h.wsID, h.created, h.updated, arch, sub, string(val)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCursorDesktopDiscoveryDedupAndBoundaries(t *testing.T) {
	setupTCCGuardTest(t)
	forgetCursorCaches()
	t.Cleanup(forgetCursorCaches)

	home := t.TempDir()
	t.Setenv("CURSOR_CONFIG_DIR", "")
	t.Setenv("CURSOR_DATA_DIR", "")
	t.Setenv("CALICO_CURSOR_IDE", "")
	desktopGOOS = "darwin"
	macOSFDAProbeFn = func(string) bool { return true }

	project := filepath.Join(home, "work", "sample-app")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	missingDir := filepath.Join(home, "work", "deleted-app")
	now := time.Now()
	nowMs := now.UnixMilli()

	const (
		cliActive   = "11111111-1111-4111-8111-111111111111"
		cliMissing  = "22222222-2222-4222-8222-222222222222"
		cliSubagent = "33333333-3333-4333-8333-333333333333"
		cliCalico   = "44444444-4444-4444-8444-444444444444"
		cliStale    = "55555555-5555-4555-8555-555555555555"
		cliBothACP  = "66666666-6666-4666-8666-666666666666"
		ideEnriched = "77777777-7777-4777-8777-777777777777"
		ideArchived = "88888888-8888-4888-8888-888888888888"
		ideFallback = "99999999-9999-4999-8999-999999999999"
	)

	wsHash := cursorWorkspaceHash(project)
	chatsBase := filepath.Join(home, ".cursor", "chats", wsHash)
	acpBase := filepath.Join(home, ".cursor", "acp-sessions")

	// 1. Active resting CLI chat (cwd via <user_info>, generic "New Agent" falls back to first user prompt).
	writeTestCursorStore(t, filepath.Join(chatsBase, cliActive), cliActive, "New Agent", nowMs-60000, nowMs-1000, []map[string]any{
		{"role": "user", "content": "<user_info>\nWorkspace Path: " + project + "\n</user_info>"},
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nBuild health endpoint\n</user_query>"}}},
		{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "Implemented /healthz."}}},
	}, false)

	// Also place a duplicate transcript mirror for cliActive under projects/agent-transcripts: must deduplicate to CLI row!
	dupTr := filepath.Join(home, ".cursor", "projects", "sample-app", "agent-transcripts", cliActive, cliActive+".jsonl")
	_ = os.MkdirAll(filepath.Dir(dupTr), 0o700)
	_ = os.WriteFile(dupTr, []byte(`{"role":"user","message":{"content":[{"type":"text","text":"Build health endpoint"}]}}`+"\n"), 0o600)

	// 2. CLI chat whose workspace no longer exists -> readable, CanTakeOver == false.
	missingDirChat := filepath.Join(home, ".cursor", "chats", cursorWorkspaceHash(missingDir), cliMissing)
	writeTestCursorStore(t, missingDirChat, cliMissing, "Deleted Workspace Chat", nowMs-50000, nowMs-2000, []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Old question"}}},
	}, false)
	writeTestCursorSidecar(t, missingDirChat, map[string]any{
		"schemaVersion": 1, "createdAtMs": nowMs - 50000, "updatedAtMs": nowMs - 2000, "hasConversation": true, "cwd": missingDir,
	})

	// 3. Subagent CLI chat -> filtered out.
	subChat := filepath.Join(chatsBase, cliSubagent)
	writeTestCursorStore(t, subChat, cliSubagent, "Subagent", nowMs-40000, nowMs-3000, []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Subagent prompt"}}},
	}, false)
	writeTestCursorSidecar(t, subChat, map[string]any{
		"schemaVersion": 1, "createdAtMs": nowMs - 40000, "updatedAtMs": nowMs - 3000, "hasConversation": true, "isSubagent": true, "cwd": project,
	})

	// 4. Calico-owned Cursor worker/router chat -> filtered out.
	writeTestCursorStore(t, filepath.Join(chatsBase, cliCalico), cliCalico, "New Agent", nowMs-30000, nowMs-4000, []map[string]any{
		{"role": "user", "content": "<user_info>\nWorkspace Path: " + project + "\n</user_info>"},
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\n[calico] Session start. Read ROUTER.md.\n</user_query>"}}},
	}, false)

	// 5. Stale CLI chat (> 7 days old) -> filtered out.
	stalePath := writeTestCursorStore(t, filepath.Join(chatsBase, cliStale), cliStale, "Stale Chat", now.Add(-10*24*time.Hour).UnixMilli(), now.Add(-10*24*time.Hour).UnixMilli(), []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Ancient prompt"}}},
	}, false)
	oldTime := now.Add(-desktopWindow - 24*time.Hour)
	_ = os.Chtimes(stalePath, oldTime, oldTime)

	// 6. Session in BOTH chats/ and acp-sessions/ -> deduplicated, newer copy wins (acp-sessions).
	writeTestCursorStore(t, filepath.Join(chatsBase, cliBothACP), cliBothACP, "Older CLI Copy", nowMs-80000, nowMs-70000, []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Initial turn"}}},
	}, false)
	acpChatDir := filepath.Join(acpBase, cliBothACP)
	acpStore := writeTestCursorStore(t, acpChatDir, cliBothACP, "Resumed ACP Copy", nowMs-80000, nowMs-500, []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Initial turn"}}},
		{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "Continued in ACP"}}},
	}, false)
	writeTestCursorSidecar(t, acpChatDir, map[string]any{"schemaVersion": 1, "cwd": project, "title": "Resumed ACP Copy"})

	// 7. Cursor IDE transcripts + state.vscdb enrichment.
	for id, prompt := range map[string]string{
		ideEnriched: "Help design caching layer",
		ideArchived: "Archived discussion",
		ideFallback: "Standalone IDE transcript without DB entry",
	} {
		p := filepath.Join(home, ".cursor", "projects", "sample-app", "agent-transcripts", id, id+".jsonl")
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		line := `{"role":"user","message":{"content":[{"type":"text","text":"<user_query>\n` + prompt + `\n</user_query>"}]}}` + "\n" +
			`{"role":"assistant","message":{"content":[{"type":"text","text":"Sure!"}]}}` + "\n"
		if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeTestCursorIDEStorage(t, filepath.Join(home, "Library", "Application Support", "Cursor", "User"),
		map[string]string{"ws1": project},
		[]struct {
			id, wsID, title      string
			created, updated     int64
			archived, sub, draft bool
		}{
			{id: ideEnriched, wsID: "ws1", title: "Caching layer design", created: nowMs - 20000, updated: nowMs - 300},
			{id: ideArchived, wsID: "ws1", title: "Archived discussion", created: nowMs - 20000, updated: nowMs - 400, archived: true},
		},
	)

	s := &Server{home: home}
	rows := s.desktopSessions(nil, map[string]bool{}, now)
	bySession := map[string]*External{}
	for _, e := range rows {
		bySession[e.Session] = e
	}

	if len(rows) != 5 {
		t.Fatalf("got %d rows, want 5 (cliActive, cliMissing, cliBothACP, ideEnriched, ideFallback); got keys=%v", len(rows), func() []string {
			var ks []string
			for k := range bySession {
				ks = append(ks, k)
			}
			return ks
		}())
	}

	// Verify cliActive
	e1 := bySession[cliActive]
	if e1 == nil || e1.ID != "cu-cli-"+cliActive || e1.Kind != "cursor" || e1.App != appCursorCLI ||
		e1.Title != "Build health endpoint" || e1.Cwd != project || e1.Live || e1.CanSend || !e1.CanTakeOver {
		t.Fatalf("cliActive row mismatch: %+v", e1)
	}

	// Verify cliMissing
	e2 := bySession[cliMissing]
	if e2 == nil || e2.CanTakeOver || !strings.Contains(e2.ReadOnly, "工作目录") {
		t.Fatalf("cliMissing row mismatch: %+v", e2)
	}

	// Verify cliBothACP deduplicated to newer ACP copy
	e3 := bySession[cliBothACP]
	if e3 == nil || e3.path != acpStore || e3.Title != "Resumed ACP Copy" || !e3.CanTakeOver {
		t.Fatalf("cliBothACP row mismatch: %+v", e3)
	}

	// Verify ideEnriched
	e4 := bySession[ideEnriched]
	if e4 == nil || e4.ID != "cu-"+ideEnriched || e4.App != appCursor || e4.Title != "Caching layer design" ||
		e4.Cwd != project || e4.CanTakeOver || e4.CanSend || e4.ReadOnly == "" {
		t.Fatalf("ideEnriched row mismatch: %+v", e4)
	}

	// Verify ideFallback (no state.vscdb row)
	e5 := bySession[ideFallback]
	if e5 == nil || e5.ID != "cu-"+ideFallback || e5.App != appCursor ||
		e5.Title != "Standalone IDE transcript without DB entry" || e5.CanTakeOver {
		t.Fatalf("ideFallback row mismatch: %+v", e5)
	}

	// Verify live listed session is excluded (no duplicate when already running).
	deduped := s.desktopSessions(nil, map[string]bool{cliActive: true}, now)
	if len(deduped) != 4 {
		t.Fatalf("listed session duplicated: got %d rows, want 4", len(deduped))
	}

	// Verify HTTP snapshot endpoint works for both cursor-store and cursor-transcript,
	// and takeover rejects read-only Cursor IDE sessions with 409.
	externalCache.Lock()
	externalCache.snapshot.Store(&externalSnapshot{at: time.Now(), list: rows})
	externalCache.Unlock()
	t.Cleanup(forgetExternalSessions)

	for _, id := range []string{"cu-cli-" + cliActive, "cu-" + ideEnriched} {
		req := httptest.NewRequest("GET", "/api/external/"+id+"/snapshot", nil)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		s.externalSnapshot(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("snapshot %s status = %d body=%s", id, rec.Code, rec.Body.String())
		}
		var patch msgPatch
		if err := json.Unmarshal(rec.Body.Bytes(), &patch); err != nil || len(patch.Msgs) == 0 {
			t.Fatalf("snapshot %s returned empty/invalid patch: %s", id, rec.Body.String())
		}
	}
	// /api/transcript (and so a session ref) reads them by kind + exact session id too.
	for session, want := range map[string]string{cliActive: "Implemented /healthz.", ideEnriched: "Sure!"} {
		msgs, _, _, err := s.transcriptPage("cursor", session, "", 0, 0, earlierPage, false)
		if err != nil || len(msgs) == 0 || msgs[len(msgs)-1].Text != want {
			t.Fatalf("transcriptPage cursor %s: err=%v msgs=%+v", session, err, msgs)
		}
	}

	req := httptest.NewRequest("POST", "/api/external/cu-"+ideEnriched+"/takeover", nil)
	req.SetPathValue("id", "cu-"+ideEnriched)
	rec := httptest.NewRecorder()
	s.takeOverExternal(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("IDE takeover status = %d, want 409 (body=%s)", rec.Code, rec.Body.String())
	}

	// A cached row whose file is gone no longer reads as an empty transcript.
	// (cliActive's IDE mirror would still read by its id: it goes too.)
	if err := os.Remove(dupTr); err != nil {
		t.Fatal(err)
	}
	for _, session := range []string{cliActive, ideEnriched} {
		if err := os.Remove(bySession[session].path); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := s.transcriptPage("cursor", session, "", 0, 0, earlierPage, false); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("transcriptPage cursor %s: err=%v after its file was removed", session, err)
		}
	}
}

func TestCursorProcessDetectionAndResumeArgs(t *testing.T) {
	t.Parallel()
	const sid = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"

	cases := []struct {
		name string
		p    *proc
		want string
	}{
		{"cursor-agent interactive", &proc{name: "cursor-agent", args: []string{"/usr/local/bin/cursor-agent"}}, "cursor"},
		{"cursor-agent resume", &proc{name: "cursor-agent", args: []string{"cursor-agent", "--resume", sid}}, "cursor"},
		{"agent symlink with cursor-agent script", &proc{name: "agent", args: []string{"/home/u/.local/bin/agent", "--disable-sigusr1", "/home/u/.local/share/cursor-agent/versions/2026.12.04/index.js"}}, "cursor"},
		{"node script rewritten by progName to index", func() *proc {
			args := []string{"/usr/local/bin/node", "/home/u/.local/share/cursor-agent/versions/2026.12.04/index.js", "--resume", sid}
			return &proc{name: progName(args), args: args}
		}(), "cursor"},
		{"bun script rewritten by progName to index", func() *proc {
			args := []string{"bun", "/home/u/.local/share/cursor-agent/versions/2026.12.04/index.js"}
			return &proc{name: progName(args), args: args}
		}(), "cursor"},
		{"node cursor-agent non-interactive acp", func() *proc {
			args := []string{"node", "/home/u/.local/share/cursor-agent/versions/2026.12.04/index.js", "--force", "acp"}
			return &proc{name: progName(args), args: args}
		}(), ""},
		{"node unrelated index.js", func() *proc {
			args := []string{"node", "/srv/webapp/index.js"}
			return &proc{name: progName(args), args: args}
		}(), ""},
		{"generic unrelated agent binary", &proc{name: "agent", args: []string{"/usr/sbin/agent", "--daemon"}}, ""},
		{"cursor-agent interactive prompt mentioning subcommand words", &proc{name: "cursor-agent", args: []string{"cursor-agent", "check", "worker", "status"}}, "cursor"},
		{"cursor-agent model flag plus interactive prompt with subcommand words", &proc{name: "cursor-agent", args: []string{"cursor-agent", "--model", "sonnet", "check", "worker", "status"}}, "cursor"},
		{"node cursor-agent interactive prompt with subcommand words", func() *proc {
			args := []string{"node", "/home/u/.local/share/cursor-agent/versions/2026.12.04/index.js", "check", "worker", "status"}
			return &proc{name: progName(args), args: args}
		}(), "cursor"},
		{"cursor-agent double-dash prompt matching subcommand", &proc{name: "cursor-agent", args: []string{"cursor-agent", "--", "status"}}, "cursor"},
		{"cursor-agent acp non-interactive", &proc{name: "cursor-agent", args: []string{"cursor-agent", "--force", "acp"}}, ""},
		{"cursor-agent print mode", &proc{name: "cursor-agent", args: []string{"cursor-agent", "-p", "hello"}}, ""},
		{"cursor-agent ls", &proc{name: "cursor-agent", args: []string{"cursor-agent", "ls"}}, ""},
		{"cursor-agent version", &proc{name: "cursor-agent", args: []string{"cursor-agent", "--version"}}, ""},
	}
	for _, tc := range cases {
		if got := externalKindOf(tc.p); got != tc.want {
			t.Errorf("%s: externalKindOf = %q, want %q", tc.name, got, tc.want)
		}
	}

	// terminalApp must skip an `agent` wrapper parent (pointing at cursor-agent)
	// rather than reporting "agent" as the terminal application name.
	wrapperArgs := []string{"/home/u/.local/bin/agent", "--disable-sigusr1", "/home/u/.local/share/cursor-agent/versions/2026.12.04/index.js"}
	childArgs := []string{"node", "/home/u/.local/share/cursor-agent/versions/2026.12.04/index.js"}
	ps := map[int]*proc{
		10: {pid: 10, ppid: 1, name: "iTerm2", args: []string{"/Applications/iTerm.app/Contents/MacOS/iTerm2"}},
		20: {pid: 20, ppid: 10, name: "zsh", args: []string{"-zsh"}},
		30: {pid: 30, ppid: 20, name: progName(wrapperArgs), args: wrapperArgs},
		40: {pid: 40, ppid: 30, name: progName(childArgs), args: childArgs},
	}
	if app, inHerdr := terminalApp(ps, ps[40]); app != "iTerm2" || inHerdr {
		t.Fatalf("terminalApp under agent wrapper = (%q, %v), want (%q, false)", app, inHerdr, "iTerm2")
	}

	if got := cursorResumeArg([]string{"cursor-agent", "--resume", sid}); got != sid {
		t.Fatalf("cursorResumeArg split = %q, want %q", got, sid)
	}
	if got := cursorResumeArg([]string{"cursor-agent", "--resume=" + sid}); got != sid {
		t.Fatalf("cursorResumeArg eq = %q, want %q", got, sid)
	}
	if got := cursorResumeArg([]string{"cursor-agent", "--resume", "not-a-uuid"}); got != "" {
		t.Fatalf("cursorResumeArg invalid = %q, want empty", got)
	}
	if got := calicoBridgeCursorSession([]string{"calico", "_bridge", "cursor", "--force", "--resume", sid}); got != sid {
		t.Fatalf("calicoBridgeCursorSession = %q, want %q", got, sid)
	}
	if got := resumeArgs("cursor", sid); !slices.Equal(got, []string{"--resume", sid}) {
		t.Fatalf("resumeArgs(cursor) = %v, want [--resume %s]", got, sid)
	}
}

func TestLocateExternalCursor(t *testing.T) {
	setupTCCGuardTest(t)
	forgetCursorCaches()
	t.Cleanup(forgetCursorCaches)

	home := t.TempDir()
	t.Setenv("CURSOR_CONFIG_DIR", "")
	ws := filepath.Join(home, "proj")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	const (
		freshID  = "12121212-1212-4212-8212-121212121212"
		resumeID = "34343434-3434-4434-8434-343434343434"
	)
	wsHash := cursorWorkspaceHash(ws)
	freshPath := writeTestCursorStore(t, filepath.Join(home, ".cursor", "chats", wsHash, freshID), freshID, "New Agent", now.UnixMilli(), now.UnixMilli(), []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nLive terminal chat\n</user_query>"}}},
	}, false)
	resumePath := writeTestCursorStore(t, filepath.Join(home, ".cursor", "chats", wsHash, resumeID), resumeID, "Resumed Chat", now.Add(-time.Hour).UnixMilli(), now.Add(-time.Hour).UnixMilli(), []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Earlier prompt"}}},
	}, false)
	_ = os.Chtimes(resumePath, now.Add(-time.Hour), now.Add(-time.Hour))

	s := &Server{home: home}

	// Explicit --resume locates older chat directly.
	e1 := &External{Kind: "cursor", Cwd: ws, Started: now}
	s.locateExternal(e1, &proc{args: []string{"cursor-agent", "--resume", resumeID}})
	if e1.Session != resumeID || e1.path != resumePath || e1.format != "cursor-store" || e1.Title != "Resumed Chat" {
		t.Fatalf("explicit resume locate mismatch: %+v", e1)
	}

	// Fresh session without --resume locates newest chat in cwd active since start.
	e2 := &External{Kind: "cursor", Cwd: ws, Started: now.Add(-2 * time.Second)}
	s.locateExternal(e2, &proc{args: []string{"cursor-agent"}})
	if e2.Session != freshID || e2.path != freshPath || e2.format != "cursor-store" || e2.Title != "Live terminal chat" {
		t.Fatalf("fresh locate mismatch: %+v", e2)
	}
}

func TestPrepareCursorACPResume(t *testing.T) {
	setupTCCGuardTest(t)
	forgetCursorCaches()
	t.Cleanup(forgetCursorCaches)

	home := t.TempDir()
	t.Setenv("CURSOR_CONFIG_DIR", "")
	ws := filepath.Join(home, "repo")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	const sid = "abababab-abab-4bab-8bab-abababababab"
	nowMs := time.Now().UnixMilli()
	srcDir := filepath.Join(home, ".cursor", "chats", cursorWorkspaceHash(ws), sid)
	srcStore := writeTestCursorStore(t, srcDir, sid, "Takeover Chat", nowMs-10000, nowMs, []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nFirst turn\n</user_query>"}}},
		{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "First reply"}}},
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nSecond turn in WAL\n</user_query>"}}},
	}, true)

	origBytes, err := os.ReadFile(srcStore)
	if err != nil {
		t.Fatal(err)
	}

	s := &Server{home: home}
	if err := s.prepareCursorACPResume(sid, ws, "Takeover Chat", srcStore); err != nil {
		t.Fatalf("prepareCursorACPResume failed: %v", err)
	}

	// Source store.db must remain untouched.
	afterBytes, err := os.ReadFile(srcStore)
	if err != nil {
		t.Fatal(err)
	}
	if string(origBytes) != string(afterBytes) {
		t.Fatal("source chats/ store.db was modified during ACP resume staging")
	}

	// Staged acp-sessions store.db must contain all messages including WAL turn.
	acpDir := filepath.Join(home, ".cursor", "acp-sessions", sid)
	acpStore := filepath.Join(acpDir, "store.db")
	tr := newTranscript(acpStore, "cursor-store")
	tr.openTail()
	if len(tr.msgs) != 3 || tr.msgs[2].Text != "Second turn in WAL" {
		t.Fatalf("staged ACP store has %d msgs (%+v), want 3 including WAL turn", len(tr.msgs), tr.msgs)
	}

	metaBytes, err := os.ReadFile(filepath.Join(acpDir, "meta.json"))
	if err != nil {
		t.Fatalf("missing staged meta.json: %v", err)
	}
	var meta map[string]any
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatalf("invalid meta.json: %v", err)
	}
	if meta["cwd"] != ws || meta["title"] != "Takeover Chat" {
		t.Fatalf("meta.json = %+v, want cwd=%q title=%q", meta, ws, "Takeover Chat")
	}

	// Idempotent when already staged.
	if err := s.prepareCursorACPResume(sid, ws, "Different Title", srcStore); err != nil {
		t.Fatalf("second prepareCursorACPResume failed: %v", err)
	}

	// Rejects invalid ID and missing store.db.
	if err := s.prepareCursorACPResume("../bad", ws, "", ""); err == nil {
		t.Fatal("expected error for invalid session id")
	}
	if err := s.prepareCursorACPResume("ffffffff-ffff-4fff-8fff-ffffffffffff", ws, "", ""); err == nil {
		t.Fatal("expected error for missing store.db")
	}
}

func TestPrepareCursorACPResumeFreshnessAndErrors(t *testing.T) {
	setupTCCGuardTest(t)
	forgetCursorCaches()
	t.Cleanup(forgetCursorCaches)

	home := t.TempDir()
	t.Setenv("CURSOR_CONFIG_DIR", "")
	ws := filepath.Join(home, "repo")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	const sid = "cdcdcdcd-cdcd-4dcd-8dcd-cdcdcdcdcdcd"
	nowMs := time.Now().UnixMilli()
	srcDir := filepath.Join(home, ".cursor", "chats", cursorWorkspaceHash(ws), sid)

	// Stage initial 2-message conversation.
	srcStore := writeTestCursorStore(t, srcDir, sid, "Initial Chat", nowMs-20000, nowMs-10000, []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nTurn 1\n</user_query>"}}},
		{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "Reply 1"}}},
	}, false)

	s := &Server{home: home}
	if err := s.prepareCursorACPResume(sid, ws, "Initial Chat", srcStore); err != nil {
		t.Fatalf("initial prepareCursorACPResume failed: %v", err)
	}

	acpDir := filepath.Join(home, ".cursor", "acp-sessions", sid)
	acpStore := filepath.Join(acpDir, "store.db")

	// Backdate acpStore and plant stale -wal/-shm sidecars that would corrupt or
	// replay old state if not cleaned before rename.
	older := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(acpStore, older, older); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(acpStore+"-wal", []byte("stale-wal-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(acpStore+"-shm", []byte("stale-shm-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Update source store in WAL mode with a newer 3rd message (strictly newer than acpStore).
	srcStore = writeTestCursorStore(t, srcDir, sid, "Updated Chat", nowMs-20000, nowMs, []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nTurn 1\n</user_query>"}}},
		{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "Reply 1"}}},
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nTurn 2 from newer WAL\n</user_query>"}}},
	}, true)
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(srcStore+"-wal", future, future)

	if err := s.prepareCursorACPResume(sid, ws, "Updated Chat", srcStore); err != nil {
		t.Fatalf("second prepareCursorACPResume re-sync failed: %v", err)
	}

	// Residual -wal/-shm sidecars on acpStore must be removed before rename.
	for _, suf := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(acpStore + suf); !os.IsNotExist(err) {
			t.Fatalf("expected stale acpStore%s to be removed, stat err=%v", suf, err)
		}
	}

	tr := newTranscript(acpStore, "cursor-store")
	tr.openTail()
	if len(tr.msgs) != 3 || tr.msgs[2].Text != "Turn 2 from newer WAL" {
		t.Fatalf("re-synced ACP store has %d msgs (%+v), want 3 including Turn 2", len(tr.msgs), tr.msgs)
	}

	// When acpStore is newer than srcStore, re-calling prepareCursorACPResume must
	// keep acpStore intact and not regress it to an older chats/ copy.
	evenNewer := time.Now().Add(10 * time.Second)
	if err := os.Chtimes(acpStore, evenNewer, evenNewer); err != nil {
		t.Fatal(err)
	}
	if err := s.prepareCursorACPResume(sid, ws, "Should Keep Newer", srcStore); err != nil {
		t.Fatalf("prepareCursorACPResume with newer acpStore failed: %v", err)
	}
	fi, err := os.Stat(acpStore)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().Equal(evenNewer) {
		t.Fatalf("acpStore mtime changed (%v != %v); newer acpStore should not have been overwritten", fi.ModTime(), evenNewer)
	}

	// WAL checkpoint error propagation: a corrupt store.db paired with a -wal file
	// must fail instead of silently ignoring checkpoint errors.
	const badID = "edededed-eded-4ded-8ded-edededededed"
	badDir := filepath.Join(home, ".cursor", "chats", cursorWorkspaceHash(ws), badID)
	if err := os.MkdirAll(badDir, 0o700); err != nil {
		t.Fatal(err)
	}
	badStore := filepath.Join(badDir, "store.db")
	if err := os.WriteFile(badStore, []byte("not-a-valid-sqlite-database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badStore+"-wal", []byte("corrupt-wal-frames"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.prepareCursorACPResume(badID, ws, "Corrupt WAL", badStore); err == nil {
		t.Fatal("expected WAL checkpoint error for corrupt store.db + -wal, got nil")
	}
	if _, err := os.Stat(filepath.Join(home, ".cursor", "acp-sessions", badID, "store.db")); !os.IsNotExist(err) {
		t.Fatalf("corrupt store.db should not have been installed into acp-sessions, stat err=%v", err)
	}
}

func TestCursorIDEMacOSTCCGate(t *testing.T) {
	const (
		ideEnriched = "77777777-1111-4777-8777-777777777777"
		ideArchived = "88888888-1111-4888-8888-888888888888"
	)

	setupFixture := func(t *testing.T) (home, project, cursorUserDir string, now time.Time) {
		t.Helper()
		home = t.TempDir()
		t.Setenv("CURSOR_CONFIG_DIR", "")
		t.Setenv("CURSOR_DATA_DIR", "")
		project = filepath.Join(home, "work", "app")
		if err := os.MkdirAll(project, 0o700); err != nil {
			t.Fatal(err)
		}
		now = time.Now()
		nowMs := now.UnixMilli()
		for id, prompt := range map[string]string{
			ideEnriched: "Fallback JSONL title",
			ideArchived: "Archived JSONL title",
		} {
			p := filepath.Join(home, ".cursor", "projects", "app", "agent-transcripts", id, id+".jsonl")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			body := `{"role":"user","message":{"content":[{"type":"text","text":"<user_query>\n` + prompt + `\n</user_query>"}]}}` + "\n"
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cursorUserDir = filepath.Join(home, "Library", "Application Support", "Cursor", "User")
		writeTestCursorIDEStorage(t, cursorUserDir,
			map[string]string{"ws1": project},
			[]struct {
				id, wsID, title      string
				created, updated     int64
				archived, sub, draft bool
			}{
				{id: ideEnriched, wsID: "ws1", title: "Enriched DB Title", created: nowMs - 20000, updated: nowMs - 300},
				{id: ideArchived, wsID: "ws1", title: "Archived DB Title", created: nowMs - 20000, updated: nowMs - 400, archived: true},
			},
		)
		return home, project, cursorUserDir, now
	}

	t.Run("darwin FDA=false skips Library Cursor User while keeping transcripts discoverable", func(t *testing.T) {
		setupTCCGuardTest(t)
		forgetCursorCaches()
		t.Cleanup(forgetCursorCaches)
		home, _, cursorUserDir, _ := setupFixture(t)
		t.Setenv("CALICO_CURSOR_IDE", "")
		desktopGOOS = "darwin"
		macOSFDAProbeFn = func(string) bool { return false }

		mu, counts, onProbe := newProbeCounter()
		tccPermGuard.mu.Lock()
		tccPermGuard.onProbe = onProbe
		tccPermGuard.mu.Unlock()

		s := &Server{home: home}
		rows := s.cursorDesktopRows()
		if len(rows) != 2 {
			t.Fatalf("got %d rows, want 2 transcripts from ~/.cursor/projects", len(rows))
		}
		byID := map[string]desktopRow{}
		for _, r := range rows {
			byID[r.session] = r
		}
		if byID[ideEnriched].title != "Fallback JSONL title" || byID[ideEnriched].cwd != "" {
			t.Fatalf("unexpected enrichment when FDA=false: %+v", byID[ideEnriched])
		}
		// Transcript viewing remains unaffected without FDA.
		tr := newTranscript(byID[ideEnriched].path, "cursor-transcript")
		tr.openTail()
		if len(tr.msgs) == 0 || tr.msgs[0].Text != "Fallback JSONL title" {
			t.Fatalf("transcript unreadable when FDA=false: %+v", tr.msgs)
		}
		// Zero probes should touch ~/Library/Application Support/Cursor/User.
		mu.Lock()
		for p, n := range counts {
			if strings.HasPrefix(p, filepath.Clean(cursorUserDir)) && n > 0 {
				t.Errorf("probed %s (%d times) while FDA=false", p, n)
			}
		}
		mu.Unlock()
	})

	t.Run("darwin FDA=true enables Library Cursor User metadata enrichment", func(t *testing.T) {
		setupTCCGuardTest(t)
		forgetCursorCaches()
		t.Cleanup(forgetCursorCaches)
		home, project, _, _ := setupFixture(t)
		t.Setenv("CALICO_CURSOR_IDE", "")
		desktopGOOS = "darwin"
		macOSFDAProbeFn = func(string) bool { return true }

		s := &Server{home: home}
		rows := s.cursorDesktopRows()
		if len(rows) != 1 || rows[0].session != ideEnriched || rows[0].title != "Enriched DB Title" || rows[0].cwd != project {
			t.Fatalf("FDA=true rows = %+v, want single enriched row for %s", rows, ideEnriched)
		}
	})

	t.Run("darwin FDA=false with CALICO_CURSOR_IDE=1 opts into enrichment", func(t *testing.T) {
		setupTCCGuardTest(t)
		forgetCursorCaches()
		t.Cleanup(forgetCursorCaches)
		home, project, _, _ := setupFixture(t)
		t.Setenv("CALICO_CURSOR_IDE", "1")
		desktopGOOS = "darwin"
		macOSFDAProbeFn = func(string) bool { return false }

		s := &Server{home: home}
		rows := s.cursorDesktopRows()
		if len(rows) != 1 || rows[0].session != ideEnriched || rows[0].title != "Enriched DB Title" || rows[0].cwd != project {
			t.Fatalf("CALICO_CURSOR_IDE=1 rows = %+v, want single enriched row", rows)
		}
	})

	t.Run("darwin FDA=true with CALICO_CURSOR_IDE=0 disables Library Cursor User scan", func(t *testing.T) {
		setupTCCGuardTest(t)
		forgetCursorCaches()
		t.Cleanup(forgetCursorCaches)
		home, _, cursorUserDir, _ := setupFixture(t)
		t.Setenv("CALICO_CURSOR_IDE", "0")
		desktopGOOS = "darwin"
		macOSFDAProbeFn = func(string) bool { return true }

		mu, counts, onProbe := newProbeCounter()
		tccPermGuard.mu.Lock()
		tccPermGuard.onProbe = onProbe
		tccPermGuard.mu.Unlock()

		s := &Server{home: home}
		rows := s.cursorDesktopRows()
		if len(rows) != 2 {
			t.Fatalf("got %d rows, want 2 un-enriched transcripts", len(rows))
		}
		mu.Lock()
		for p, n := range counts {
			if strings.HasPrefix(p, filepath.Clean(cursorUserDir)) && n > 0 {
				t.Errorf("probed %s (%d times) while CALICO_CURSOR_IDE=0", p, n)
			}
		}
		mu.Unlock()
	})

	t.Run("EPERM on Cursor User dir circuit-breaks after single probe", func(t *testing.T) {
		setupTCCGuardTest(t)
		forgetCursorCaches()
		t.Cleanup(forgetCursorCaches)
		home, _, cursorUserDir, _ := setupFixture(t)
		t.Setenv("CALICO_CURSOR_IDE", "1")
		desktopGOOS = "darwin"
		macOSFDAProbeFn = func(string) bool { return false }

		mu, counts, onProbe := newProbeCounter()
		tccPermGuard.mu.Lock()
		tccPermGuard.onProbe = onProbe
		tccPermGuard.openFn = func(p string) (*os.File, error) {
			if filepath.Clean(p) == filepath.Clean(cursorUserDir) {
				return nil, &fs.PathError{Op: "open", Path: p, Err: syscall.EPERM}
			}
			return os.Open(p)
		}
		tccPermGuard.mu.Unlock()

		s := &Server{home: home}
		for i := 0; i < 3; i++ {
			rows := s.cursorDesktopRows()
			if len(rows) != 2 {
				t.Fatalf("poll %d: got %d rows, want 2 fallback transcripts", i, len(rows))
			}
		}
		if got := probeCount(mu, counts, cursorUserDir); got != 1 {
			t.Fatalf("cursorUserDir probed %d times across 3 polls, want 1", got)
		}
	})
}

func TestActiveBridgeCursorSessionsDedup(t *testing.T) {
	setupTCCGuardTest(t)
	forgetCursorCaches()
	t.Cleanup(forgetCursorCaches)

	home := t.TempDir()
	dataDir := filepath.Join(home, ".calico")
	t.Setenv("CURSOR_CONFIG_DIR", "")
	t.Setenv("CURSOR_DATA_DIR", "")
	t.Setenv("CALICO_HOME", "")

	project := filepath.Join(home, "proj")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}

	// Obtain a guaranteed-exited PID for testing stale .panes/*.json entries.
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("spawn exited helper process: %v", err)
	}
	deadPID := cmd.Process.Pid

	const (
		liveFreshID = "10101010-1010-4010-8010-101010101010"
		deadPaneID  = "20202020-2020-4020-8020-202020202020"
		zeroPIDID   = "30303030-3030-4030-8030-303030303030"
	)

	now := time.Now()
	nowMs := now.UnixMilli()
	acpBase := filepath.Join(home, ".cursor", "acp-sessions")
	for id, title := range map[string]string{
		liveFreshID: "Fresh Active Bridge Pane",
		deadPaneID:  "Exited Bridge Pane",
		zeroPIDID:   "Missing PID Pane",
	} {
		dir := filepath.Join(acpBase, id)
		writeTestCursorStore(t, dir, id, title, nowMs-5000, nowMs-1000, []map[string]any{
			{"role": "user", "content": []map[string]any{{"type": "text", "text": title}}},
		}, false)
		writeTestCursorSidecar(t, dir, map[string]any{"schemaVersion": 1, "cwd": project, "title": title})
	}

	s := &Server{home: home, dataDir: dataDir}
	trDir := s.bridgeTranscriptDir("cursor")
	if err := writeACPPaneMeta(trDir, acpPaneMeta{PaneID: "w1:p1", SessionID: liveFreshID, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if err := writeACPPaneMeta(trDir, acpPaneMeta{PaneID: "w1:p2", SessionID: deadPaneID, PID: deadPID}); err != nil {
		t.Fatal(err)
	}
	if err := writeACPPaneMeta(trDir, acpPaneMeta{PaneID: "w1:p3", SessionID: zeroPIDID, PID: 0}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trDir, ".panes", "corrupt.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}

	active := s.activeBridgeCursorSessions()
	if !active[liveFreshID] || len(active) != 1 {
		t.Fatalf("activeBridgeCursorSessions() = %v, want only {%s: true}", active, liveFreshID)
	}

	// Feeding active bridge sessions into desktopSessions' listed set must hide
	// liveFreshID while keeping exited/stale sessions visible.
	rows := s.desktopSessions(nil, active, now)
	seen := map[string]bool{}
	for _, e := range rows {
		seen[e.Session] = true
	}
	if seen[liveFreshID] {
		t.Fatalf("active fresh bridge session %s was duplicated in Recent list", liveFreshID)
	}
	if !seen[deadPaneID] || !seen[zeroPIDID] {
		t.Fatalf("expected non-active sessions in Recent list, got %v", seen)
	}
}

func TestCursorIDEIndexNarrowedQuery(t *testing.T) {
	setupTCCGuardTest(t)
	forgetCursorCaches()
	t.Cleanup(forgetCursorCaches)

	home := t.TempDir()
	t.Setenv("CALICO_CURSOR_IDE", "1")
	desktopGOOS = "darwin"
	macOSFDAProbeFn = func(string) bool { return true }

	ws1Dir := filepath.Join(home, "work", "ws1")
	ws2Dir := filepath.Join(home, "work", "ws2")
	_ = os.MkdirAll(ws1Dir, 0o700)
	_ = os.MkdirAll(ws2Dir, 0o700)

	const (
		id1 = "aaaa1111-1111-4111-8111-111111111111"
		id2 = "bbbb2222-2222-4222-8222-222222222222"
		id3 = "cccc3333-3333-4333-8333-333333333333"
	)
	nowMs := time.Now().UnixMilli()
	userDir := filepath.Join(home, "Library", "Application Support", "Cursor", "User")
	writeTestCursorIDEStorage(t, userDir,
		map[string]string{"ws1": ws1Dir, "ws2": ws2Dir},
		[]struct {
			id, wsID, title      string
			created, updated     int64
			archived, sub, draft bool
		}{
			{id: id1, wsID: "ws1", title: "One", created: nowMs - 3000, updated: nowMs - 1000},
			{id: id2, wsID: "ws2", title: "Two", created: nowMs - 3000, updated: nowMs - 2000},
			{id: id3, wsID: "ws2", title: "Three", created: nowMs - 3000, updated: nowMs - 3000},
		},
	)

	mu, counts, onProbe := newProbeCounter()
	tccPermGuard.mu.Lock()
	tccPermGuard.onProbe = onProbe
	tccPermGuard.mu.Unlock()

	s := &Server{home: home}
	got1 := s.cursorIDEIndex([]string{id1})
	if len(got1) != 1 || got1[id1].title != "One" || got1[id1].cwd != ws1Dir {
		t.Fatalf("narrowed cursorIDEIndex([id1]) = %+v, want only id1 with ws1", got1)
	}
	ws2File := filepath.Join(userDir, "workspaceStorage", "ws2", "workspace.json")
	if n := probeCount(mu, counts, ws2File); n != 0 {
		t.Fatalf("unreferenced workspaceStorage/ws2/workspace.json probed %d times, want 0", n)
	}

	// Changing requested IDs with the same state.vscdb fingerprint must not return
	// stale cache missing id2.
	got12 := s.cursorIDEIndex([]string{id1, id2})
	if len(got12) != 2 || got12[id2].title != "Two" || got12[id2].cwd != ws2Dir {
		t.Fatalf("cursorIDEIndex([id1, id2]) = %+v, want both id1 and id2", got12)
	}
}

func TestCursorEnvIsolation(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	t.Setenv("CURSOR_CONFIG_DIR", outside)
	t.Setenv("CURSOR_DATA_DIR", outside)
	t.Setenv("XDG_CONFIG_HOME", outside)

	s := &Server{home: home}
	wantDefault := filepath.Join(home, ".cursor")
	if got := s.cursorConfigDir(); got != wantDefault {
		t.Fatalf("cursorConfigDir() with outside env = %q, want %q", got, wantDefault)
	}
	if got := s.cursorDataDir(); got != wantDefault {
		t.Fatalf("cursorDataDir() with outside env = %q, want %q", got, wantDefault)
	}

	// Env dirs inside s.home are honored.
	inCfg := filepath.Join(home, "custom-cfg")
	inData := filepath.Join(home, "custom-data")
	t.Setenv("CURSOR_CONFIG_DIR", inCfg)
	t.Setenv("CURSOR_DATA_DIR", inData)
	if got := s.cursorConfigDir(); got != inCfg {
		t.Fatalf("cursorConfigDir() with inside env = %q, want %q", got, inCfg)
	}
	if got := s.cursorDataDir(); got != inData {
		t.Fatalf("cursorDataDir() with inside env = %q, want %q", got, inData)
	}
}

func TestSQLiteFileURIAndEarlierCursorEdgeCases(t *testing.T) {
	setupTCCGuardTest(t)
	forgetCursorCaches()
	t.Cleanup(forgetCursorCaches)

	// '%' must be escaped to %25 alongside '#' and '?'.
	gotURI := sqliteFileURI("/tmp/100%#a?b/store.db", "mode=ro&immutable=1")
	wantURI := "file:/tmp/100%25%23a%3Fb/store.db?mode=ro&immutable=1"
	if gotURI != wantURI {
		t.Fatalf("sqliteFileURI = %q, want %q", gotURI, wantURI)
	}

	// End-to-end read from a directory containing %, #, and ?.
	tmp := t.TempDir()
	specialDir := filepath.Join(tmp, "dir%20#1?q")
	nowMs := time.Now().UnixMilli()
	msgs := []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "First"}}},
		{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "Second"}}},
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Third"}}},
		{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "Fourth"}}},
	}
	storePath := writeTestCursorStore(t, specialDir, "99999999-9999-4999-8999-999999999991", "Special Path", nowMs-1000, nowMs, msgs, false)

	tr := newTranscript(storePath, "cursor-store")
	tr.openTail()
	if len(tr.msgs) != 4 {
		t.Fatalf("openTail in special path got %d msgs, want 4", len(tr.msgs))
	}

	// Exact-fit earlier page (len(keep) == want) must return nextCur == 0.
	page, _, nextCur := earlierCursorStoreMessages(storePath, 0, 3, 2)
	if len(page) != 2 || nextCur != 0 || page[0].Text != "First" || page[1].Text != "Second" {
		t.Fatalf("exact-fit earlierCursorStoreMessages = (len=%d, next=%d), want (2, 0)", len(page), nextCur)
	}
	// Smaller-than-want earlier page (len(keep) < want) also returns nextCur == 0.
	page2, _, nextCur2 := earlierCursorStoreMessages(storePath, 0, 3, 10)
	if len(page2) != 2 || nextCur2 != 0 {
		t.Fatalf("small earlierCursorStoreMessages = (len=%d, next=%d), want (2, 0)", len(page2), nextCur2)
	}
}

func TestFindCursorStoreByIDFreshness(t *testing.T) {
	setupTCCGuardTest(t)
	forgetCursorCaches()
	t.Cleanup(forgetCursorCaches)

	home := t.TempDir()
	t.Setenv("CURSOR_CONFIG_DIR", "")
	ws := filepath.Join(home, "repo")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}

	const sid = "f1f1f1f1-f1f1-41f1-81f1-f1f1f1f1f1f1"
	cfgDir := filepath.Join(home, ".cursor")
	chatDir := filepath.Join(cfgDir, "chats", cursorWorkspaceHash(ws), sid)
	acpDir := filepath.Join(cfgDir, "acp-sessions", sid)
	now := time.Now().Truncate(time.Second)
	nowMs := now.UnixMilli()

	chatStore := writeTestCursorStore(t, chatDir, sid, "Chat Store", nowMs-10000, nowMs-5000, []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Turn 1"}}},
	}, false)
	acpStore := writeTestCursorStore(t, acpDir, sid, "ACP Store", nowMs-10000, nowMs-5000, []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Turn 1"}}},
	}, false)

	s := &Server{home: home}

	// 1. chats/ store.db newer than acp-sessions/ -> returns chats/ store.
	tOld := now.Add(-20 * time.Second)
	tNew := now.Add(-5 * time.Second)
	_ = os.Chtimes(acpStore, tOld, tOld)
	_ = os.Chtimes(chatStore, tNew, tNew)
	if got := s.findCursorStoreByID(cfgDir, sid, ws); got != chatStore {
		t.Fatalf("chats newer: findCursorStoreByID = %q, want %q", got, chatStore)
	}

	// 2. acp-sessions/ store.db newer than chats/ -> returns acp-sessions/ store.
	tNewer := now.Add(5 * time.Second)
	_ = os.Chtimes(acpStore, tNewer, tNewer)
	if got := s.findCursorStoreByID(cfgDir, sid, ws); got != acpStore {
		t.Fatalf("acp newer: findCursorStoreByID = %q, want %q", got, acpStore)
	}

	// 3. chats/ store.db older than acp-sessions/, but chats/ store.db-wal newer -> returns chats/ store.
	chatStore = writeTestCursorStore(t, chatDir, sid, "Chat WAL Store", nowMs-10000, nowMs, []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Turn 1"}}},
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "Turn 2 in WAL"}}},
	}, true)
	_ = os.Chtimes(chatStore, tOld, tOld)
	tWAL := now.Add(15 * time.Second)
	_ = os.Chtimes(chatStore+"-wal", tWAL, tWAL)
	if got := s.findCursorStoreByID(cfgDir, sid, ws); got != chatStore {
		t.Fatalf("chats -wal newer: findCursorStoreByID = %q, want %q", got, chatStore)
	}

	// 4. acp-sessions/ newer than both chats/ store.db and chats/ store.db-wal -> returns acp-sessions/ store.
	tNewest := now.Add(25 * time.Second)
	_ = os.Chtimes(acpStore, tNewest, tNewest)
	if got := s.findCursorStoreByID(cfgDir, sid, ws); got != acpStore {
		t.Fatalf("acp newer than chats -wal: findCursorStoreByID = %q, want %q", got, acpStore)
	}
}

func TestPrepareCursorACPResumeLiveRetakeover(t *testing.T) {
	for _, tc := range []struct {
		name            string
		passACPAsSource bool
	}{
		{name: "storePath_equals_acpStore", passACPAsSource: true},
		{name: "storePath_empty", passACPAsSource: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupTCCGuardTest(t)
			forgetCursorCaches()
			t.Cleanup(forgetCursorCaches)

			home := t.TempDir()
			t.Setenv("CURSOR_CONFIG_DIR", "")
			ws := filepath.Join(home, "repo")
			if err := os.MkdirAll(ws, 0o700); err != nil {
				t.Fatal(err)
			}

			const sid = "f2f2f2f2-f2f2-42f2-82f2-f2f2f2f2f2f2"
			cfgDir := filepath.Join(home, ".cursor")
			chatDir := filepath.Join(cfgDir, "chats", cursorWorkspaceHash(ws), sid)
			acpStore := filepath.Join(cfgDir, "acp-sessions", sid, "store.db")
			now := time.Now().Truncate(time.Second)
			nowMs := now.UnixMilli()

			// Initial T1 takeover into acp-sessions/.
			chatStore := writeTestCursorStore(t, chatDir, sid, "Resume Retakeover", nowMs-30000, nowMs-20000, []map[string]any{
				{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nT1 prompt\n</user_query>"}}},
				{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "T1 reply"}}},
			}, false)

			s := &Server{home: home}
			if err := s.prepareCursorACPResume(sid, ws, "Resume Retakeover", chatStore); err != nil {
				t.Fatalf("initial prepareCursorACPResume failed: %v", err)
			}
			tOld := now.Add(-20 * time.Second)
			_ = os.Chtimes(acpStore, tOld, tOld)

			// User later resumes the session in interactive cursor-agent (`--resume <sid>`)
			// and adds T2 turns to chats/ (with a live -wal newer than acpStore).
			chatStore = writeTestCursorStore(t, chatDir, sid, "Resume Retakeover", nowMs-30000, nowMs-5000, []map[string]any{
				{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nT1 prompt\n</user_query>"}}},
				{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "T1 reply"}}},
				{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nT2 prompt\n</user_query>"}}},
				{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "T2 reply in WAL"}}},
			}, true)
			tT2 := now.Add(5 * time.Second)
			_ = os.Chtimes(chatStore+"-wal", tT2, tT2)

			// locateExternalCursor on live `--resume` must pick the newer chats/ store.
			ext := &External{Kind: "cursor", Cwd: ws, Started: now}
			s.locateExternal(ext, &proc{args: []string{"cursor-agent", "--resume", sid}})
			if ext.Session != sid || ext.path != chatStore || ext.format != "cursor-store" {
				t.Fatalf("locateExternal live --resume = %+v, want path=%q", ext, chatStore)
			}

			// Re-takeover when prepareCursorACPResume is passed storePath == acpStore or ""
			// must still inspect chats/ and re-sync the newer T2 turns cleanly.
			srcArg := ""
			if tc.passACPAsSource {
				srcArg = acpStore
			}
			if err := s.prepareCursorACPResume(sid, ws, "Resume Retakeover", srcArg); err != nil {
				t.Fatalf("prepareCursorACPResume(storePath=%q) failed: %v", srcArg, err)
			}
			tr := newTranscript(acpStore, "cursor-store")
			tr.openTail()
			if len(tr.msgs) != 4 || tr.msgs[3].Text != "T2 reply in WAL" {
				t.Fatalf("after storePath=%q re-sync: got %d msgs (%+v), want 4 ending with T2 reply", srcArg, len(tr.msgs), tr.msgs)
			}
		})
	}
}
