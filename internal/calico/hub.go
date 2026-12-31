package calico

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	qrcode "github.com/skip2/go-qrcode"
)

// ---------------------------------------------------------------- forwarding to nodes

// routed sends a request about a pane, workspace or agent on another machine
// to that machine's node; everything about this machine is handled here.
func (s *Server) routed(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		machine, path := "", r.URL.Path
		for _, key := range []string{"id", "target"} {
			if v := r.PathValue(key); v != "" {
				local, m := split(v)
				machine = m
				path = strings.Replace(path, "/"+v+"/", "/"+local+"/", 1)
			}
		}
		var body []byte
		switch {
		case r.URL.Path == "/api/file", r.URL.Path == "/api/uploads", r.URL.Path == "/api/transcript", r.URL.Path == "/api/transcript/overview", r.URL.Path == "/api/transcript/subagent", r.URL.Path == "/api/transcript/work", r.URL.Path == "/api/models", r.URL.Path == "/api/agent-plugins", r.URL.Path == "/api/quota", r.URL.Path == "/api/quota/refresh", r.URL.Path == "/api/trust", r.URL.Path == "/api/update":
			machine = r.URL.Query().Get("machine")
			// machine=all fans out locally; an isolated hub never forwards quota reads.
			if (r.URL.Path == "/api/quota" || r.URL.Path == "/api/quota/refresh") && (s.isolated || strings.EqualFold(strings.TrimSpace(machine), "all")) {
				machine = ""
			}
		case r.URL.Path == "/api/agents" && r.Method == "POST":
			body, _ = io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
			var b struct {
				Machine string `json:"machine"`
			}
			json.Unmarshal(body, &b)
			machine = b.Machine
			r.Body = io.NopCloser(bytes.NewReader(body))
		case r.URL.Path == "/api/state", strings.HasPrefix(r.URL.Path, "/api/panes/") && strings.HasSuffix(r.URL.Path, "/ask"):
			machine = "" // a dialog's showing is this Hub's, read through its herdr: the one its to-do queue and answers name
		}
		if machine == "" {
			h(w, r)
			return
		}
		if r.URL.Path == "/api/update" && r.Method == http.MethodPost {
			s.updateRemote(w, r, machine)
			return
		}
		r, ok := s.remoteLaunchFor(w, r, machine, body) // a launch there: its sid is the hub's
		if !ok {
			return
		}
		s.forward(w, r, machine, path, body)
	}
}

func (s *Server) forward(w http.ResponseWriter, r *http.Request, machine, path string, body []byte) {
	isUpdate := r.URL.Path == "/api/update"
	start := time.Now()
	if isUpdate {
		log.Printf("remote-update start (machine=%s)", machine)
	}
	client, err := s.herdr.Client(machine)
	if err != nil {
		if isUpdate {
			log.Printf("remote-update failed (machine=%s dur=%s): node offline", machine, time.Since(start).Round(time.Millisecond))
		}
		writeJSON(w, 503, map[string]any{
			"error":   "所选执行机器 " + machine + " 未连上 Hub（可切换机器或检查该机 `calico node`）",
			"code":    "machine_offline",
			"machine": machine,
		})
		return
	}
	if isUpdate && selfUpdateForwardTimeout > 0 {
		var cancel context.CancelFunc
		ctx, c := context.WithTimeout(r.Context(), selfUpdateForwardTimeout)
		cancel = c
		defer cancel()
		r = r.WithContext(ctx)
	}
	rp := &httputil.ReverseProxy{
		Transport:     client.Transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", "node"
			pr.Out.URL.Path, pr.Out.URL.RawPath = path, ""
			q := pr.In.URL.Query()
			q.Del("machine")
			pr.Out.URL.RawQuery = q.Encode()
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("Cookie")
			if body != nil {
				pr.Out.Body = io.NopCloser(bytes.NewReader(body))
				pr.Out.ContentLength = int64(len(body))
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			// The node keeps its own pane ids; 上班喵 here reads the hub's, machine included.
			if target := r.PathValue("target"); target != "" && strings.HasSuffix(r.URL.Path, "/prompt") && resp.StatusCode == http.StatusOK {
				s.seen.noteSent(target, start)
				s.noteWent(target)
			}
			if r.URL.Path == "/api/file" && r.URL.Query().Get("download") != "1" && r.URL.Query().Get("as") == "html" && resp.StatusCode == http.StatusOK && isHTMLPath(r.URL.Query().Get("path")) {
				setHTMLSandboxHeaders(resp.Header)
				return nil
			}
			if r.URL.Path == "/api/file" && resp.StatusCode == http.StatusOK && isInlineImage(r.URL.Query()) {
				// Older nodes return an attachment, empty and marked binary above the limit.
				switch resp.Header.Get("X-File-Kind") {
				case "image":
					setInlineImageHeaders(resp.Header, r.URL.Query())
				case "binary":
					if size, err := strconv.ParseInt(resp.Header.Get("X-File-Size"), 10, 64); err == nil && size > fileImageMax {
						return errInlineImageTooLarge
					}
				}
				return nil
			}
			if r.URL.Path == "/api/file" && r.URL.Query().Get("download") != "1" && r.URL.Query().Get("as") == "video" && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent) {
				if ct, ok := videoMIME(r.URL.Query().Get("path")); ok && (resp.Header.Get("X-File-Kind") == "video" || strings.HasPrefix(resp.Header.Get("Content-Type"), "video/")) {
					setVideoHeaders(resp.Header, ct)
					return nil
				}
			}
			if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
				if isUpdate && resp.StatusCode != http.StatusOK {
					raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
					resp.Body.Close()
					msg := strings.TrimSpace(string(raw))
					if msg == "" {
						msg = resp.Status
					}
					log.Printf("remote-update failed (machine=%s status=%d dur=%s): %s", machine, resp.StatusCode, time.Since(start).Round(time.Millisecond), sanitizeUpdateErr(msg))
					jb, _ := json.Marshal(map[string]any{"error": "节点 " + machine + " 返回异常：" + sanitizeUpdateErr(msg)})
					resp.Body = io.NopCloser(bytes.NewReader(jb))
					resp.ContentLength = int64(len(jb))
					resp.Header.Set("Content-Type", "application/json; charset=utf-8")
					resp.Header.Set("Content-Length", strconv.Itoa(len(jb)))
				}
				return nil
			}
			b, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				return err
			}
			if isUpdate {
				dur := time.Since(start).Round(time.Millisecond)
				var res struct {
					OK      bool   `json:"ok"`
					From    string `json:"from"`
					Version string `json:"version"`
					Latest  bool   `json:"latest"`
					Error   string `json:"error"`
				}
				_ = json.Unmarshal(b, &res)
				if resp.StatusCode == http.StatusOK {
					log.Printf("remote-update ok (machine=%s from=%s version=%s latest=%v dur=%s)", machine, res.From, res.Version, res.Latest, dur)
				} else {
					log.Printf("remote-update failed (machine=%s status=%d dur=%s): %s", machine, resp.StatusCode, dur, sanitizeUpdateErr(res.Error))
				}
			}
			b = s.answerRemoteLaunch(r, resp.StatusCode, suffixIDs(b, machine))
			resp.Body = io.NopCloser(bytes.NewReader(b))
			resp.ContentLength = int64(len(b))
			resp.Header.Set("Content-Length", strconv.Itoa(len(b)))
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if err == errInlineImageTooLarge {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": err.Error()})
				return
			}
			if isUpdate {
				dur := time.Since(start).Round(time.Millisecond)
				log.Printf("remote-update failed (machine=%s dur=%s): %s", machine, dur, sanitizeUpdateErr(err.Error()))
				msg := "转发到 " + machine + " 失败：" + sanitizeUpdateErr(err.Error())
				switch {
				case isTimeoutErr(err):
					msg = "转发到 " + machine + " 更新超时：节点未在规定时间内返回，可能下载较慢或网络卡顿，请稍后刷新查看版本"
				case isConnResetOrEOF(err):
					msg = "转发到 " + machine + " 时连接中断：节点可能正在重启或暂时掉线，请稍候刷新查看版本；若未升级可重试"
				}
				writeJSON(w, 502, map[string]any{"error": msg})
				return
			}
			writeJSON(w, 502, map[string]any{"error": "转发到 " + machine + " 失败：" + err.Error()})
		},
	}
	opSending(r.Context()) // a command's message goes to its node: only the node's answer tells what came of it
	rp.ServeHTTP(w, r)
}

