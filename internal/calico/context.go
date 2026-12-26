package calico

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// How full an agent's context window is, read from the tail of its transcript.
// Claude Code logs usage on every assistant turn; Codex logs token_count events
// that also carry the model's window.

type ctxUsage struct {
	Used              int           `json:"used"`
	Window            int           `json:"window"`
	Input             int           `json:"-"` // Claude: Used without the output, what its own status line counts
	AutoCompactWindow int           `json:"-"`
	CacheTTL          time.Duration `json:"-"`
}

func (u ctxUsage) Pct() int {
	if u.Window <= 0 || u.Used <= 0 {
		return 0
	}
	return u.Used * 100 / u.Window
}

var usageCache = struct {
	sync.Mutex
	m map[string]usageMark
}{m: map[string]usageMark{}}

type fileStamp struct {
	mod  time.Time
	size int64
}

func statFileStamp(path string) fileStamp {
	if path == "" {
		return fileStamp{size: -1}
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return fileStamp{size: -1}
	}
	return fileStamp{mod: fi.ModTime(), size: fi.Size()}
}

func (a fileStamp) exists() bool { return a.size >= 0 }

func (a fileStamp) equal(b fileStamp) bool {
	return a.size == b.size && a.mod.Equal(b.mod)
}

type usageMark struct {
	tr  fileStamp
	db  fileStamp
	wal fileStamp
	u   ctxUsage
}

// isACPUsageFormat reports whether a transcript format uses Calico's JSONL
// bridge log (built-in bridges or standalone local ACP plugins).
func isACPUsageFormat(format string) bool {
	switch format {
	case "doubao", "cursor", "pi", "omp", "acp":
		return true
	}
	return false
}

func firstPositive(nums ...int) int {
	for _, n := range nums {
		if n > 0 {
			return n
		}
	}
	return 0
}

type acpUsageFields struct {
	Used         int `json:"used"`
	Window       int `json:"window"`
	Size         int `json:"size"`
	CtxWin       int `json:"context_window"`
	CtxWinC      int `json:"contextWindow"`
	ModelWin     int `json:"model_context_window"`
	Total        int `json:"total_tokens"`
	TotalC       int `json:"totalTokens"`
	In           int `json:"input_tokens"`
	InC          int `json:"inputTokens"`
	CacheRead    int `json:"cache_read_input_tokens"`
	CacheReadC   int `json:"cachedReadTokens"`
	CacheRdC2    int `json:"cacheReadInputTokens"`
	CacheRdShort int `json:"cacheRead"`
	CacheWr      int `json:"cache_creation_input_tokens"`
	CacheWrC     int `json:"cachedWriteTokens"`
	CacheWrC2    int `json:"cacheCreationInputTokens"`
	CacheWrShort int `json:"cacheWrite"`
	Out          int `json:"output_tokens"`
	OutC         int `json:"outputTokens"`
}

func (f acpUsageFields) extract() (used, window, inTok, outTok int) {
	inTok = firstPositive(f.In, f.InC)
	cacheRead := firstPositive(f.CacheRead, f.CacheReadC, f.CacheRdC2, f.CacheRdShort)
	cacheWr := firstPositive(f.CacheWr, f.CacheWrC, f.CacheWrC2, f.CacheWrShort)
	outTok = firstPositive(f.Out, f.OutC)
	used = firstPositive(f.Used, f.Total, f.TotalC, inTok+cacheRead+cacheWr+outTok)
	window = firstPositive(f.Window, f.Size, f.CtxWin, f.CtxWinC, f.ModelWin)
	return used, window, inTok, outTok
}

