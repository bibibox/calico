package web

import (
	"strings"
	"testing"
)

// TestAvatarTopicPillCenterlineAlign verifies that pure topic-bar pills
// (.re.is-topic-bar:not(.is-topic-cont):not(.is-topic-with-quote)) use block-level
// flex layout instead of inline-flex so browser anonymous inline line-box baseline
// struts do not push the pill down relative to the Calico avatar on desktop,
// and optically hang left by their left padding (-7px)
// so the inner topic dot aligns flush with the assistant body text left edge without
// overflowing or colliding with the avatar. It also checks that non-topic messages
// and .say.cont remain untouched.
func TestAvatarTopicPillCenterlineAlign(t *testing.T) {
	t.Parallel()

	targets := []struct {
		name string
		src  string
	}{
		{"AppCSS", string(AppCSS())},
	}

	for _, tc := range targets {
		src := tc.src
		// 1. Pure topic pill overrides inline-flex with display: flex so it never
		// acquires an inline line-box baseline offset inside .msg.assistant, and
		// hangs left by its 7px left padding to optically align the inner dot.
		wantPureFlex := "#v-calico :where(.say:not(.is-same-topic)) .re.is-topic-bar:where(:not(.is-topic-cont):not(.is-topic-with-quote)) {\n  display: flex;\n  max-width: calc(100% + 7px);\n  margin: 0 0 6px -7px;\n}"
		if !strings.Contains(src, wantPureFlex) {
			t.Errorf("%s: missing display: flex + optical left-hang override on pure .re.is-topic-bar", tc.name)
		}

		// 2. Quoted topic pill also stays block-level flex with matching optical left-hang.
		wantWithQuoteFlex := "#v-calico .re.is-topic-bar.is-topic-with-quote {\n  display: flex;\n  align-items: center;\n  gap: 6px;\n  width: fit-content;\n  max-width: calc(100% + 7px);\n  min-width: 0;\n  margin: 0 0 6px -7px;"
		if !strings.Contains(src, wantWithQuoteFlex) {
			t.Errorf("%s: missing display: flex + optical left-hang on .re.is-topic-bar.is-topic-with-quote", tc.name)
		}

		// 2b. Calico keeps its own <=760px avatar rail (22px + 8px gap) and ports no
		// narrow-only topic-pill overrides.
		if !strings.Contains(src, "#v-calico {\n    --say-av: 22px;\n    --say-gap: 8px;\n  }") {
			t.Errorf("%s: Calico's mobile --say-gap: 8px avatar rail changed", tc.name)
		}
		if strings.Contains(src, "#v-calico .re.is-topic-bar.is-topic-with-quote { margin-left: -6px;") {
			t.Errorf("%s: narrow-only 6px topic-pill hang must not be ported", tc.name)
		}

		// 3. Avatar sits flush at top when message carries a quote/topic bar,
		// while plain messages keep their 2px optical offset for the first line.
		if !strings.Contains(src, "#v-calico .say.has-quote > .avatar { margin-top: 0; }") {
			t.Errorf("%s: missing #v-calico .say.has-quote > .avatar { margin-top: 0; }", tc.name)
		}
		if !strings.Contains(src, ".avatar { width: var(--say-av, 26px); height: var(--say-av, 26px); border-radius: 8px; border: 1px solid var(--line); display: grid; place-items: center; background: var(--bg); margin-top: 2px; }") {
			t.Errorf("%s: default .avatar margin-top: 2px changed unexpectedly", tc.name)
		}

		// 4. Desktop topic-bar top margin matches the avatar height:
		//    26px avatar (cy 13.0) vs 2px + 21.4px pill (cy 12.7) -> |Δcy| <= 0.5px
		if !strings.Contains(src, "#v-calico .say:not(.is-same-topic):not(.cont) .msg.assistant > .re.is-topic-bar:where(:not(.is-topic-cont)):first-child { margin-top: 2px; }") {
			t.Errorf("%s: missing desktop margin-top: 2px for first-child topic bar", tc.name)
		}

		// 5. Continuation rows without visible avatars stay untouched.
		if !strings.Contains(src, ".say.cont .avatar { border-color: transparent; background: none; visibility: hidden; }") {
			t.Errorf("%s: .say.cont .avatar hidden rule changed unexpectedly", tc.name)
		}
	}
}
