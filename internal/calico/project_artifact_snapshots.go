package calico

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// File bytes are immutable and shared by hash. A delivered version belongs to
// its session (like project_session_deliveries), a manually added file to its
// project. Revisiting a path with unchanged bytes leaves its drafts in place.
const outputStorageMax = 512 << 20

var outputJobs = make(chan struct{}, projectArtifactSessions)

// Do not wait for file IO on the broadcaster. Consult only the completed
// session, local project bindings and its final replies. A later project scan
// still covers missed events, older sessions and linked worktrees.
func (s *Server) queueOutputCapture(panes []AgentView, external []*External) {
	if s == nil || s.node || s.sup == nil || s.sup.db == nil {
		return
	}
	select {
	case outputJobs <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-outputJobs }()
		db := s.sup.db
		projects, err := listHubProjects(db)
		if err != nil || len(projects) == 0 {
			return
		}
		var roots []projectRootInfo
		for _, p := range projects {
			for _, d := range p.Directories {
				if d.Machine == "" {
					roots = append(roots, projectRootInfo{Project: p.ID, bound: d.Path, projectDirInfo: projectDirInfo{Path: d.Path}})
				}
			}
		}
		manual, err := loadSessionProjectOverrides(db)
		if err != nil {
			return
		}
		var cands []projectCandidate
		for _, r := range s.personalRows(panes, external, nil) {
			if !r.stale && r.Machine == "" && r.cwd != "" {
				cands = append(cands, projectCandidate{SessionRef: r.SessionRef})
			}
		}
		for _, r := range s.assignSessionProjects(roots, manual, cands) {
			// Linked git worktrees may sit outside the main directory. Reuse
			// recorded membership only while the exact link and cwd still match.
			if r.Project == "" && !r.Manual {
				k := r.key()
				_ = db.QueryRow(`SELECT a.automatic FROM project_activity_sessions a
                    JOIN sessions s ON s.id=a.sid JOIN project_directories d
                    ON d.project=a.automatic AND d.path=a.bound AND d.machine=s.machine
                    WHERE s.kind=? AND s.machine=? AND s.native=? AND a.cwd=? AND a.worker=0`, k[0], k[1], k[2], r.Cwd).Scan(&r.Project)
			}
			if r.Project == "" {
				continue
			}
			stored, err := loadSessionDeliveries(db, []sessionKey{r.key()})
			if err == nil {
				s.readProjectDeliveries(context.Background(), []projectSessionRow{r}, stored)
			}
		}
	}()
}

// Commit the pending delivery time together with the delivery. Even if the
// request is canceled immediately after that commit, a later scan can retry
// just those files, without reading a transcript or probing old paths.
func markOutputCaptures(r projectSessionRow, before, after []projectDelivery) {
	if r.Machine != "" || r.stale || r.Cwd == "" || r.Cwd == "~" || r.Cwd == "/" {
		return
	}
	prev := map[string]int64{}
	for _, d := range before {
		prev[d.Path] = d.At
	}
	for i, d := range after {
		if outputLimit(d.Path) == 0 {
			continue
		}
		// When a standalone link is listed again the original delivery time
		// stays put. Only a changed hash adds another version.
		if at := max(d.At, d.ref); at > prev[d.Path] {
			after[i].Pending = at
		}
	}
}

func (s *Server) captureDeliveries(ctx context.Context, r projectSessionRow, list []projectDelivery) {
	if r.Machine != "" || r.stale || !slices.ContainsFunc(list, func(d projectDelivery) bool { return d.Pending > 0 }) {
		return
	}
	dir := s.expand(r.Cwd)
	if !filepath.IsAbs(dir) || dir == "/" || dir == s.home {
		return
	}
	db := s.sup.db
	if r.SID == "" {
		k := r.key()
		if db.QueryRowContext(ctx, `SELECT id FROM sessions WHERE kind=? AND machine=? AND native=?`, k[0], k[1], k[2]).Scan(&r.SID) != nil {
			return
		}
	}
	before, _ := json.Marshal(list)
	for i, d := range list {
		if d.Pending == 0 {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		var hidden bool
		err := db.QueryRowContext(ctx, `SELECT removed FROM project_artifacts WHERE project=? AND machine='' AND path=? AND url=''`, r.Project, d.Path).Scan(&hidden)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if !hidden {
			_, err = s.saveOutputSnapshot(ctx, r.SID, projectArtifact{Path: d.Path}, dir, d.Pending)
			switch err {
			case nil, errOutputFile, errOutputSize, errOutputQuota, errOutputFormat:
			default:
				continue // transient DB or IO failure
			}
		}
		list[i].Pending = 0
	}
	// Only clear the exact records we read. On a concurrent update or a busy
	// database, a retry is harmless because equal bytes are deduplicated.
	after, _ := json.Marshal(list)
	if !bytes.Equal(before, after) {
		_, _ = db.ExecContext(ctx, `UPDATE project_session_deliveries SET deliveries=? WHERE sid=? AND deliveries=?`, string(after), r.SID, string(before))
	}
}

func outputLimit(p string) int64 {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".html", ".htm":
		return fileHTMLMax
	case ".md", ".markdown", ".txt", ".csv", ".tsv":
		return fileTextMax
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg":
		return fileImageMax
	}
	return 0
}

var (
	errOutputFile   = errors.New("unavailable")
	errOutputSize   = errors.New("size")
	errOutputQuota  = errors.New("quota")
	errOutputFormat = errors.New("format")
)