// parseACPUsagePayload extracts token occupancy and context window size from
// an ACP usage_update notification, session/prompt result, or bridge JSONL
// usage record, accepting both snake_case and camelCase field names.
func parseACPUsagePayload(raw []byte) (used, window, inTok, outTok int) {
	var e struct {
		acpUsageFields
		Usage *acpUsageFields `json:"usage"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return 0, 0, 0, 0
	}
	used, window, inTok, outTok = e.acpUsageFields.extract()
	if e.Usage != nil {
		nu, nw, ni, no := e.Usage.extract()
		used = firstPositive(used, nu)
		window = firstPositive(window, nw)
		inTok = firstPositive(inTok, ni)
		outTok = firstPositive(outTok, no)
	}
	return used, window, inTok, outTok
}

// contextUsage returns the latest usage in a transcript; fallbackWindow is the
// window to assume when the log format omits it (Claude, or ACP usage lines
// that report token counts without a context window size).
func contextUsage(path, format string, fallbackWindow int) ctxUsage {
	tr := statFileStamp(path)
	if !tr.exists() {
		return ctxUsage{}
	}
	db := fileStamp{size: -1}
	wal := fileStamp{size: -1}
	if format == "agy" {
		if dbPath := agyConversationDBPath(path); dbPath != "" {
			db = statFileStamp(dbPath)
			wal = statFileStamp(dbPath + "-wal")
		}
	}
	usageCache.Lock()
	m, ok := usageCache.m[path]
	usageCache.Unlock()
	if !ok || !m.tr.equal(tr) || !m.db.equal(db) || !m.wal.equal(wal) {
		m = usageMark{tr: tr, db: db, wal: wal, u: readUsage(path, format, tr.size)}
		usageCache.Lock()
		usageCache.m[path] = m
		usageCache.Unlock()
	}
	u := m.u
	if format == "claude" {
		if fallbackWindow <= 0 {
			fallbackWindow = 200000
		}
		u.Window = fallbackWindow
	} else if (format == "codex" || isACPUsageFormat(format)) && u.Used > 0 && u.Window <= 0 {
		if fallbackWindow <= 0 {
			fallbackWindow = 200000
		}
		u.Window = fallbackWindow
	}
	return u
}

func readUsage(path, format string, size int64) ctxUsage {
	if format == "agy" {
		return agyUsage(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return ctxUsage{}
	}
	defer f.Close()
	const tail = 1 << 20
	if size > tail {
		f.Seek(size-tail, io.SeekStart)
	}
	var last ctxUsage
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for sc.Scan() {
		last.applyLine(format, sc.Bytes())
	}
	return last
}

// applyLine folds one log line's usage record into u (the latest reported
// value wins); shared by contextUsage and the live chat stream. Windows are
// only what the log itself reports.
func (u *ctxUsage) applyLine(format string, line []byte) {
	switch format {
	case "claude":
		if !bytes.Contains(line, []byte(`"usage"`)) {
			return
		}
		var e struct {
			Type      string `json:"type"`
			Sidechain bool   `json:"isSidechain"`
			Message   struct {
				Usage *claudeUsage `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "assistant" || e.Sidechain || e.Message.Usage == nil {
			return
		}
		e.Message.Usage.applyTo(u)
	case "codex":
		if !bytes.Contains(line, []byte(`"token_count"`)) {
			return
		}
		var e struct {
			Payload struct {
				Type string `json:"type"`
				Info *struct {
					Last struct {
						Total int `json:"total_tokens"`
					} `json:"last_token_usage"`
					Window int `json:"model_context_window"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &e) != nil || e.Payload.Type != "token_count" || e.Payload.Info == nil {
			return
		}
		if e.Payload.Info.Last.Total > 0 {
			*u = ctxUsage{Used: e.Payload.Info.Last.Total, Window: e.Payload.Info.Window}
		}
	case "doubao", "cursor", "pi", "omp", "acp":
		if !bytes.Contains(line, []byte(`"usage"`)) && !bytes.Contains(line, []byte(`"usage_update"`)) {
			return
		}
		var head struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &head) != nil || (head.Type != "usage" && head.Type != "usage_update") {
			return
		}
		if used, win, _, _ := parseACPUsagePayload(line); used > 0 {
			u.Used = used
			if win > 0 {
				u.Window = win
			}
		}
	}
}

// claudeUsage is message.usage on a Claude Code assistant line.
type claudeUsage struct {
	In            int `json:"input_tokens"`
	Read          int `json:"cache_read_input_tokens"`
	Create        int `json:"cache_creation_input_tokens"`
	Out           int `json:"output_tokens"`
	Ephemeral1h   int `json:"ephemeral_1h_input_tokens"`
	Ephemeral5m   int `json:"ephemeral_5m_input_tokens"`
	CacheCreation *struct {
		Ephemeral1h int `json:"ephemeral_1h_input_tokens"`
		Ephemeral5m int `json:"ephemeral_5m_input_tokens"`
	} `json:"cache_creation"`
}

// applyTo: the context in use is everything the turn sent plus what it wrote.
func (mu *claudeUsage) applyTo(u *ctxUsage) {
	if n := mu.In + mu.Read + mu.Create + mu.Out; n > 0 {
		u.Used, u.Input = n, n-mu.Out
	}
	ephem1h := mu.Ephemeral1h
	ephem5m := mu.Ephemeral5m
	if mu.CacheCreation != nil {
		if mu.CacheCreation.Ephemeral1h > ephem1h {
			ephem1h = mu.CacheCreation.Ephemeral1h
		}
		if mu.CacheCreation.Ephemeral5m > ephem5m {
			ephem5m = mu.CacheCreation.Ephemeral5m
		}
	}
	if ephem1h > 0 {
		u.CacheTTL = time.Hour
	} else if ephem5m > 0 {
		u.CacheTTL = 5 * time.Minute
	}
}

// agyConversationDBPath derives <home>/conversations/<id>.db from an
// Antigravity transcript path (<home>/brain/<id>/.system_generated/logs/transcript.jsonl).
func agyConversationDBPath(path string) string {
	logs := filepath.Dir(path)
	id := filepath.Base(filepath.Dir(filepath.Dir(logs)))
	home := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(logs))))
	if id == "" || id == "." || id == string(filepath.Separator) {
		return ""
	}
	return filepath.Join(home, "conversations", id+".db")
}

// agyUsage: Antigravity keeps no usage in its transcript; its conversation
// database does. Each model call's metadata (protobuf) carries a context
// meter at field 1.9.10: 1 = tokens in the window now, 4 = the window.
// path is <home>/brain/<id>/.system_generated/logs/transcript.jsonl.
func agyUsage(path string) ctxUsage {
	db := agyConversationDBPath(path)
	if db == "" || !isFile(db) {
		return ctxUsage{}
	}
	conn, err := sql.Open("sqlite", "file:"+db+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return ctxUsage{}
	}
	defer conn.Close()
	rows, err := conn.Query(`SELECT data FROM gen_metadata ORDER BY idx DESC LIMIT 8`)
	if err != nil {
		return ctxUsage{}
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		if rows.Scan(&b) != nil {
			continue
		}
		if u, ok := agyMeter(b); ok {
			return u
		}
	}
	return ctxUsage{}
}

func agyMeter(b []byte) (ctxUsage, bool) {
	for _, f1 := range pbBytes(b, 1) {
		for _, f9 := range pbBytes(f1, 9) {
			for _, m := range pbBytes(f9, 10) {
				used, window := pbVarint(m, 1), pbVarint(m, 4)
				if used > 0 && window > 0 {
					return ctxUsage{Used: used, Window: window}, true
				}
			}
		}
	}
	return ctxUsage{}, false
}

// pbFields walks one protobuf message, calling fn for each field; it stops
// at anything malformed.
func pbFields(b []byte, fn func(num, wire int, v uint64, sub []byte)) {
	uv := func() (uint64, bool) {
		var v uint64
		for s := 0; s < 64; s += 7 {
			if len(b) == 0 {
				return 0, false
			}
			x := b[0]
			b = b[1:]
			v |= uint64(x&0x7f) << s
			if x < 0x80 {
				return v, true
			}
		}
		return 0, false
	}
	for len(b) > 0 {
		key, ok := uv()
		if !ok {
			return
		}
		num, wire := int(key>>3), int(key&7)
		switch wire {
		case 0:
			v, ok := uv()
			if !ok {
				return
			}
			fn(num, wire, v, nil)
		case 1, 5:
			n := 8
			if wire == 5 {
				n = 4
			}
			if len(b) < n {
				return
			}
			b = b[n:]
		case 2:
			l, ok := uv()
			if !ok || uint64(len(b)) < l {
				return
			}
			fn(num, wire, 0, b[:l])
			b = b[l:]
		default:
			return
		}
	}
}

func pbBytes(b []byte, num int) (out [][]byte) {
	pbFields(b, func(n, w int, _ uint64, sub []byte) {
		if n == num && w == 2 {
			out = append(out, sub)
		}
	})
	return
}

func pbVarint(b []byte, num int) (v int) {
	pbFields(b, func(n, w int, x uint64, _ []byte) {
		if n == num && w == 0 {
			v = int(x)
		}
	})
	return
}
