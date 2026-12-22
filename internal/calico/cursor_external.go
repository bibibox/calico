package calico

import (
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Cursor stores conversations in three local locations depending on how the
// user ran Cursor:
//
//   - Interactive Cursor CLI (`cursor-agent` / `agent`): SQLite blob stores at
//     <configDir>/chats/<md5(resolve(cwd))>/<chatId>/store.db (with optional
//     meta.json sidecar in 2026.12+ and optional JSONL transcript mirror under
//     <dataDir>/projects/<slug>/agent-transcripts/<chatId>/<chatId>.jsonl).
//   - Cursor CLI ACP sessions (`cursor-agent acp`, 2026.12+): SQLite blob stores
//     at <configDir>/acp-sessions/<sessionId>/store.db + meta.json.
//   - Cursor IDE (desktop app): JSONL transcripts at
//     <dataDir>/projects/<slug>/agent-transcripts/<composerId>/<composerId>.jsonl
//     with optional metadata enrichment from Cursor's User/globalStorage/state.vscdb
//     (composerHeaders) and User/workspaceStorage/<wsId>/workspace.json.
//
// Cursor CLI sessions (`chats/` and `acp-sessions/`) share the same SQLite blob
// store format and can be taken over into a herdr pane via `calico _bridge cursor
// --resume <id>` (staging `chats/` store.db into `acp-sessions/<id>/` without
// mutating the source). Cursor IDE sessions use IDE-only state that `cursor-agent`
// cannot resume, so they are listed read-only with full transcript viewing.

const (
	appCursor    = "Cursor"
	appCursorCLI = "Cursor CLI"
)

func (s *Server) isRealUserHome() bool {
	if s == nil || s.home == "" {
		return true
	}
	if realHome, err := os.UserHomeDir(); err == nil && realHome != "" {
		return filepath.Clean(s.home) == filepath.Clean(realHome)
	}
	return false
}

// allowEnvPath reports whether an environment-supplied directory path may be
// honored for this Server. Real user servers honor any path; test servers
// pointing at a synthetic temp home only honor paths inside s.home so ambient
// developer env vars cannot leak into isolated tests.
func (s *Server) allowEnvPath(p string) bool {
	if p == "" {
		return false
	}
	if s == nil || s.home == "" || s.isRealUserHome() {
		return true
	}
	cleanP := filepath.Clean(p)
	cleanHome := filepath.Clean(s.home)
	return cleanP == cleanHome || strings.HasPrefix(cleanP, cleanHome+string(filepath.Separator))
}

// cursorConfigDir matches cursor-agent's config root resolution:
// CURSOR_CONFIG_DIR > XDG_CONFIG_HOME/cursor > ~/.cursor (env overrides gated
// to real home or paths inside s.home for test isolation).
func (s *Server) cursorConfigDir() string {
	if d := strings.TrimSpace(os.Getenv("CURSOR_CONFIG_DIR")); s.allowEnvPath(d) {
		return d
	}
	home := ""
	if s != nil {
		home = s.home
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); s.allowEnvPath(xdg) {
		return filepath.Join(xdg, "cursor")
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, ".cursor")
}

// cursorDataDir matches cursor-agent's data root resolution:
// CURSOR_DATA_DIR > ~/.cursor (env override gated to real home or paths inside
// s.home for test isolation).
func (s *Server) cursorDataDir() string {
	if d := strings.TrimSpace(os.Getenv("CURSOR_DATA_DIR")); s.allowEnvPath(d) {
		return d
	}
	home := ""
	if s != nil {
		home = s.home
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, ".cursor")
}

func (s *Server) cursorIDEUserDirs() []string {
	home := ""
	if s != nil {
		home = s.home
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	switch desktopGOOS {
	case "darwin":
		if !cursorIDEScanAllowed(home) {
			return nil
		}
		return []string{filepath.Join(home, "Library", "Application Support", "Cursor", "User")}
	case "linux":
		if !cursorIDEScanAllowed(home) {
			return nil
		}
		dirs := []string{}
		if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); s.allowEnvPath(xdg) {
			dirs = append(dirs, filepath.Join(xdg, "Cursor", "User"))
		}
		def := filepath.Join(home, ".config", "Cursor", "User")
		if len(dirs) == 0 || dirs[0] != def {
			dirs = append(dirs, def)
		}
		return dirs
	case "windows":
		if !cursorIDEScanAllowed(home) {
			return nil
		}
		return []string{filepath.Join(home, "AppData", "Roaming", "Cursor", "User")}
	}
	return nil
}

func cursorWorkspaceHash(cwd string) string {
	if cwd == "" {
		return ""
	}
	clean := filepath.Clean(cwd)
	sum := md5.Sum([]byte(clean))
	return hex.EncodeToString(sum[:])
}

func cursorWorkspaceHashes(cwd string) []string {
	return cursorWorkspaceHashesForHome("", cwd)
}

func cursorWorkspaceHashesForHome(home, cwd string) []string {
	if cwd == "" {
		return nil
	}
	h1 := cursorWorkspaceHash(cwd)
	out := []string{h1}
	if norm := normPathForHome(home, cwd); norm != "" && norm != filepath.Clean(cwd) {
		if h2 := cursorWorkspaceHash(norm); h2 != "" && h2 != h1 {
			out = append(out, h2)
		}
	}
	return out
}

// ---------------------------------------------------------------- process detection

var cursorNonInteractiveSubs = map[string]bool{
	"acp":                         true,
	"ls":                          true,
	"status":                      true,
	"whoami":                      true,
	"login":                       true,
	"logout":                      true,
	"models":                      true,
	"update":                      true,
	"about":                       true,
	"create-chat":                 true,
	"mcp":                         true,
	"plugin":                      true,
	"worker":                      true,
	"help":                        true,
	"persist":                     true,
	"install-shell-integration":   true,
	"uninstall-shell-integration": true,
	"team":                        true,
	"bedrock":                     true,
	"generate-rule":               true,
	"rule":                        true,
}

var cursorNonInteractiveFlags = map[string]bool{
	"-p":            true,
	"--print":       true,
	"-v":            true,
	"--version":     true,
	"-h":            true,
	"--help":        true,
	"--list-models": true,
}

func isCursorAgentScriptArg(a string) bool {
	low := strings.ToLower(a)
	return strings.Contains(low, "/cursor-agent/") || strings.Contains(low, `\cursor-agent\`) || filepath.Base(low) == "cursor-agent"
}

func hasCursorAgentScriptArg(args []string) bool {
	for _, a := range args {
		if isCursorAgentScriptArg(a) {
			return true
		}
	}
	return false
}

var cursorValueFlags = map[string]bool{
	"--api-key":       true,
	"-H":              true,
	"--header":        true,
	"-e":              true,
	"--endpoint":      true,
	"--output-format": true,
	"--mode":          true,
	"--model":         true,
	"--sandbox":       true,
	"--workspace":     true,
	"--add-dir":       true,
	"--plugin-dir":    true,
	"--worktree-base": true,
	"-w":              true,
	"--worktree":      true,
	"--resume":        true,
}

func isCursorNonInteractiveArgs(args []string) bool {
	seenPositional := false
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if cursorNonInteractiveFlags[a] {
			return true
		}
		if cursorValueFlags[a] {
			// Skip the option value token (if present and not another flag).
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		if !seenPositional && isCursorAgentScriptArg(a) {
			continue
		}
		if !seenPositional {
			seenPositional = true
			if cursorNonInteractiveSubs[a] {
				return true
			}
		}
	}
	return false
}

// externalKindOf maps a process to its Calico external agent kind, handling
// Cursor CLI invoked as `cursor-agent`, via its `agent` symlink, or directly
// under `node`/`bun` (including when progName rewrites `node .../index.js` to
// "index"), verified by the cursor-agent script path so generic `agent`/`node`
// processes never match.
func externalKindOf(p *proc) string {
	if p == nil {
		return ""
	}
	name := strings.ToLower(p.name)
	if k := externalKinds[name]; k != "" {
		if k == "cursor" && isCursorNonInteractiveArgs(p.args) {
			return ""
		}
		return k
	}
	base := ""
	if len(p.args) > 0 {
		base = strings.ToLower(strings.TrimPrefix(filepath.Base(p.args[0]), "-"))
	}
	isCursorRunner := name == "agent" || name == "node" || name == "bun" ||
		base == "agent" || base == "node" || base == "bun"
	if isCursorRunner && hasCursorAgentScriptArg(p.args) {
		if isCursorNonInteractiveArgs(p.args) {
			return ""
		}
		return "cursor"
	}
	return ""
}

// cursorResumeArg extracts an explicit `--resume <id>` conversation ID from
// cursor-agent CLI arguments.
func cursorResumeArg(args []string) string {
	for i, a := range args {
		switch {
		case a == "--resume":
			if i+1 < len(args) && conversationRe.MatchString(args[i+1]) {
				return args[i+1]
			}
		case strings.HasPrefix(a, "--resume="):
			if v := strings.TrimPrefix(a, "--resume="); conversationRe.MatchString(v) {
				return v
			}
		}
	}
	return ""
}

// calicoBridgeCursorSession extracts the resumed session ID from a running
// `calico _bridge cursor ... --resume <id>` process inside herdr so its resting
// CLI entry is not duplicated in the sidebar while active.
func calicoBridgeCursorSession(args []string) string {
	for i := 0; i+2 < len(args); i++ {
		if args[i] == "_bridge" && args[i+1] == "cursor" {
			return cursorResumeArg(args[i+2:])
		}
	}
	return ""
}

// activeBridgeCursorSessions returns session IDs of live `calico _bridge cursor`
// panes (including newly started panes launched without `--resume <id>`) by
// reading `<bridgeTranscriptDir("cursor")>/.panes/*.json` and keeping entries
// whose bridge PID is still alive.
func (s *Server) activeBridgeCursorSessions() map[string]bool {
	if s == nil {
		return nil
	}
	dir := s.bridgeTranscriptDir("cursor")
	if dir == "" {
		return nil
	}
	panesDir := filepath.Join(dir, ".panes")
	entries, err := tccPermGuard.readDir(panesDir)
	if err != nil {
		return nil
	}
	var out map[string]bool
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		b, err := tccPermGuard.readFile(filepath.Join(panesDir, ent.Name()))
		if err != nil || len(b) == 0 || len(b) > 64<<10 {
			continue
		}
		var m acpPaneMeta
		if json.Unmarshal(b, &m) != nil || m.SessionID == "" {
			continue
		}
		if m.PID <= 0 || !alive(m.PID) {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[m.SessionID] = true
	}
	return out
}

// ---------------------------------------------------------------- SQLite & protobuf helpers

func sqliteFileURI(path, query string) string {
	esc := strings.NewReplacer("%", "%25", "#", "%23", "?", "%3F").Replace(path)
	return "file:" + esc + "?" + query
}

// openSQLiteReadOnly opens a SQLite database strictly read-only without ever
// creating -shm/-wal files on disk. When a non-empty WAL exists it reads live
// WAL frames via mode=ro; when no WAL exists (cleanly closed WAL DB) it uses
// immutable=1 so SQLite does not fail with SQLITE_CANTOPEN trying to create -shm.
func openSQLiteReadOnly(path string) (*sql.DB, error) {
	if !tccPermGuard.probeFile(path) {
		return nil, os.ErrNotExist
	}
	walInfo, walErr := tccPermGuard.stat(path + "-wal")
	hasWAL := walErr == nil && walInfo.Mode().IsRegular() && walInfo.Size() > 0
	if hasWAL {
		db, err := sql.Open("sqlite", sqliteFileURI(path, "mode=ro&_pragma=busy_timeout(2000)"))
		if err == nil {
			if perr := db.Ping(); perr == nil {
				return db, nil
			}
			db.Close()
		}
	}
	db, err := sql.Open("sqlite", sqliteFileURI(path, "mode=ro&immutable=1"))
	if err != nil {
		return nil, err
	}
	if perr := db.Ping(); perr != nil {
		db.Close()
		return nil, perr
	}
	return db, nil
}

// parseCursorRootBlobIDs decodes the top-level protobuf wire format of a
// Cursor store.db root blob. Field 1 (repeated 32-byte bytes) holds the exact
// ordered SHA-256 blob IDs of the conversation messages; field 26 (varint)
// optionally carries an updatedAt Unix-ms timestamp.
func parseCursorRootBlobIDs(data []byte) (blobIDs []string, updatedAtMs int64) {
	i, n := 0, len(data)
	readVarint := func() (uint64, bool) {
		var v uint64
		var shift uint
		for i < n && shift < 64 {
			b := data[i]
			i++
			v |= uint64(b&0x7f) << shift
			if b&0x80 == 0 {
				return v, true
			}
			shift += 7
		}
		return 0, false
	}
	for i < n {
		tag, ok := readVarint()
		if !ok || tag == 0 {
			break
		}
		fieldNum := tag >> 3
		wireType := tag & 7
		switch wireType {
		case 0: // varint
			val, ok := readVarint()
			if !ok {
				return blobIDs, updatedAtMs
			}
			if fieldNum == 26 && val >= 1_000_000_000_000 && val < 9_999_999_999_999 {
				updatedAtMs = int64(val)
			}
		case 1: // 64-bit
			if i+8 > n {
				return blobIDs, updatedAtMs
			}
			i += 8
		case 2: // length-delimited
			l, ok := readVarint()
			if !ok || l > uint64(n-i) {
				return blobIDs, updatedAtMs
			}
			end := i + int(l)
			if fieldNum == 1 && l == 32 {
				blobIDs = append(blobIDs, hex.EncodeToString(data[i:end]))
			}
			i = end
		case 5: // 32-bit
			if i+4 > n {
				return blobIDs, updatedAtMs
			}
			i += 4
		default:
			return blobIDs, updatedAtMs
		}
	}
	return blobIDs, updatedAtMs
}

// ---------------------------------------------------------------- text & marker helpers

var (
	cursorUserQueryRe = regexp.MustCompile(`(?s)<user_query>\s*(.*?)\s*</user_query>`)
	cursorTimestampRe = regexp.MustCompile(`(?s)^\s*<timestamp>.*?</timestamp>\s*`)
	cursorWsPathRe    = regexp.MustCompile(`(?m)^Workspace Path:\s*(.+?)\s*$`)
	cursorExitCodeRe  = regexp.MustCompile(`(?m)^Exit code:\s*(-?\d+)\b`)
)

func cursorCommandOutputFailed(out string) bool {
	for _, m := range cursorExitCodeRe.FindAllStringSubmatch(out, -1) {
		if code, err := strconv.Atoi(m[1]); err == nil && code != 0 {
			return true
		}
	}
	return false
}

func isCursorUserInfoBlob(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(text), "<user_info>")
}

func extractCursorWorkspacePath(text string) string {
	m := cursorWsPathRe.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	p := strings.TrimSpace(m[1])
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return ""
}

func cleanCursorUserText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || isCursorUserInfoBlob(s) {
		return ""
	}
	if m := cursorUserQueryRe.FindStringSubmatch(s); m != nil {
		return strings.TrimSpace(m[1])
	}
	s = strings.TrimSpace(cursorTimestampRe.ReplaceAllString(s, ""))
	return s
}

func isCursorGenericTitle(title string) bool {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "", "new agent", "new chat":
		return true
	}
	return false
}

// calicoTextMarked reports whether decoded prompt text contains any Calico
// router/worker ownership markers.
func calicoTextMarked(s string) bool {
	if s == "" {
		return false
	}
	if calicoSession(s) {
		return true
	}
	for _, marker := range calicoTranscriptMarkers {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return calicoFollowBatchRe.MatchString(s)
}

// ---------------------------------------------------------------- store.db inspection & reading

type cursorStoreDBMeta struct {
	AgentID          string `json:"agentId"`
	LatestRootBlobID string `json:"latestRootBlobId"`
	Name             string `json:"name"`
	Mode             string `json:"mode"`
	CreatedAt        int64  `json:"createdAt"`
}

type cursorSidecarMeta struct {
	SchemaVersion   int    `json:"schemaVersion"`
	CreatedAtMs     int64  `json:"createdAtMs"`
	UpdatedAtMs     int64  `json:"updatedAtMs"`
	HasConversation *bool  `json:"hasConversation"`
	IsSubagent      bool   `json:"isSubagent"`
	Title           string `json:"title"`
	Cwd             string `json:"cwd"`
}

type cursorStoreSummary struct {
	agentID         string
	title           string
	firstUserRaw    string
	cwd             string
	created         time.Time
	updated         time.Time
	isSubagent      bool
	hasConversation bool
	calicoOwned     bool
	valid           bool
}

var cursorStoreMetaCache = struct {
	sync.Mutex
	m map[string]struct {
		fp  int64
		sum cursorStoreSummary
	}
}{m: map[string]struct {
	fp  int64
	sum cursorStoreSummary
}{}}

func forgetCursorCaches() {
	cursorStoreMetaCache.Lock()
	cursorStoreMetaCache.m = map[string]struct {
		fp  int64
		sum cursorStoreSummary
	}{}
	cursorStoreMetaCache.Unlock()
	cursorIDEIndexCache.Lock()
	cursorIDEIndexCache.m = map[string]cursorIDEIndexEntry{}
	cursorIDEIndexCache.Unlock()
}

func cursorStoreFingerprint(storePath string) (fp int64, newest time.Time, ok bool) {
	fi, err := tccPermGuard.stat(storePath)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return 0, time.Time{}, false
	}
	newest = fi.ModTime()
	fp = fi.ModTime().UnixNano() ^ (fi.Size() << 13)
	if wfi, werr := tccPermGuard.stat(storePath + "-wal"); werr == nil && wfi.Mode().IsRegular() {
		if wfi.ModTime().After(newest) {
			newest = wfi.ModTime()
		}
		fp ^= wfi.ModTime().UnixNano()*31 ^ (wfi.Size() << 7)
	}
	if mfi, merr := tccPermGuard.stat(filepath.Join(filepath.Dir(storePath), "meta.json")); merr == nil && mfi.Mode().IsRegular() {
		fp ^= mfi.ModTime().UnixNano()*17 ^ (mfi.Size() << 3)
	}
	return fp, newest, true
}

func decodeCursorStoreMetaJSON(raw string) (cursorStoreDBMeta, bool) {
	var m cursorStoreDBMeta
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return m, false
	}
	if strings.HasPrefix(trimmed, "{") {
		return m, json.Unmarshal([]byte(trimmed), &m) == nil
	}
	if b, err := hex.DecodeString(trimmed); err == nil {
		return m, json.Unmarshal(b, &m) == nil
	}
	return m, false
}

func readCursorSidecar(chatDir string) (cursorSidecarMeta, bool) {
	var sc cursorSidecarMeta
	b, err := tccPermGuard.readFile(filepath.Join(chatDir, "meta.json"))
	if err != nil || len(b) == 0 || len(b) > 256<<10 {
		return sc, false
	}
	if json.Unmarshal(b, &sc) != nil {
		return sc, false
	}
	return sc, true
}

func cursorBlobContentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func inspectCursorStore(storePath string) (cursorStoreSummary, bool) {
	fp, newest, ok := cursorStoreFingerprint(storePath)
	if !ok {
		return cursorStoreSummary{}, false
	}
	cursorStoreMetaCache.Lock()
	if ent, found := cursorStoreMetaCache.m[storePath]; found && ent.fp == fp {
		cursorStoreMetaCache.Unlock()
		return ent.sum, ent.sum.valid
	}
	cursorStoreMetaCache.Unlock()

	sum := cursorStoreSummary{updated: newest}
	chatDir := filepath.Dir(storePath)
	if sc, hasSC := readCursorSidecar(chatDir); hasSC {
		sum.isSubagent = sc.IsSubagent
		if sc.Cwd != "" && filepath.IsAbs(sc.Cwd) {
			sum.cwd = filepath.Clean(sc.Cwd)
		}
		if !isCursorGenericTitle(sc.Title) {
			sum.title = messageTitle(sc.Title)
		}
		if sc.CreatedAtMs > 0 {
			sum.created = time.UnixMilli(sc.CreatedAtMs)
		}
		if sc.UpdatedAtMs > 0 {
			if t := time.UnixMilli(sc.UpdatedAtMs); t.After(sum.updated) {
				sum.updated = t
			}
		}
		if sc.HasConversation != nil {
			sum.hasConversation = *sc.HasConversation
		}
	}

	db, err := openSQLiteReadOnly(storePath)
	if err != nil {
		return sum, false
	}
	defer db.Close()

	var metaVal string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = '0'`).Scan(&metaVal); err != nil {
		return sum, false
	}
	dbMeta, ok := decodeCursorStoreMetaJSON(metaVal)
	if !ok {
		return sum, false
	}
	sum.valid = true
	sum.agentID = dbMeta.AgentID
	if sum.created.IsZero() && dbMeta.CreatedAt > 0 {
		sum.created = time.UnixMilli(dbMeta.CreatedAt)
	}
	if sum.title == "" && !isCursorGenericTitle(dbMeta.Name) {
		sum.title = messageTitle(dbMeta.Name)
	}

	if dbMeta.LatestRootBlobID != "" {
		var rootData []byte
		if err := db.QueryRow(`SELECT data FROM blobs WHERE id = ?`, dbMeta.LatestRootBlobID).Scan(&rootData); err == nil && len(rootData) > 0 {
			blobIDs, rootUpdatedMs := parseCursorRootBlobIDs(rootData)
			if rootUpdatedMs > 0 {
				if t := time.UnixMilli(rootUpdatedMs); t.After(sum.updated) {
					sum.updated = t
				}
			}
			// Inspect the first several message blobs to extract Workspace Path,
			// the first user prompt (title), and Calico ownership markers.
			limit := min(len(blobIDs), 16)
			for i := 0; i < limit; i++ {
				var raw []byte
				if db.QueryRow(`SELECT data FROM blobs WHERE id = ?`, blobIDs[i]).Scan(&raw) != nil || len(raw) == 0 || raw[0] != '{' {
					continue
				}
				var msg struct {
					Role    string          `json:"role"`
					Content json.RawMessage `json:"content"`
				}
				if json.Unmarshal(raw, &msg) != nil || msg.Role != "user" {
					continue
				}
				txt := cursorBlobContentText(msg.Content)
				if isCursorUserInfoBlob(txt) {
					if sum.cwd == "" {
						sum.cwd = extractCursorWorkspacePath(txt)
					}
					continue
				}
				cleaned := cleanCursorUserText(txt)
				if cleaned == "" {
					continue
				}
				if calicoTextMarked(cleaned) {
					sum.calicoOwned = true
				}
				if sum.firstUserRaw == "" {
					sum.firstUserRaw = cleaned
					sum.hasConversation = true
					if sum.title == "" {
						sum.title = messageTitle(cleaned)
					}
				}
				if sum.cwd != "" && sum.firstUserRaw != "" {
					break
				}
			}
		}
	}

	cursorStoreMetaCache.Lock()
	if len(cursorStoreMetaCache.m) > 2000 {
		cursorStoreMetaCache.m = map[string]struct {
			fp  int64
			sum cursorStoreSummary
		}{}
	}
	cursorStoreMetaCache.m[storePath] = struct {
		fp  int64
		sum cursorStoreSummary
	}{fp: fp, sum: sum}
	cursorStoreMetaCache.Unlock()
	return sum, sum.valid
}

func firstCursorStoreUserLine(storePath string) string {
	sum, ok := inspectCursorStore(storePath)
	if !ok {
		return ""
	}
	if sum.firstUserRaw != "" {
		return messageTitle(sum.firstUserRaw)
	}
	return sum.title
}

func cursorToolResultText(raw json.RawMessage, expContent []struct {
	Type string `json:"type"`
	Text string `json:"text"`
}) string {
	if len(raw) > 0 {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed != "" && trimmed != "null" {
			return trimmed
		}
	}
	var parts []string
	for _, b := range expContent {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// readCursorStoreTranscript parses a Cursor store.db SQLite conversation into a
// populated transcript whose messages carry 1-based monotonic `at` cursors.
func readCursorStoreTranscript(storePath string) (*transcript, bool) {
	db, err := openSQLiteReadOnly(storePath)
	if err != nil {
		return nil, false
	}
	defer db.Close()

	var metaVal string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = '0'`).Scan(&metaVal); err != nil {
		return nil, false
	}
	dbMeta, ok := decodeCursorStoreMetaJSON(metaVal)
	if !ok || dbMeta.LatestRootBlobID == "" {
		return nil, false
	}
	var rootData []byte
	if err := db.QueryRow(`SELECT data FROM blobs WHERE id = ?`, dbMeta.LatestRootBlobID).Scan(&rootData); err != nil || len(rootData) == 0 {
		return nil, false
	}
	blobIDs, _ := parseCursorRootBlobIDs(rootData)
	tr := newTranscript(storePath, "cursor-store")
	stmt, err := db.Prepare(`SELECT data FROM blobs WHERE id = ?`)
	if err != nil {
		return tr, true
	}
	defer stmt.Close()

	var seq int64
	nextAt := func() int64 {
		seq++
		return seq
	}

	for _, bid := range blobIDs {
		var raw []byte
		if stmt.QueryRow(bid).Scan(&raw) != nil || len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var msg struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		switch msg.Role {
		case "user":
			txt := cleanCursorUserText(cursorBlobContentText(msg.Content))
			if txt == "" || noise(txt) {
				continue
			}
			tr.lineAt = nextAt()
			tr.finishRunningThoughts(0)
			tr.add(&Message{Kind: "user", Text: txt})
		case "assistant":
			var s string
			if json.Unmarshal(msg.Content, &s) == nil {
				if strings.TrimSpace(s) != "" {
					tr.lineAt = nextAt()
					tr.finishRunningThoughts(0)
					tr.add(&Message{Kind: "assistant", Text: s})
				}
				continue
			}
			var blocks []struct {
				Type       string          `json:"type"`
				Text       string          `json:"text"`
				ToolCallID string          `json:"toolCallId"`
				ToolName   string          `json:"toolName"`
				Args       json.RawMessage `json:"args"`
			}
			if json.Unmarshal(msg.Content, &blocks) != nil {
				continue
			}
			for _, b := range blocks {
				switch b.Type {
				case "reasoning":
					th := strings.TrimSpace(b.Text)
					if th == "" {
						continue
					}
					tr.lineAt = nextAt()
					body, truncated := clipThought(th, maxThought)
					tr.add(&Message{
						Kind:      "thought",
						Text:      body,
						Summary:   thoughtSummary(body),
						Status:    "done",
						Truncated: truncated,
					})
				case "text":
					if strings.TrimSpace(b.Text) == "" {
						continue
					}
					tr.lineAt = nextAt()
					tr.finishRunningThoughts(0)
					tr.add(&Message{Kind: "assistant", Text: b.Text})
				case "tool-call":
					tr.lineAt = nextAt()
					tr.finishRunningThoughts(0)
					tr.markTurnAssistantsInterim()
					m := buildToolMessage(b.ToolName, b.Args)
					if b.ToolCallID != "" {
						m.StepID = "tool:" + b.ToolCallID
						tr.tools[b.ToolCallID] = m
					}
					m.Status = "running"
					tr.add(m)
				}
			}
		case "tool":
			var blocks []struct {
				Type       string          `json:"type"`
				ToolCallID string          `json:"toolCallId"`
				ToolName   string          `json:"toolName"`
				Result     json.RawMessage `json:"result"`
				IsError    bool            `json:"isError"`
				ExpContent []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"experimental_content"`
			}
			if json.Unmarshal(msg.Content, &blocks) != nil {
				continue
			}
			for _, b := range blocks {
				if b.Type != "tool-result" || b.ToolCallID == "" {
					continue
				}
				if m := tr.tools[b.ToolCallID]; m != nil {
					out := cursorToolResultText(b.Result, b.ExpContent)
					isErr := b.IsError || (m.Category == "command" && cursorCommandOutputFailed(out))
					attachToolOutput(m, out, isErr)
				}
			}
		}
	}
	return tr, true
}

// loadCursorStore refreshes a transcript backed by Cursor's store.db.
// Unchanged files return false after a cheap stat fingerprint check.
func (t *transcript) loadCursorStore(initial bool) bool {
	fp, _, ok := cursorStoreFingerprint(t.path)
	if !ok {
		return false
	}
	if !initial && fp == t.storeMod {
		return false
	}
	fresh, ok := readCursorStoreTranscript(t.path)
	if !ok {
		return false
	}
	t.storeMod = fp
	t.tools = fresh.tools
	t.lastPlan = fresh.lastPlan
	t.userCount = fresh.userCount
	t.turnID = fresh.turnID
	t.msgs = fresh.msgs
	t.dropped = 0
	t.began = 0
	if len(t.msgs) > maxMessages {
		if keepFrom := t.webStart(); keepFrom > 0 {
			t.dropped = keepFrom
			t.began = int64(keepFrom)
			t.msgs = append([]*Message(nil), t.msgs[keepFrom:]...)
		}
	}
	return true
}

// earlierCursorStoreMessages is earlierLog for a Cursor store.db, whose
// positions are 1-based message ordinals: the turns strictly before the cursor
// `before`, plus the next cursor (0 at top).
func earlierCursorStoreMessages(path string, from, before int64, want int) (msgs []*Message, mine bool, cursor int64) {
	if before <= 1 {
		return nil, false, 0
	}
	fresh, ok := readCursorStoreTranscript(path)
	if !ok || len(fresh.msgs) == 0 {
		return nil, false, 0
	}
	all := fresh.msgs
	lo := 0
	for lo < len(all) && all[lo].at < from {
		lo++
	}
	hi := lo
	for hi < len(all) && all[hi].at < before {
		hi++
	}
	if lo == hi {
		return nil, false, 0
	}
	p, _ := pageStart(all[lo:hi], want, true) // read whole: every turn's start is in it
	page := lo + p
	for _, m := range all[:page] {
		mine = mine || m.Kind == "user"
	}
	if page == 0 {
		return all[page:hi], mine, 0
	}
	return all[page:hi], mine, all[page].at
}

// ---------------------------------------------------------------- Cursor IDE metadata enrichment

type cursorIDERecord struct {
	id       string
	title    string
	cwd      string
	created  time.Time
	updated  time.Time
	archived bool
	subagent bool
	draft    bool
}

type cursorIDEIndexEntry struct {
	fp      int64
	idKey   string
	records map[string]cursorIDERecord
}

var cursorIDEIndexCache = struct {
	sync.Mutex
	m map[string]cursorIDEIndexEntry
}{m: map[string]cursorIDEIndexEntry{}}

func normalizeCursorIDEQueryIDs(ids []string) ([]string, string) {
	if len(ids) == 0 {
		return nil, ""
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out, strings.Join(out, ",")
}

func (s *Server) cursorIDEIndex(ids []string) map[string]cursorIDERecord {
	out := map[string]cursorIDERecord{}
	uniqIDs, idKey := normalizeCursorIDEQueryIDs(ids)
	if len(uniqIDs) == 0 {
		return out
	}
	for _, userDir := range s.cursorIDEUserDirs() {
		if tccPermGuard.isDenied(userDir) || !tccPermGuard.probeDir(userDir) {
			continue
		}
		dbPath := filepath.Join(userDir, "globalStorage", "state.vscdb")
		fp, _, ok := cursorStoreFingerprint(dbPath)
		if !ok {
			continue
		}
		cursorIDEIndexCache.Lock()
		if ent, found := cursorIDEIndexCache.m[dbPath]; found && ent.fp == fp && ent.idKey == idKey {
			cursorIDEIndexCache.Unlock()
			for k, v := range ent.records {
				out[k] = v
			}
			continue
		}
		cursorIDEIndexCache.Unlock()

		recs := readCursorIDEIndex(userDir, dbPath, uniqIDs)
		cursorIDEIndexCache.Lock()
		cursorIDEIndexCache.m[dbPath] = cursorIDEIndexEntry{fp: fp, idKey: idKey, records: recs}
		cursorIDEIndexCache.Unlock()
		for k, v := range recs {
			out[k] = v
		}
	}
	return out
}

func readCursorIDEWorkspaceCwd(userDir, wsID string) string {
	if wsID == "" || wsID == "." || wsID == ".." || strings.ContainsAny(wsID, `/\`) {
		return ""
	}
	b, err := tccPermGuard.readFile(filepath.Join(userDir, "workspaceStorage", wsID, "workspace.json"))
	if err != nil || len(b) > 64<<10 {
		return ""
	}
	var wj struct {
		Folder    string `json:"folder"`
		Workspace string `json:"workspace"`
	}
	if json.Unmarshal(b, &wj) != nil {
		return ""
	}
	raw := wj.Folder
	if raw == "" {
		raw = wj.Workspace
	}
	return agyCLIWorkspace(raw)
}

func readCursorIDEIndex(userDir, dbPath string, ids []string) map[string]cursorIDERecord {
	recs := map[string]cursorIDERecord{}
	if len(ids) == 0 {
		return recs
	}
	db, err := openSQLiteReadOnly(dbPath)
	if err != nil {
		return recs
	}
	defer db.Close()

	// Verify composerHeaders exists and check available columns for schema resilience.
	cols := map[string]bool{}
	crows, err := db.Query(`PRAGMA table_info(composerHeaders)`)
	if err != nil {
		return recs
	}
	for crows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt sql.NullString
		if crows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk) == nil {
			cols[name] = true
		}
	}
	crows.Close()
	if !cols["composerId"] {
		return recs
	}

	colOrEmpty := func(c string) string {
		if cols[c] {
			return "COALESCE(" + c + ", '')"
		}
		return "''"
	}
	colOrZero := func(c string) string {
		if cols[c] {
			return "COALESCE(" + c + ", 0)"
		}
		return "0"
	}
	selectPrefix := fmt.Sprintf(`SELECT composerId, %s, %s, %s, %s, %s, %s FROM composerHeaders WHERE composerId IN (`,
		colOrEmpty("workspaceId"),
		colOrZero("createdAt"),
		colOrZero("lastUpdatedAt"),
		colOrZero("isArchived"),
		colOrZero("isSubagent"),
		colOrEmpty("value"),
	)

	wsCache := map[string]string{}
	const chunkSize = 200
	for start := 0; start < len(ids); start += chunkSize {
		end := min(start+chunkSize, len(ids))
		chunk := ids[start:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		rows, err := db.Query(selectPrefix+strings.Join(placeholders, ",")+`)`, args...)
		if err != nil {
			continue
		}
		for rows.Next() {
			var id, wsID, val string
			var createdAt, updatedAt, archived, subagent int64
			if rows.Scan(&id, &wsID, &createdAt, &updatedAt, &archived, &subagent, &val) != nil || id == "" {
				continue
			}
			cwd := ""
			if wsID != "" {
				var cached bool
				cwd, cached = wsCache[wsID]
				if !cached {
					cwd = readCursorIDEWorkspaceCwd(userDir, wsID)
					wsCache[wsID] = cwd
				}
			}
			rec := cursorIDERecord{
				id:       id,
				cwd:      cwd,
				archived: archived != 0,
				subagent: subagent != 0,
			}
			if createdAt > 0 {
				rec.created = time.UnixMilli(createdAt)
			}
			if updatedAt > 0 {
				rec.updated = time.UnixMilli(updatedAt)
			}
			if val != "" {
				var hv struct {
					Name                 string `json:"name"`
					IsDraft              bool   `json:"isDraft"`
					IsBestOfNSubcomposer bool   `json:"isBestOfNSubcomposer"`
					IsArchived           bool   `json:"isArchived"`
				}
				if json.Unmarshal([]byte(val), &hv) == nil {
					if !isCursorGenericTitle(hv.Name) {
						rec.title = messageTitle(hv.Name)
					}
					rec.draft = hv.IsDraft
					rec.subagent = rec.subagent || hv.IsBestOfNSubcomposer
					rec.archived = rec.archived || hv.IsArchived
				}
			}
			recs[id] = rec
		}
		rows.Close()
	}
	return recs
}

// ---------------------------------------------------------------- discovery (live & resting)

// locateExternalCursor finds the store.db for a running interactive Cursor CLI
// process outside herdr.
func (s *Server) locateExternalCursor(e *External, p *proc, since time.Time) {
	cfgDir := s.cursorConfigDir()
	if id := cursorResumeArg(p.args); id != "" {
		e.Session = id
		if store := s.findCursorStoreByID(cfgDir, id, e.Cwd); store != "" {
			e.path, e.format = store, "cursor-store"
			if sum, ok := inspectCursorStore(store); ok {
				if e.Title == "" {
					e.Title = sum.title
				}
				if e.Cwd == "" {
					e.Cwd = sum.cwd
				}
			}
		}
		return
	}
	if e.Cwd == "" {
		return
	}
	var bestID, bestPath string
	var bestAt time.Time
	for _, wsHash := range cursorWorkspaceHashesForHome(s.home, e.Cwd) {
		wsDir := filepath.Join(cfgDir, "chats", wsHash)
		entries, err := tccPermGuard.readDir(wsDir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			id := ent.Name()
			if !ent.IsDir() || !conversationRe.MatchString(id) {
				continue
			}
			store := filepath.Join(wsDir, id, "store.db")
			_, newest, ok := cursorStoreFingerprint(store)
			if !ok || newest.Before(since) || newest.Before(bestAt) {
				continue
			}
			sum, valid := inspectCursorStore(store)
			if !valid || sum.isSubagent || sum.calicoOwned {
				continue
			}
			bestID, bestPath, bestAt = id, store, newest
		}
	}
	if bestPath != "" {
		e.Session, e.path, e.format = bestID, bestPath, "cursor-store"
		if sum, ok := inspectCursorStore(bestPath); ok && e.Title == "" {
			e.Title = sum.title
		}
	}
}

func (s *Server) findCursorChatStoreByID(cfgDir, id, cwd string) string {
	if !conversationRe.MatchString(id) {
		return ""
	}
	for _, wsHash := range cursorWorkspaceHashesForHome(s.home, cwd) {
		if p := filepath.Join(cfgDir, "chats", wsHash, id, "store.db"); tccPermGuard.isFile(p) {
			return p
		}
	}
	chatsRoot := filepath.Join(cfgDir, "chats")
	wsDirs, err := tccPermGuard.readDir(chatsRoot)
	if err != nil {
		return ""
	}
	for _, ent := range wsDirs {
		if !ent.IsDir() {
			continue
		}
		if p := filepath.Join(chatsRoot, ent.Name(), id, "store.db"); tccPermGuard.isFile(p) {
			return p
		}
	}
	return ""
}

func (s *Server) findCursorStoreByID(cfgDir, id, cwd string) string {
	if !conversationRe.MatchString(id) {
		return ""
	}
	acpPath := filepath.Join(cfgDir, "acp-sessions", id, "store.db")
	hasACP := tccPermGuard.isFile(acpPath)
	chatPath := s.findCursorChatStoreByID(cfgDir, id, cwd)
	if !hasACP {
		return chatPath
	}
	if chatPath == "" {
		return acpPath
	}
	acpMod, acpOK := cursorStoreModTime(acpPath)
	chatMod, chatOK := cursorStoreModTime(chatPath)
	if chatOK && (!acpOK || chatMod.After(acpMod)) {
		return chatPath
	}
	return acpPath
}

// cursorDesktopRows are the sidebar's: the newest desktopMax of the week.
func (s *Server) cursorDesktopRows() []desktopRow {
	return s.cursorRows(time.Now().Add(-desktopWindow), desktopMax)
}

// cursorRows discovers resting Cursor CLI (`chats/` and `acp-sessions/`) and
// Cursor IDE (`projects/*/agent-transcripts/`) sessions active after cutoff,
// deduplicated by session ID, newest first and at most limit (negative: all,
// the IDE's archived ones too). nil: a folder of theirs is there but could
// not be read; read, or with no Cursor here, never nil.
func (s *Server) cursorRows(cutoff time.Time, limit int) []desktopRow {
	cfgDir := s.cursorConfigDir()
	bySession := map[string]desktopRow{}
	failed := false
	readDir := func(dir string) []os.DirEntry {
		entries, err := tccPermGuard.readDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			failed = true
		}
		return entries
	}

	addCLICandidate := func(id, storePath string, preferOnTie bool) {
		if !conversationRe.MatchString(id) {
			return
		}
		_, newest, ok := cursorStoreFingerprint(storePath)
		if !ok || newest.Before(cutoff) {
			return
		}
		sum, valid := inspectCursorStore(storePath)
		if !valid || sum.isSubagent || sum.calicoOwned {
			return
		}
		if sum.updated.Before(cutoff) {
			return
		}
		if !sum.hasConversation && sum.title == "" {
			return
		}
		if sum.created.IsZero() {
			sum.created = sum.updated
		}
		row := desktopRow{
			id:      "cu-cli-" + id,
			kind:    "cursor",
			app:     appCursorCLI,
			session: id,
			title:   sum.title,
			cwd:     sum.cwd,
			path:    storePath,
			format:  "cursor-store",
			created: sum.created,
			updated: sum.updated,
		}
		if prev, exists := bySession[id]; exists {
			if prev.updated.After(row.updated) || (prev.updated.Equal(row.updated) && !preferOnTie) {
				return
			}
		}
		bySession[id] = row
	}

	// 1. Interactive Cursor CLI chats: <configDir>/chats/<wsHash>/<chatId>/store.db
	chatsRoot := filepath.Join(cfgDir, "chats")
	for _, ws := range readDir(chatsRoot) {
		if !ws.IsDir() {
			continue
		}
		wsPath := filepath.Join(chatsRoot, ws.Name())
		for _, c := range readDir(wsPath) {
			if !c.IsDir() {
				continue
			}
			addCLICandidate(c.Name(), filepath.Join(wsPath, c.Name(), "store.db"), false)
		}
	}

	// 2. Cursor CLI ACP sessions: <configDir>/acp-sessions/<sessionId>/store.db
	acpRoot := filepath.Join(cfgDir, "acp-sessions")
	for _, c := range readDir(acpRoot) {
		if !c.IsDir() {
			continue
		}
		addCLICandidate(c.Name(), filepath.Join(acpRoot, c.Name(), "store.db"), true)
	}

	// 3. Cursor IDE transcripts: <dataDir>/projects/<slug>/agent-transcripts/<id>/<id>.jsonl
	//    (and legacy <id>.jsonl). Collect recent transcript files first; only touch
	//    Cursor's User/globalStorage/state.vscdb if at least one recent IDE transcript exists.
	type ideCand struct {
		id      string
		path    string
		modTime time.Time
	}
	var ideCands []ideCand
	seenIDE := map[string]bool{}
	projectsRoot := filepath.Join(s.cursorDataDir(), "projects")
	for _, proj := range readDir(projectsRoot) {
		if !proj.IsDir() {
			continue
		}
		trDir := filepath.Join(projectsRoot, proj.Name(), "agent-transcripts")
		for _, ent := range readDir(trDir) {
			name := ent.Name()
			var id, p string
			if ent.IsDir() {
				id = name
				if !conversationRe.MatchString(id) {
					continue
				}
				p = filepath.Join(trDir, id, id+".jsonl")
			} else if strings.HasSuffix(name, ".jsonl") {
				id = strings.TrimSuffix(name, ".jsonl")
				if !conversationRe.MatchString(id) {
					continue
				}
				p = filepath.Join(trDir, name)
			} else {
				continue
			}
			if _, isCLI := bySession[id]; isCLI || seenIDE[id] {
				continue
			}
			fi, err := tccPermGuard.stat(p)
			if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.ModTime().Before(cutoff) {
				continue
			}
			seenIDE[id] = true
			ideCands = append(ideCands, ideCand{id: id, path: p, modTime: fi.ModTime()})
		}
	}
	if failed {
		return nil
	}

	if len(ideCands) > 0 {
		sort.Slice(ideCands, func(i, j int) bool { return ideCands[i].modTime.After(ideCands[j].modTime) })
		ideIDs := make([]string, len(ideCands))
		for i, c := range ideCands {
			ideIDs[i] = c.id
		}
		ideMeta := s.cursorIDEIndex(ideIDs)
		for _, c := range ideCands {
			if calicoTranscriptMarked(c.path) {
				continue
			}
			row := desktopRow{
				id:      "cu-" + c.id,
				kind:    "cursor",
				app:     appCursor,
				session: c.id,
				path:    c.path,
				format:  "cursor-transcript",
				created: c.modTime,
				updated: c.modTime,
			}
			if rec, ok := ideMeta[c.id]; ok {
				if rec.archived && limit >= 0 || rec.subagent || rec.draft {
					continue
				}
				row.archived = rec.archived
				if rec.title != "" {
					row.title = rec.title
				}
				if rec.cwd != "" {
					row.cwd = rec.cwd
				}
				if !rec.created.IsZero() {
					row.created = rec.created
				}
				if rec.updated.After(row.updated) {
					row.updated = rec.updated
				}
			}
			if row.title == "" {
				row.title = firstUserLine(c.path, "cursor-transcript")
			}
			if row.title == "" {
				continue
			}
			bySession[c.id] = row
		}
	}

	rows := make([]desktopRow, 0, len(bySession))
	for _, r := range bySession {
		rows = append(rows, r)
	}
	return newestRows(rows, limit)
}

// cursorCLIResumeData reports whether a resting Cursor CLI session has a
// readable SQLite store.db that `calico _bridge cursor --resume <id>` can load.
func (s *Server) cursorCLIResumeData(sessionID, cwd, storePath string) bool {
	if !conversationRe.MatchString(sessionID) {
		return false
	}
	if storePath != "" && strings.HasSuffix(storePath, "store.db") && tccPermGuard.isFile(storePath) {
		return true
	}
	return s.findCursorStoreByID(s.cursorConfigDir(), sessionID, cwd) != ""
}

// ---------------------------------------------------------------- takeover / ACP resume staging

// cursorStoreModTime returns the latest modification time across store.db and
// any non-empty store.db-wal file so freshness comparisons see live WAL writes.
func cursorStoreModTime(storePath string) (time.Time, bool) {
	fi, err := os.Stat(storePath)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return time.Time{}, false
	}
	newest := fi.ModTime()
	if wfi, werr := os.Stat(storePath + "-wal"); werr == nil && wfi.Mode().IsRegular() && wfi.Size() > 0 {
		if wfi.ModTime().After(newest) {
			newest = wfi.ModTime()
		}
	}
	return newest, true
}

// prepareCursorACPResume ensures a Cursor CLI session from `<configDir>/chats/`
// is available at `<configDir>/acp-sessions/<sessionID>/store.db` (+ meta.json)
// so `cursor-agent acp` (2026.12+) can load and replay it via `session/load`.
// If `acp-sessions/<sessionID>/store.db` already exists, it is re-synced when
// the source store (including any `-wal`) is newer; stale `-wal`/`-shm` sidecars
// under `acp-sessions/` are removed before swapping in the new file.
// Source files under `chats/` are never modified: when a WAL file exists, a
// temporary copy is checkpointed first before installing into `acp-sessions/`.
func (s *Server) prepareCursorACPResume(sessionID, cwd, title, storePath string) error {
	if !conversationRe.MatchString(sessionID) {
		return fmt.Errorf("invalid cursor session id %q", sessionID)
	}
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		return fmt.Errorf("resolve cwd: %w", err)
	}
	cfgDir := s.cursorConfigDir()
	acpDir := filepath.Join(cfgDir, "acp-sessions", sessionID)
	acpStore := filepath.Join(acpDir, "store.db")
	acpMeta := filepath.Join(acpDir, "meta.json")

	acpMod, acpOK := cursorStoreModTime(acpStore)

	srcStore := storePath
	if srcStore == "" || filepath.Clean(srcStore) == filepath.Clean(acpStore) || !strings.HasSuffix(srcStore, "store.db") || !isFile(srcStore) {
		srcStore = s.findCursorChatStoreByID(cfgDir, sessionID, absCwd)
	}

	if acpOK {
		if srcStore == "" || filepath.Clean(srcStore) == filepath.Clean(acpStore) {
			if !isFile(acpMeta) {
				if err := writeCursorACPMeta(acpMeta, absCwd, title); err != nil {
					return fmt.Errorf("write acp meta.json: %w", err)
				}
			}
			return nil
		}
		srcMod, srcOK := cursorStoreModTime(srcStore)
		if !srcOK || !srcMod.After(acpMod) {
			if !isFile(acpMeta) {
				if err := writeCursorACPMeta(acpMeta, absCwd, title); err != nil {
					return fmt.Errorf("write acp meta.json: %w", err)
				}
			}
			return nil
		}
	}

	if srcStore == "" || !isFile(srcStore) {
		return errors.New("cursor store.db not found")
	}

	if err := os.MkdirAll(acpDir, 0o700); err != nil {
		return fmt.Errorf("create acp-sessions dir: %w", err)
	}

	// Copy source store.db (and any -wal/-shm) into a temporary directory first
	// and checkpoint the temp copy so the original chats/ directory stays untouched
	// and acp-sessions gets a clean single-file SQLite database.
	tmpDir, err := os.MkdirTemp(acpDir, ".stage-*")
	if err != nil {
		return fmt.Errorf("create staging dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	tmpStore := filepath.Join(tmpDir, "store.db")
	if err := copyFileMode(srcStore, tmpStore, 0o600); err != nil {
		return fmt.Errorf("copy store.db: %w", err)
	}
	hasWAL := false
	for _, suf := range []string{"-wal", "-shm"} {
		if isFile(srcStore + suf) {
			if err := copyFileMode(srcStore+suf, tmpStore+suf, 0o600); err != nil {
				return fmt.Errorf("copy store.db%s: %w", suf, err)
			}
			if suf == "-wal" {
				hasWAL = true
			}
		}
	}
	if hasWAL {
		db, derr := sql.Open("sqlite", sqliteFileURI(tmpStore, "_pragma=busy_timeout(2000)"))
		if derr != nil {
			return fmt.Errorf("open staging store.db: %w", derr)
		}
		var busy, logFrames, checkpointed int
		if err := db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
			_ = db.Close()
			return fmt.Errorf("checkpoint staging store.db WAL: %w", err)
		}
		if busy != 0 {
			_ = db.Close()
			return fmt.Errorf("checkpoint staging store.db WAL blocked (busy=%d, log=%d, checkpointed=%d)", busy, logFrames, checkpointed)
		}
		var mode string
		if err := db.QueryRow(`PRAGMA journal_mode=DELETE`).Scan(&mode); err != nil {
			_ = db.Close()
			return fmt.Errorf("switch staging store.db journal mode: %w", err)
		}
		if !strings.EqualFold(mode, "delete") {
			_ = db.Close()
			return fmt.Errorf("switch staging store.db journal mode: got %q, want delete", mode)
		}
		if err := db.Close(); err != nil {
			return fmt.Errorf("close staging store.db: %w", err)
		}
	}

	// Remove any stale -wal/-shm sidecars on acpStore before renaming so old WAL
	// frames cannot replay onto the newly staged database.
	for _, suf := range []string{"-wal", "-shm"} {
		if err := os.Remove(acpStore + suf); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove stale acp store.db%s: %w", suf, err)
		}
	}
	if err := os.Rename(tmpStore, acpStore); err != nil {
		return fmt.Errorf("install acp store.db: %w", err)
	}
	cursorStoreMetaCache.Lock()
	delete(cursorStoreMetaCache.m, acpStore)
	cursorStoreMetaCache.Unlock()
	if err := writeCursorACPMeta(acpMeta, absCwd, title); err != nil {
		return fmt.Errorf("write acp meta.json: %w", err)
	}
	return nil
}

func writeCursorACPMeta(path, absCwd, title string) error {
	meta := map[string]any{
		"schemaVersion": 1,
		"cwd":           absCwd,
	}
	if !isCursorGenericTitle(title) {
		meta["title"] = strings.TrimSpace(title)
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	tmp := path + ".tmp." + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func copyFileMode(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
