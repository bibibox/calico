package calico

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestInlineChipBaselineAlignmentContracts(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	rel := "web/app.css"
	raw, err := readWebBundleFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	css := string(raw)

	// 1) File path chip icon ::before must be positioned out-of-flow and vertically centered via
	//    inset-block: 0 + margin-block: auto (never transform, which prefers-reduced-motion clears,
	//    and never an in-flow first flex item that hijacks flex container baseline).
	iconBlock := mustExtractCSSBlock(t, css, `:is(.msg, .td-text, .mem-body, .fv-md, .rv-md) a.fpath > code.code-link::before`)
	for _, want := range []string{
		`content: "\2060" / "";`,
		`position: absolute;`,
		`inset-inline-start: .4em;`,
		`inset-block: 0;`,
		`margin-block: auto;`,
		`inline-size: .92em;`,
		`block-size: .92em;`,
		`center / contain no-repeat;`,
	} {
		if !strings.Contains(iconBlock, want) {
			t.Errorf("%s: fpath icon ::before missing %q\nblock:\n%s", rel, want, iconBlock)
		}
	}
	for _, forbid := range []string{`display: inline;`, `left 54%`, `transform:`} {
		if strings.Contains(iconBlock, forbid) {
			t.Errorf("%s: fpath icon ::before must not contain %q\nblock:\n%s", rel, forbid, iconBlock)
		}
	}

	// 2) File path chip anchor must align natively on baseline with zero negative-em drift hack.
	anchorBlock := mustExtractCSSBlock(t, css, `:is(.msg, .td-text, .mem-body, .fv-md, .rv-md) a.fpath.has-code-link`)
	for _, want := range []string{
		`display: inline-flex;`,
		`align-items: baseline;`,
		`max-inline-size: 100%;`,
		`vertical-align: baseline;`,
	} {
		if !strings.Contains(anchorBlock, want) {
			t.Errorf("%s: a.fpath.has-code-link missing %q\nblock:\n%s", rel, want, anchorBlock)
		}
	}
	if regexp.MustCompile(`vertical-align:\s*-`).MatchString(anchorBlock) {
		t.Errorf("%s: a.fpath.has-code-link must not use negative vertical-align hack\nblock:\n%s", rel, anchorBlock)
	}

	// 3) File path inner code-link must match plain <code> / worker-link normal line-height,
	//    reserve space for the out-of-flow icon, and pair overflow: hidden + overflow: clip
	//    so modern engines (incl. Safari/WebKit) do not turn it into a scroll container.
	codeBlock := mustExtractCSSBlock(t, css, `:is(.msg, .td-text, .mem-body, .fv-md, .rv-md) a.fpath > code.code-link,`)
	for _, want := range []string{
		`position: relative;`,
		`display: block;`,
		`padding-inline-start: 1.62em;`,
		`line-height: normal;`,
		`overflow: hidden;`,
		`overflow: clip;`,
		`text-overflow: ellipsis;`,
	} {
		if !strings.Contains(codeBlock, want) {
			t.Errorf("%s: a.fpath > code.code-link missing %q\nblock:\n%s", rel, want, codeBlock)
		}
	}
	if strings.Contains(codeBlock, `line-height: 1.38;`) {
		t.Errorf("%s: a.fpath > code.code-link must not inflate height with line-height: 1.38\nblock:\n%s", rel, codeBlock)
	}

	// 4) Compact path and file:line flex variants must align on baseline and clip without scroll containers.
	compactFlexBlock := mustExtractCSSBlock(t, css, `:is(.msg, .td-text, .mem-body, .fv-md, .rv-md) a.fpath > code.code-link:is(.is-compact-path, .is-fref),`)
	if !strings.Contains(compactFlexBlock, `align-items: baseline;`) {
		t.Errorf("%s: compact/fref code.code-link must use align-items: baseline\nblock:\n%s", rel, compactFlexBlock)
	}
	nestedFrefBlock := mustExtractCSSBlock(t, css, `:is(.msg, .td-text, .mem-body, .fv-md, .rv-md) code.code-link.is-fref.is-compact-path .fref-path`)
	if !strings.Contains(nestedFrefBlock, `align-items: baseline;`) {
		t.Errorf("%s: compact fref .fref-path must use align-items: baseline\nblock:\n%s", rel, nestedFrefBlock)
	}
	for _, sel := range []string{
		`:is(.msg, .td-text, .mem-body, .fv-md, .rv-md) a.fpath > code.code-link .fpath-dir`,
		`:is(.msg, .td-text, .mem-body, .fv-md, .rv-md) a.fpath > code.code-link .fpath-name`,
		`:is(.msg, .td-text, .mem-body, .fv-md, .rv-md) code.code-link.is-fref .fref-path`,
	} {
		blk := mustExtractCSSBlock(t, css, sel)
		if !strings.Contains(blk, `overflow: hidden;`) || !strings.Contains(blk, `overflow: clip;`) {
			t.Errorf("%s: %s must pair overflow: hidden with overflow: clip\nblock:\n%s", rel, sel, blk)
		}
	}

	// 5) Git entity pill must share the same baseline + normal line-height + 0.86em font-size
	//    contract, with SVG icon centered independently via align-self: center.
	entityBlock := mustExtractCSSBlock(t, css, `:is(.msg, .td-text, .mem-body, .fv-md, .rv-md) a.url.entity-pill`)
	for _, want := range []string{
		`display: inline-flex;`,
		`align-items: baseline;`,
		`vertical-align: baseline;`,
		`font-size: .86em;`,
		`line-height: normal;`,
	} {
		if !strings.Contains(entityBlock, want) {
			t.Errorf("%s: a.url.entity-pill missing %q\nblock:\n%s", rel, want, entityBlock)
		}
	}
	if regexp.MustCompile(`vertical-align:\s*-`).MatchString(entityBlock) {
		t.Errorf("%s: a.url.entity-pill must not use negative vertical-align hack\nblock:\n%s", rel, entityBlock)
	}
	epIcoBlock := mustExtractCSSBlock(t, css, `a.url.entity-pill .ep-ico`)
	if !strings.Contains(epIcoBlock, `align-self: center;`) {
		t.Errorf("%s: a.url.entity-pill .ep-ico must use align-self: center\nblock:\n%s", rel, epIcoBlock)
	}
	epTextBlock := mustExtractCSSBlock(t, css, `a.url.entity-pill .ep-text`)
	if !strings.Contains(epTextBlock, `align-self: baseline;`) {
		t.Errorf("%s: a.url.entity-pill .ep-text must use align-self: baseline\nblock:\n%s", rel, epTextBlock)
	}
}

func mustExtractCSSBlock(t *testing.T, css, selectorPrefix string) string {
	t.Helper()
	idx := strings.Index(css, selectorPrefix)
	if idx < 0 {
		t.Fatalf("selector prefix %q not found in CSS", selectorPrefix)
	}
	open := strings.IndexByte(css[idx:], '{')
	if open < 0 {
		t.Fatalf("opening brace not found after %q", selectorPrefix)
	}
	close := strings.IndexByte(css[idx+open:], '}')
	if close < 0 {
		t.Fatalf("closing brace not found after %q", selectorPrefix)
	}
	return css[idx : idx+open+close+1]
}
