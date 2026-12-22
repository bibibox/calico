package calico

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestPublicDocsAssetsAndCalicoCopy keeps the user-facing docs (README.md and
// docs/*.md) free of dead local asset or link targets and of the retired
// border-collie persona names; the upstream credit in README.md may name Collie.
func TestPublicDocsAssetsAndCalicoCopy(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..")
	refRe := regexp.MustCompile(`(?:src|srcset|href)="([^"#?]+)"|\]\(([^)#?\s]+)\)`)
	legacyRe := regexp.MustCompile(`(?i)collie|border[ -]calico|边牧|边境牧羊犬`)

	const upstreamCredit = "[Collie](https://github.com/lihuanyu0w0/collie)"

	files := []string{"README.md"}
	mds, err := filepath.Glob(filepath.Join(root, "docs", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range mds {
		files = append(files, filepath.ToSlash(strings.TrimPrefix(p, root+string(filepath.Separator))))
	}

	for _, rel := range files {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		src := string(raw)
		for _, m := range refRe.FindAllStringSubmatch(src, -1) {
			ref := m[1] + m[2]
			if strings.Contains(ref, ":") {
				continue // external URLs
			}
			if _, err := os.Stat(filepath.Join(root, filepath.Dir(rel), ref)); err != nil {
				t.Errorf("%s references missing %q", rel, ref)
			}
		}
		if hit := legacyRe.FindString(strings.ReplaceAll(src, upstreamCredit, "")); hit != "" {
			t.Errorf("%s still carries retired persona wording %q", rel, hit)
		}
	}
}
