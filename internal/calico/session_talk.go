package calico

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A session's talk time is when it last talked: the log's own timestamp of
// its last user message or final reply that talkText keeps. What an app
// writes on merely reopening a session (Codex's thread settings), context it
// injects, tools and commentary mid-turn move a log's size and file time and
// the apps' updated times, never this. Project lists and project activity go
// by it (docs/projects.md).
//
// Each machine reads its own logs: the hub its own, a node a batch the hub
// asks for (handleNodeTalk). A log is read back from its end, a growing window
// at a time, until such a message turns up, and the answer is kept by the
// log's path, size and file time, so an unchanged log is not read again; on
// the hub across restarts too (session_talk: paths and times only, never
// text). Logs not read yet are read one at a time in the background, in the
// order asked; a caller waits for them only as long as its context lets it.
// Until then, and for a session whose log is not found, can't be read or has
// no timed message (Cursor's logs carry no times), there is no talk time.

const (
	talkWindow      = 256 << 10       // bytes read back first; four times as many each time after
	talkRetry       = time.Minute     // a session with no log here is looked for again after this
	talkRemoteFresh = 2 * time.Second // a node's last answer younger than this is not asked again
	nodeTalkPath    = "/api/node/talk"

	// What Calico and the Codex IDE wrap a typed message in.
	talkRefsHead = "[Referenced sessions, read only what you need:"
	talkIDEHead  = "## My request for Codex:"
)

type talkKey struct{ kind, session string } // on one machine

// talkLog is a log as last read: its size and file time (Unix ns) then, and
// its talk time (Unix ms), 0 for none, -1 when it could not be read (kept in
// memory only, so it is tried again once the file changes or Calico restarts).
type talkLog struct {
	size, mod, at int64
	stamp         *indexStamp // in memory only, at a complete line we can resume from
}

// talkPath is where a session's log was found when last looked for; "" none.
type talkPath struct {
	path, format string
	at           time.Time
}

type talkCache struct {
	mu      sync.Mutex
	loaded  bool
	running bool
	logs    map[string]talkLog
	paths   map[talkKey]talkPath
	busy    map[talkKey]chan struct{} // queued or being read; closed once done
	queue   []talkKey
	remote  map[string]*talkCopy // by machine
}

// talkCopy is a node's last answer: talk times (Unix ms) by session, and how
// many it was still reading.
type talkCopy struct {
	at      time.Time
	m       map[talkKey]int64
	pending int
	busy    bool
}

// sessionTalk is the talk time of each session of keys (kind, machine, native
// id) that has one now: this machine's from its own logs, a node's from its
// last answer, asked anew in the background once talkRemoteFresh old. It
// returns once all are known or ctx ends, with how many logs were still being
// read then.
func (s *Server) sessionTalk(ctx context.Context, keys []sessionKey) (map[sessionKey]time.Time, int) {
	byMachine := map[string][]talkKey{}
	for _, k := range keys {
		byMachine[k[1]] = append(byMachine[k[1]], talkKey{k[0], k[2]})
	}
	out, pending := map[sessionKey]time.Time{}, 0
	var mu sync.Mutex
	var wg sync.WaitGroup
	for machine, ks := range byMachine {
		wg.Go(func() {
			var got map[talkKey]int64
			var n int
			if machine == "" {
				got, n = s.localTalk(ctx, ks)
			} else {
				got, n = s.remoteTalk(ctx, machine, ks)
			}
			mu.Lock()
			defer mu.Unlock()
			pending += n
			for _, k := range ks {
				if at := got[k]; at > 0 {
					out[sessionKey{k.kind, machine, k.session}] = time.UnixMilli(at)
				}
			}
		})
	}
	wg.Wait()
	return out, pending
}