// ---------------------------------------------------------------- devices and pairing

// A Device is something allowed in: a phone or browser (cookie) or a computer
// running `calico node` (bearer token, may also use the CLI).
type Device struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // "browser" | "machine"
	Name string `json:"name"`
	// Alias is the human-chosen display name for a browser/phone device.
	// Empty means the default UA/device-derived Name is shown. Computer
	// aliases live in Herdr.aliases (keyed by the same stable id).
	Alias     string    `json:"alias,omitempty"`
	OS        string    `json:"os,omitempty"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`
}

const nodeLocalUIOS = "node-local-ui"

func (d *Device) isNodeLocalUI() bool {
	return d != nil && d.Kind == "browser" && d.OS == nodeLocalUIOS
}

func isOwnerIdentity(master bool, d *Device) bool {
	return master || (d != nil && d.Kind == "browser")
}

const (
	pairCodeTTL        = 10 * time.Minute
	pairCodeRetainTTL  = 24 * time.Hour
	pairCodeMaxHistory = 512
)

var pairFailDelay = 500 * time.Millisecond

type pairCode struct {
	kind    string
	expires time.Time
	usedAt  time.Time
}

type Auth struct {
	db      *sql.DB
	master  string
	now     func() time.Time
	loadErr error // non-nil when initial kv['devices'] read/decode failed; blocks save() overwrites

	saveMu  sync.Mutex // serializes SQLite writes (lock order: saveMu before mu)
	mu      sync.Mutex
	devices map[string]*Device // by hash
	codes   map[string]pairCode
	dirty   bool
	// machineIDs holds every machine id ever issued or referenced. Panes,
	// sessions and history keep a machine's id after it is removed, so an id
	// is never handed to another machine, across restarts too.
	machineIDs map[string]bool
	// tunnelMu orders removing a machine against attaching its tunnel, so a
	// tunnel authenticated just before the removal cannot come back after it.
	tunnelMu sync.Mutex
}

var authSaveRetryBackoffs = []time.Duration{
	25 * time.Millisecond,
	75 * time.Millisecond,
	150 * time.Millisecond,
}

func (a *Auth) nowTime() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func newAuth(db *sql.DB, master string) *Auth {
	a := &Auth{db: db, master: master, devices: map[string]*Device{}, codes: map[string]pairCode{}, machineIDs: map[string]bool{}}
	if db == nil {
		return a
	}
	if err := a.loadDevices(); err != nil {
		a.loadErr = err
		log.Printf("load devices failed (writes disabled to prevent overwrite): %v", err)
	}
	a.loadMachineIDs()
	return a
}

// loadDevices reads the paired devices, retrying a busy database briefly. A
// read or decode failure is returned so save never overwrites devices it
// could not see.
func (a *Auth) loadDevices() error {
	var raw string
	var err error
	for attempt := 0; ; attempt++ {
		err = a.db.QueryRow(`SELECT v FROM kv WHERE k='devices'`).Scan(&raw)
		if err == nil || errors.Is(err, sql.ErrNoRows) {
			break
		}
		if attempt >= len(authSaveRetryBackoffs) {
			break
		}
		time.Sleep(authSaveRetryBackoffs[attempt])
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("query devices: %w", err)
	}
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var list []*Device
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return fmt.Errorf("decode devices: %w", err)
	}
	for _, d := range list {
		if d == nil || d.Hash == "" {
			continue
		}
		a.devices[d.Hash] = d
	}
	return nil
}

