package calico

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// Codex 0.178+ can fork a thread without copying its history (history_mode
// "paginated"): the fork's rollout opens with a session_meta whose
// history_base names another thread and how much of it comes first — the
// first end_byte_offset bytes of that thread's own rollout, which end its
// history at end_ordinal_exclusive. Ordinals count the lines of a thread's
// whole history, a fork's own lines (its session_meta first) going on from its
// base's end; byte offsets are the rollout's own. A base can itself be such a
// fork. A transcript reads the thread's history as one byte space: each base's
// kept bytes, oldest first, then the fork's own log. An offset there means the
// same in every fork that shares the prefix, so an inherited message keeps its
// turn id and page cursor from the thread it was first logged in.

const (
	maxCodexBaseDepth = 32
	maxCodexHead      = 16 << 20 // a longer first line is a broken base, not read
	maxCodexCutLine   = 1 << 20  // a longer line at a base's cut has its ordinal unchecked
)

var errCodexHeadPending = errors.New("codex rollout has no complete first line yet")

func codexBaseErr(format string, args ...any) error {
	return fmt.Errorf("%w（%s）", errForkBroken, fmt.Sprintf(format, args...))
}

type codexBaseRef struct {
	Thread  string `json:"thread_id"`
	EndOrd  int64  `json:"end_ordinal_exclusive"`
	EndByte int64  `json:"end_byte_offset"`
}

// codexHead is what a rollout's first line, its session_meta, says.
type codexHead struct {
	id, forkedFrom string
	base           *codexBaseRef // a paginated fork's
	n              int64         // the line's length
}

// Only a paginated fork keeps the parent's entries out of its own file.
// In older forks, a copied permission can look like the thread's own.
func (h codexHead) copiedFork() bool { return h.forkedFrom != "" && h.base == nil }

