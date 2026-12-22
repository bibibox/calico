package calico

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A base Codex archived is read from archived_sessions; a link out of
// CODEX_HOME, from either place, is not followed.
func TestCodexPaginatedForkBaseArchivedNotLinkedOut(t *testing.T) {
	const p, c = "bbbbbbbb-0000-4000-8000-000000000001", "bbbbbbbb-0000-4000-8000-000000000002"
	home := t.TempDir()
	parent, po := cxRollout(t, home, p, cxLines(cxMeta(p, "", "", 0, 0), cxTurn("t1", "q1", "a1"), cxTurn("t2", "q2", "a2"))...)
	child, _ := cxRollout(t, home, c, cxLines(cxMeta(c, p, p, 6, po[6]), cxTurn("t3", "q3", "a3"))...)
	archived := filepath.Join(home, "archived_sessions", filepath.Base(parent))
	os.MkdirAll(filepath.Dir(archived), 0o700)
	if err := os.Rename(parent, archived); err != nil {
		t.Fatal(err)
	}
	tr := newTranscript(child, "codex")
	if !tr.update() || !slices.Equal(cxUsers(tr.msgs), []string{"q1", "q3"}) {
		t.Fatalf("archived base: %v %v", cxUsers(tr.msgs), tr.baseErr)
	}

	out := t.TempDir()
	os.Rename(archived, filepath.Join(out, filepath.Base(parent)))
	os.Symlink(filepath.Join(out, filepath.Base(parent)), archived)
	if _, err := codexHistoryBase(child); !errors.Is(err, errForkBroken) {
		t.Fatalf("archived link out: %v", err)
	}
	os.Remove(archived)
	os.Symlink(out, filepath.Join(home, "sessions", "2026", "12", "17"))
	if _, err := codexHistoryBase(child); !errors.Is(err, errForkBroken) {
		t.Fatalf("sessions link out: %v", err)
	}
}

// A malformed reference or ordinals that disagree with it are a broken base:
// a notice stands where its history would be, above the fork's own lines.
func TestCodexPaginatedForkBrokenBaseNotice(t *testing.T) {
	const p, c = "bbbbbbbb-0000-4000-8000-000000000003", "bbbbbbbb-0000-4000-8000-000000000004"
	home := t.TempDir()
	ord := func(line string, n int) string { return line[:len(line)-1] + fmt.Sprintf(`,"ordinal":%d}`, n) }
	pl := cxLines(cxMeta(p, "", "", 0, 0), cxTurn("t1", "q1", "a1"), cxTurn("t2", "q2", "a2"))
	for i := range pl {
		pl[i] = ord(pl[i], i)
	}
	_, po := cxRollout(t, home, p, pl...)
	for name, meta := range map[string]string{
		"history_base malformed":  `{"type":"session_meta","payload":{"id":"` + c + `","history_mode":"paginated","history_base":{"thread_id":7}}}`,
		"meta ordinal not at end": ord(cxMeta(c, p, p, 6, po[6]), 5),
		"cut line ordinal off":    cxMeta(c, p, p, 7, po[6]),
	} {
		child, _ := cxRollout(t, home, c, cxLines(meta, cxTurn("t3", "q3", "a3"))...)
		if _, err := codexHistoryBase(child); !errors.Is(err, errForkBroken) {
			t.Errorf("%s: %v", name, err)
		}
		tr := newTranscript(child, "codex")
		if !tr.update() || len(tr.msgs) == 0 || !strings.HasPrefix(tr.msgs[0].Text, "⚠ 继承的历史记录不可用") ||
			tr.msgs[0].at != 0 || !slices.Equal(cxUsers(tr.msgs), []string{"q3"}) {
			t.Errorf("%s: view %+v", name, tr.msgs)
		}
	}
	child, _ := cxRollout(t, home, c, cxLines(ord(cxMeta(c, p, p, 6, po[6]), 6), cxTurn("t3", "q3", "a3"))...)
	if b, err := codexHistoryBase(child); err != nil || len(b) != 1 {
		t.Fatalf("ordinals that agree: %v %v", b, err)
	}
}

// The latest plan in a base is scanned for once; the fork's own log is still read.
func TestCodexPaginatedForkBasePlanOnce(t *testing.T) {
	const p, c = "bbbbbbbb-0000-4000-8000-000000000005", "bbbbbbbb-0000-4000-8000-000000000006"
	home := t.TempDir()
	plan := func(step string) string {
		return `{"type":"response_item","payload":{"type":"function_call","name":"update_plan","call_id":"c-` + step +
			`","arguments":"{\"plan\":[{\"step\":\"` + step + `\",\"status\":\"in_progress\"}]}"}}`
	}
	parent, po := cxRollout(t, home, p, cxLines(cxMeta(p, "", "", 0, 0), []string{plan("basestep")}, cxTurn("t1", "q1", "a1"))...)
	child, _ := cxRollout(t, home, c, cxLines(cxMeta(c, p, p, 7, po[7]), cxTurn("t2", "q2", "a2"))...)
	latest := func() string {
		tr := newTranscript(child, "codex")
		fi, _ := os.Stat(child)
		if _, ok := tr.history(); !ok || tr.base == nil {
			t.Fatalf("base: %v", tr.baseErr)
		}
		m := tr.latestPlanBefore(tr.base.size() + fi.Size())
		if m == nil {
			return ""
		}
		return m.Input + m.Detail
	}
	if got := latest(); !strings.Contains(got, "basestep") {
		t.Fatalf("base plan: %q", got)
	}
	b, _ := os.ReadFile(parent)
	os.WriteFile(parent, bytes.Replace(b, []byte("basestep"), []byte("BASESTEP"), 1), 0o600)
	if got := latest(); !strings.Contains(got, "basestep") {
		t.Fatalf("base scanned again: %q", got)
	}
	f, _ := os.OpenFile(child, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(plan("ownstep") + "\n")
	f.Close()
	if got := latest(); !strings.Contains(got, "ownstep") {
		t.Fatalf("own plan: %q", got)
	}
}
