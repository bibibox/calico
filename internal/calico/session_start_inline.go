package calico

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// sessionStartInlineStartMarker / sessionStartInlineEndMarker bracket the
	// hub-inlined up-front memory block inside sessionStart() so cold-switch
	// transcript cleaners can strip it cleanly and Turn-1 prefixes stay cached.
	sessionStartInlineStartMarker = "Up-front memory (inlined by hub; already loaded, no need to re-read):"
	sessionStartInlineEndMarker   = "--- end up-front memory ---"

	// Safe byte caps for inlined up-front memory in sessionStart():
	//   - Per-file cap (20 KiB) covers typical instructions/indexes/messages
	//     without forcing Turn-1 re-reads; oversized static files are skipped
	//     and listed for explicit on-demand Read.
	//   - Total cap (40 KiB) comfortably covers the up-front budget plus
	//     messages.md. When messages.md exceeds its remaining budget, its newest
	//     complete entries are tail-sliced inline with a full-path pointer.
	sessionStartInlineMaxFileBytes         = 20 * 1024
	sessionStartInlineMaxTotalBytes        = 40 * 1024
	sessionStartInlineMessagesMaxReadBytes = 1 << 20 // cap disk read to trailing 1 MiB
)

// Ordered from most stable to most dynamic so the Turn-1 prompt prefix achieves
// maximum Prompt Cache reuse across turns and session rotations.
var sessionStartUpFrontRelPaths = []string{
	"instructions.md",
	"notes/index.md",
	tasksIndexRelPath,
	"messages.md",
}

// Slow-changing up-front files inlined in their own budget slot when Hub renders
// the live topic-aware sliding window directly in RAM/SQLite.
var sessionStartStaticUpFrontRelPaths = []string{
	"instructions.md",
	"notes/index.md",
	tasksIndexRelPath,
}

func sanitizeSessionStartInlineBody(raw []byte) string {
	s := strings.ToValidUTF8(string(raw), "\ufffd")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, sessionStartInlineEndMarker, "--- end up-front memory (escaped) ---")
	s = strings.TrimRight(s, "\n")
	if strings.TrimSpace(s) == "" {
		return "(empty)"
	}
	return s
}

// readBoundedTailFile reads up to maxReadBytes from the end of path. When the
// file exceeds maxReadBytes, it discards any partial leading line so downstream
// entry parsing always starts on a clean line boundary.
func readBoundedTailFile(path string, maxReadBytes int64) (raw []byte, truncated bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if fi.IsDir() {
		return nil, false, fmt.Errorf("is directory")
	}
	if maxReadBytes > 0 && fi.Size() > maxReadBytes {
		if _, err := f.Seek(fi.Size()-maxReadBytes, io.SeekStart); err != nil {
			return nil, false, err
		}
		raw, err = io.ReadAll(io.LimitReader(f, maxReadBytes))
		if err != nil {
			return nil, false, err
		}
		if nl := strings.IndexByte(string(raw), '\n'); nl >= 0 && nl+1 < len(raw) {
			raw = raw[nl+1:]
		}
		return raw, true, nil
	}
	raw, err = io.ReadAll(f)
	return raw, false, err
}

