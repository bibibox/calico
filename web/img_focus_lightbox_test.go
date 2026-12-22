package web

import (
	"strings"
	"testing"
)

func TestThumbFocusVisibleInsetAndSoftened(t *testing.T) {
	css02Bytes, err := rawFS.ReadFile("css/02-drawers-files-lightbox.css")
	if err != nil {
		t.Fatalf("read 02-drawers-files-lightbox.css: %v", err)
	}
	css06Bytes, err := rawFS.ReadFile("css/06-rich-rendering-motion.css")
	if err != nil {
		t.Fatalf("read 06-rich-rendering-motion.css: %v", err)
	}

	checks := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "thumb/md-img-btn focus-visible inset soft ring",
			src:  string(css02Bytes),
			want: ".thumb:focus-visible, .md-img-btn:focus-visible { outline: 2px solid color-mix(in srgb, var(--accent) 55%, transparent); outline-offset: -2px; }",
		},
		{
			name: "md-gallery gal-tile focus-visible inset soft ring",
			src:  string(css06Bytes),
			want: ".md-gallery .gal-tile:focus-visible { outline: 2px solid color-mix(in srgb, var(--accent) 55%, transparent); outline-offset: -2px; }",
		},
		{
			name: "file-gallery gal-tile focus-visible inset soft ring",
			src:  string(css06Bytes),
			want: ".file-gallery .gal-tile:focus-visible { outline: 2px solid color-mix(in srgb, var(--accent) 55%, transparent); outline-offset: -2px; }",
		},
	}
	for _, tc := range checks {
		if !strings.Contains(tc.src, tc.want) {
			t.Errorf("%s: missing %q", tc.name, tc.want)
		}
	}

	for _, forbidden := range []struct {
		name string
		src  string
		bad  string
	}{
		{
			name: "thumb/md-img-btn no outer black outline",
			src:  string(css02Bytes),
			bad:  ".thumb:focus-visible, .md-img-btn:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }",
		},
		{
			name: "md-gallery gal-tile no outer black outline",
			src:  string(css06Bytes),
			bad:  ".md-gallery .gal-tile:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }",
		},
		{
			name: "file-gallery gal-tile no outer black outline",
			src:  string(css06Bytes),
			bad:  ".file-gallery .gal-tile:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }",
		},
	} {
		if strings.Contains(forbidden.src, forbidden.bad) {
			t.Errorf("%s: still contains %q", forbidden.name, forbidden.bad)
		}
	}
}

func TestLightboxPreviewLocksFinalFitSize(t *testing.T) {
	cssBytes, err := rawFS.ReadFile("css/02-drawers-files-lightbox.css")
	if err != nil {
		t.Fatalf("read 02-drawers-files-lightbox.css: %v", err)
	}
	css := string(cssBytes)
	for _, want := range []string{
		"--lb-max-w: min(100%, 92vw);",
		"--lb-fit-h: min(88dvh, calc(var(--vh) - 72px - env(safe-area-inset-top) - env(safe-area-inset-bottom)));",
		".lb-img.is-preview {",
		"width: min(var(--lb-nat-w), var(--lb-max-w), calc(var(--lb-fit-h) * var(--lb-ar)));",
		"aspect-ratio: var(--lb-ar);",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("css/02-drawers-files-lightbox.css missing %q", want)
		}
	}

	jsBytes, err := rawFS.ReadFile("js/14-files-lightbox.js")
	if err != nil {
		t.Fatalf("read js/14-files-lightbox.js: %v", err)
	}
	js := string(jsBytes)
	for _, want := range []string{
		`const clearLbPreview = () => {`,
		`lbImg.classList.remove("is-preview");`,
		`lbImg.style.setProperty("--lb-nat-w", ` + "`${dim.w}px`" + `);`,
		`lbImg.style.setProperty("--lb-ar", (dim.w / dim.h).toFixed(6));`,
		`lbImg.classList.add("is-preview");`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("js/14-files-lightbox.js missing %q", want)
		}
	}
}