// machineRefsSQL lists what the hub's data still refers to by machine id,
// including ids issued before they were recorded and since removed: rows are
// (machine id, false) or (pane id ending in @machine, true). The agent maps
// are keyed by pane, machine_aliases by machine id (its values are display
// names), settings.worker_machine holds an id. Damaged stored JSON is skipped
// so it cannot fail the scan.
const machineRefsSQL = `SELECT machine, 0 FROM sessions UNION SELECT machine, 0 FROM session_ids
UNION SELECT machine, 0 FROM worker_runs UNION SELECT machine, 0 FROM project_directories
UNION SELECT machine, 0 FROM project_session_overrides UNION SELECT machine, 0 FROM project_launches
UNION SELECT machine, 0 FROM project_activity_sessions UNION SELECT machine, 0 FROM project_session_deliveries
UNION SELECT machine, 0 FROM project_artifacts
UNION SELECT json_extract(data, '$.machine'), 0 FROM workers WHERE json_valid(data)
UNION SELECT json_extract(v, '$.worker_machine'), 0 FROM kv WHERE k='settings' AND json_valid(v)
UNION SELECT json_extract(value, '$.machine'), 0 FROM json_each((SELECT v FROM kv WHERE k='ended_sessions' AND json_valid(v))) WHERE type='object'
UNION SELECT key, 0 FROM json_each((SELECT v FROM kv WHERE k='machine_aliases' AND json_valid(v)))
UNION SELECT j.key, 1 FROM kv, json_each(CASE WHEN json_valid(kv.v) THEN kv.v END) j
WHERE kv.k IN ('agent_names','agent_born','agent_runs','agent_perms')`

// loadMachineIDs restores the issued machine ids and adds those still held by
// paired devices and stored data; new ones are written on the next save.
func (a *Auth) loadMachineIDs() {
	var raw string
	var ids []string
	if a.db.QueryRow(`SELECT v FROM kv WHERE k='machine_ids'`).Scan(&raw) == nil {
		json.Unmarshal([]byte(raw), &ids)
	}
	for _, id := range ids {
		a.machineIDs[id] = true
	}
	n := len(a.machineIDs)
	for _, d := range a.devices {
		if d.Kind == "machine" {
			a.machineIDs[d.ID] = true
		}
	}
	rows, err := a.db.Query(machineRefsSQL)
	if err != nil {
		log.Printf("load machine ids: %v", err)
	} else {
		for rows.Next() {
			var ref sql.NullString
			var pane bool
			if err := rows.Scan(&ref, &pane); err != nil {
				log.Printf("load machine ids: %v", err)
				continue
			}
			id := ref.String
			if pane {
				id = machineOf(id)
			}
			if id != "" {
				a.machineIDs[id] = true
			}
		}
		if err := rows.Err(); err != nil {
			log.Printf("load machine ids: %v", err)
		}
		rows.Close()
	}
	a.dirty = len(a.machineIDs) > n
}

func hashToken(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:]) }

func randomToken() string {
	b := make([]byte, 24)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// who identifies a token: the master token, a device, or nothing.
func (a *Auth) who(token string) (master bool, d *Device) {
	if token == "" {
		return false, nil
	}
	x, y := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(a.master))
	if subtle.ConstantTimeCompare(x[:], y[:]) == 1 {
		return true, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d = a.devices[hashToken(token)]
	if d == nil {
		return false, nil
	}
	if time.Since(d.LastSeen) > time.Minute {
		d.LastSeen = time.Now()
		a.dirty = true
	}
	cp := *d
	return false, &cp
}

func (a *Auth) pruneCodesLocked(now time.Time) {
	for c, p := range a.codes {
		ref := p.expires
		if !p.usedAt.IsZero() && p.usedAt.After(ref) {
			ref = p.usedAt
		}
		if now.Sub(ref) > pairCodeRetainTTL {
			delete(a.codes, c)
		}
	}
	if len(a.codes) < pairCodeMaxHistory {
		return
	}
	type stale struct {
		code string
		ts   time.Time
	}
	var inactive []stale
	for c, p := range a.codes {
		if !p.usedAt.IsZero() || now.After(p.expires) {
			ts := p.expires
			if !p.usedAt.IsZero() {
				ts = p.usedAt
			}
			inactive = append(inactive, stale{c, ts})
		}
	}
	sort.Slice(inactive, func(i, j int) bool { return inactive[i].ts.Before(inactive[j].ts) })
	for _, it := range inactive {
		if len(a.codes) < pairCodeMaxHistory {
			break
		}
		delete(a.codes, it.code)
	}
}

func (a *Auth) newCode(kind string) (string, time.Time) {
	b := make([]byte, 5)
	rand.Read(b)
	code := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b) // 8 chars
	now := a.nowTime()
	exp := now.Add(pairCodeTTL)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneCodesLocked(now)
	a.codes[code] = pairCode{kind: kind, expires: exp}
	return code, exp
}

// redeem turns a one-time code into a device with its own token.
func (a *Auth) redeem(code, kind, name, osName string) (*Device, string, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	a.mu.Lock()
	defer a.mu.Unlock()
	if code == "" {
		return nil, "", fmt.Errorf("配对码无效，请核对后重试或重新生成")
	}
	p, ok := a.codes[code]
	if !ok {
		return nil, "", fmt.Errorf("配对码无效，请核对后重试或重新生成")
	}
	if !p.usedAt.IsZero() {
		return nil, "", fmt.Errorf("配对码已被使用（每个配对码只能用一次），请重新生成新的配对码")
	}
	now := a.nowTime()
	if now.After(p.expires) {
		return nil, "", fmt.Errorf("配对码已过期，请重新生成新的配对码")
	}
	if p.kind != kind {
		return nil, "", fmt.Errorf("这个配对码不是给%s用的", map[string]string{"browser": "手机或浏览器", "machine": "电脑"}[kind])
	}
	p.usedAt = now
	a.codes[code] = p
	token := randomToken()
	d := &Device{ID: a.uniqueID(kind, name), Kind: kind, Name: name, OS: osName, Hash: hashToken(token), CreatedAt: now, LastSeen: now}
	a.devices[d.Hash] = d
	if kind == "machine" {
		a.machineIDs[d.ID] = true
	}
	a.dirty = true
	return d, token, nil
}

// PairCodeStatus is the lifecycle state of one displayed pairing code. The
// devices page polls it so a code consumed by the install command (or by a
// second browser) is detected immediately and replaced instead of staying on
// screen and being pasted into the login gate.
type PairCodeStatus struct {
	Code    string    `json:"code"`
	Kind    string    `json:"kind,omitempty"`
	State   string    `json:"state"` // active | used | expired | unknown
	Expires time.Time `json:"expires,omitempty"`
}

