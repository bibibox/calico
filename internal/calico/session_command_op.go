package calico

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A command that delivers a message (opActions) may carry the page's
// operation ID, X-Calico-Operation: Date.now()'s 13 digits, a dot, 32
// lowercase hex. It runs at most once: the same ID again, with the same
// action, target and input, gets the first one's answer, waiting for it while
// it runs; other content under it, 409 operation_conflict; one this process
// no longer holds, or older than opWindow, 409 operation_unknown, never run
// again. Each JSON answer, an NDJSON line too, says in a top-level delivery
// how far the message got (deliveryOf). Without the header, or on another
// action, a command answers as it always has.

const opHeader = "X-Calico-Operation"

var (
	opActions = map[string]bool{"prompt": true, "text": true, "keys": true, "external-send": true, "resume-send": true, "queue": true}
	opIDRe    = regexp.MustCompile(`^[0-9]{13}\.[0-9a-f]{32}$`)
)

// opWindow: an ID more than this off the Hub's clock never runs. Its record
// (integration_dedup, pruned at 30 days) outlives twice that, so an ID whose
// record is gone is out of the window too.
const opWindow = 24 * time.Hour

// opKeep: how long a finished operation's answer stays here for a repeat.
const opKeep = 10 * time.Minute

// operation runs the command as operation id, under t's lock and id's
// ("write "+id, sessionCommand): once.
func (s *Server) operation(w *opWriter, r *http.Request, id, action string, t commandTarget, input json.RawMessage, run commandRunner) {
	ms, _ := strconv.ParseInt(id[:13], 10, 64)
	now := time.Now()
	switch at := time.UnixMilli(ms); {
	case at.After(now.Add(opWindow)):
		badCommand(w, "操作编号的时间和 Hub 差得太多，请核对这台设备的时间")
		return
	case at.Before(now.Add(-opWindow)):
		unknownOperation(w)
		return
	}
	fp := opPrint(action, t, input)
	if rec := s.ops.get(id, now); rec != nil {
		switch {
		case rec.fp != fp:
			conflictOperation(w)
		case rec.code == 0: // it answered nothing: its page went
			unknownOperation(w)
		default:
			w.Header().Set("Content-Type", rec.ctype)
			w.WriteHeader(rec.code)
			w.Write(rec.body)
		}
		return
	}
	first, same, err := s.opFirst(id, fp)
	switch {
	case err != nil: // id may be one run before a restart: nothing tells
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"code": "operation_unrecorded", "delivery": "unknown",
			"error": "Hub 暂时记不下这次操作，确认不了这条消息是否发出过：先到会话里核对，不要直接重发"})
	case !first && same:
		unknownOperation(w)
	case !first:
		conflictOperation(w)
	default:
		w.rec, w.store = &opRecord{id: id, fp: fp}, &s.ops
		run(w, r, t, input)
	}
}

func unknownOperation(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]any{"code": "operation_unknown", "delivery": "unknown",
		"error": "这条消息之前提交过，现在确认不了结果：先到会话里核对，不要直接重发"})
}

func conflictOperation(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]any{"code": "operation_conflict", "delivery": "rejected",
		"error": "这个操作编号已经用在另一条内容上，消息没有发出"})
}

// opPrint is what an operation carries, hashed: its action, target and input.
func opPrint(action string, t commandTarget, input json.RawMessage) string {
	var v any
	json.Unmarshal(input, &v)
	tb, _ := json.Marshal(t)
	ib, _ := json.Marshal(v) // keys sorted: the same input however the page ordered it
	sum := sha256.Sum256([]byte(action + "\x00" + string(tb) + "\x00" + string(ib)))
	return hex.EncodeToString(sum[:])
}

