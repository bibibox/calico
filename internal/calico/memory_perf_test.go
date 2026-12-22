package calico

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMemoryLastDreamOutcomeChangesETagWithoutChangingWatermark(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	sp.setLastDream(time.Now().Truncate(time.Second))
	path := "/api/super/memory?summary=1&include_done=0"
	read := func(etag string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		sp.s.superMemory(w, r)
		return w
	}
	previous := call(http.MethodGet, path, nil)
	if previous.Code != http.StatusOK || strings.Contains(previous.Body.String(), "last_dream_outcome") {
		t.Fatalf("memory with no prior outcome = %d %s", previous.Code, previous.Body)
	}
	for _, outcome := range []string{"ok", "skipped", "failed", "recovered"} {
		sp.setLastDreamOutcome(outcome)
		oldETag := previous.Header().Get("ETag")
		current := read(oldETag)
		var data struct {
			Outcome string    `json:"last_dream_outcome"`
			Last    time.Time `json:"last_dream"`
		}
		if current.Code != http.StatusOK || current.Header().Get("ETag") == oldETag {
			t.Fatalf("new outcome %s should invalidate ETag: %d %s", outcome, current.Code, current.Body)
		}
		if err := json.Unmarshal(current.Body.Bytes(), &data); err != nil || data.Outcome != outcome || !data.Last.Equal(sp.lastDream()) {
			t.Fatalf("memory outcome = %+v, err=%v, want %s and the existing watermark", data, err, outcome)
		}
		if unchanged := read(current.Header().Get("ETag")); unchanged.Code != http.StatusNotModified {
			t.Fatalf("unchanged outcome %s = HTTP %d", outcome, unchanged.Code)
		}
		previous = current
	}
}

