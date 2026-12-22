package web

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestConsecutiveCalicoMsgBoundaryPlanA(t *testing.T) {
	t.Parallel()

	assembledCSS, err := AssembleAppCSS(rawFS)
	if err != nil {
		t.Fatalf("AssembleAppCSS: %v", err)
	}
	assembledJS, err := AssembleAppJS(rawFS)
	if err != nil {
		t.Fatalf("AssembleAppJS: %v", err)
	}

	desktopContRe := regexp.MustCompile(`(?s)#v-calico \.thread > \.say:not\(\.working-row\) \+ \.say\.cont\s*\{\s*--say-cont-pt:\s*(\d+)px;\s*--say-cont-line-a:\s*(\d+)%;\s*--say-cont-line-m:\s*(\d+)%;\s*margin-top:\s*calc\((\d+)px - var\(--thread-gap\)\);\s*padding-top:\s*var\(--say-cont-pt\);\s*\}`)
	darkAttrContRe := regexp.MustCompile(`(?s):root\[data-theme="dark"\] #v-calico \.thread > \.say:not\(\.working-row\) \+ \.say\.cont\s*\{\s*--say-cont-line-a:\s*(\d+)%;\s*--say-cont-line-m:\s*(\d+)%;\s*\}`)
	darkMediaContRe := regexp.MustCompile(`(?s)@media\s*\(prefers-color-scheme:\s*dark\)\s*\{\s*:root:not\(\[data-theme="light"\]\) #v-calico \.thread > \.say:not\(\.working-row\) \+ \.say\.cont\s*\{\s*--say-cont-line-a:\s*(\d+)%;\s*--say-cont-line-m:\s*(\d+)%;\s*\}\s*\}`)
	mobileContRe := regexp.MustCompile(`(?s)@media\s*\(max-width:\s*760px\)\s*\{[^@]*?#v-calico \.thread > \.say:not\(\.working-row\) \+ \.say\.cont\s*\{\s*--say-cont-pt:\s*(\d+)px;\s*margin-top:\s*calc\((\d+)px - var\(--thread-gap\)\);\s*\}`)
	hairlineRe := regexp.MustCompile(`(?m)^#v-calico \.thread > \.say:not\(\.working-row\) \+ \.say\.cont::after\s*\{([^}]*)\}`)
	fadeEndRe := regexp.MustCompile(`transparent\s+(\d+)%`)
	activeThreadCompRe := regexp.MustCompile(`(?s)#v-calico \.thread > \.say:not\(\.working-row\) \+ \.say\.cont\.in-active-thread::before\s*\{([^}]*)\}`)
	forcedColorsRe := regexp.MustCompile(`(?s)@media\s*\(forced-colors:\s*active\)\s*\{[^@]*?#v-calico \.thread > \.say:not\(\.working-row\) \+ \.say\.cont::after\s*\{([^}]*)\}`)
	hoverFlickerRe := regexp.MustCompile(`(?s)(?::hover|:focus-within)[^{]*\.say\.cont::after`)
	leakedContRe := regexp.MustCompile(`(?m)^(?:\.thread\s*>\s*)?\.say\.cont\s*\{`)

	// Minimalist Plan A must never emit or style meta header rows or left-rail anchor dots.
	jsSrc := string(assembledJS)
	for _, forbidden := range []string{"msg-meta-row", "cont-anchor"} {
		if strings.Contains(jsSrc, forbidden) {
			t.Fatalf("web/app.js must omit minimalist-cut class %q", forbidden)
		}
	}

	for _, tc := range []struct {
		name string
		css  string
	}{
		{"web/app.css", string(assembledCSS)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			css := tc.css
			noComments := stripCSSComments(css)

			for _, forbidden := range []string{".msg-meta-row", ".cont-anchor"} {
				if strings.Contains(noComments, forbidden) {
					t.Fatalf("%s must omit minimalist-cut selector %q", tc.name, forbidden)
				}
			}
			if leakedContRe.MatchString(noComments) {
				t.Fatalf("%s must scope consecutive .say.cont rules to #v-calico .thread adjacent siblings", tc.name)
			}

			// 1. Desktop spacing clears 21px floating .msg-acts while centering the hairline between rows.
			dm := desktopContRe.FindStringSubmatch(noComments)
			if len(dm) < 5 {
				t.Fatalf("%s missing desktop #v-calico .thread > .say:not(.working-row) + .say.cont rule", tc.name)
			}
			deskPadTop, _ := strconv.Atoi(dm[1])
			lightAlpha, _ := strconv.Atoi(dm[2])
			lightMid, _ := strconv.Atoi(dm[3])
			deskAbove, _ := strconv.Atoi(dm[4])
			if deskAbove < 24 || deskAbove > 26 {
				t.Fatalf("%s desktop gap above hairline must be 24-26px (clears 21px .msg-acts while staying balanced), got %dpx", tc.name, deskAbove)
			}
			if deskPadTop < 22 || deskPadTop > 24 {
				t.Fatalf("%s desktop padding-top below hairline must be 22-24px, got %dpx", tc.name, deskPadTop)
			}
			if diff := deskAbove - (deskPadTop - 1); diff < -4 || diff > 4 {
				t.Fatalf("%s desktop hairline spacing must stay visually centered (above=%dpx, below=%dpx)", tc.name, deskAbove, deskPadTop-1)
			}
			if lightAlpha <= 0 || lightAlpha >= 100 || lightMid <= 0 || lightMid >= lightAlpha {
				t.Fatalf("%s light hairline alpha tokens must dilute --line cleanly (got a=%d%%, m=%d%%)", tc.name, lightAlpha, lightMid)
			}
			for _, dcheck := range []struct {
				label string
				re    *regexp.Regexp
			}{
				{`[data-theme="dark"]`, darkAttrContRe},
				{`prefers-color-scheme: dark`, darkMediaContRe},
			} {
				dk := dcheck.re.FindStringSubmatch(noComments)
				if len(dk) < 3 {
					t.Fatalf("%s missing dark-mode hairline softening override for %s", tc.name, dcheck.label)
				}
				darkAlpha, _ := strconv.Atoi(dk[1])
				darkMid, _ := strconv.Atoi(dk[2])
				if darkAlpha <= 0 || darkAlpha >= 100 || darkAlpha > lightAlpha || darkMid <= 0 || darkMid >= darkAlpha {
					t.Fatalf("%s dark hairline alpha (%s) must stay softer than light (got a=%d%%, m=%d%%)", tc.name, dcheck.label, darkAlpha, darkMid)
				}
			}

			// 2. Mobile <=760px compacts cleanly while clearing 21-22px .msg-acts and centering the hairline.
			mm := mobileContRe.FindStringSubmatch(noComments)
			if len(mm) < 3 {
				t.Fatalf("%s missing @media (max-width: 760px) .say.cont spacing override", tc.name)
			}
			mobPadTop, _ := strconv.Atoi(mm[1])
			mobAbove, _ := strconv.Atoi(mm[2])
			if mobAbove < 22 || mobAbove > 26 {
				t.Fatalf("%s mobile gap above hairline must be 22-26px (clears mobile .msg-acts), got %dpx", tc.name, mobAbove)
			}
			if mobPadTop < 21 || mobPadTop > 24 {
				t.Fatalf("%s mobile padding-top below hairline must be 21-24px, got %dpx", tc.name, mobPadTop)
			}
			if diff := mobAbove - (mobPadTop - 1); diff < -4 || diff > 4 {
				t.Fatalf("%s mobile hairline spacing must stay visually centered (above=%dpx, below=%dpx)", tc.name, mobAbove, mobPadTop-1)
			}

			// 3. 1px body-column-aligned fading hairline on ::after (soft oklab --line fade to transparent by 45-50%, no scroll ghosting).
			hm := hairlineRe.FindStringSubmatch(noComments)
			if len(hm) < 2 {
				t.Fatalf("%s missing 1px hairline rule on .say:not(.working-row) + .say.cont::after", tc.name)
			}
			hBody := hm[1]
			for _, want := range []string{
				"position: absolute;",
				"top: 0;",
				"left: calc(var(--say-av, 26px) + var(--say-gap, 12px));",
				"right: 0;",
				"height: 1px;",
				"pointer-events: none;",
				"linear-gradient(",
				"color-mix(in oklab, var(--line)",
				"var(--say-cont-line-a",
				"var(--say-cont-line-m",
			} {
				if !strings.Contains(hBody, want) {
					t.Fatalf("%s hairline ::after missing %q in:\n%s", tc.name, want, hBody)
				}
			}
			if strings.Contains(hBody, "var(--line-2)") {
				t.Fatalf("%s hairline ::after must avoid heavy var(--line-2) token:\n%s", tc.name, hBody)
			}
			fadeStops := fadeEndRe.FindAllStringSubmatch(hBody, -1)
			if len(fadeStops) == 0 {
				t.Fatalf("%s hairline ::after missing transparent fade-end stop in:\n%s", tc.name, hBody)
			}
			for _, fs := range fadeStops {
				pct, _ := strconv.Atoi(fs[1])
				if pct < 45 || pct > 50 {
					t.Fatalf("%s hairline ::after must fade to transparent within 45-50%% width, got %d%%", tc.name, pct)
				}
			}
			for _, bad := range []string{"transition:", "animation:", "transform:", "will-change:"} {
				if strings.Contains(hBody, bad) {
					t.Fatalf("%s hairline ::after must stay static without %q (prevents scroll ghosting)", tc.name, bad)
				}
			}
			if hoverFlickerRe.MatchString(noComments) {
				t.Fatalf("%s hairline ::after must not toggle on hover/focus", tc.name)
			}

			// 4. Active-thread ::before rail indicator must coexist without collision and offset by padding-top.
			am := activeThreadCompRe.FindStringSubmatch(noComments)
			if len(am) < 2 || !strings.Contains(am[1], "top: calc(var(--say-cont-pt, 23px) + 4px);") {
				t.Fatalf("%s missing active-thread ::before top compensation for .say.cont padding-top", tc.name)
			}

			// 5. High-contrast forced-colors fallback and theme token coverage across light/dark + 6 coats.
			if !forcedColorsRe.MatchString(noComments) {
				t.Fatalf("%s missing @media (forced-colors: active) fallback for consecutive hairline", tc.name)
			}
			for _, coatSel := range []string{
				`:root[data-coat="shiba"]`,
				`:root[data-coat="husky"]`,
				`:root[data-coat="russian-blue"]`,
				`:root[data-coat="ragdoll"]`,
				`:root[data-coat="black-cat"]`,
				`:root[data-theme="dark"]`,
				`:root[data-theme="dark"][data-coat="shiba"]`,
				`:root[data-theme="dark"][data-coat="husky"]`,
				`:root[data-theme="dark"][data-coat="russian-blue"]`,
				`:root[data-theme="dark"][data-coat="ragdoll"]`,
				`:root[data-theme="dark"][data-coat="black-cat"]`,
			} {
				idx := strings.Index(noComments, coatSel+" {")
				if idx < 0 {
					t.Fatalf("%s missing theme block %s", tc.name, coatSel)
				}
				end := strings.Index(noComments[idx:], "}")
				if end < 0 {
					t.Fatalf("%s unterminated theme block %s", tc.name, coatSel)
				}
				blk := noComments[idx : idx+end]
				if !strings.Contains(blk, "--line:") || !strings.Contains(blk, "--line-2:") {
					t.Fatalf("%s theme block %s must define both --line and --line-2 for hairline gradient", tc.name, coatSel)
				}
			}
		})
	}
}