// localTalk answers keys from this machine's logs, waiting for those not read
// yet until ctx ends; only keys with a talk time are in the answer. pending:
// how many were still being read.
func (s *Server) localTalk(ctx context.Context, keys []talkKey) (out map[talkKey]int64, pending int) {
	out = make(map[talkKey]int64, len(keys))
	miss := s.talkHits(keys, out)
	if len(miss) == 0 {
		return out, 0
	}
	for _, ch := range s.queueTalk(miss) {
		select {
		case <-ch:
		case <-ctx.Done():
			select {
			case <-ch:
			default:
				pending++
			}
		}
	}
	s.talkHits(miss, out)
	return out, pending
}

// talkHits puts in out the talk time of each key whose log was read as it is
// now, and returns the keys to read (again): never found, gone, changed, a
// compressed Codex rollout with a plain one beside it now, or not found for
// talkRetry.
func (s *Server) talkHits(keys []talkKey, out map[talkKey]int64) (miss []talkKey) {
	c := &s.talk
	type look struct {
		p     talkPath
		found bool
		l     talkLog
	}
	looks := make([]look, len(keys))
	c.mu.Lock()
	c.load(s.talkDB())
	for i, k := range keys {
		p, found := c.paths[k]
		looks[i] = look{p, found, c.logs[p.path]}
	}
	c.mu.Unlock()
	for i, k := range keys {
		x := looks[i]
		if !x.found || x.p.path == "" {
			if !x.found || time.Since(x.p.at) >= talkRetry {
				miss = append(miss, k)
			}
			continue
		}
		if fi, err := statTalkLog(x.p.path); err != nil || fi.Size() != x.l.size || fi.ModTime().UnixNano() != x.l.mod || plainBeside(x.p.path) != "" {
			miss = append(miss, k)
		} else if x.l.at > 0 {
			out[k] = x.l.at
		}
	}
	return miss
}

// queueTalk queues keys not queued yet for the background reader and returns
// what tells each is done.
func (s *Server) queueTalk(keys []talkKey) []chan struct{} {
	c := &s.talk
	c.mu.Lock()
	defer c.mu.Unlock()
	chs := make([]chan struct{}, len(keys))
	for i, k := range keys {
		ch, ok := c.busy[k]
		if !ok {
			ch = make(chan struct{})
			c.busy[k] = ch
			c.queue = append(c.queue, k)
		}
		chs[i] = ch
	}
	if !c.running {
		c.running = true
		go s.readTalks()
	}
	return chs
}

// readTalks reads queued sessions' logs, one at a time, until none is left:
// each found again where it is not any more, read again only when it
// changed, and stored before it is told done.
func (s *Server) readTalks() {
	c := &s.talk
	var idx talkIndex
	for {
		c.mu.Lock()
		if len(c.queue) == 0 {
			c.running = false
			c.mu.Unlock()
			return
		}
		k := c.queue[0]
		c.queue = c.queue[1:]
		p, found := c.paths[k]
		c.mu.Unlock()

		was := ""
		if plain := plainBeside(p.path); plain != "" {
			p.path = plain // as historyTranscript reads it
		}
		fi, err := statTalkLog(p.path)
		if err != nil {
			if found {
				was = p.path
			}
			p = s.findTalkLog(k, &idx)
			fi, err = statTalkLog(p.path)
		}
		var l talkLog
		if err != nil {
			p.path = ""
		} else {
			c.mu.Lock()
			old, ok := c.logs[p.path]
			c.mu.Unlock()
			if ok && old.size == fi.Size() && old.mod == fi.ModTime().UnixNano() {
				l = old
			} else {
				l = p.read(fi, old)
				if l.at >= 0 {
					s.storeTalk(p.path, &l)
				}
			}
		}
		gone := was != "" && was != p.path
		if gone {
			s.storeTalk(was, nil)
		}
		c.mu.Lock()
		c.paths[k] = p
		if gone {
			delete(c.logs, was)
		}
		if p.path != "" {
			c.logs[p.path] = l
		}
		close(c.busy[k])
		delete(c.busy, k)
		c.mu.Unlock()
	}
}

