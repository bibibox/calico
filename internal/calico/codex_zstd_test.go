package calico

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// cxCompress compresses the rollout at path in place, as Codex does: only its .zst is left.
func cxCompress(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	z := path + ".zst"
	if err := os.WriteFile(z, enc.EncodeAll(b, nil), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	return z
}

// cxToolTurn is a whole turn that runs a command before its reply.
func cxToolTurn(i int) []string {
	turn := cxTurn(fmt.Sprintf("t%d", i), fmt.Sprintf("q%d", i), fmt.Sprintf("a%d", i))
	call := fmt.Sprintf(`{"type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{\"command\":[\"ls\"]}","call_id":"c%d"}}`, i)
	out := fmt.Sprintf(`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c%d","output":"ok %d"}}`, i, i)
	return slices.Concat(turn[:3], []string{call, out}, turn[3:])
}

func historyGet(h http.HandlerFunc, id, q string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest("GET", "/x?kind=codex&session="+id+q, nil))
	return rec
}

// A conversation Codex compressed reads back as the same one plain: grouped and
// plain pages, a jump back, the questions overview and a run of work's steps,
// at the same offsets, decompressed once. A running session never binds it,
// and a plain rollout beside one wins.
func TestCodexZstHistoryReadsAsPlain(t *testing.T) {
	s, home := historyServer(t)
	var turns [][]string
	for i := range 80 {
		turns = append(turns, cxToolTurn(i))
	}
	cxRollout(t, home, cxP, cxLines(cxMeta(cxP, "", "", 0, 0), turns...)...)
	zp, _ := cxRollout(t, home, cxC, cxLines(cxMeta(cxC, "", "", 0, 0), turns...)...)
	z := cxCompress(t, zp)
	if p := findCodexRolloutByID(home, cxC); p != "" {
		t.Fatalf("a running session bound a compressed rollout: %s", p)
	}

	same := func(h http.HandlerFunc, q string) []byte {
		t.Helper()
		plain, zst := historyGet(h, cxP, q), historyGet(h, cxC, q)
		if plain.Code != 200 || zst.Code != plain.Code || zst.Body.String() != plain.Body.String() {
			t.Fatalf("%s: compressed %d %s\nplain %d %s", q, zst.Code, zst.Body, plain.Code, plain.Body)
		}
		return plain.Body.Bytes()
	}
	inflated := func() *zstLog {
		zstLogs.Lock()
		defer zstLogs.Unlock()
		return zstLogs.m[z]
	}
	var work *Message
	for _, grouped := range []string{"&grouped=1", ""} {
		pages, q := 0, grouped
		for ; ; pages++ {
			var page struct {
				Messages []*Message `json:"messages"`
				Earlier  int64      `json:"earlier"`
			}
			if err := json.Unmarshal(same(s.getTranscript, q), &page); err != nil || pages > 20 {
				t.Fatalf("page %d: %v", pages, err)
			}
			if i := slices.IndexFunc(page.Messages, func(m *Message) bool { return m.Work != nil && m.Block != "" }); i >= 0 {
				work = page.Messages[i]
			}
			if page.Earlier == 0 {
				break
			}
			q = fmt.Sprintf("%s&before=%d", grouped, page.Earlier)
		}
		if pages < 2 {
			t.Fatalf("%q read in %d page(s): paging not covered", grouped, pages+1)
		}
	}
	if work == nil {
		t.Fatal("no run of work in the grouped pages")
	}
	once := inflated()
	var steps struct {
		Messages []*Message `json:"messages"`
	}
	json.Unmarshal(same(s.transcriptWork, fmt.Sprintf("&from=%d&to=%d&block=%s", work.Work.From, work.Work.To, url.QueryEscape(work.Block))), &steps)
	if len(steps.Messages) == 0 {
		t.Fatal("no steps in the run of work")
	}

	var po, zo chatOverview
	json.Unmarshal(historyGet(s.transcriptOverview, cxP, "").Body.Bytes(), &po)
	json.Unmarshal(historyGet(s.transcriptOverview, cxC, "").Body.Bytes(), &zo)
	if len(zo.Turns) != 80 || !slices.Equal(zo.Turns, po.Turns) {
		t.Fatalf("overview: %d turns, compressed and plain differ", len(zo.Turns))
	}
	same(s.getTranscript, fmt.Sprintf("&grouped=1&from=%d", po.Turns[5].At))
	if once == nil || inflated() != once {
		t.Fatal("the compressed rollout was decompressed again for a later read")
	}

	gp, _ := cxRollout(t, home, cxG, cxLines(cxMeta(cxG, "", "", 0, 0), cxTurn("t1", "q1", "a1"))...)
	if err := os.WriteFile(gp+".zst", []byte("not read"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, _, err := s.historyTranscript("codex", cxG, ""); p != gp || err != nil {
		t.Fatalf("beside a plain rollout: %s %v", p, err)
	}
}

// cxArchive moves a rollout to archived_sessions, as Codex archives a thread.
func cxArchive(t *testing.T, home, path string) {
	t.Helper()
	dir := filepath.Join(home, "archived_sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(dir, filepath.Base(path))); err != nil {
		t.Fatal(err)
	}
}

// A paginated fork reads its compressed base, archived or not, and a
// compressed fork its bases, as plain ones.
func TestCodexZstForkBase(t *testing.T) {
	s, home := historyServer(t)
	parent, po := cxRollout(t, home, cxP, cxLines(cxMeta(cxP, "", "", 0, 0), cxTurn("t1", "q1", "a1"), cxTurn("t2", "q2", "a2"), cxTurn("t3", "q3", "a3"))...)
	child, co := cxRollout(t, home, cxC, cxLines(cxMeta(cxC, cxP, cxP, 11, po[11]), []string{cxSettings}, cxTurn("t4", "q4", "a4"))...)
	grand, _ := cxRollout(t, home, cxG, cxLines(cxMeta(cxG, cxC, cxC, 11+7, co[7]), cxTurn("t5", "q5", "a5"))...)
	zp := cxCompress(t, parent)
	if qs, err := cxForkUsers(child); err != nil || !slices.Equal(qs, []string{"q1", "q2", "q4"}) {
		t.Fatalf("fork of a compressed base: %v %v", qs, err)
	}
	cxArchive(t, home, zp)
	if qs, err := cxForkUsers(child); err != nil || !slices.Equal(qs, []string{"q1", "q2", "q4"}) {
		t.Fatalf("fork of an archived compressed base: %v %v", qs, err)
	}
	cxCompress(t, grand)
	msgs, _, _, err := s.transcriptPage("codex", cxG, "", 0, 0, earlierPage, false)
	if got := cxUsers(msgs); err != nil || !slices.Equal(got, []string{"q1", "q2", "q4", "q5"}) {
		t.Fatalf("compressed fork: %v %v", got, err)
	}
}

// A compressed rollout is a conversation's own log only when it decompresses
// and opens with the session_meta of the thread its name holds: otherwise
// every history read (session refs included) is an error, never another
// conversation or an empty one. One that is not there, or only archived, is a
// 404, grouped or not.
func TestCodexZstHistoryRefusesBroken(t *testing.T) {
	s, home := historyServer(t)
	const (
		cut      = "aaaaaaaa-0000-4000-8000-000000000004"
		archived = "aaaaaaaa-0000-4000-8000-000000000005"
		missing  = "aaaaaaaa-0000-4000-8000-000000000006"
	)
	p, _ := cxRollout(t, home, cut, cxLines(cxMeta(cut, "", "", 0, 0), cxTurn("t1", "q1", "a1"))...)
	z := cxCompress(t, p)
	b, err := os.ReadFile(z)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(z, b[:len(b)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	p, _ = cxRollout(t, home, cxP, cxLines(cxMeta(cxC, "", "", 0, 0), cxTurn("t1", "another's q", "another's a"))...)
	cxCompress(t, p)
	p, _ = cxRollout(t, home, cxG, "not a rollout")
	cxCompress(t, p)
	p, _ = cxRollout(t, home, archived, cxLines(cxMeta(archived, "", "", 0, 0), cxTurn("t1", "q1", "a1"))...)
	cxArchive(t, home, cxCompress(t, p))

	externalCache.Lock() // listed nowhere, so nothing is discovered
	externalCache.snapshot.Store(&externalSnapshot{at: time.Now(), list: []*External{}})
	externalCache.Unlock()
	t.Cleanup(forgetExternalSessions)
	reads := map[string]http.HandlerFunc{"&grouped=1": s.getTranscript, "": s.getTranscript, "&v=": s.transcriptOverview, "&from=0&block=b": s.transcriptWork}
	for id, want := range map[string]int{cut: 500, cxP: 500, cxG: 500, archived: 404, missing: 404} {
		for q, h := range reads {
			if rec := historyGet(h, id, q); rec.Code != want {
				t.Errorf("%s%s: %d %s, want %d", id, q, rec.Code, rec.Body, want)
			}
		}
		if _, _, status, err := s.sessionRefPage(t.Context(), SessionRef{Kind: "codex", Session: id}, 0); status != want || err == nil {
			t.Errorf("session ref %s: %d %v, want %d", id, status, err, want)
		}
	}
}

// A compressed rollout rewritten in place (the same file, the same length, a
// new time) reads anew, grouped too.
func TestCodexZstRewrittenInPlace(t *testing.T) {
	s, home := historyServer(t)
	write := func(reply string) string {
		p, _ := cxRollout(t, home, cxP, cxLines(cxMeta(cxP, "", "", 0, 0), cxTurn("t1", "q1", reply))...)
		return cxCompress(t, p)
	}
	reads := func(want, not string) {
		t.Helper()
		for _, q := range []string{"&grouped=1", ""} {
			if body := historyGet(s.getTranscript, cxP, q).Body.String(); !strings.Contains(body, want) || strings.Contains(body, not) {
				t.Fatalf("%q: want %s, not %s: %s", q, want, not, body)
			}
		}
	}
	z := write("alpha")
	was, _ := os.Stat(z)
	reads("alpha", "bravo")
	write("bravo")
	at := was.ModTime().Add(time.Minute)
	if err := os.Chtimes(z, at, at); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(z); err != nil || !os.SameFile(fi, was) {
		t.Fatalf("not rewritten in place: %v", err)
	}
	reads("bravo", "alpha")
}