func TestMemorySummaryDoneFileSearchAndETag(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	memDir := sp.memDir()
	dreamsDir := filepath.Join(sp.routerDir(), "dreams")
	if err := os.MkdirAll(dreamsDir, 0o700); err != nil {
		t.Fatal(err)
	}

	mustWrite := func(base, rel, body string, mod time.Time) {
		t.Helper()
		p := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if !mod.IsZero() {
			if err := os.Chtimes(p, mod, mod); err != nil {
				t.Fatal(err)
			}
		}
	}

	now := time.Now().Truncate(time.Second)
	mustWrite(memDir, "instructions.md", "# Instructions\n- Keep responses crisp.\n", now)
	mustWrite(memDir, "notes/index.md", "# Notes\n- note-01.md: architecture overview\n", now)
	mustWrite(memDir, "tasks/active-one.md", "# Active One\n- Working on latency.\n", now)
	for i := 1; i <= 6; i++ {
		mustWrite(memDir, fmt.Sprintf("notes/note-%02d.md", i),
			fmt.Sprintf("# Note %02d\n\nSummary line for note %02d.\n\n%s\n", i, i, strings.Repeat("Extra detail block.\n", 40)),
			now.Add(-time.Duration(i)*time.Hour))
	}
	for i := 1; i <= 120; i++ {
		tag := ""
		if i == 77 {
			tag = "\n- Unique needle: quantum-zebra-77\n"
		}
		mustWrite(memDir, fmt.Sprintf("tasks/done/2026-11-task-%03d.md", i),
			fmt.Sprintf("# Done Task %03d\n\nFinished batch %03d cleanly.%s\n%s\n", i, i, tag, strings.Repeat("Detail line.\n", 25)),
			now.Add(-time.Duration(i)*time.Hour))
	}
	for i := 1; i <= 4; i++ {
		mustWrite(dreamsDir, fmt.Sprintf("2026-11-%02d-0400.md", 20+i),
			fmt.Sprintf("# Dream %d\n\nConsolidated %d notes and archived tasks.\n\n%s\n", i, i, strings.Repeat("Journal line.\n", 30)),
			now.Add(-time.Duration(5-i)*24*time.Hour))
	}

	// 1) Explicit ?full=1 stays backward-compatible with full text + ETag + done_count,
	//    while default GET /api/super/memory now serves the slim summary payload.
	fullRec := call("GET", "/api/super/memory?full=1", nil)
	if fullRec.Code != 200 {
		t.Fatalf("GET /api/super/memory?full=1 = %d: %s", fullRec.Code, fullRec.Body.String())
	}
	fullETag := fullRec.Header().Get("ETag")
	if fullETag == "" {
		t.Fatalf("expected non-empty ETag on GET /api/super/memory?full=1")
	}
	var fullOut struct {
		Files     []memFile `json:"files"`
		Dreams    []memFile `json:"dreams"`
		DoneCount int       `json:"done_count"`
		Version   string    `json:"version"`
	}
	if err := json.Unmarshal(fullRec.Body.Bytes(), &fullOut); err != nil {
		t.Fatal(err)
	}
	if fullOut.DoneCount != 120 {
		t.Fatalf("full done_count = %d, want 120", fullOut.DoneCount)
	}
	if len(fullOut.Files) < 129 {
		t.Fatalf("full files len = %d, want >= 129", len(fullOut.Files))
	}
	for _, f := range fullOut.Files {
		if f.SummaryOnly {
			t.Fatalf("?full=1 mode must not set summary_only on %s", f.Name)
		}
	}

	// 1b) Default GET /api/super/memory (no query params) defaults to slim summary mode.
	defRec := call("GET", "/api/super/memory", nil)
	if defRec.Code != 200 {
		t.Fatalf("GET /api/super/memory (default) = %d: %s", defRec.Code, defRec.Body.String())
	}
	if defRec.Body.Len()*4 >= fullRec.Body.Len() {
		t.Fatalf("expected default /api/super/memory (%d B) to be much smaller than ?full=1 (%d B)", defRec.Body.Len(), fullRec.Body.Len())
	}
	var defOut struct {
		SummaryMode bool      `json:"summary_mode"`
		DoneCount   int       `json:"done_count"`
		Files       []memFile `json:"files"`
		Dreams      []memFile `json:"dreams"`
	}
	if err := json.Unmarshal(defRec.Body.Bytes(), &defOut); err != nil {
		t.Fatal(err)
	}
	if !defOut.SummaryMode || defOut.DoneCount != 120 {
		t.Fatalf("expected default /api/super/memory to use summary mode with done_count=120: %+v", defOut)
	}
	for _, f := range defOut.Files {
		if strings.HasPrefix(f.Name, "tasks/done/") {
			t.Fatalf("default /api/super/memory must omit tasks/done file %s", f.Name)
		}
	}

	// 1c) Pure metadata mode (?meta=1) omits bodies even for up-front files and latest dream.
	metaRec := call("GET", "/api/super/memory?meta=1", nil)
	if metaRec.Code != 200 {
		t.Fatalf("GET /api/super/memory?meta=1 = %d: %s", metaRec.Code, metaRec.Body.String())
	}
	var metaOut struct {
		SummaryMode bool      `json:"summary_mode"`
		MetaMode    bool      `json:"meta_mode"`
		Files       []memFile `json:"files"`
		Dreams      []memFile `json:"dreams"`
	}
	if err := json.Unmarshal(metaRec.Body.Bytes(), &metaOut); err != nil {
		t.Fatal(err)
	}
	if !metaOut.SummaryMode || !metaOut.MetaMode {
		t.Fatalf("expected ?meta=1 flags true, got %+v", metaOut)
	}
	for _, f := range metaOut.Files {
		if !f.SummaryOnly || f.Text != "" {
			t.Fatalf("?meta=1 file %s must be summary_only with empty text: %+v", f.Name, f)
		}
	}
	for _, d := range metaOut.Dreams {
		if !d.SummaryOnly || d.Text != "" {
			t.Fatalf("?meta=1 dream %s must be summary_only with empty text: %+v", d.Name, d)
		}
	}

	// 2) Summary mode omits tasks/done and deferred bodies, shrinking payload dramatically.
	sumRec := call("GET", "/api/super/memory?summary=1&include_done=0", nil)
	if sumRec.Code != 200 {
		t.Fatalf("GET /api/super/memory?summary=1&include_done=0 = %d: %s", sumRec.Code, sumRec.Body.String())
	}
	if sumRec.Body.Len()*4 >= fullRec.Body.Len() {
		t.Fatalf("expected summary payload (%d B) to be much smaller than full (%d B)", sumRec.Body.Len(), fullRec.Body.Len())
	}
	var sumOut struct {
		SummaryMode bool      `json:"summary_mode"`
		DoneCount   int       `json:"done_count"`
		Files       []memFile `json:"files"`
		Dreams      []memFile `json:"dreams"`
	}
	if err := json.Unmarshal(sumRec.Body.Bytes(), &sumOut); err != nil {
		t.Fatal(err)
	}
	if !sumOut.SummaryMode || sumOut.DoneCount != 120 {
		t.Fatalf("unexpected summary header: summary_mode=%v done_count=%d", sumOut.SummaryMode, sumOut.DoneCount)
	}
	byName := map[string]memFile{}
	for _, f := range sumOut.Files {
		if strings.HasPrefix(f.Name, "tasks/done/") {
			t.Fatalf("include_done=0 must omit done file %s", f.Name)
		}
		byName[f.Name] = f
	}
	for _, f := range sumOut.Files {
		if !f.SummaryOnly || f.Text != "" {
			t.Fatalf("summary mode must omit full text for %s: %+v", f.Name, f)
		}
	}
	if byName["instructions.md"].Size <= 0 || byName["notes/index.md"].Size <= 0 || byName["tasks/active-one.md"].Size <= 0 {
		t.Fatalf("up-front files must retain metadata in summary mode: ins=%+v idx=%+v task=%+v",
			byName["instructions.md"], byName["notes/index.md"], byName["tasks/active-one.md"])
	}
	if byName["tasks/active-one.md"].Title == "" {
		t.Fatalf("active task must preserve Title in summary mode: %+v", byName["tasks/active-one.md"])
	}
	n1 := byName["notes/note-01.md"]
	if !n1.SummaryOnly || n1.Text != "" || !strings.Contains(n1.Preview, "Summary line for note 01") {
		t.Fatalf("non-index note with redundant title must keep preview: %+v", n1)
	}
	if len(sumOut.Dreams) != 4 {
		t.Fatalf("expected 4 dreams in summary mode, got %d", len(sumOut.Dreams))
	}
	for i, d := range sumOut.Dreams {
		if !d.SummaryOnly || d.Text != "" || d.Preview == "" {
			t.Fatalf("dream[%d] must be summary_only with preview and empty text: %+v", i, d)
		}
	}

	// 3) Conditional ETag returns 304 Not Modified, and saving memory invalidates it.
	sumETag := sumRec.Header().Get("ETag")
	mux := http.NewServeMux()
	sp.s.superRoutes(mux)
	req304 := httptest.NewRequest("GET", "/api/super/memory?summary=1&include_done=0", nil)
	req304.Header.Set("Authorization", "Bearer "+sp.s.token)
	req304.Header.Set("If-None-Match", sumETag)
	rec304 := httptest.NewRecorder()
	mux.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified || rec304.Body.Len() != 0 {
		t.Fatalf("expected 304 empty body on matching ETag, got %d len=%d", rec304.Code, rec304.Body.Len())
	}
	saveRec := call("POST", "/api/super/memory", map[string]any{"path": "instructions.md", "text": "# Instructions\n- Updated rule.\n"})
	if saveRec.Code != 200 {
		t.Fatalf("POST /api/super/memory = %d: %s", saveRec.Code, saveRec.Body.String())
	}
	reqAfterSave := httptest.NewRequest("GET", "/api/super/memory?summary=1&include_done=0", nil)
	reqAfterSave.Header.Set("Authorization", "Bearer "+sp.s.token)
	reqAfterSave.Header.Set("If-None-Match", sumETag)
	recAfterSave := httptest.NewRecorder()
	mux.ServeHTTP(recAfterSave, reqAfterSave)
	if recAfterSave.Code != http.StatusOK || recAfterSave.Header().Get("ETag") == sumETag {
		t.Fatalf("expected 200 with new ETag after save, got %d etag=%s", recAfterSave.Code, recAfterSave.Header().Get("ETag"))
	}

	// 4) Paginated archived done endpoint returns newest-first pages with previews.
	p1 := call("GET", "/api/super/memory/done?offset=0&limit=50", nil)
	if p1.Code != 200 {
		t.Fatalf("GET /api/super/memory/done page 1 = %d: %s", p1.Code, p1.Body.String())
	}
	var donePage struct {
		Files   []memFile `json:"files"`
		Total   int       `json:"total"`
		Offset  int       `json:"offset"`
		Limit   int       `json:"limit"`
		HasMore bool      `json:"has_more"`
	}
	if err := json.Unmarshal(p1.Body.Bytes(), &donePage); err != nil {
		t.Fatal(err)
	}
	if donePage.Total != 120 || len(donePage.Files) != 50 || !donePage.HasMore {
		t.Fatalf("unexpected done page 1: total=%d len=%d has_more=%v", donePage.Total, len(donePage.Files), donePage.HasMore)
	}
	if donePage.Files[0].Name != "tasks/done/2026-11-task-001.md" || !donePage.Files[0].SummaryOnly || !strings.Contains(donePage.Files[0].Preview, "Finished batch 001") {
		t.Fatalf("unexpected newest done item: %+v", donePage.Files[0])
	}
	p3 := call("GET", "/api/super/memory/done?offset=100&limit=50", nil)
	if err := json.Unmarshal(p3.Body.Bytes(), &donePage); err != nil {
		t.Fatal(err)
	}
	if len(donePage.Files) != 20 || donePage.HasMore {
		t.Fatalf("unexpected final done page: len=%d has_more=%v", len(donePage.Files), donePage.HasMore)
	}

	// 5) On-demand single file endpoints (/api/super/memory/file?path=... and /api/super/memory?file=...)
	//    read memory & dreams with ETag/304 and reject traversal.
	fRec := call("GET", "/api/super/memory/file?path=tasks/done/2026-11-task-077.md", nil)
	if fRec.Code != 200 || !strings.Contains(fRec.Body.String(), "quantum-zebra-77") {
		t.Fatalf("GET /api/super/memory/file done = %d: %s", fRec.Code, fRec.Body.String())
	}
	fShortRec := call("GET", "/api/super/memory?file=tasks/done/2026-11-task-077.md", nil)
	if fShortRec.Code != 200 || !strings.Contains(fShortRec.Body.String(), "quantum-zebra-77") || fShortRec.Header().Get("ETag") == "" {
		t.Fatalf("GET /api/super/memory?file= done = %d etag=%q: %s", fShortRec.Code, fShortRec.Header().Get("ETag"), fShortRec.Body.String())
	}
	reqFile304 := httptest.NewRequest("GET", "/api/super/memory?file=tasks/done/2026-11-task-077.md", nil)
	reqFile304.Header.Set("Authorization", "Bearer "+sp.s.token)
	reqFile304.Header.Set("If-None-Match", fShortRec.Header().Get("ETag"))
	recFile304 := httptest.NewRecorder()
	mux.ServeHTTP(recFile304, reqFile304)
	if recFile304.Code != http.StatusNotModified || recFile304.Body.Len() != 0 {
		t.Fatalf("expected 304 on /api/super/memory?file=... matching ETag, got %d len=%d", recFile304.Code, recFile304.Body.Len())
	}
	dRec := call("GET", "/api/super/memory/file?path=dreams/2026-11-21-0400.md", nil)
	if dRec.Code != 200 || !strings.Contains(dRec.Body.String(), "Consolidated 1 notes") {
		t.Fatalf("GET /api/super/memory/file dream = %d: %s", dRec.Code, dRec.Body.String())
	}
	for _, bad := range []string{"../herd.db", "/etc/passwd", "tasks/../../secret.md", "notes/not-md.txt", "dreams/sub/a.md"} {
		badRec := call("GET", "/api/super/memory/file?path="+bad, nil)
		if badRec.Code != 400 {
			t.Fatalf("path %q expected 400, got %d", bad, badRec.Code)
		}
	}
	missRec := call("GET", "/api/super/memory/file?path=tasks/done/missing.md", nil)
	if missRec.Code != 404 {
		t.Fatalf("missing file expected 404, got %d", missRec.Code)
	}

	// 6) Server-side search finds matches inside archived done tasks and caps broad queries.
	sRec := call("GET", "/api/super/memory/search?q=quantum-zebra-77+077", nil)
	if sRec.Code != 200 {
		t.Fatalf("GET /api/super/memory/search = %d: %s", sRec.Code, sRec.Body.String())
	}
	var sOut struct {
		Files      []memFile `json:"files"`
		Dreams     []memFile `json:"dreams"`
		TotalFiles int       `json:"total_files"`
		TotalHits  int       `json:"total_hits"`
		Truncated  bool      `json:"truncated"`
	}
	if err := json.Unmarshal(sRec.Body.Bytes(), &sOut); err != nil {
		t.Fatal(err)
	}
	if sOut.TotalFiles != 1 || len(sOut.Files) != 1 || sOut.Files[0].Name != "tasks/done/2026-11-task-077.md" {
		t.Fatalf("unexpected search match: %+v", sOut)
	}
	// Default /api/super/memory/search returns compact snippets only (SummaryOnly=true, Text="").
	if !sOut.Files[0].SummaryOnly || sOut.Files[0].Text != "" || !strings.Contains(sOut.Files[0].Snippet, "quantum-zebra-77") || sOut.Files[0].Preview == "" || sOut.Files[0].Hits < 1 {
		t.Fatalf("default memory search must return snippet-only summary, got %+v", sOut.Files[0])
	}
	// Explicit include_text=1 opts in to full file bodies.
	sFullRec := call("GET", "/api/super/memory/search?q=quantum-zebra-77+077&include_text=1", nil)
	if sFullRec.Code != 200 {
		t.Fatalf("GET /api/super/memory/search?include_text=1 = %d: %s", sFullRec.Code, sFullRec.Body.String())
	}
	var sFullOut struct {
		Files []memFile `json:"files"`
	}
	if err := json.Unmarshal(sFullRec.Body.Bytes(), &sFullOut); err != nil {
		t.Fatal(err)
	}
	if len(sFullOut.Files) != 1 || sFullOut.Files[0].SummaryOnly || !strings.Contains(sFullOut.Files[0].Text, "Detail line.") {
		t.Fatalf("include_text=1 must return full file text, got %+v", sFullOut.Files)
	}
	broadRec := call("GET", "/api/super/memory/search?q=Finished+batch&limit=10", nil)
	if err := json.Unmarshal(broadRec.Body.Bytes(), &sOut); err != nil {
		t.Fatal(err)
	}
	if sOut.TotalFiles != 120 || len(sOut.Files) != 10 || !sOut.Truncated {
		t.Fatalf("expected capped broad search (total=120, len=10, truncated=true), got total=%d len=%d truncated=%v",
			sOut.TotalFiles, len(sOut.Files), sOut.Truncated)
	}
	for _, f := range sOut.Files {
		if !f.SummaryOnly || f.Text != "" || f.Snippet == "" {
			t.Fatalf("broad search item must be snippet-only: %+v", f)
		}
	}
}