// sliceMessagesTailByEntry slices messages.md to fit within budget bytes by
// keeping the newest complete entries (oldest-first) plus the trailing
// "Active topics" summary when it fits, prefixed by a full-file path pointer.
// Returns ("", false) when not even one complete entry fits within budget.
func sliceMessagesTailByEntry(raw []byte, disp string, budget int) (string, bool) {
	if budget <= 0 {
		return "", false
	}
	body := sanitizeSessionStartInlineBody(raw)
	if body == "(empty)" {
		return "", false
	}
	lines := strings.Split(body, "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}

	var footerLines []string
	for len(lines) > 0 {
		last := lines[len(lines)-1]
		if !strings.HasPrefix(last, "Open todos, ") && !strings.HasPrefix(last, "Active topics ") {
			break
		}
		footerLines = append(footerLines, last)
		lines = lines[:len(lines)-1]
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
	}
	for i, j := 0, len(footerLines)-1; i < j; i, j = i+1, j-1 {
		footerLines[i], footerLines[j] = footerLines[j], footerLines[i]
	}
	activeTopicsLine := strings.Join(footerLines, "\n\n")

	// Group complete "- " conversation entries. Leading title lines (e.g. "# Recent ...")
	// are skipped when slicing so the full budget goes to the newest entries.
	var entries []string
	var cur []string
	flushCur := func() {
		for len(cur) > 0 && strings.TrimSpace(cur[len(cur)-1]) == "" {
			cur = cur[:len(cur)-1]
		}
		if len(cur) > 0 {
			entries = append(entries, strings.Join(cur, "\n"))
		}
		cur = nil
	}
	sawBullet := false
	for _, ln := range lines {
		if strings.HasPrefix(ln, "- ") {
			sawBullet = true
			flushCur()
			cur = []string{ln}
			continue
		}
		if sawBullet {
			cur = append(cur, ln)
		}
	}
	flushCur()

	// Fallback for non-bullet messages.md formats: split by non-empty lines so
	// multi-line logs still slice cleanly on line boundaries while a single
	// oversized monolithic line falls back to unreadPaths.
	if !sawBullet {
		for _, ln := range lines {
			trimmed := strings.TrimSpace(ln)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			entries = append(entries, ln)
		}
	}
	if len(entries) == 0 {
		return "", false
	}

	notice := fmt.Sprintf("... (older entries omitted; full file: %s)", disp)
	tryPack := func(includeTopics bool) (string, bool) {
		overhead := len(notice)
		footer := ""
		if includeTopics && activeTopicsLine != "" {
			footer = "\n\n" + activeTopicsLine
			overhead += len(footer)
		}
		if overhead >= budget {
			return "", false
		}
		avail := budget - overhead
		var keptRev []string
		used := 0
		for i := len(entries) - 1; i >= 0; i-- {
			need := 1 + len(entries[i]) // "\n" + entry
			if used+need > avail {
				break
			}
			keptRev = append(keptRev, entries[i])
			used += need
		}
		if len(keptRev) == 0 {
			return "", false
		}
		for i, j := 0, len(keptRev)-1; i < j; i, j = i+1, j-1 {
			keptRev[i], keptRev[j] = keptRev[j], keptRev[i]
		}
		out := notice + "\n" + strings.Join(keptRev, "\n") + footer
		if len(out) > budget {
			return "", false
		}
		return out, true
	}

	if activeTopicsLine != "" {
		if out, ok := tryPack(true); ok {
			return out, true
		}
	}
	return tryPack(false)
}

// buildSessionStartInlineMemory reads up-front memory files under memDir within
// safe per-file and total byte caps. Any file that is absent, unreadable, or
// over budget is returned in unreadPaths so the caller can list it for Read,
// except messages.md which slices its newest complete entries inline with a
// full-file path pointer whenever at least one complete entry fits.
func buildSessionStartInlineMemory(memDir, memPrefix string, maxFileBytes, maxTotalBytes int) (inlineBlock string, unreadPaths []string) {
	return buildSessionStartInlineMemoryForPaths(memDir, memPrefix, sessionStartUpFrontRelPaths, maxFileBytes, maxTotalBytes)
}

// buildSessionStartStaticInlineMemory inlines only the slow-changing static
// up-front files (instructions.md, notes/index.md, tasks/index.md) in a budget
// slot separated from the dynamic Hub sliding window so a large messages.md
// never crowds out static files and static files never starve live anchors.
func buildSessionStartStaticInlineMemory(memDir, memPrefix string, maxFileBytes, maxTotalBytes int) (inlineBlock string, unreadPaths []string) {
	return buildSessionStartInlineMemoryForPaths(memDir, memPrefix, sessionStartStaticUpFrontRelPaths, maxFileBytes, maxTotalBytes)
}

func buildSessionStartInlineMemoryForPaths(memDir, memPrefix string, relPaths []string, maxFileBytes, maxTotalBytes int) (inlineBlock string, unreadPaths []string) {
	if maxFileBytes <= 0 {
		maxFileBytes = sessionStartInlineMaxFileBytes
	}
	if maxTotalBytes <= 0 {
		maxTotalBytes = sessionStartInlineMaxTotalBytes
	}
	if strings.TrimSpace(memPrefix) == "" {
		memPrefix = "memory"
	}
	if strings.TrimSpace(memDir) == "" {
		unreadPaths = make([]string, 0, len(relPaths))
		for _, rel := range relPaths {
			unreadPaths = append(unreadPaths, memPrefix+"/"+rel)
		}
		return "", unreadPaths
	}

	var b strings.Builder
	inlined := 0
	totalBytes := 0
	for _, rel := range relPaths {
		disp := memPrefix + "/" + rel
		disk := filepath.Join(memDir, filepath.FromSlash(rel))
		fi, err := os.Stat(disk)
		if err != nil || fi.IsDir() {
			unreadPaths = append(unreadPaths, disp)
			continue
		}
		remTotal := maxTotalBytes - totalBytes
		avail := maxFileBytes
		if remTotal < avail {
			avail = remTotal
		}
		if rel == "messages.md" {
			if avail <= 0 {
				unreadPaths = append(unreadPaths, disp)
				continue
			}
			raw, tailReadTruncated, rerr := readBoundedTailFile(disk, sessionStartInlineMessagesMaxReadBytes)
			if rerr != nil {
				unreadPaths = append(unreadPaths, disp)
				continue
			}
			var body string
			var usedBytes int
			if !tailReadTruncated && len(raw) <= avail {
				body = sanitizeSessionStartInlineBody(raw)
				usedBytes = len(raw)
			} else {
				sliced, ok := sliceMessagesTailByEntry(raw, disp, avail)
				if !ok {
					unreadPaths = append(unreadPaths, disp)
					continue
				}
				body = sliced
				usedBytes = len(sliced)
			}
			if inlined == 0 {
				b.WriteString(sessionStartInlineStartMarker)
				b.WriteByte('\n')
			}
			totalBytes += usedBytes
			inlined++
			fmt.Fprintf(&b, "=== %s ===\n%s\n", disp, body)
			continue
		}
		if fi.Size() > int64(avail) {
			unreadPaths = append(unreadPaths, disp)
			continue
		}
		raw, rerr := os.ReadFile(disk)
		if rerr != nil || len(raw) > avail {
			unreadPaths = append(unreadPaths, disp)
			continue
		}
		if inlined == 0 {
			b.WriteString(sessionStartInlineStartMarker)
			b.WriteByte('\n')
		}
		totalBytes += len(raw)
		inlined++
		fmt.Fprintf(&b, "=== %s ===\n%s\n", disp, sanitizeSessionStartInlineBody(raw))
	}
	if inlined == 0 {
		return "", unreadPaths
	}
	b.WriteString(sessionStartInlineEndMarker)
	b.WriteByte('\n')
	return b.String(), unreadPaths
}