// pairCodeStatus reports the current state of a code without consuming it.
// Codes are normalized exactly like redeem does (upper-case, trimmed).
func (a *Auth) pairCodeStatus(code string) PairCodeStatus {
	code = strings.ToUpper(strings.TrimSpace(code))
	out := PairCodeStatus{Code: code, State: "unknown"}
	if code == "" {
		return out
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.codes[code]
	if !ok {
		return out
	}
	out.Kind = p.kind
	out.Expires = p.expires
	switch {
	case !p.usedAt.IsZero():
		out.State = "used"
	case a.nowTime().After(p.expires):
		out.State = "expired"
	default:
		out.State = "active"
	}
	return out
}

var slugRe = regexp.MustCompile(`[^a-z0-9-]+`)

func (a *Auth) uniqueID(kind, name string) string {
	base := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(base) > 20 {
		base = base[:20]
	}
	if base == "" {
		base = kind
	}
	taken := map[string]bool{}
	for _, d := range a.devices {
		taken[d.ID] = true
	}
	id := base
	for i := 2; taken[id] || a.machineIDs[id]; i++ {
		id = fmt.Sprintf("%s-%d", base, i)
	}
	return id
}

// knownMachineID reports whether id was ever issued to or held for a machine.
func (a *Auth) knownMachineID(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.machineIDs[id]
}

func (a *Auth) list() []Device {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []Device{}
	for _, d := range a.devices {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (a *Auth) remove(id string) *Device {
	a.mu.Lock()
	defer a.mu.Unlock()
	for h, d := range a.devices {
		if d.ID == id {
			delete(a.devices, h)
			a.dirty = true
			return d
		}
	}
	return nil
}

// get returns a copy of the paired device with the given stable id, or nil.
func (a *Auth) get(id string) *Device {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, d := range a.devices {
		if d.ID == id {
			cp := *d
			return &cp
		}
	}
	return nil
}

// rename sets a paired browser/phone device's custom display alias. An empty
// alias clears it back to the default name. The caller persists via save().
func (a *Auth) rename(id, alias string) *Device {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, d := range a.devices {
		if d.ID == id {
			d.Alias = alias
			a.dirty = true
			cp := *d
			return &cp
		}
	}
	return nil
}

func (a *Auth) rollbackRedeem(hash, code string, usedAt time.Time) {
	code = strings.ToUpper(strings.TrimSpace(code))
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.devices, hash)
	if code != "" {
		if p, ok := a.codes[code]; ok && p.usedAt.Equal(usedAt) {
			p.usedAt = time.Time{}
			a.codes[code] = p
		}
	}
}

func (a *Auth) restoreDevice(d *Device) {
	if d == nil || d.Hash == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.devices[d.Hash] = d
}

func (a *Auth) restoreAlias(id, prevAlias string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, d := range a.devices {
		if d.ID == id {
			d.Alias = prevAlias
			return
		}
	}
}

var errAuthPersist = errors.New("failed to persist auth devices")

func (a *Auth) redeemAndSave(code, kind, name, osName string) (*Device, string, error) {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	d, token, err := a.redeem(code, kind, name, osName)
	if err != nil {
		return nil, "", err
	}
	if err := a.saveLocked(); err != nil {
		a.rollbackRedeem(d.Hash, code, d.CreatedAt)
		return nil, "", fmt.Errorf("%w: %v", errAuthPersist, err)
	}
	return d, token, nil
}

func (a *Auth) removeAndSave(id string) (*Device, error) {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	d := a.remove(id)
	if d == nil {
		return nil, nil
	}
	if err := a.saveLocked(); err != nil {
		a.restoreDevice(d)
		return nil, fmt.Errorf("%w: %v", errAuthPersist, err)
	}
	return d, nil
}

func (a *Auth) save() error {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	return a.saveLocked()
}

func (a *Auth) saveLocked() error {
	a.mu.Lock()
	if a.loadErr != nil {
		err := fmt.Errorf("refusing to overwrite devices after load failure: %w", a.loadErr)
		a.mu.Unlock()
		log.Printf("save devices: %v", err)
		return err
	}
	if !a.dirty {
		a.mu.Unlock()
		return nil
	}
	// Deep-copy Device values under a.mu so concurrent who()/rename() updates
	// never race with json.Marshal, and hold saveMu across the DB write so an
	// older snapshot can never overwrite a newer device list.
	list := make([]Device, 0, len(a.devices))
	for _, d := range a.devices {
		list = append(list, *d)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	ids := slices.Sorted(maps.Keys(a.machineIDs))
	a.dirty = false
	a.mu.Unlock()
	if a.db == nil {
		return nil
	}
	b, err := json.Marshal(list)
	if err != nil {
		a.mu.Lock()
		a.dirty = true
		a.mu.Unlock()
		log.Printf("marshal devices: %v", err)
		return err
	}
	idb, _ := json.Marshal(ids)
	// One statement: the issued ids are never stored behind the device list.
	var lastErr error
	for attempt := 0; ; attempt++ {
		_, err := a.db.Exec(`INSERT INTO kv(k,v) VALUES('devices',?),('machine_ids',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(b), string(idb))
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt >= len(authSaveRetryBackoffs) {
			break
		}
		time.Sleep(authSaveRetryBackoffs[attempt])
	}
	a.mu.Lock()
	a.dirty = true
	a.mu.Unlock()
	log.Printf("save devices: %v", lastErr)
	return lastErr
}

// ---------------------------------------------------------------- addresses

type lanIface struct {
	Name  string
	Flags net.Flags
	IPs   []net.IP
}

func systemLanIfaces() []lanIface {
	ifs, _ := net.Interfaces()
	out := make([]lanIface, 0, len(ifs))
	for _, ifc := range ifs {
		addrs, _ := ifc.Addrs()
		ips := make([]net.IP, 0, len(addrs))
		for _, a := range addrs {
			switch v := a.(type) {
			case *net.IPNet:
				ips = append(ips, v.IP)
			case *net.IPAddr:
				ips = append(ips, v.IP)
			}
		}
		out = append(out, lanIface{Name: ifc.Name, Flags: ifc.Flags, IPs: ips})
	}
	return out
}

// lanAddresses lists the URLs other devices can try, best first: addresses
// given with -url, then IPv4 (10/8, 192.168/16, 172.16/12, 100.64/10,
// other global unicast), then IPv6 (global unicast, ULA), then loopback.
func lanAddresses(port int, extra []string) []string {
	return lanAddressesFrom(port, extra, systemLanIfaces())
}

func lanAddressesFrom(port int, extra []string, ifaces []lanIface) []string {
	return lanAddressesFiltered(port, extra, ifaces, true)
}

func lanAddressesFiltered(port int, extra []string, ifaces []lanIface, includeIPv6 bool) []string {
	var out []string
	seen := map[string]bool{}
	add := func(u string) {
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	for _, e := range extra {
		if e = strings.TrimRight(strings.TrimSpace(e), "/"); e != "" {
			add(e)
		}
	}
	type cand struct {
		ip   net.IP
		rank int
	}
	var cs []cand
	hasV4, hasV6 := false, false
	hasLoopbackV4, hasLoopbackV6 := false, false
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || virtualIf(ifc.Name) {
			continue
		}
		if ifc.Flags&net.FlagLoopback != 0 {
			for _, raw := range ifc.IPs {
				if raw == nil || !raw.IsLoopback() {
					continue
				}
				if raw.To4() != nil {
					hasLoopbackV4 = true
				} else if includeIPv6 && raw.To16() != nil {
					hasLoopbackV6 = true
				}
			}
			continue
		}
		for _, raw := range ifc.IPs {
			if raw == nil || !raw.IsGlobalUnicast() {
				continue
			}
			if ip4 := raw.To4(); ip4 != nil {
				if ip4[0] == 0 || (ip4[0] == 198 && ip4[1]&0xfe == 18) {
					continue
				}
				hasV4 = true
				// Company networks are usually 10/8; home Wi-Fi 192.168/16;
				// 172.16/12 is often a local or container network.
				rank := 4
				switch {
				case ip4[0] == 10:
					rank = 0
				case ip4[0] == 192 && ip4[1] == 168:
					rank = 1
				case ip4[0] == 172 && ip4[1]&0xf0 == 16:
					rank = 2
				case ip4[0] == 100 && ip4[1]&0xc0 == 64:
					rank = 3
				}
				cs = append(cs, cand{ip4, rank})
				continue
			}
			if includeIPv6 {
				if ip16 := raw.To16(); ip16 != nil {
					hasV6 = true
					rank := 5
					if ip16.IsPrivate() { // ULA fc00::/7
						rank = 6
					}
					cs = append(cs, cand{ip16, rank})
				}
			}
		}
	}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].rank < cs[j].rank })
	portStr := strconv.Itoa(port)
	for _, c := range cs {
		add("http://" + net.JoinHostPort(c.ip.String(), portStr))
	}
	if includeIPv6 && !hasV4 && !hasLoopbackV4 && (hasV6 || hasLoopbackV6) {
		add("http://" + net.JoinHostPort("::1", portStr))
	} else {
		add("http://" + net.JoinHostPort("127.0.0.1", portStr))
	}
	return out
}

func splitHost(hostport string) string {
	hostport = strings.TrimSpace(hostport)
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return host
	}
	return strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
}

func canonicalIP(host string) string {
	h := strings.TrimSpace(host)
	if i := strings.IndexByte(h, '%'); i >= 0 {
		h = h[:i]
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.String()
	}
	return host
}

func isLoopbackHost(hostport string) bool {
	h := splitHost(hostport)
	if strings.EqualFold(h, "localhost") {
		return true
	}
	if i := strings.IndexByte(h, '%'); i >= 0 {
		h = h[:i]
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func isLocalUIURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Host == "" || u.Port() == "" {
		return false
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return isLoopbackHost(u.Host)
}

func normalizeBaseURL(raw string) string {
	a := strings.TrimRight(strings.TrimSpace(raw), "/")
	if a == "" || strings.Contains(a, "://") {
		return a
	}
	if ip := net.ParseIP(a); ip != nil && ip.To4() == nil {
		return "http://[" + a + "]"
	}
	return "http://" + a
}

func hasIPv4Loopback() bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return true
	}
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip != nil && ip.To4() != nil && ip.IsLoopback() {
			return true
		}
	}
	return false
}

func formatTCPHostPort(a *net.TCPAddr) string {
	host := a.IP.String()
	if a.Zone != "" {
		host += "%" + a.Zone
	}
	return net.JoinHostPort(host, strconv.Itoa(a.Port))
}

func localDialAddr(bound *net.TCPAddr, ipv4Loopback func() bool) string {
	if bound == nil {
		return ""
	}
	portStr := strconv.Itoa(bound.Port)
	if bound.IP != nil && !bound.IP.IsUnspecified() {
		return formatTCPHostPort(bound)
	}
	if bound.IP != nil && bound.IP.To4() != nil {
		return net.JoinHostPort("127.0.0.1", portStr)
	}
	if ipv4Loopback == nil {
		ipv4Loopback = hasIPv4Loopback
	}
	if ipv4Loopback() {
		return net.JoinHostPort("127.0.0.1", portStr)
	}
	return net.JoinHostPort("::1", portStr)
}

// ---------------------------------------------------------------- hub endpoints

func (s *Server) hubRoutes(mux *http.ServeMux) {
	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.auth(h)) }
	mux.HandleFunc("POST /api/pair", s.pair)
	mux.HandleFunc("GET /api/node/connect", s.nodeConnect)
	mux.HandleFunc("POST /api/node/local-session", s.nodeLocalSession)
	api("POST /api/pair/new", s.pairNew)
	api("GET /api/pair/status", s.pairStatus)
	api("GET /api/local-app", s.localApp)
	api("GET /api/qr", s.qr)
	api("GET /api/devices", s.listDevices)
	api("GET /api/version", s.getVersion)
	api("POST /api/update/cancel", s.cancelUpdate)
	api("GET /api/history", s.listHistory)
	api("POST /api/history/{id}/delete", s.deleteHistory)
	api("POST /api/devices/{id}/delete", s.deleteDevice)
	api("POST /api/devices/{id}/rename", s.renameDevice)
	api("POST /api/machine/rename", s.renameMachine)
	api("GET /api/hubs", s.getHubs)
	api("POST /api/hubs", s.setHubs)
	api("POST /api/hubs/register", s.registerHub)
}

func (s *Server) detectedLanIfaces() []lanIface {
	if s != nil && s.lanIfaces != nil {
		return s.lanIfaces()
	}
	return systemLanIfaces()
}

func (s *Server) addresses(r *http.Request) []string {
	var list []string
	switch {
	case s.listenIP != nil && !s.listenIP.IsUnspecified():
		// Bound to a specific IP (e.g. 127.0.0.1:7788, 10.1.2.3:7788, or
		// [2001:db8::1]:7788): advertise explicit -url plus only that bound
		// endpoint so unreachable NIC addresses (including IPv6 on an
		// IPv4-bound socket) are never added.
		seen := map[string]bool{}
		add := func(u string) {
			if u = strings.TrimRight(strings.TrimSpace(u), "/"); u != "" && !seen[u] {
				seen[u] = true
				list = append(list, u)
			}
		}
		for _, e := range s.publicURLs {
			add(e)
		}
		if s.port > 0 {
			add("http://" + net.JoinHostPort(s.listenIP.String(), strconv.Itoa(s.port)))
		}
	case s.listenIP != nil && s.listenIP.IsUnspecified() && s.listenIP.To4() != nil:
		// Socket bound strictly to IPv4 wildcard (AF_INET 0.0.0.0): scan IPv4 only.
		list = lanAddressesFiltered(s.port, s.publicURLs, s.detectedLanIfaces(), false)
	default:
		// Dual-stack wildcard (:: or unset in tests): scan both IPv4 and routable IPv6.
		list = lanAddressesFiltered(s.port, s.publicURLs, s.detectedLanIfaces(), true)
	}
	// The address this browser already uses works for it; keep it visible.
	if r != nil && r.Host != "" {
		cur := "http://" + r.Host
		if s.requestIsHTTPS(r) {
			cur = "https://" + r.Host
		}
		found := false
		for _, a := range list {
			if a == cur {
				found = true
			}
		}
		if !found && !isLoopbackHost(r.Host) {
			list = append([]string{cur}, list...)
		}
	}
	return list
}

func (s *Server) pairNew(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind string `json:"kind"`
	}
	decode(w, r, &body)
	if body.Kind != "machine" {
		body.Kind = "browser"
	}
	code, exp := s.auths.newCode(body.Kind)
	writeJSON(w, 200, map[string]any{"code": code, "expires": exp, "kind": body.Kind, "addresses": s.addresses(r)})
}

// pairStatus lets the authenticated devices page check whether the code it is
// showing has already been consumed (e.g. by the node install command) or
// expired, so it can rotate to a fresh code without a manual page reload.
func (s *Server) pairStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" || len(code) > 32 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad code"})
		return
	}
	writeJSON(w, http.StatusOK, s.auths.pairCodeStatus(code))
}

// nodeLocalSession exchanges a paired node's machine identity for a browser
// session token. The node's loopback UI proxy calls it server-to-server and
// seeds the cookie of the browser the installer auto-opens at
// 127.0.0.1:17788, so that page lands in the main UI instead of asking for a
// second pairing code. The route is self-authenticating: only a live machine
// device token is accepted. The returned token is an ordinary browser device
// credential; the node persists and reuses it, so one node install keeps one
// browser device.
func (s *Server) nodeLocalSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	_, d := s.identity(r)
	if d == nil || d.Kind != "machine" {
		w.Header().Set("X-Calico-Auth", "required")
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "node identity required"})
		return
	}
	var body struct {
		UIToken string `json:"ui_token"`
	}
	// Body is optional; a missing/garbage body simply mints a fresh session.
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
	}
	if t := strings.TrimSpace(body.UIToken); t != "" {
		if _, bd := s.auths.who(t); bd.isNodeLocalUI() {
			writeJSON(w, http.StatusOK, map[string]any{"token": t, "cookie_name": s.cookieName()})
			return
		}
	}
	token := randomToken()
	now := s.auths.nowTime()
	name := d.Name + " · 本机界面"
	if rn := []rune(name); len(rn) > 40 {
		name = string(rn[:40])
	}
	s.auths.saveMu.Lock()
	s.auths.mu.Lock()
	dev := &Device{
		ID:        s.auths.uniqueID("browser", "local-ui-"+d.ID),
		Kind:      "browser",
		Name:      name,
		OS:        nodeLocalUIOS,
		Hash:      hashToken(token),
		CreatedAt: now,
		LastSeen:  now,
	}
	s.auths.devices[dev.Hash] = dev
	s.auths.dirty = true
	s.auths.mu.Unlock()
	err := s.auths.saveLocked()
	if err != nil {
		s.auths.rollbackRedeem(dev.Hash, "", time.Time{})
	}
	s.auths.saveMu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "failed to persist session device"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "id": dev.ID, "cookie_name": s.cookieName()})
}

func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var body struct {
		Code string `json:"code"`
		Kind string `json:"kind"`
		Name string `json:"name"`
		OS   string `json:"os"`
		// Another hub's page keeps the token itself: it can't use our cookie.
		WantToken bool `json:"want_token"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Kind != "machine" {
		body.Kind = "browser"
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = map[string]string{"browser": "浏览器", "machine": "电脑"}[body.Kind]
	}
	if len([]rune(name)) > 40 {
		name = string([]rune(name)[:40])
	}
	d, token, err := s.auths.redeemAndSave(body.Code, body.Kind, name, body.OS)
	if err != nil {
		if errors.Is(err, errAuthPersist) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "failed to persist paired device"})
			return
		}
		if pairFailDelay > 0 {
			time.Sleep(pairFailDelay)
		}
		w.Header().Set("X-Calico-Auth", "invalid")
		writeJSON(w, 401, map[string]any{"error": err.Error()})
		return
	}
	resp := map[string]any{"ok": true, "id": d.ID, "token": token}
	if d.Kind == "browser" && !body.WantToken {
		s.setTokenCookie(w, r, token)
		if redir := s.resolveDefaultWebPluginRedirect(r.Context()); redir != "" {
			resp["redirect"] = redir
		}
	}
	writeJSON(w, 200, resp)
}

func forwardedProto(r *http.Request) string {
	if r == nil {
		return ""
	}
	if xfp := firstForwardedToken(r.Header.Get("X-Forwarded-Proto")); xfp == "http" || xfp == "https" {
		return xfp
	}
	if xfs := firstForwardedToken(r.Header.Get("X-Forwarded-Scheme")); xfs == "http" || xfs == "https" {
		return xfs
	}
	if fwd := strings.TrimSpace(r.Header.Get("Forwarded")); fwd != "" {
		firstEntry, _, _ := strings.Cut(fwd, ",")
		for _, part := range strings.Split(firstEntry, ";") {
			k, v, ok := strings.Cut(part, "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(k), "proto") {
				continue
			}
			v = strings.ToLower(strings.Trim(strings.TrimSpace(v), `"`))
			if v == "http" || v == "https" {
				return v
			}
		}
	}
	return ""
}

func isTrustedProxyRemoteAddr(remoteAddr string) bool {
	ip := net.ParseIP(canonicalIP(splitHost(remoteAddr)))
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return true
	}
	// RFC 6598 CGNAT (100.64.0.0/10), common for mesh VPNs and VPC proxies.
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return true
	}
	return false
}