// opFirst records id, run with fp, in SQLite: first, unless a run before
// this process's recorded it; then it only looks, and same says whether that
// one may have carried fp: unless the look shows it didn't. No message text
// is kept.
func (s *Server) opFirst(id, fp string) (first, same bool, err error) {
	if s.sup == nil || s.sup.db == nil {
		return true, false, nil
	}
	tx, err := s.sup.db.Begin()
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	now := time.Now()
	if first, err = insertDedupRow(tx, "session_op", id, now); err != nil {
		return false, false, err
	}
	if !first {
		err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM integration_dedup WHERE source = 'session_op_print' AND dedup_key = ?)`, id+" "+fp).Scan(&same)
		return false, err != nil || same, nil
	}
	if _, err = insertDedupRow(tx, "session_op_print", id+" "+fp, now); err != nil {
		return false, false, err
	}
	return true, false, tx.Commit()
}

// opStore keeps, for a repeat, the answers of the operations this process
// ran within opKeep; one runs only as id's first, so only that one is kept.
type opStore struct {
	mu sync.Mutex
	m  map[string]*opRecord
}

// opRecord is an operation run here: what it carried and its answer.
type opRecord struct {
	id, fp string
	ended  time.Time
	code   int
	ctype  string
	body   []byte
}

// get is id's record, nil for none; records over opKeep old go first.
func (c *opStore) get(id string, now time.Time) *opRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, r := range c.m {
		if now.Sub(r.ended) > opKeep {
			delete(c.m, k)
		}
	}
	return c.m[id]
}

// end keeps rec with its answer.
func (c *opStore) end(rec *opRecord, code int, ctype string, body []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec.ended, rec.code, rec.ctype, rec.body = time.Now(), code, ctype, body
	if c.m == nil {
		c.m = map[string]*opRecord{}
	}
	c.m[rec.id] = rec
}

// opNote is how far an operation's message got, kept in its command's
// context: "" nothing left; "sending" it may be leaving (opSending), or went
// to its node; "written" a channel took it; "unsure" something may have left
// and then the call failed; "confirmed", "held" what its source told.
type opNote struct {
	mu sync.Mutex
	at string
}

type opNoteKey struct{}

func noteOf(ctx context.Context) *opNote {
	n, _ := ctx.Value(opNoteKey{}).(*opNote)
	return n
}

func (n *opNote) get() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.at
}

// opSending marks, right before an operation's message may leave, that it
// may from here on.
func opSending(ctx context.Context) {
	if n := noteOf(ctx); n != nil {
		n.mu.Lock()
		if n.at == "" {
			n.at = "sending"
		}
		n.mu.Unlock()
	}
}

// sendRefused: herdr or Codex said no to a send, so it did not take it.
func sendRefused(err error) bool {
	var he *HerdrError
	var ce *codexError
	return errors.As(err, &he) || errors.As(err, &ce)
}

// opSent notes how a send ended: done, written; refused (sendRefused) while
// nothing had gone, nothing went; any other failure once something may have
// left, unsure.
func opSent(ctx context.Context, err error) {
	n := noteOf(ctx)
	if n == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	switch {
	case err == nil:
		if n.at != "unsure" {
			n.at = "written"
		}
	case n.at == "sending" && sendRefused(err):
		n.at = ""
	case n.at != "":
		n.at = "unsure"
	}
}

// opWrote says some of an operation's message is out (a paste's text before
// its enter): whatever came of the rest, it must not be sent again.
func opWrote(ctx context.Context) bool {
	n := noteOf(ctx)
	if n == nil {
		return false
	}
	at := n.get()
	return at == "written" || at == "unsure"
}

// opProved notes what the message's own source told of it: "confirmed",
// "held", or "" for a node that refused the launch before sending.
func opProved(ctx context.Context, how string) {
	if n := noteOf(ctx); n != nil {
		n.mu.Lock()
		n.at = how
		n.mu.Unlock()
	}
}

// opWriter answers an operation: each JSON object written, the whole body or
// an NDJSON line, as its handler wrote it but for a top-level delivery put
// first. A body goes out as the command ends, a line at once: a launch's
// first one shows while it starts. All that went out ends its record.
type opWriter struct {
	http.ResponseWriter
	note   *opNote
	rec    *opRecord
	store  *opStore
	code   int
	stream bool
	buf    []byte // not out yet
	out    []byte
}

func (o *opWriter) WriteHeader(code int) {
	if o.code != 0 {
		return
	}
	o.code = code
	o.Header().Del("Content-Length") // a node's: the body grows
	if o.stream = strings.HasPrefix(o.Header().Get("Content-Type"), "application/x-ndjson"); o.stream {
		o.ResponseWriter.WriteHeader(code)
	}
}

func (o *opWriter) Write(b []byte) (int, error) {
	if o.code == 0 {
		o.WriteHeader(http.StatusOK)
	}
	o.buf = append(o.buf, b...)
	for o.stream {
		i := bytes.IndexByte(o.buf, '\n')
		if i < 0 {
			break
		}
		line := o.buf[:i+1]
		o.buf = o.buf[i+1:]
		o.emit(line)
	}
	return len(b), nil
}

func (o *opWriter) Flush() {
	if o.stream {
		http.NewResponseController(o.ResponseWriter).Flush()
	}
}

func (o *opWriter) Unwrap() http.ResponseWriter { return o.ResponseWriter }

// finish sends what is left and ends the operation's record, if it ran one.
func (o *opWriter) finish() {
	if o.code != 0 && !o.stream {
		o.ResponseWriter.WriteHeader(o.code)
	}
	o.emit(o.buf)
	if o.rec != nil {
		o.store.end(o.rec, o.code, o.Header().Get("Content-Type"), o.out)
	}
}

// opReply is what deliveryOf reads of an answer.
type opReply struct {
	Error    json.RawMessage `json:"error"`
	Sent     *bool           `json:"sent"`
	Starting bool            `json:"starting"`
	Delivery json.RawMessage `json:"delivery"`
}

func (o *opWriter) emit(b []byte) {
	if len(b) == 0 {
		return
	}
	var v opReply
	if i := bytes.IndexFunc(b, func(r rune) bool { return !strings.ContainsRune(" \t\r\n", r) }); i >= 0 && b[i] == '{' && json.Valid(b) {
		json.Unmarshal(b, &v)
		if v.Delivery == nil {
			sep := ","
			if rest := bytes.TrimSpace(b[i+1:]); len(rest) > 0 && rest[0] == '}' {
				sep = ""
			}
			b = slices.Concat(b[:i+1], []byte(`"delivery":"`+o.deliveryOf(v)+`"`+sep), b[i+1:])
		}
	}
	o.ResponseWriter.Write(b)
	o.out = append(o.out, b...)
}

// deliveryOf is how far answer v, under status o.code, says the message got:
// a launch's first line, accepted; done, what its source proved, else
// written; failed, rejected while nothing may have left, unknown once
// something may have. Gone to a node, only its answer tells: its own delivery
// stands (emit); else a refusal (400, 404, 409) rejected, a first message not
// sent unknown, a 202 no proof of a hold, written.
func (o *opWriter) deliveryOf(v opReply) string {
	at := o.note.get()
	switch {
	case v.Starting:
		return "accepted"
	case o.code < 400 && v.Error == nil && (v.Sent == nil || *v.Sent):
		if at == "confirmed" || at == "held" {
			return at
		}
		return "written"
	case at == "", at == "sending" && v.Sent == nil && (o.code == 400 || o.code == 404 || o.code == 409):
		return "rejected"
	}
	return "unknown"
}