// Only an explicit save may read a file outside the delivering directory or
// on another machine. A late scan cannot reconstruct an overwritten version.
func (s *Server) readOutput(ctx context.Context, a projectArtifact, dir string, delivered int64) ([]byte, int64, error) {
	limit := outputLimit(a.Path)
	if limit == 0 {
		return nil, 0, errOutputFormat
	}
	var data []byte
	var modified int64
	if a.Machine != "" {
		if dir != "" || delivered != 0 {
			return nil, 0, errOutputFile
		}
		h, err := s.lookupProjectDirHost(a.Machine)
		if err != nil || !h.online || h.client == nil {
			return nil, 0, errOutputFile
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/api/file?download=1&exact=1&path="+url.QueryEscape(a.Path), nil)
		if err != nil {
			return nil, 0, errOutputFile
		}
		resp, err := h.client.Do(req)
		if err != nil {
			return nil, 0, errOutputFile
		}
		defer resp.Body.Close()
		if resp.StatusCode == 413 || resp.ContentLength > limit {
			return nil, 0, errOutputSize
		}
		if resp.StatusCode != 200 {
			return nil, 0, errOutputFile
		}
		modified, _ = strconv.ParseInt(resp.Header.Get("X-File-Mtime-Ms"), 10, 64)
		data, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || resp.ContentLength >= 0 && int64(len(data)) != resp.ContentLength {
			return nil, 0, errOutputFile
		}
	} else {
		p := s.expand(a.Path)
		if dir != "" {
			if shouldSkipMacOSBackgroundPath(s.home, p) || projectDeliveryFile(a.Path) == "" {
				return nil, 0, errOutputFile
			}
		} else {
			dir = filepath.Dir(p)
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, 0, errOutputFile
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, 0, errOutputFile
		}
		defer root.Close()
		// Do not follow a link into a hidden directory inside the root either.
		for sub := filepath.Dir(rel); sub != "."; sub = filepath.Dir(sub) {
			fi, err := root.Lstat(sub)
			if err != nil || !fi.IsDir() {
				return nil, 0, errOutputFile
			}
		}
		fi, err := root.Lstat(rel)
		if os.IsNotExist(err) {
			return nil, 0, err
		}
		if err != nil || !fi.Mode().IsRegular() {
			return nil, 0, errOutputFile
		}
		modified = fi.ModTime().UnixMilli()
		if delivered > 0 && modified > delivered {
			return nil, 0, errOutputFile
		}
		if fi.Size() > limit {
			return nil, 0, errOutputSize
		}
		f, err := root.Open(rel)
		if err != nil {
			return nil, 0, errOutputFile
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			return nil, 0, err
		}
		end, err := f.Stat()
		if err != nil || !os.SameFile(fi, end) || !end.ModTime().Equal(fi.ModTime()) || int64(len(data)) != fi.Size() {
			return nil, 0, errOutputFile
		}
	}
	if int64(len(data)) > limit {
		return nil, 0, errOutputSize
	}
	if limit != fileImageMax && (!utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0) {
		return nil, 0, errOutputFormat
	}
	return data, modified, nil
}

func (s *Server) saveOutputSnapshot(ctx context.Context, owner string, a projectArtifact, dir string, delivered int64) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	data, modified, err := s.readOutput(ctx, a, dir, delivered)
	if err != nil {
		return 0, err
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	captured := time.Now().UnixMilli()
	var id int64
	err = inTx(s.sup.db, func(tx *sql.Tx) error {
		var prev string
		var at int64
		err := tx.QueryRowContext(ctx, `SELECT id, hash, captured FROM project_output_versions WHERE owner=? AND machine=? AND path=? ORDER BY id DESC LIMIT 1`, owner, a.Machine, a.Path).Scan(&id, &prev, &at)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if hash == prev || at > captured {
			return nil
		}
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO project_output_blobs(hash,data) VALUES(?,?)`, hash, data)
		if err != nil {
			return err
		}

		inserted, _ := res.RowsAffected()
		res, err = tx.ExecContext(ctx, `INSERT INTO project_output_versions(owner,machine,path,hash,captured,modified,delivered) VALUES (?,?,?,?,?,?,?)`, owner, a.Machine, a.Path, hash, captured, modified, delivered)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		if err != nil || inserted == 0 {
			return err
		}
		return trimOutputStorage(ctx, tx, outputStorageMax, hash)
	})
	return id, err
}

// Evict superseded content first, then the oldest snapshots of distinct
// paths. Protect the incoming bytes and all references to an annotated or
// sending version. Insufficient space rolls back the entire save.
func trimOutputStorage(ctx context.Context, tx *sql.Tx, limit int64, incoming string) error {
	var total int64
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(length(data)),0) FROM project_output_blobs`).Scan(&total); err != nil {
		return err
	}
	if total <= limit {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT v.hash,length(b.data) FROM project_output_versions v
        JOIN project_output_blobs b ON b.hash=v.hash WHERE v.hash<>? GROUP BY v.hash
        HAVING min(v.notes='[]' AND v.sending=0)=1
        ORDER BY min(EXISTS(
            SELECT 1 FROM project_output_versions n WHERE n.owner=v.owner AND n.machine=v.machine AND n.path=v.path AND n.id>v.id
        )) DESC, max(v.captured), max(v.id)`, incoming)
	if err != nil {
		return err
	}
	defer rows.Close()
	var discard []string
	for total > limit && rows.Next() {
		var hash string
		var size int64
		if err := rows.Scan(&hash, &size); err != nil {
			return err
		}
		discard = append(discard, hash)
		total -= size
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if total > limit {
		return errOutputQuota
	}
	hashes, _ := json.Marshal(discard)
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_output_versions WHERE hash IN (SELECT value FROM json_each(?))`, string(hashes)); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM project_output_blobs WHERE hash IN (SELECT value FROM json_each(?))`, string(hashes))
	return err
}