func (s *Server) hasHTTPSPublicURL(reqHost string) bool {
	if s == nil || len(s.publicURLs) == 0 {
		return false
	}
	rHost, rPort := canonicalHostPort(reqHost, "https")
	if rHost == "" {
		return false
	}
	for _, raw := range s.publicURLs {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
			continue
		}
		uHost, uPort := canonicalHostPort(u.Host, "https")
		if uHost == rHost && uPort == rPort {
			return true
		}
	}
	return false
}

// requestIsHTTPS reports whether the client reached Calico over HTTPS, either
// directly (r.TLS != nil) or via a trusted reverse proxy signaling HTTPS.
// Direct plain-HTTP LAN/loopback access always stays false so cookies persist.
func (s *Server) requestIsHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if forwardedProto(r) != "https" {
		return false
	}
	// Never set Secure=true when the browser explicitly reports a same-host
	// plain-HTTP Origin (protects against misconfigured intermediate headers).
	if orig := strings.TrimSpace(r.Header.Get("Origin")); orig != "" {
		if u, err := url.Parse(orig); err == nil && strings.EqualFold(u.Scheme, "http") {
			oHost, oPort := canonicalHostPort(u.Host, "http")
			rHost, rPort := canonicalHostPort(r.Host, "http")
			if oHost != "" && oHost == rHost && oPort == rPort {
				return false
			}
		}
	}
	if isTrustedProxyRemoteAddr(r.RemoteAddr) {
		return true
	}
	return s != nil && s.hasHTTPSPublicURL(r.Host)
}

