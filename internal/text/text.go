// Package text shortens what is shown.
package text

import "strings"

// Clip is s without the space around it, cut to at most n bytes between characters.
func Clip(s string, n int) string { return ClipRaw(strings.TrimSpace(s), n) }

// ClipRaw is Clip with the space around s kept.
func ClipRaw(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + " …"
}

// OneLine is s with every run of white space made one space.
func OneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