func statTalkLog(path string) (os.FileInfo, error) {
	if path == "" {
		return nil, os.ErrNotExist
	}
	return tccPermGuard.stat(path)
}

// plainBeside is the plain rollout a compressed one at path has beside it,
// which Codex writes on going on with the thread and reads before it; "" none.
func plainBeside(path string) string {
	if plain := strings.TrimSuffix(path, ".zst"); isZstLog(path) && tccPermGuard.isFile(plain) {
		return plain
	}
	return ""
}

// talkIndex is where this machine's Codex and Claude logs are by session,
// each found by one pass over their folders when first needed.
type talkIndex struct {
	codex, claude map[string]string
}

// findTalkLog finds k's log here: Codex's and Claude's in the index, a
// compressed Codex one only when no plain one is there; any other kind as
// reading it would (findTranscript). The path is the file a read opens.
func (s *Server) findTalkLog(k talkKey, idx *talkIndex) talkPath {
	p := talkPath{at: time.Now()}
	if !validHistorySession(k.session) { // never guessed by pane or folder
		return p
	}
	switch kind := s.resolveTranscriptKind(k.kind); kind {
	case "codex":
		if idx.codex == nil {
			idx.codex = s.codexLogIndex()
		}
		p.path, p.format = idx.codex[k.session], kind
	case "claude":
		if idx.claude == nil {
			idx.claude = s.claudeLogIndex()
		}
		p.path, p.format = idx.claude[k.session], kind
	default:
		p.path, p.format = s.findTranscript(kind, "id", k.session, "", "")
	}
	if p.path == "" {
		return talkPath{at: p.at}
	}
	p.path = resolveTranscriptPath(p.path, p.format)
	return p
}

// codexLogIndex is every rollout under Codex's sessions by thread, in one
// walk: a plain one over a compressed one.
func (s *Server) codexLogIndex() map[string]string {
	m := map[string]string{}
	walkCodexRollouts(s.codexHome(), time.Time{}, "", func(p string, e os.DirEntry) bool {
		name := e.Name()
		stem, zst := strings.CutSuffix(name, zstLogExt)
		if !zst {
			var ok bool
			if stem, ok = strings.CutSuffix(name, ".jsonl"); !ok {
				return true
			}
		}
		if i := len(stem) - 36; i > 0 && stem[i-1] == '-' && isForkUUID(stem[i:]) && (m[stem[i:]] == "" || !zst) {
			m[stem[i:]] = p
		}
		return true
	})
	return m
}

// claudeLogIndex is every transcript at the top of Claude's project folders
// by session, as findClaudeSessionByID finds one, in one pass over their
// names; of one session in several, the one written last.
func (s *Server) claudeLogIndex() map[string]string {
	m, mod := map[string]string{}, map[string]time.Time{}
	projects := filepath.Join(s.claudeConfigDir(), "projects")
	dirs, _ := tccPermGuard.readDir(projects)
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		files, _ := tccPermGuard.readDir(filepath.Join(projects, d.Name()))
		for _, f := range files {
			if !isClaudeCandidateFile(f.Name()) || !f.Type().IsRegular() {
				continue
			}
			id, p := claudeSessionID(f.Name()), filepath.Join(projects, d.Name(), f.Name())
			if m[id] != "" {
				fi, err := f.Info()
				if err != nil || !fi.ModTime().After(mod[id]) {
					continue
				}
				mod[id] = fi.ModTime()
			} else if fi, err := f.Info(); err == nil {
				mod[id] = fi.ModTime()
			}
			m[id] = p
		}
	}
	return m
}