// readCodexHead reads the session_meta. A first line still being written is
// errCodexHeadPending; one that is not a session_meta names nothing. A first
// line too long to read, or a paginated fork's history_base that is malformed
// or disagrees with the meta's own ordinal, is a broken base.
func readCodexHead(f io.ReaderAt) (codexHead, error) {
	var h codexHead
	line, err := bufio.NewReader(io.NewSectionReader(f, 0, maxCodexHead)).ReadBytes('\n')
	switch {
	case err == io.EOF && len(line) < maxCodexHead:
		return h, errCodexHeadPending
	case err == io.EOF:
		return h, codexBaseErr("记录的第一行超过 %d MiB", maxCodexHead>>20)
	case err != nil:
		return h, err
	}
	h.n = int64(len(line))
	var e struct {
		Type    string `json:"type"`
		Payload struct {
			ID          string `json:"id"`
			ForkedFrom  string `json:"forked_from_id"`
			HistoryMode string `json:"history_mode"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "session_meta" {
		return h, nil
	}
	h.id, h.forkedFrom = e.Payload.ID, e.Payload.ForkedFrom
	if e.Payload.HistoryMode != "paginated" {
		return h, nil
	}
	var b struct {
		Ordinal *int64 `json:"ordinal"` // where its own lines start: the base's end
		Payload struct {
			Base *codexBaseRef `json:"history_base"`
		} `json:"payload"`
	}
	err = json.Unmarshal(line, &b)
	h.base = b.Payload.Base
	if r := h.base; err != nil || r != nil && (r.EndOrd < 1 || r.EndByte < 1 || b.Ordinal != nil && *b.Ordinal != r.EndOrd) {
		return h, codexBaseErr("分叉记下的原会话引用无效")
	}
	return h, nil
}

// histPart is the first n bytes of thread's rollout, holding lines lines. The
// rollout is name inside root and is never opened outside it; a compressed
// one reads decompressed.
type histPart struct {
	thread, root, name string
	n, lines           int64
}

func (p histPart) open() (logFile, error) {
	f, err := os.OpenInRoot(p.root, p.name)
	if err != nil {
		return nil, err
	}
	l, _, err := readLog(filepath.Join(p.root, p.name), f)
	return l, err
}

// codexBase is the history a paginated fork's own log continues, oldest part
// first; nil for a log of its own.
type codexBase []histPart

func (b codexBase) size() (n int64) {
	for _, p := range b {
		n += p.n
	}
	return n
}

// codexHistoryBase resolves what the rollout at path continues. Each base must
// be a rollout of the same CODEX_HOME, named for its thread and still holding
// the bytes the fork took, ending a line, past its own session_meta. A chain
// that loops, runs too deep or breaks off is refused, never read short.
func codexHistoryBase(path string) (codexBase, error) {
	f, _, err := openLog(path)
	if err != nil {
		return nil, err
	}
	h, err := readCodexHead(f)
	f.Close()
	if err != nil || h.base == nil {
		return nil, err
	}
	home := ""
	if s := codexSessionsDir(path); s != "" {
		home = filepath.Dir(s)
	}
	var b codexBase
	seen := map[string]bool{h.id: true}
	for ref := h.base; ref != nil; {
		if !isForkUUID(ref.Thread) || seen[ref.Thread] || len(b) == maxCodexBaseDepth {
			return nil, codexBaseErr("分叉引用的原会话 %q 无效、成环或层数过多", ref.Thread)
		}
		seen[ref.Thread] = true
		part, next, err := codexBasePart(home, ref)
		if err != nil {
			return nil, err
		}
		b = append(b, part)
		ref = next
	}
	slices.Reverse(b)
	return b, nil
}

// codexBaseRollout finds thread's rollout under home's sessions, or flat in
// archived_sessions, where Codex moves a thread it archives; a compressed one
// only when no plain one is there.
func codexBaseRollout(home, thread string) (root, name string) {
	if home == "" {
		return "", ""
	}
	if p := findCodexRolloutByID(home, thread); p != "" {
		root = filepath.Join(home, "sessions")
		name, _ = filepath.Rel(root, p)
		return root, name
	}
	archived := filepath.Join(home, "archived_sessions", "rollout-*-"+thread)
	ps, _ := filepath.Glob(archived + ".jsonl")
	if len(ps) == 0 {
		if root, name = codexZstRollout(home, thread); root != "" {
			return root, name
		}
		ps, _ = filepath.Glob(archived + zstLogExt)
	}
	if len(ps) == 0 {
		return "", ""
	}
	return filepath.Dir(ps[0]), filepath.Base(ps[0])
}

// codexBasePart checks the rollout ref takes from, returning the part kept
// and what that rollout continues in turn.
func codexBasePart(home string, ref *codexBaseRef) (histPart, *codexBaseRef, error) {
	root, name := codexBaseRollout(home, ref.Thread)
	if root == "" || !isCodexRolloutPath(name) {
		return histPart{}, nil, codexBaseErr("找不到原会话 %s 的记录", ref.Thread)
	}
	part := histPart{thread: ref.Thread, root: root, name: name, n: ref.EndByte}
	f, err := part.open()
	if err != nil {
		return histPart{}, nil, codexBaseErr("读不了原会话 %s 的记录", ref.Thread)
	}
	defer f.Close()
	h, err := readCodexHead(f)
	if err != nil || h.id != ref.Thread {
		return histPart{}, nil, codexBaseErr("原会话 %s 的记录开头对不上", ref.Thread)
	}
	var own int64 // the ordinal its own lines start at
	if h.base != nil {
		own = h.base.EndOrd
	}
	lines := ref.EndOrd - own
	var last [1]byte
	if ref.EndByte < h.n || lines < 1 || lines > ref.EndByte {
		return histPart{}, nil, codexBaseErr("原会话 %s 的截点不在它自己的记录里", ref.Thread)
	}
	if _, err := f.ReadAt(last[:], ref.EndByte-1); err != nil || last[0] != '\n' {
		return histPart{}, nil, codexBaseErr("原会话 %s 的记录比分叉时短，或截点不在行尾", ref.Thread)
	}
	if !codexLineEndsAt(f, ref.EndByte, ref.EndOrd-1) {
		return histPart{}, nil, codexBaseErr("原会话 %s 的截点和行号对不上", ref.Thread)
	}
	part.lines = lines
	return part, h.base, nil
}

// codexLineEndsAt: the line ending at end, when short enough to find and
// carrying an ordinal, is the history's line ord.
func codexLineEndsAt(f io.ReaderAt, end, ord int64) bool {
	start, ok := findLineStartAtOrBefore(f, end-1, maxCodexCutLine)
	if !ok {
		return true
	}
	line := make([]byte, end-start)
	if _, err := f.ReadAt(line, start); err != nil {
		return false
	}
	var e struct {
		Ordinal *int64 `json:"ordinal"`
	}
	return json.Unmarshal(line, &e) != nil || e.Ordinal == nil || *e.Ordinal == ord
}

// codexSessionsDir locates the active rollout under <CODEX_HOME>/sessions/YYYY/MM/DD.
func codexSessionsDir(path string) string {
	d := filepath.Dir(filepath.Clean(path))
	for range 4 {
		if filepath.Base(d) == "sessions" {
			return d
		}
		d = filepath.Dir(d)
	}
	return ""
}

// histFile reads a thread's history as one file: its base's parts, then the
// fork's own log (leaf, which the caller closes). A part is opened when first
// read; Read goes on from pos.
type histFile struct {
	base  codexBase
	leaf  io.ReaderAt
	files []logFile
	pos   int64
}

func (h *histFile) ReadAt(p []byte, off int64) (int, error) {
	n, at := 0, int64(0)
	for i, part := range h.base {
		if len(p) > 0 && off < at+part.n {
			if h.files == nil {
				h.files = make([]logFile, len(h.base))
			}
			if h.files[i] == nil {
				f, err := part.open()
				if err != nil {
					return n, err
				}
				h.files[i] = f
			}
			k := min(int64(len(p)), at+part.n-off)
			m, err := h.files[i].ReadAt(p[:k], off-at)
			n += m
			if int64(m) < k { // the rollout no longer holds what the fork took from it
				if err == nil || err == io.EOF {
					err = io.ErrUnexpectedEOF
				}
				return n, err
			}
			p, off = p[k:], off+k
		}
		at += part.n
	}
	if len(p) == 0 {
		return n, nil
	}
	m, err := h.leaf.ReadAt(p, off-at)
	return n + m, err
}

func (h *histFile) Read(p []byte) (int, error) {
	n, err := h.ReadAt(p, h.pos)
	h.pos += int64(n)
	if n > 0 && err == io.EOF {
		err = nil
	}
	return n, err
}

// Close closes the parts it opened.
func (h *histFile) Close() {
	for _, f := range h.files {
		if f != nil {
			f.Close()
		}
	}
}

// codexBasePlans: the latest plan (nil: none) in a base, keyed by its newest
// part's thread and length. The bytes a fork takes never change.
var codexBasePlans = struct {
	sync.Mutex
	m map[histPart]*Message
}{m: map[histPart]*Message{}}

// basePlan is the latest plan in h's base, scanned once per base.
func (h *histFile) basePlan() *Message {
	last := h.base[len(h.base)-1]
	k := histPart{thread: last.thread, n: last.n}
	codexBasePlans.Lock()
	m, ok := codexBasePlans.m[k]
	codexBasePlans.Unlock()
	if !ok {
		m = findLatestPlanInRange(h, "codex", 0, h.base.size(), true)
		codexBasePlans.Lock()
		if len(codexBasePlans.m) >= 256 {
			clear(codexBasePlans.m)
		}
		codexBasePlans.m[k] = m
		codexBasePlans.Unlock()
	}
	if m == nil {
		return nil
	}
	c := *m
	return &c
}