func (s *Server) setTokenCookie(w http.ResponseWriter, r *http.Request, token string) {
	const maxAge = 365 * 24 * 3600
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: maxAge, Expires: time.Now().Add(maxAge * time.Second), Secure: s.requestIsHTTPS(r),
	})
}

func (s *Server) qr(w http.ResponseWriter, r *http.Request) {
	text := r.URL.Query().Get("text")
	if text == "" || len(text) > 1024 {
		http.Error(w, "bad text", 400)
		return
	}
	level := qrcode.Medium
	if len(text) > 180 {
		level = qrcode.Low
	}
	png, err := qrcode.Encode(text, level, 512)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=600")
	w.Write(png)
}

func (s *Server) listDevices(w http.ResponseWriter, r *http.Request) {
	machines := map[string]Machine{}
	for _, m := range s.herdr.Machines() {
		machines[m.ID] = m
	}
	type view struct {
		Device
		Online       bool     `json:"online"`
		Current      bool     `json:"current"`
		Home         string   `json:"home,omitempty"`
		Version      string   `json:"version,omitempty"`
		HerdrVersion string   `json:"herdr_version,omitempty"`
		Agents       []string `json:"agents"`
		PluginAgents []string `json:"plugin_agents,omitempty"`
	}
	_, me := s.identity(r)
	out := []view{}
	for _, d := range s.auths.list() {
		v := view{Device: d}
		v.Hash = ""
		if d.Kind == "machine" {
			// Computer aliases live in the fleet store keyed by the stable
			// pairing id, so they render even while the node is offline.
			v.Alias = s.herdr.MachineAlias(d.ID)
			if m, ok := machines[d.ID]; ok {
				v.Online, v.Home, v.Version, v.HerdrVersion, v.Agents, v.PluginAgents = m.Online, m.Home, m.Version, m.HerdrVersion, m.Agents, m.PluginAgents
			}
		}
		v.Current = me != nil && me.ID == d.ID
		out = append(out, v)
	}
	local := s.herdr.Machines()[0]
	_, herdrErr := s.herdr.local.conn.call(r.Context(), "workspace.list", nil)
	resp := map[string]any{
		"devices": out,
		"hub": map[string]any{
			"name":              local.Name,
			"alias":             s.herdr.MachineAlias(""),
			"home":              local.Home,
			"herdr":             herdrErr == nil,
			"herdr_version":     localHerdrVersion(local.Home),
			"min_herdr_version": minHerdrVersion,
			"version":           version,
			"agents":            localAgents(local.Home, true),
			"plugin_agents":     localPluginAgentIDs(s.calicoDataDir(), local.Home),
		},
		"addresses": s.addresses(r),
		"latest":    latestVersion(true),
	}
	if s.sup != nil && !s.node {
		resp["auto_update"] = s.sup.autoUpdateEnabled()
		if pu := s.sup.pendingUpdateView(); pu != nil {
			resp["pending_update"] = pu
		}
		if ue := s.sup.lastUpdateErrorView(); ue != nil {
			resp["update_error"] = ue
		}
	}
	writeJSON(w, 200, resp)
}