// A long turn can append megabytes of tools and commentary without talking.
// On a plain Codex log with a matching prefix, look only in the new bytes.
func (p talkPath) read(fi os.FileInfo, old talkLog) talkLog {
	if fi == nil {
		return talkLog{at: -1}
	}
	l := talkLog{size: fi.Size(), mod: fi.ModTime().UnixNano()}
	tr := newTranscript(p.path, p.format)
	size, ok := tr.size()
	if !ok {
		l.at = -1
		return l
	}
	var start int64
	if p.format == "codex" && size >= talkWindow && size == l.size && tr.singleLog(fi) {
		if old.stamp != nil && old.size < size && old.stamp.matches(p.path, fi) {
			start, l.at = old.size, old.at
		}
		l.stamp = stampLog(p.path, fi)
	}
	for win := int64(talkWindow); ; win *= 4 {
		from := max(start, size-win)
		tr.offset, tr.partial = from, from > start
		tr.limit = size // keep the speaker even when it has scrolled out of the chat view
		tr.update()
		m := lastTalk(tr.msgs)
		if m == nil && from > start {
			tr = tr.restart()
			continue
		}
		if m != nil {
			l.at = m.StartedAt
		}
		// A later tool can reclassify untagged prose as commentary. A
		// partial last line also needs its beginning on the next read.
		if tr.offset != size || (m != nil && m.Kind == "assistant" && m.Phase == "") {
			l.stamp = nil
		}
		return l
	}
}

func lastTalk(msgs []*Message) *Message {
	for i := len(msgs) - 1; i >= 0; i-- {
		if m := msgs[i]; m != nil && (m.Kind == "user" || m.Kind == "assistant") && m.StartedAt > 0 && talkText(m) != "" {
			return m
		}
	}
	return nil
}

// talkText is what m says worth keeping, as it says it: a user message
// without what Calico or the Codex IDE wraps it in, or a reply that is
// neither commentary mid-turn nor an error; "" leaves m out.
func talkText(m *Message) string {
	text := m.Text
	switch {
	case m.Kind == "user":
		if _, req, ok := strings.Cut(text, talkIDEHead); ok {
			text = req
		}
		text, _, _ = strings.Cut(text, workerBriefFooterHeading)
		text, _, _ = strings.Cut(text, talkRefsHead)
	case m.Phase == "interim" || m.Error || strings.HasPrefix(strings.TrimSpace(text), "⚠"):
		return ""
	}
	return strings.TrimSpace(text)
}

func (s *Server) talkDB() *sql.DB {
	if s.sup != nil {
		return s.sup.db
	}
	return nil
}

// load readies c, with the logs read before from db if any; once.
func (c *talkCache) load(db *sql.DB) {
	if c.loaded {
		return
	}
	c.loaded = true
	c.logs, c.paths, c.busy, c.remote = map[string]talkLog{}, map[talkKey]talkPath{}, map[talkKey]chan struct{}{}, map[string]*talkCopy{}
	if db == nil {
		return
	}
	rows, err := db.Query(`SELECT path, size, mod, at FROM session_talk`)
	if err != nil {
		log.Printf("session talk: %v", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		var l talkLog
		if rows.Scan(&p, &l.size, &l.mod, &l.at) == nil {
			c.logs[p] = l
		}
	}
}

// storeTalk keeps the log at path as read (l), or forgets it (nil), on the
// hub. Errors only cost reading it again after a restart.
func (s *Server) storeTalk(path string, l *talkLog) {
	db := s.talkDB()
	if db == nil {
		return
	}
	var err error
	if l == nil {
		_, err = db.Exec(`DELETE FROM session_talk WHERE path = ?`, path)
	} else {
		_, err = db.Exec(`INSERT OR REPLACE INTO session_talk (path, size, mod, at) VALUES (?, ?, ?, ?)`, path, l.size, l.mod, l.at)
	}
	if err != nil {
		log.Printf("session talk: %v", err)
	}
}

// remoteTalk answers keys on machine from its last answer, asking it again in
// the background once that is talkRemoteFresh old; with no answer yet, it asks
// now and waits until ctx ends.
func (s *Server) remoteTalk(ctx context.Context, machine string, keys []talkKey) (map[talkKey]int64, int) {
	c := &s.talk
	c.mu.Lock()
	c.load(s.talkDB())
	if cp := c.remote[machine]; cp != nil {
		m, pending, ask := cp.m, cp.pending, !cp.busy && time.Since(cp.at) >= talkRemoteFresh
		cp.busy = cp.busy || ask
		c.mu.Unlock()
		if ask {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), projectActivityTimeout)
				defer cancel()
				s.askTalk(ctx, machine, keys)
			}()
		}
		return m, pending
	}
	c.mu.Unlock()
	return s.askTalk(ctx, machine, keys)
}

