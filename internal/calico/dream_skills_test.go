package calico

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDreamSkillUpdates(t *testing.T) {
	t.Parallel()
	sp, db, _ := newPendingTestEnv(t)
	// v0.4.10 keeps pending suggestions and the IDs of cards awaiting a decision.
	const legacy = `{"items":[{"key":"create:legacy","kind":"create","name":"legacy","raw":"Review changes","status":"pending"},{"key":"fix:existing","kind":"fix","name":"existing","raw":"Fix pagination","status":"surfaced","surfaced_entry":"e11","surfaced_trigger":"t10"}]}`
	sp.st.routerKV[dreamSkillSuggestionsKVKey] = legacy
	dir := filepath.Join(sp.routerDir(), "dreams")
	at := time.Date(2026, 12, 12, 4, 0, 0, 0, time.UTC)
	run := journalName(at)
	path := filepath.Join(dir, run+".skills.json")
	info := "Check artifacts; review notes (a, b), and retry on error."
	valid := `{"create:legacy":null,"fix:existing":"Preserve cursor ordering","create:release-check":"` + info + `"}`

	for _, invalid := range []string{
		`null`, `{"create:new":"Propose","fix:existing":false}`, `{"create:new":"Propose","bad":"Other"}`,
		`{"fix:existing":"  "}`, valid + "{}",
	} {
		mustWriteFileWithMod(t, path, invalid, at)
		if err := sp.ingestDreamSkillUpdates(run); err == nil || sp.st.routerKV[dreamSkillSuggestionsKVKey] != legacy {
			t.Fatalf("invalid updates changed the queue: %q, err=%v", invalid, err)
		}
	}
	mustWriteFileWithMod(t, path, valid, at)
	if err := sp.ingestDreamSkillUpdates(run); err != nil {
		t.Fatal(err)
	}
	if err := sp.ingestDreamSkillUpdates(run); err != nil {
		t.Fatal(err)
	}

	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	restarted := &Super{st: reloaded}
	items := restarted.loadDreamSkillStoreLocked().Items
	if len(items) != 3 || items[0].Status != dreamSkillStatusResolved || items[1].SurfacedEntry != "e11" ||
		items[1].Raw != "Preserve cursor ordering" || items[2].Status != dreamSkillStatusPending || items[2].Raw != info {
		t.Fatalf("reloaded queue = %+v", items)
	}
	if got := items[2].Source; got != "dreams/"+run+".md" {
		t.Fatalf("proposal source = %q", got)
	}

	if err := sp.writeDreamInput(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "dream", "input.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"create:legacy" [resolved]`) || !strings.Contains(string(b), `"fix:existing" [surfaced]`) {
		t.Fatalf("Dream input missing queue status:\n%s", b)
	}
}

func TestDreamSkillsDaytimeGate(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.st.Settings.MorningBrief = &RoutineConfig{At: "09:00"}
	at := time.Date(2026, 12, 12, 4, 0, 0, 0, time.UTC)
	day := at.Add(5*time.Hour + 30*time.Minute)
	sp.checkRoutinesAt(t.Context(), day, nil, false)
	if got := routineTriggers(sp, dreamSkillsRef); len(got) != 0 {
		t.Fatalf("empty queue triggered a card: %+v", got)
	}
	detail := "Check package checksums"
	if err := sp.applyDreamSkillUpdates([]byte(`{"create:release-check":"`+detail+`"}`), "dreams/test.md", at); err != nil {
		t.Fatal(err)
	}
	for _, now := range []time.Time{at, day.Add(-time.Minute), day.Add(3 * time.Hour)} {
		sp.checkRoutinesAt(t.Context(), now, nil, false)
		if got := routineTriggers(sp, dreamSkillsRef); len(got) != 0 {
			t.Fatalf("trigger outside the daytime window at %s: %+v", now, got)
		}
	}
	for _, now := range []time.Time{day, day.Add(time.Minute)} {
		sp.checkRoutinesAt(t.Context(), now, nil, false)
	}
	trigs := routineTriggers(sp, dreamSkillsRef)
	if len(trigs) != 1 || len(routineTriggers(sp, "routine:"+routineMorningBrief)) != 0 {
		t.Fatalf("expected one standalone card with morning brief off, got %+v", trigs)
	}
	for _, needle := range []string{detail, "--opt", "--re", "dreams/test.md"} {
		if !strings.Contains(trigs[0].Text, needle) {
			t.Errorf("missing %q in %q", needle, trigs[0].Text)
		}
	}
}

