package web

import (
	"regexp"
	"strings"
	"testing"
)

func TestHiddenChatAndSidecardScrollbars(t *testing.T) {
	assembledBytes, err := AssembleAppCSS(rawFS)
	if err != nil {
		t.Fatalf("AssembleAppCSS: %v", err)
	}

	targets := []string{
		".viewer.chatbg",
		"#thread",
		"#wd-thread",
		".wd-skel-veil",
		".side-scroll",
		".np-body",
	}
	preserved := []string{
		".fv-body",
		".td-body",
		".sheet-body",
		".mc-body",
		".dp-body",
		".auto-body",
		".msg pre",
	}

	hideBlockRe := regexp.MustCompile(`(?s)\.viewer\.chatbg,\s*#thread,\s*#wd-thread,\s*\.wd-skel-veil,\s*\.side-scroll,\s*\.np-body\s*\{([^}]*)\}`)
	webkitFallbackRe := regexp.MustCompile(`(?s)@supports\s+not\s*\(scrollbar-width:\s*none\)\s*\{[^{]*\.viewer\.chatbg::-webkit-scrollbar,\s*#thread::-webkit-scrollbar,\s*#wd-thread::-webkit-scrollbar,\s*\.wd-skel-veil::-webkit-scrollbar,\s*\.side-scroll::-webkit-scrollbar,\s*\.np-body::-webkit-scrollbar\s*\{([^}]*)\}`)
	npBodyRe := regexp.MustCompile(`(?ms)^\.np-body\s*\{([^}]*)\}`)
	anyNPBodyRe := regexp.MustCompile(`(?s)\.np-body\s*\{([^}]*)\}`)

	for _, tc := range []struct {
		name string
		css  string
	}{
		{"web/app.css", string(assembledBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := hideBlockRe.FindStringSubmatch(tc.css)
			if len(m) < 2 {
				t.Fatalf("%s missing hidden-scrollbar rule block for %v", tc.name, targets)
			}
			body := m[1]
			if !strings.Contains(body, "scrollbar-width: none;") {
				t.Fatalf("%s hidden-scrollbar block missing scrollbar-width: none", tc.name)
			}
			if !strings.Contains(body, "-ms-overflow-style: none;") {
				t.Fatalf("%s hidden-scrollbar block missing -ms-overflow-style: none", tc.name)
			}
			for _, keep := range preserved {
				if strings.Contains(m[0], keep) {
					t.Fatalf("%s hidden-scrollbar block must not include regular scroller %s", tc.name, keep)
				}
			}

			wm := webkitFallbackRe.FindStringSubmatch(tc.css)
			if len(wm) < 2 {
				t.Fatalf("%s missing @supports not (scrollbar-width: none) ::-webkit-scrollbar fallback", tc.name)
			}
			if !strings.Contains(wm[1], "display: none;") {
				t.Fatalf("%s ::-webkit-scrollbar fallback missing display: none", tc.name)
			}

			// Ensure later notebook stylesheet keeps .np-body hidden and never resets scrollbar-width: thin.
			npMatches := npBodyRe.FindAllStringSubmatch(tc.css, -1)
			if len(npMatches) == 0 {
				t.Fatalf("%s missing top-level .np-body rule", tc.name)
			}
			for _, nm := range anyNPBodyRe.FindAllStringSubmatch(tc.css, -1) {
				if strings.Contains(nm[1], "scrollbar-width: thin") {
					t.Fatalf("%s .np-body must not reset scrollbar-width: thin", tc.name)
				}
			}
			lastNP := npMatches[len(npMatches)-1][1]
			if !strings.Contains(lastNP, "scrollbar-width: none;") {
				t.Fatalf("%s top-level .np-body rule must declare scrollbar-width: none", tc.name)
			}
			if strings.Contains(tc.css, ".np-body:hover { scrollbar-color:") {
				t.Fatalf("%s must not re-enable scrollbar-color on .np-body:hover", tc.name)
			}
		})
	}
}