// askTalk asks machine for keys' talk times and keeps its answer as its last;
// a failed ask keeps the last times, reading nothing more, and is not asked
// again for a while.
func (s *Server) askTalk(ctx context.Context, machine string, keys []talkKey) (map[talkKey]int64, int) {
	got, pending, ok := s.fetchNodeTalk(ctx, machine, keys)
	c := &s.talk
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := c.remote[machine]
	if cp == nil {
		cp = &talkCopy{m: map[talkKey]int64{}}
		c.remote[machine] = cp
	}
	cp.at, cp.busy, cp.pending = time.Now(), false, pending
	if ok {
		cp.m = got
	}
	return cp.m, cp.pending
}

// fetchNodeTalk asks a node about its own sessions, giving it until ctx ends
// to read their logs; anything but a well-formed answer is false.
func (s *Server) fetchNodeTalk(ctx context.Context, machine string, keys []talkKey) (map[talkKey]int64, int, bool) {
	if s.herdr == nil {
		return nil, 0, false
	}
	client, err := s.herdr.Client(machine)
	if err != nil {
		return nil, 0, false
	}
	req := nodeTalkRequest{Sessions: make([][2]string, len(keys)), Wait: 1000}
	if dl, ok := ctx.Deadline(); ok {
		req.Wait = max(0, time.Until(dl).Milliseconds()-500) // the rest to answer
	}
	for i, k := range keys {
		req.Sessions[i] = [2]string{k.kind, k.session}
	}
	body, _ := json.Marshal(req)
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://node"+nodeTalkPath, bytes.NewReader(body))
	if err != nil {
		return nil, 0, false
	}
	hr.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(hr)
	if err != nil {
		return nil, 0, false
	}
	defer resp.Body.Close()
	var out struct {
		At      []int64 `json:"at"`
		Pending int     `json:"pending"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&out) != nil || len(out.At) != len(keys) {
		return nil, 0, false
	}
	m := make(map[talkKey]int64, len(keys))
	for i, k := range keys {
		if out.At[i] > 0 {
			m[k] = out.At[i]
		}
	}
	return m, max(out.Pending, 0), true
}

type nodeTalkRequest struct {
	Sessions [][2]string `json:"sessions"` // kind, native id
	Wait     int64       `json:"wait"`     // ms the node may read logs for before answering
}

// handleNodeTalk answers the hub with the talk time (Unix ms) of each of this
// node's own sessions asked, 0 for none now, in the order asked, after reading
// logs for as long as it was given, and how many it is still reading. A
// session id historyTranscript would not take is never looked for.
func (s *Server) handleNodeTalk(w http.ResponseWriter, r *http.Request) {
	var req nodeTalkRequest
	if !decode(w, r, &req) {
		return
	}
	var keys []talkKey
	for _, k := range req.Sessions {
		if validHistorySession(k[1]) {
			keys = append(keys, talkKey{strings.ToLower(k[0]), k[1]})
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(min(max(req.Wait, 0), projectActivityTimeout.Milliseconds()))*time.Millisecond)
	defer cancel()
	got, pending := s.localTalk(ctx, keys)
	at := make([]int64, len(req.Sessions))
	for i, k := range req.Sessions {
		at[i] = got[talkKey{strings.ToLower(k[0]), k[1]}]
	}
	writeJSON(w, http.StatusOK, map[string]any{"at": at, "pending": pending})
}