func TestDreamSkillCardResolution(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"picked", "custom", "dismissed", "silent", "failed"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			sp, _, call := newPendingTestEnv(t)
			day := time.Date(2026, 12, 12, 8, 30, 0, 0, time.UTC)
			morning := &RoutineConfig{Enabled: true, At: "08:30"}
			if err := sp.applyDreamSkillUpdates([]byte(`{"fix:release-check":"Check package checksums"}`), "dreams/test.md", day); err != nil {
				t.Fatal(err)
			}
			sp.checkDreamSkillsAt(day, morning)
			trigs := routineTriggers(sp, dreamSkillsRef)
			if len(trigs) != 1 {
				t.Fatalf("expected one standalone card at 08:30, got %+v", trigs)
			}
			trig := trigs[0]
			deliverRouterTurnForTest(sp, trig.ID)

			switch action {
			case "silent", "failed":
				sp.mu.Lock()
				sp.settleRunningTimerTriggersLocked([]string{trig.ID}, action, "", day)
				sp.mu.Unlock()
			default:
				card, _ := sp.Reply(mainThread, "Update the release skill?", "#"+trig.ID, []string{"Apply", "Skip"})
				if action == "dismissed" {
					sp.Dismiss(card.ID)
				} else {
					body := map[string]any{"re": card.ID, "text": "Skip", "pick": action == "picked"}
					if rec := call(http.MethodPost, "/api/super/say", body); rec.Code != http.StatusOK {
						t.Fatalf("decision: %d %s", rec.Code, rec.Body.String())
					}
				}
			}

			wantStatus := dreamSkillStatusResolved
			if action == "failed" {
				wantStatus = dreamSkillStatusPending
			}
			sp.mu.Lock()
			item := sp.loadDreamSkillStoreLocked().Items[0]
			sp.mu.Unlock()
			if item.Status != wantStatus {
				t.Fatalf("item after %s = %+v", action, item)
			}
			if err := sp.applyDreamSkillUpdates([]byte(`{"fix:release-check":"Check package checksums and signatures"}`), "dreams/test.md", day); err != nil {
				t.Fatal(err)
			}
			sp.checkDreamSkillsAt(day.Add(time.Minute), morning)
			if got := len(routineTriggers(sp, dreamSkillsRef)); got != 1 {
				t.Fatalf("same-day trigger count = %d", got)
			}
			sp.checkDreamSkillsAt(day.AddDate(0, 0, 1), morning)
			wantCount := 1
			if action == "failed" {
				wantCount = 2
			}
			if got := len(routineTriggers(sp, dreamSkillsRef)); got != wantCount {
				t.Fatalf("next-day trigger count = %d, want %d", got, wantCount)
			}
		})
	}
}

func TestDreamPromptAndSkillPromptBudget(t *testing.T) {
	t.Parallel()
	date := "2026-12-12-0400"
	skills := buildDreamSkillsPrompt("calico", time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC), nil)
	check := func(label, dream string) {
		t.Helper()
		t.Logf("%s: Dream %d B + skills %d B = %d B", label, len(dream), len(skills), len(dream)+len(skills))
		if len(dream)+len(skills) > 4608 {
			t.Errorf("%s: prompt budget exceeded", label)
		}
		for _, r := range dream + skills {
			if r > 127 {
				t.Fatalf("%s: non-ASCII character %q in static prompts", label, r)
			}
		}
	}
	check("template", dreamPrompt)
	for _, ask := range []bool{false, true} {
		prompt := renderDreamPrompt(date, "calico", 10, "\n"+migrateNote+"\n", ask)
		mode := "bypass"
		if ask {
			mode = "ask-before-tool"
		}
		check(mode, prompt)
		for _, want := range []string{"dreams/" + date + ".skills.json", "create:release-check", "fix:calendar-sync", "null for an exact queue key", "daytime decision card"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("Dream prompt missing %q", want)
			}
		}
	}
}