func TestTimersPaginationAndAutoETags(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Now()
	sp.mu.Lock()
	for i := 1; i <= 5; i++ {
		sp.st.Timers = append(sp.st.Timers, &Timer{
			ID: fmt.Sprintf("m%d", i), Spec: "daily 09:00", Thread: mainThread,
			Text: fmt.Sprintf("active timer %d", i), NextRun: now.Add(time.Duration(i) * time.Hour), Enabled: true,
		})
	}
	for i := 1; i <= 55; i++ {
		lr := now.Add(-time.Duration(i) * time.Hour)
		sp.st.Timers = append(sp.st.Timers, &Timer{
			ID: fmt.Sprintf("m%d", 100+i), Spec: "at 2026-10-01 09:00", Thread: mainThread,
			Text: fmt.Sprintf("ended timer %d", i), LastRun: &lr, Enabled: false,
		})
	}
	sp.mu.Unlock()

	// Default timers endpoint returns all 60 timers (backward compatible).
	allRec := call("GET", "/api/super/timers", nil)
	if allRec.Code != 200 {
		t.Fatalf("GET /api/super/timers = %d", allRec.Code)
	}
	var allOut struct {
		Timers []Timer `json:"timers"`
	}
	if err := json.Unmarshal(allRec.Body.Bytes(), &allOut); err != nil {
		t.Fatal(err)
	}
	if len(allOut.Timers) != 60 {
		t.Fatalf("default timers len = %d, want 60", len(allOut.Timers))
	}

	// Lightweight mode: ended_limit=0 returns only 5 enabled timers + ended_count=55.
	liteRec := call("GET", "/api/super/timers?ended_limit=0", nil)
	var liteOut struct {
		Timers       []Timer `json:"timers"`
		ActiveCount  int     `json:"active_count"`
		EndedCount   int     `json:"ended_count"`
		EndedHasMore bool    `json:"ended_has_more"`
	}
	if err := json.Unmarshal(liteRec.Body.Bytes(), &liteOut); err != nil {
		t.Fatal(err)
	}
	if len(liteOut.Timers) != 5 || liteOut.ActiveCount != 5 || liteOut.EndedCount != 55 || !liteOut.EndedHasMore {
		t.Fatalf("unexpected ended_limit=0 output: %+v", liteOut)
	}

	// Ended-only pagination.
	p1 := call("GET", "/api/super/timers?ended_only=1&ended_offset=0&ended_limit=30", nil)
	var ep struct {
		Ended        []Timer `json:"ended"`
		EndedCount   int     `json:"ended_count"`
		EndedHasMore bool    `json:"ended_has_more"`
	}
	if err := json.Unmarshal(p1.Body.Bytes(), &ep); err != nil {
		t.Fatal(err)
	}
	if len(ep.Ended) != 30 || ep.EndedCount != 55 || !ep.EndedHasMore {
		t.Fatalf("unexpected ended page 1: len=%d count=%d more=%v", len(ep.Ended), ep.EndedCount, ep.EndedHasMore)
	}
	p2 := call("GET", "/api/super/timers?ended_only=1&ended_offset=30&ended_limit=30", nil)
	if err := json.Unmarshal(p2.Body.Bytes(), &ep); err != nil {
		t.Fatal(err)
	}
	if len(ep.Ended) != 25 || ep.EndedHasMore {
		t.Fatalf("unexpected ended page 2: len=%d more=%v", len(ep.Ended), ep.EndedHasMore)
	}

	// ETag / 304 support across auto tab endpoints.
	mux := http.NewServeMux()
	sp.s.superRoutes(mux)
	for _, path := range []string{"/api/super/timers?ended_limit=0", "/api/super/triggers", "/api/super/integrations", "/api/super/settings", "/api/super/notebook"} {
		r1 := httptest.NewRequest("GET", path, nil)
		r1.Header.Set("Authorization", "Bearer "+sp.s.token)
		w1 := httptest.NewRecorder()
		mux.ServeHTTP(w1, r1)
		et := w1.Header().Get("ETag")
		if w1.Code != 200 || et == "" {
			t.Fatalf("%s expected 200 with ETag, got %d etag=%q", path, w1.Code, et)
		}
		r2 := httptest.NewRequest("GET", path, nil)
		r2.Header.Set("Authorization", "Bearer "+sp.s.token)
		r2.Header.Set("If-None-Match", et)
		w2 := httptest.NewRecorder()
		mux.ServeHTTP(w2, r2)
		if w2.Code != http.StatusNotModified {
			t.Fatalf("%s expected 304 on matching ETag, got %d", path, w2.Code)
		}
	}
}