func (s *Server) deleteDevice(w http.ResponseWriter, r *http.Request) {
	s.auths.tunnelMu.Lock()
	d, err := s.auths.removeAndSave(r.PathValue("id"))
	if err == nil && d != nil && d.Kind == "machine" {
		s.herdr.detach(d.ID, nil)
	}
	s.auths.tunnelMu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "failed to persist device removal"})
		return
	}
	if d == nil {
		writeJSON(w, 404, map[string]any{"error": "not found"})
		return
	}
	if d.Kind == "machine" {
		s.herdr.SetMachineAlias(d.ID, "")
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// nodeConnect upgrades a computer's connection into a multiplexed tunnel.
// The hub opens streams on it: "herdr" reaches that computer's herdr socket,
// "http" its node API (chat, screens, directories, launching).
func (s *Server) nodeConnect(w http.ResponseWriter, r *http.Request) {
	_, d := s.identity(r)
	if d == nil || d.Kind != "machine" {
		w.Header().Set("X-Calico-Auth", "required")
		writeJSON(w, 401, map[string]any{"error": "unauthorized"})
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "calico-node") {
		writeJSON(w, 400, map[string]any{"error": "upgrade required"})
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		writeJSON(w, 500, map[string]any{"error": "no hijack"})
		return
	}
	conn, buf, err := hj.Hijack()
	if err != nil {
		return
	}
	buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: calico-node\r\nConnection: Upgrade\r\n\r\n")
	if err := buf.Flush(); err != nil {
		conn.Close()
		return
	}
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.KeepAliveInterval = 15 * time.Second
	sess, err := yamux.Client(&bufConn{Conn: conn, r: buf.Reader}, cfg)
	if err != nil {
		conn.Close()
		return
	}
	open := func() (net.Conn, error) { return sess.Open() }
	httpDial := streamDialer(open, "http")
	m := &Machine{
		ID: d.ID, Name: d.Name, OS: r.Header.Get("X-Calico-OS"), Home: r.Header.Get("X-Calico-Home"),
		Bin: r.Header.Get("X-Calico-Bin"), Version: r.Header.Get("X-Calico-Version"),
		HerdrVersion: parseHerdrVersion(r.Header.Get("X-Calico-Herdr-Version")),
		Agents:       parseAgentsHeader(r.Header.Get("X-Calico-Agents")), PluginAgents: parsePluginAgentsHeader(r.Header.Get("X-Calico-Agent-Plugins")),
		LaunchPerm: r.Header.Get("X-Calico-Launch-Permission") == launchPermsVersion,
		Online:     true, Since: time.Now(),
		relayUpdate: r.Header.Get("X-Calico-Relay-Update") == "1",
		conn:        &herdrConn{dial: streamDialer(open, "herdr")},
		client: &http.Client{Transport: &http.Transport{
			DialContext:           func(ctx context.Context, _, _ string) (net.Conn, error) { return httpDial(ctx) },
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 0,
			ExpectContinueTimeout: 1 * time.Second,
		}},
		close: func() { sess.Close() },
	}
	if n := strings.TrimSpace(r.Header.Get("X-Calico-Name")); n != "" {
		m.Name = n
	}
	m.ip = canonicalIP(splitHost(r.RemoteAddr))
	if u := r.Header.Get("X-Calico-UI"); isLocalUIURL(u) {
		m.ui = u
	}
	s.auths.tunnelMu.Lock()
	paired := s.auths.get(d.ID) != nil
	if paired {
		s.herdr.attach(m)
	}
	s.auths.tunnelMu.Unlock()
	if !paired { // removed while this tunnel was being set up
		sess.Close()
		return
	}
	go s.syncRemoteMachineSessions(m.ID)
	log.Printf("node %s (%s) connected from %s", m.ID, m.Name, r.RemoteAddr)
	<-sess.CloseChan()
	s.herdr.detach(m.ID, m)
	log.Printf("node %s disconnected", m.ID)
}

// bufConn reads through the bufio.Reader that may already hold tunnel bytes.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (s *Server) whoToken(tok string) (bool, *Device) {
	if tok == "" {
		return false, nil
	}
	if s.auths == nil {
		x, y := sha256.Sum256([]byte(tok)), sha256.Sum256([]byte(s.token))
		return subtle.ConstantTimeCompare(x[:], y[:]) == 1, nil
	}
	return s.auths.who(tok)
}

