package calico

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestMobileCalicoAvatarInlineLayoutContract(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..")
	rel := "web/app.css"
	raw, err := readWebBundleFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	css := string(raw)

	// 1. Base desktop/tablet layout keeps 26px avatar + 12px gap via single-source custom properties,
	//    shared by .say, .avatar, .event, .event:has(> .wstate), and .working-row.say.
	for _, want := range []string{
		".say { display: grid; grid-template-columns: var(--say-av, 26px) minmax(0, 1fr); gap: var(--say-gap, 12px); align-items: start; }",
		".avatar { width: var(--say-av, 26px); height: var(--say-av, 26px); border-radius: 8px; border: 1px solid var(--line); display: grid; place-items: center; background: var(--bg); margin-top: 2px; }",
		".avatar img { display: block; width: 20px; height: 20px; }",
		"grid-template-columns: var(--say-av, 26px) auto minmax(0, 1fr); gap: var(--say-gap, 12px);",
		".working-row.say { display: grid; gap: var(--say-gap, 12px); align-items: center; }",
		".event:has(> .wstate) { grid-template-columns: var(--say-av, 26px) auto minmax(0, 1fr) auto; }",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("%s missing shared avatar-spine rule %q", rel, want)
		}
	}

	// 2. Mobile <=760px compacts the rail cleanly to 22px + 8px on #v-calico so the avatar stays inline
	//    beside line 1 of .msg.assistant and aligns with .say.cont, .event, and .working-row.say.
	mobileBlockIdx := strings.Index(css, "#v-calico {\n    --say-av: 22px;\n    --say-gap: 8px;\n  }")
	if mobileBlockIdx < 0 {
		t.Fatalf("%s missing mobile #v-calico compact avatar tokens (--say-av: 22px; --say-gap: 8px)", rel)
	}
	mediaBefore := css[:mobileBlockIdx]
	if !strings.Contains(mediaBefore[strings.LastIndex(mediaBefore, "@media"):], "@media (max-width: 760px)") {
		t.Fatalf("%s #v-calico compact avatar tokens must be scoped inside @media (max-width: 760px)", rel)
	}
	for _, want := range []string{
		"#v-calico .say > .avatar {\n    border-radius: 7px;\n    margin-top: 2px;\n  }",
		"#v-calico .say > .avatar img { width: 16px; height: 16px; }",
		"#v-calico .working-row.say > .avatar { margin-top: 0; }",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("%s missing mobile inline avatar rule %q", rel, want)
		}
	}

	// 3. Regression guards: never collapse #super-thread > .say into a 1-column stack (which strands
	//    the avatar on its own blank line above prose) and never hide .say.cont > .avatar in a 2-col grid
	//    (which would pull .msg.assistant into the narrow 22px avatar column).
	singleColRe := regexp.MustCompile(`#super-thread\s*>\s*\.say\s*\{[^}]*grid-template-columns:\s*minmax\(0,\s*1fr\)`)
	if singleColRe.MatchString(css) {
		t.Fatalf("%s must NOT collapse #super-thread > .say into a single-column vertical stack", rel)
	}
	hideContAvatarRe := regexp.MustCompile(`#super-thread\s*>\s*\.say\.cont\s*>\s*\.avatar\s*\{[^}]*display:\s*none`)
	if hideContAvatarRe.MatchString(css) {
		t.Fatalf("%s must NOT set display:none on #super-thread > .say.cont > .avatar in a 2-column grid", rel)
	}

	// 4. Quoted Calico messages anchor the avatar at the top-left of the row (margin-top: 0)
	//    and horizontally align the top quote bar beside it without leaving a blank hole above the avatar.
	for _, want := range []string{
		"#v-calico .say.has-quote > .avatar { margin-top: 0; }",
		"#v-calico .say .msg.assistant > .re:first-child { margin-top: 4px; }",
		"#v-calico .say .msg.assistant > .re:first-child { margin-top: 0; }",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("%s missing top-left quote avatar alignment rule %q", rel, want)
		}
	}
	pushedAvatarRe := regexp.MustCompile(`#v-calico\s+\.say(?:\.is-pinned)?\.has-quote\s*>\s*\.avatar\s*\{\s*margin-top:\s*[1-9]`)
	if pushedAvatarRe.MatchString(css) {
		t.Fatalf("%s must NOT push .say.has-quote > .avatar downward below the quote bar", rel)
	}

	// 5. Assistant messages without persistent bottom controls must not reserve empty height
	//    below the last text block (zero trailing margin before .msg-acts + compact absolute desktop overlay
	//    strictly under the 22px .say.cont boundary).
	for _, want := range []string{
		".msg.assistant > :last-child:not(.msg-acts),\n.msg.assistant > :has(+ :is(.msg-acts, .msg-suggest-row)) { margin-bottom: 0; }",
		"#v-calico .say .msg-acts {\n  position: absolute; left: -6px; top: 100%; height: 21px; padding-top: 1px; margin: 0; max-width: calc(100% + 6px);\n}",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("%s missing compact bottom action-bar rule %q", rel, want)
		}
	}
}