func TestAutoTabsPerfAndZeroFlashContractsJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("node:fs");
const vm = require("node:vm");
const assert = require("node:assert/strict");

const bundle = require("./scripts/web-bundle.cjs");
const cssSrc = bundle.readWebAppCSS();
const appSrc = bundle.readWebAppJS();
const panelsSrc = bundle.readWebAppPanelsJS();

// 1) CSS containment contracts: off-screen archive lists use content-visibility: auto with fallback
assert.match(cssSrc, /\.mem-done-blist > \.mem-fold\s*\{[\s\S]*?content-visibility:\s*auto;[\s\S]*?contain-intrinsic-block-size:\s*auto\s+\d+px;/,
  "archive done list items must use content-visibility: auto with contain-intrinsic-block-size");
assert.match(cssSrc, /@supports not \(content-visibility:\s*auto\)\s*\{[\s\S]*?contain:\s*layout style paint;/,
  "archive containment must include @supports fallback");

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

function makeEl(id = "", tag = "DIV") {
  const listeners = new Map();
  const attrs = new Map();
  const el = {
    id, tagName: tag, value: "", textContent: "", innerHTML: "", hidden: false, disabled: false, open: false,
    className: "", title: "", style: { setProperty() {}, removeProperty() {} }, dataset: {},
    classList: makeClassList(), children: [], options: [], scrollTop: 0, scrollHeight: 200, clientHeight: 200,
    clientWidth: 800, offsetWidth: 800, offsetParent: {}, isConnected: true, _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) {
      const list = listeners.get(type);
      if (!list) return;
      const idx = list.indexOf(fn);
      if (idx >= 0) list.splice(idx, 1);
    },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) {
      if (Object.prototype.hasOwnProperty.call(el._qs, sel)) return el._qs[sel];
      const child = makeEl(id + ":" + sel);
      el._qs[sel] = child;
      return child;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains() { return false; },
    append() {}, remove() {}, after() {}, insertAdjacentHTML() {},
    focus() {}, blur() {}, click() {}, scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 800, width: 800, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}
for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");

const storage = new Map();
const fetchLog = [];
let pendingIntResolve = null;
let pendingTimersResolve = null;

const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {},
  removeEventListener() {},
};

let rafSeq = 0;
const rafQueue = new Map();
function flushRAF() {
  const entries = [...rafQueue.entries()];
  rafQueue.clear();
  for (const [, fn] of entries) fn();
}
const ioInstances = [];
class MockIntersectionObserver {
  constructor(cb, opts = {}) {
    this.cb = cb;
    this.opts = opts;
    this.observed = new Set();
    this.disconnected = false;
    ioInstances.push(this);
  }
  observe(el) { this.observed.add(el); }
  unobserve(el) { this.observed.delete(el); }
  disconnect() { this.disconnected = true; this.observed.clear(); }
  trigger(isIntersecting = true) {
    if (this.disconnected || this.observed.size === 0) return;
    const entries = [...this.observed].map((target) => ({ target, isIntersecting }));
    this.cb(entries, this);
  }
}

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { const id = ++rafSeq; rafQueue.set(id, fn); return id; },
  cancelAnimationFrame: (id) => { rafQueue.delete(id); },
  document: doc,
  location: { hash: "#/auto", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/auto", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "Linux", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "perf-test-uuid" },
  performance: { now: () => Date.now() },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: MockIntersectionObserver,
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "", lineHeight: "21px" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url) => {
    const u = String(url);
    fetchLog.push(u);
    if (u.startsWith("/api/super/integrations")) {
      return await new Promise((res) => { pendingIntResolve = () => res({ ok: true, status: 200, headers: { get: () => '"int-v1"' }, text: async () => JSON.stringify({ integrations: [], notify: {}, hook_key: "hk" }) }); });
    }
    if (u.startsWith("/api/super/timers")) {
      return await new Promise((res) => { pendingTimersResolve = () => res({ ok: true, status: 200, headers: { get: () => '"tm-v1"' }, text: async () => JSON.stringify({ timers: [], active_count: 0, ended_count: 85, ended_has_more: true }) }); });
    }
    return { ok: true, status: 200, headers: { get: () => "" }, text: async () => JSON.stringify({ ok: true }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { buildRemoteSearchMemoryView, inboxHTML, timersHTML, syncInboxOverflow, setupInboxInfiniteScroll, selectInboxThread, openAuto, loadAuto, autoCache, mountAppPanelsIfRegistered, getInboxLimit: () => inboxRenderLimit, getRecommendedFoldOpen: () => recommendedFoldOpen, setRecommendedFoldOpen: (v) => { recommendedFoldOpen = !!v; }, setSup: (s) => { sup = normSup(s); }, setView: (v) => { view = v; }, setAutoTab: (t) => { autoTab = t; }, getBody: () => $(\"#auto-body\") };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc.replace("  return __panelsExport;\n};", "  Object.assign(globalThis.__test, { renderMemoryHTML, renderMemCrewHTML, recommendedRoutinesHTML, syncRecommendedSummaryMeta });\n  return __panelsExport;\n};"), ctx, { filename: "web/app-panels.js" });
ctx.__test.mountAppPanelsIfRegistered();
const T = ctx.__test;

// 2) Memory page: 350 archived files x 400 workers renders lazily with 0 textareas in <50ms
const nowIso = new Date().toISOString();
const workers = [];
for (let i = 1; i <= 400; i++) {
  workers.push({ name: "worker-" + String(i).padStart(3, "0"), kind: "claude", created_at: nowIso, ended: i > 5, status: i <= 5 ? "idle" : "ended" });
}
T.setSup({ workers });

const bigFiles = [
  { name: "instructions.md", text: "# Rules\n- Keep fast.\n", size: 30, mod: nowIso },
  { name: "notes/index.md", text: "# Notes\n- topic-01.md\n", size: 30, mod: nowIso },
];
for (let i = 1; i <= 350; i++) {
  bigFiles.push({
    name: "tasks/done/2026-11-task-" + i + ".md",
    text: "# Task " + i + "\n- Worker: worker-001\n\x60\x60\x60js\nconsole.log(" + i + ");\n\x60\x60\x60\n",
    preview: "Worker: worker-001",
    size: 1200,
    mod: nowIso,
  });
}
const t0 = Date.now();
const memRes = T.renderMemoryHTML({ dir: "~/.calico", up_front: 200, messages: 0, loaded: 200, budget: 10240, files: bigFiles, dreams: [] }, "");
const elapsed = Date.now() - t0;
assert.equal((memRes.html.match(/<textarea/g) || []).length, 0, "idle memory view must create 0 eager textareas");
assert.ok(memRes.html.includes('data-mem-lazy="1"'), "collapsed memory cards must defer markdown body via data-mem-lazy");
assert.ok(elapsed < 150, "rendering 350 files with 400 workers must stay fast, took " + elapsed + "ms");

// Fast O(|text|) crew matcher matches exact word/hyphen boundary and rejects substring collisions
const crewHtml = T.renderMemCrewHTML("assigned to worker-001 and not worker-0010 or xworker-001");
assert.ok(crewHtml.includes("worker-001"), "crew matcher must match exact worker token");
assert.ok(!crewHtml.includes("worker-010"), "crew matcher must respect word/hyphen boundaries");

// Summary mode with done_count > 0 and no inline done files renders lightweight lazy done fold
const sumRes = T.renderMemoryHTML({ dir: "~/.calico", summary_mode: true, done_count: 350, up_front: 200, messages: 0, loaded: 200, budget: 10240, files: bigFiles.slice(0, 2), dreams: [] }, "");
assert.ok(sumRes.html.includes('data-done-lazy="1"'), "summary mode must render lazy done section");
assert.ok(sumRes.html.includes("350 件"), "lazy done section must show accurate archive count");

// Remote snippet-only memory search results keep server hits, render snippet highlight, and stay lazy until expanded
const remoteView = T.buildRemoteSearchMemoryView(
  { dir: "~/.calico", summary_mode: true, done_count: 120, up_front: 200, messages: 0, loaded: 200, budget: 10240, files: [], dreams: [] },
  {
    query: "quantum zebra",
    files: [{ name: "tasks/done/2026-11-task-077.md", text: "", title: "Done Task 077", preview: "Unique needle: quantum-zebra-77", snippet: "Unique needle: quantum-zebra-77", hits: 3, summary_only: true, size: 4200, mod: nowIso }],
    dreams: [{ name: "2026-11-21-0400.md", text: "", title: "Dream 1", preview: "Dream mentions quantum only", snippet: "Dream mentions quantum only", hits: 2, summary_only: true, size: 3100, mod: nowIso }],
    totalFiles: 2,
    totalHits: 5,
    truncated: false,
  },
);
const remoteRes = T.renderMemoryHTML(remoteView, "quantum zebra");
assert.ok(remoteRes.html.includes("2026-11-task-077.md"), "remote snippet-only file hit must remain visible");
assert.ok(remoteRes.html.includes("2026-11-21 04:00"), "remote snippet-only dream hit must remain visible even when snippet holds only one query term");
assert.ok(remoteRes.html.includes('data-mem-lazy="1"'), "remote snippet-only search results must keep lazy body for on-demand expansion");
assert.ok(remoteRes.html.includes('<mark class="mem-hl">quantum</mark>'), "remote snippet-only hit must highlight query term in snippet");
assert.equal(remoteRes.matchedFiles, 2);
assert.equal(remoteRes.totalHits, 5);

// 3) Timers lazy ended section, #t17774 hierarchy order + collapsible recommended fold & Inbox 40-row pagination
const tmHtml = T.timersHTML([{ id: "m1", spec: "daily 09:00", text: "ping", enabled: true, next_run: nowIso }], { endedCount: 120, endedHasMore: true, endedList: [], endedLoaded: false });
assert.ok(tmHtml.includes('data-ended-lazy="1"') && tmHtml.includes("120 个"), "timers must defer ended rows when ended_count > 0");
assert.equal((tmHtml.match(/class="tm-row is-ended"/g) || []).length, 0, "0 ended timer rows should render before expand");

// 3a) #t17774 hierarchy when customTimers.length > 0 vs === 0:
//     - customTimers > 0: custom timers render FIRST, Recommended moves BELOW and collapses by default.
assert.ok(tmHtml.indexOf('class="tm-custom-title"') < tmHtml.indexOf('id="tm-recommended"'), "with custom timers, custom section must render above Recommended");
assert.ok(tmHtml.indexOf('id="tm-recommended"') < tmHtml.indexOf('data-ended-timers'), "collapsible Recommended sits below active custom list and above archived ended fold");
assert.ok(tmHtml.includes('class="card set-sec tm-rec is-collapsible"'), "with custom timers, Recommended must use collapsible strip class");
assert.ok(tmHtml.includes('<details class="tm-rec-fold" id="tm-rec-fold">'), "collapsible Recommended must start closed by default");
assert.ok(tmHtml.includes('id="tm-rec-meta">4 个预设</span>') && tmHtml.includes("展开") && tmHtml.includes("收起"), "0-enabled collapsible summary must show 4 个预设 and expand/collapse hints");
assert.ok(!/<summary[^>]*>[\s\S]*?<h[1-6]\b/i.test(tmHtml), "summary must not nest heading tags (a11y accordion rule)");

//     - customTimers > 0 with enabled presets shows 已开 N/4 with .is-active
const tmHtmlWithOn = T.timersHTML(
  [{ id: "m1", spec: "daily 09:00", text: "ping", enabled: true, next_run: nowIso }],
  {
    routines: {
      morning_brief: { enabled: true, at: "08:30" },
      weekly_review: { enabled: false, day: "mon", at: "09:00" },
      stale_follow: { enabled: true, at: "17:30" },
      proactive_checkin: { enabled: false, start_at: "09:00", end_at: "22:00", interval_hours: 3 },
    },
  }
);
assert.ok(tmHtmlWithOn.includes('class="tm-rec-sum-meta is-active" id="tm-rec-meta">已开 2/4</span>'), "collapsible summary must show active count 已开 2/4");

//     - customTimers === 0: Recommended stays at TOP and expanded (non-collapsible card).
const tmZeroHtml = T.timersHTML([], { endedCount: 0, endedList: [], endedLoaded: true });
assert.ok(tmZeroHtml.indexOf('id="tm-recommended"') < tmZeroHtml.indexOf('class="tm-custom-title"'), "with 0 custom timers, Recommended must render on top");
assert.ok(tmZeroHtml.includes('<header class="tm-rec-head">') && !tmZeroHtml.includes('id="tm-rec-fold"'), "with 0 custom timers, Recommended must render expanded without fold wrapper");

//     - Session toggle persistence: toggling #tm-rec-fold open persists across re-renders (e.g. SSE refresh),
//       and toggling closed persists closed state.
{
  const body = T.getBody();
  const mockFold = makeEl("tm-rec-fold", "DETAILS");
  mockFold.open = true;
  body.dispatch("toggle", { target: mockFold });
  assert.equal(T.getRecommendedFoldOpen(), true, "opening #tm-rec-fold must persist session expand state");
  const rerenderedOpen = T.timersHTML([{ id: "m1", spec: "daily 09:00", text: "ping", enabled: true, next_run: nowIso }], {});
  assert.ok(rerenderedOpen.includes('<details class="tm-rec-fold" id="tm-rec-fold" open>'), "subsequent timersHTML re-render must preserve open state across SSE/refresh");
  mockFold.open = false;
  body.dispatch("toggle", { target: mockFold });
  assert.equal(T.getRecommendedFoldOpen(), false, "closing #tm-rec-fold must persist session collapsed state");
  const rerenderedClosed = T.timersHTML([{ id: "m1", spec: "daily 09:00", text: "ping", enabled: true, next_run: nowIso }], {});
  assert.ok(rerenderedClosed.includes('<details class="tm-rec-fold" id="tm-rec-fold">'), "subsequent timersHTML re-render after close must stay collapsed");

  // Live switch change updates #tm-rec-meta in place without rebuilding DOM
  const recRoot = makeEl("tm-recommended", "SECTION");
  const metaEl = makeEl("tm-rec-meta", "SPAN");
  metaEl.textContent = "4 个预设";
  const mbChk = makeEl("routine-morning-enabled", "INPUT");
  mbChk.type = "checkbox"; mbChk.name = "morning_brief_enabled"; mbChk.checked = true; mbChk.classList.add("set-switch");
  const wrChk = makeEl("routine-weekly-enabled", "INPUT");
  wrChk.type = "checkbox"; wrChk.name = "weekly_review_enabled"; wrChk.checked = false;
  const sfChk = makeEl("routine-stale-enabled", "INPUT");
  sfChk.type = "checkbox"; sfChk.name = "stale_follow_enabled"; sfChk.checked = false;
  const pcChk = makeEl("routine-proactive-enabled", "INPUT");
  pcChk.type = "checkbox"; pcChk.name = "proactive_checkin_enabled"; pcChk.checked = false;
  recRoot._qs["#tm-rec-meta"] = metaEl;
  recRoot._qs['[name="morning_brief_enabled"]'] = mbChk;
  recRoot._qs['[name="weekly_review_enabled"]'] = wrChk;
  recRoot._qs['[name="stale_follow_enabled"]'] = sfChk;
  recRoot._qs['[name="proactive_checkin_enabled"]'] = pcChk;
  mbChk.closest = (s) => (s === "#tm-recommended" ? recRoot : null);
  body.dispatch("change", { target: mbChk });
  assert.equal(metaEl.textContent, "已开 1/4", "toggling a switch must update summary meta in place to 已开 1/4");
  assert.equal(metaEl.classList.contains("is-active"), true, "meta gets .is-active when >=1 preset enabled");
  mbChk.checked = false;
  body.dispatch("change", { target: mbChk });
  assert.equal(metaEl.textContent, "4 个预设", "turning off last switch must restore 4 个预设");
  assert.equal(metaEl.classList.contains("is-active"), false, "meta drops .is-active when 0 presets enabled");
}

// 3a-cont) Recommended official-routine partition renders inside the Timers tab with
//     all twelve field names, bilingual fallbacks and safe defaults (no routines opt).
assert.ok(tmHtml.includes('id="tm-recommended"') && tmHtml.includes('id="tm-rec-title"'), "timers HTML must mount the Recommended section");
assert.ok(tmHtml.includes("推荐定时") && tmHtml.includes("每日晨报") && tmHtml.includes("每周复盘") && tmHtml.includes("滞留事项轻提醒") && tmHtml.includes("主动参谋"), "recommended section must carry the full zh routine copy");
assert.ok(tmHtml.includes('class="tm-custom-title"') && tmHtml.includes("自定义定时"), "custom timers must keep a partition heading");
for (const name of ["morning_brief_enabled", "morning_brief_at", "weekly_review_enabled", "weekly_review_day", "weekly_review_at", "stale_follow_enabled", "stale_follow_at", "proactive_checkin_enabled", "proactive_checkin_interval", "proactive_checkin_start", "proactive_checkin_end", "proactive_checkin_prompt"]) {
  assert.equal((tmHtml.match(new RegExp('name="' + name + '"', "g")) || []).length, 1, "recommended field " + name + " must render exactly once");
}
assert.ok(!/id="routine-morning-enabled"[^>]*\bchecked/.test(tmHtml), "cold default morning switch must be off");
assert.ok(!/id="routine-weekly-enabled"[^>]*\bchecked/.test(tmHtml), "cold default weekly switch must be off");
assert.ok(!/id="routine-stale-enabled"[^>]*\bchecked/.test(tmHtml), "cold default stale switch must be off");
assert.ok(!/id="routine-proactive-enabled"[^>]*\bchecked/.test(tmHtml), "cold default proactive switch must be off");
assert.ok(tmHtml.includes('name="morning_brief_at" value="09:00"'), "morning default time 09:00");
assert.ok(tmHtml.includes('name="weekly_review_day"') && tmHtml.includes('<option value="mon" selected>'), "weekly default weekday mon");
assert.ok(tmHtml.includes('name="stale_follow_at" value="17:30"'), "stale default time 17:30");
assert.ok(tmHtml.includes('name="proactive_checkin_interval"') && tmHtml.includes('<option value="4" selected>'), "proactive default interval 4h");
assert.ok(tmHtml.includes('name="proactive_checkin_start" value="09:00"') && tmHtml.includes('name="proactive_checkin_end" value="22:00"'), "proactive default window 09:00-22:00");

// Populated routines must reflect persisted enabled/time/day/window/interval/prompt state.
const recHtml = T.recommendedRoutinesHTML({
  morning_brief: { enabled: true, at: "07:15" },
  weekly_review: { enabled: true, day: "wed", at: "09:30" },
  stale_follow: { enabled: false, at: "17:30" },
  proactive_checkin: { enabled: true, start_at: "10:00", end_at: "20:00", interval_hours: 2, prompt: "Focus on release blockers" },
});
assert.ok(recHtml.includes('id="routine-morning-enabled" name="morning_brief_enabled" aria-describedby="routine-morning-desc" checked'), "enabled morning switch must render checked");
assert.ok(recHtml.includes('name="morning_brief_at" value="07:15"'), "morning time must reflect persisted value");
assert.ok(recHtml.includes('<option value="wed" selected>'), "weekly weekday must reflect persisted day");
assert.ok(recHtml.includes('name="weekly_review_at" value="09:30"'), "weekly time must reflect persisted value");
assert.ok(recHtml.includes('name="stale_follow_at" value="17:30"'), "stale time must render");
assert.ok(!/id="routine-stale-enabled"[^>]*\bchecked/.test(recHtml), "disabled stale switch must stay unchecked");
assert.ok(recHtml.includes('id="routine-proactive-enabled" name="proactive_checkin_enabled" aria-describedby="routine-proactive-desc" checked'), "enabled proactive switch must render checked");
assert.ok(recHtml.includes('<option value="2" selected>'), "proactive interval must reflect persisted hours");
assert.ok(recHtml.includes('name="proactive_checkin_start" value="10:00"') && recHtml.includes('name="proactive_checkin_end" value="20:00"'), "proactive window must reflect persisted start/end");
assert.ok(recHtml.includes("Focus on release blockers"), "proactive prompt must reflect persisted text");
assert.equal((recHtml.match(/class="set-routine-row is-on/g) || []).length, 3, "exactly the three enabled rows get is-on");
assert.ok(recHtml.includes('data-pick="compact"') && recHtml.includes('name="weekly_review_day"') && recHtml.includes('name="proactive_checkin_interval"'), "weekday and proactive interval picks keep the compact enhancement hook");

const manyTriggers = Array.from({ length: 120 }, (_, i) => ({
  id: "t" + (i + 1),
  source: i % 3 === 0 ? "github" : "chat",
  thread: i % 3 === 0 ? "github:org/repo#12" : "chat:main",
  from: "you",
  action: "respond",
  status: "delivered",
  text: "msg " + i,
  at: nowIso,
}));
const manyThreads = [
  { id: "chat:main", triggers: manyTriggers.filter((t) => t.thread === "chat:main"), subscribers: [], last_at: nowIso },
  { id: "github:org/repo#12", triggers: manyTriggers.filter((t) => t.thread === "github:org/repo#12"), subscribers: ["worker-001"], last_at: nowIso },
];
const inbHtml = T.inboxHTML(manyTriggers, manyThreads);
assert.equal((inbHtml.match(/class="row inbox-row/g) || []).length, 40, "inbox must paginate initial render to 40 rows");
assert.ok(inbHtml.includes("事件来源") && inbHtml.includes("全部来源（2）"), "inbox toolbar must use natural Chinese source wording");
assert.ok(inbHtml.includes('data-act="inbox-routes-toggle"') && inbHtml.includes("订阅路由"), "inbox toolbar must include single-row subscription routes toggle");
assert.ok(inbHtml.includes('id="inbox-routes-panel" hidden'), "subscription routes panel must start collapsed");
assert.ok(!inbHtml.includes("线程"), "inbox UI must not contain machine-translated 线程 copy");
assert.ok(!inbHtml.includes("inbox-subs-fold"), "inbox must drop old stacked details fold");
assert.ok(!inbHtml.includes('data-act="inbox-more"'), "inbox must remove manual load-more button");
assert.ok(inbHtml.includes('data-inbox-sentinel="more"') && inbHtml.includes("正在加载更多…"), "inbox must render subtle infinite-scroll sentinel");

// 3b) Routes toggle in place + IntersectionObserver infinite scroll (with anti-dup guard & source-switch reset)
{
  const body = T.getBody();
  T.setView("auto");
  T.setAutoTab("inbox");
  T.autoCache.inbox = { triggers: manyTriggers, threads: manyThreads };

  const routesBtn = makeEl("routes-btn", "BUTTON");
  routesBtn.dataset = { act: "inbox-routes-toggle" };
  routesBtn.closest = (s) => (s === "button" ? routesBtn : null);
  const routesPanel = makeEl("inbox-routes-panel", "DIV");
  routesPanel.hidden = true;
  body._qs["#inbox-routes-panel"] = routesPanel;

  body.dispatch("click", { target: routesBtn });
  assert.equal(routesPanel.hidden, false, "clicking 订阅路由 must expand panel");
  assert.equal(routesBtn.getAttribute("aria-expanded"), "true");
  assert.equal(routesBtn.classList.contains("is-open"), true);
  body.dispatch("click", { target: routesBtn });
  assert.equal(routesPanel.hidden, true, "clicking 订阅路由 again must collapse panel");
  assert.equal(routesBtn.getAttribute("aria-expanded"), "false");

  // Setup mock list + sentinel for infinite scroll batching
  const ul = makeEl("inbox-list", "UL");
  let appendedChunks = 0;
  let appendedRows = 0;
  ul.insertAdjacentHTML = (_pos, html) => {
    appendedChunks++;
    appendedRows += (html.match(/class="row inbox-row/g) || []).length;
  };
  const statusEl = makeEl("inbox-status", "SPAN");
  statusEl.textContent = "正在加载更多…";
  const foot = makeEl("inbox-feed-foot", "DIV");
  foot.dataset = { inboxSentinel: "more" };
  foot._qs[".inbox-feed-status"] = statusEl;
  body._qs["#inbox-list"] = ul;
  body._qs["#inbox-feed-foot"] = foot;
  body._qs['[data-inbox-sentinel="more"]'] = foot;

  ioInstances.length = 0;
  T.setupInboxInfiniteScroll(body);
  assert.equal(ioInstances.length, 1, "infinite scroll must register IntersectionObserver");
  assert.equal(ioInstances[0].opts.root, body, "IntersectionObserver root must be #auto-body");
  assert.equal(ioInstances[0].opts.rootMargin, "0px 0px 240px 0px", "IntersectionObserver must preload within 240px rootMargin");

  // Duplicate intersect before rAF commits must only schedule one 40-item batch
  ioInstances[0].trigger(true);
  ioInstances[0].trigger(true);
  flushRAF();
  assert.equal(T.getInboxLimit(), 80, "first intersection appends exactly +40 items (40 -> 80)");
  assert.equal(appendedChunks, 1, "anti-duplicate guard prevents double batching");
  assert.equal(appendedRows, 40, "incremental insertAdjacentHTML appends 40 rows");
  assert.equal(statusEl.textContent, "正在加载更多…", "footer stays in loading hint while more rows remain");
  assert.equal(ioInstances[0].disconnected, false, "observer stays active while more rows remain");

  // Second intersection loads final 40 items (80 -> 120) and shows done footer
  ioInstances[0].trigger(true);
  flushRAF();
  assert.equal(T.getInboxLimit(), 120, "second intersection loads remaining rows to 120");
  assert.equal(appendedRows, 80, "incremental insertAdjacentHTML appended 80 additional rows total");
  assert.equal(statusEl.textContent, "已显示全部 120 条", "footer shows subtle total count when fully loaded");
  assert.equal(foot.classList.contains("is-done"), true, "footer adds .is-done when complete");
  assert.equal(ioInstances[0].disconnected, true, "observer disconnects once all items are rendered");

  // Switching source filter resets render limit back to 40 and scrolls back to top
  body.scrollTop = 640;
  delete body._qs['[data-inbox-sentinel="more"]'];
  body._qs['[data-inbox-sentinel="more"]'] = null;
  T.selectInboxThread("github:org/repo#12");
  assert.equal(T.getInboxLimit(), 40, "switching event source must reset pagination limit to 40");
  assert.equal(body.scrollTop, 0, "switching event source must reset scrollTop to 0");
  assert.ok(body.innerHTML.includes("已显示全部 40 条"), "40-item filtered source immediately shows done footer");
  T.selectInboxThread("");
  assert.equal(T.getInboxLimit(), 40, "switching back to all sources keeps limit reset at 40");
}

// 4) Zero-flash .is-integrations atomic switching & no /api/super/lark?fresh spam
(async () => {
  const body = T.getBody();
  T.setView("auto");
  body._renderedTab = "memory";
  body._tabRendered = true;
  body.classList.remove("is-integrations");

  // Cold switch from memory -> integrations: must NOT add is-integrations before fetch resolves!
  T.setAutoTab("integrations");
  T.openAuto();
  assert.equal(body.classList.contains("is-integrations"), false, "cold switch to integrations must NOT toggle .is-integrations before new DOM commits");
  assert.ok(pendingIntResolve, "integrations fetch must be in flight");
  pendingIntResolve();
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(body.classList.contains("is-integrations"), true, "after fetch resolves, .is-integrations commits atomically with integrations DOM");
  assert.equal(body._renderedTab, "integrations");
  assert.ok(!fetchLog.some((u) => u.includes("/api/super/lark?fresh")), "integrations loadAuto must NOT spam /api/super/lark?fresh");

  // Cold switch from integrations -> timers: must NOT remove is-integrations before timers fetch resolves!
  T.setAutoTab("timers");
  T.openAuto();
  assert.equal(body.classList.contains("is-integrations"), true, "cold switch away from integrations must keep width steady until timers DOM commits");
  pendingTimersResolve();
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(body.classList.contains("is-integrations"), false, "after timers fetch resolves, .is-integrations clears atomically");
  assert.equal(body._renderedTab, "timers");
  assert.ok(body.innerHTML.includes('id="tm-recommended"'), "cold timers load must render the Recommended partition even when settings fetch is a generic mock");
  assert.ok(body.innerHTML.includes('name="morning_brief_enabled"') && body.innerHTML.includes('name="weekly_review_day"'), "cold timers load must include all recommended controls");
  assert.ok(fetchLog.some((u) => u.includes("/api/super/settings")), "timers load must warm the settings envelope for recommended routines");

  // Warm switch back to integrations: renders SYNCHRONOUSLY in Frame 0 from autoCache with atomic class toggle!
  T.setAutoTab("integrations");
  T.openAuto();
  assert.equal(body.classList.contains("is-integrations"), true, "warm switch to integrations toggles class synchronously in Frame 0");
  assert.equal(body._renderedTab, "integrations", "warm switch mounts integrations DOM synchronously from cache");
  assert.ok(body.innerHTML.includes("int-grid"), "warm switch paints real integrations cards immediately");

  console.log("ALL AUTO PERF & ZERO-FLASH CONTRACTS PASSED");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("auto perf & zero-flash JS contract test failed: %v\n%s", err, out)
	}
}