// identityWithToken tries every credential carried on r in priority order:
// 1) this hub's scoped cookie (calico_token_<hash>)
// 2) legacy unscoped cookie (calico_token) for smooth upgrade
// 3) Authorization: Bearer <token>
// 4) SSE ?access_token=<token> (GET text/event-stream only)
// An empty, stale, or foreign-hub cookie never masks a valid later candidate.
func (s *Server) identityWithToken(r *http.Request) (master bool, d *Device, tok string, fromCookie bool) {
	try := func(candidate string, isCookie bool) bool {
		if candidate == "" {
			return false
		}
		m, dev := s.whoToken(candidate)
		if m || dev != nil {
			master, d, tok, fromCookie = m, dev, candidate, isCookie
			return true
		}
		return false
	}
	cn := s.cookieName()
	for _, c := range r.Cookies() {
		if c.Name == cn && try(c.Value, true) {
			return
		}
	}
	if cn != cookieName {
		for _, c := range r.Cookies() {
			if c.Name == cookieName && try(c.Value, true) {
				return
			}
		}
	}
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		if try(strings.TrimSpace(strings.TrimPrefix(h, "Bearer ")), false) {
			return
		}
	}
	if t := r.URL.Query().Get("access_token"); t != "" && r.Method == http.MethodGet &&
		strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		// An EventSource can't set headers; another hub's page passes the
		// token in the URL, for event streams only.
		if try(t, false) {
			return
		}
	}
	return false, nil, "", false
}

// identity reports who made a request: the master token or a paired device.
func (s *Server) identity(r *http.Request) (master bool, d *Device) {
	master, d, _, _ = s.identityWithToken(r)
	return master, d
}

// localCLIMaster: r is the calico CLI on the Hub's own computer: the master
// token in its Authorization header (never a cookie or URL a browser carries)
// over a loopback connection no proxy relayed. For what runs commands here.
func (s *Server) localCLIMaster(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" ||
		!isLoopbackHost(r.RemoteAddr) {
		return false
	}
	master, _ := s.whoToken(strings.TrimSpace(strings.TrimPrefix(h, "Bearer ")))
	return master
}

// pairURL is what a phone opens after scanning.
func pairURL(base, code string) string {
	return strings.TrimRight(base, "/") + "/?pair=" + url.QueryEscape(code)
}

// printQR renders a QR code with half-block characters for a terminal.
func printQR(w io.Writer, text string) {
	q, err := qrcode.New(text, qrcode.Low)
	if err != nil {
		return
	}
	q.DisableBorder = false
	bm := q.Bitmap()
	for y := 0; y < len(bm); y += 2 {
		var b strings.Builder
		b.WriteString("  ")
		for x := 0; x < len(bm[y]); x++ {
			top := bm[y][x]
			bot := y+1 < len(bm) && bm[y+1][x]
			switch {
			case top && bot:
				b.WriteString(" ")
			case top:
				b.WriteString("▄")
			case bot:
				b.WriteString("▀")
			default:
				b.WriteString("█")
			}
		}
		fmt.Fprintln(w, b.String())
	}
}

// virtualIf reports container and VM bridges, whose addresses only make sense
// inside this machine.
func virtualIf(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, p := range []string{
		"docker", "br-", "veth", "virbr", "cni", "flannel", "vmnet", "bridge", "lxc", "podman",
		"vboxnet", "cali", "cilium", "kube", "nerdctl", "weave",
	} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}
