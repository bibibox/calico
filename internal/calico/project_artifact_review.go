package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A note stays with the immutable version it was written on. Other versions
// can display a relocated copy without changing that original anchor.
type outputAnchor struct {
	Tag    string  `json:"tag,omitempty"`
	Label  string  `json:"label,omitempty"`
	Offset int     `json:"offset"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	W      float64 `json:"w"`
	H      float64 `json:"h"`
}

type outputNote struct {
	ID     string       `json:"id"`
	Text   string       `json:"text"`
	Sent   bool         `json:"sent,omitempty"`
	Check  bool         `json:"check,omitempty"`
	Anchor outputAnchor `json:"anchor"`
}

type outputVersion struct {
	ID        int64                  `json:"id"`
	Artifact  string                 `json:"artifact"`
	Machine   string                 `json:"machine,omitempty"`
	Path      string                 `json:"path"`
	Source    *projectArtifactSource `json:"source,omitempty"`
	Captured  int64                  `json:"captured"`
	Modified  int64                  `json:"modified"`
	Delivered int64                  `json:"delivered,omitempty"`
	Hash      string                 `json:"hash"`
	Size      int64                  `json:"size"`
	Revision  int                    `json:"revision"`
	Notes     []outputNote           `json:"notes"`
}

func validOutputNotes(notes []outputNote) bool {
	ids := map[string]bool{}
	if notes == nil || len(notes) > 100 {
		return false
	}
	for _, n := range notes {
		a := n.Anchor
		if n.ID == "" || len(n.ID) > 80 || ids[n.ID] || strings.TrimSpace(n.Text) == "" || len(n.Text) > 12000 ||
			len(a.Label) > 512 || len(a.Tag) > 64 || a.Offset < 0 || a.Offset > fileHTMLMax ||
			a.X < 0 || a.Y < 0 || a.W < 0 || a.H < 0 || a.X+a.W > 1.000001 || a.Y+a.H > 1.000001 {
			return false
		}
		ids[n.ID] = true
	}
	return true
}

type outputReview struct {
	selected projectArtifact
	owner    string
	versions []outputVersion
}

// Cards in a conversation need only that session's recorded deliveries and
// snapshot counts. Do not scan transcripts, probe worktrees or capture files
// on scroll. Opening a review rechecks live membership in loadOutputReview.
func (s *Server) superReplyOutputs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	project, sid := r.PathValue("id"), r.URL.Query().Get("sid")
	rows, err := s.sup.db.QueryContext(r.Context(), `SELECT s.machine, j.value->>'Path', count(v.id)
        FROM sessions s JOIN project_session_deliveries d ON d.sid=s.id JOIN json_each(d.deliveries) j ON j.type='object'
        LEFT JOIN project_session_overrides o ON o.sid=s.id
        LEFT JOIN project_activity_sessions a ON a.sid=s.id AND a.worker=0
        LEFT JOIN project_directories p ON p.project=a.automatic AND p.path=a.bound AND p.machine=s.machine
        LEFT JOIN project_artifacts f ON f.project=?1 AND f.machine=s.machine AND f.path=j.value->>'Path' AND f.url=''
        LEFT JOIN project_output_versions v ON v.owner=s.id AND v.machine=s.machine AND v.path=j.value->>'Path'
        WHERE s.id=?2 AND coalesce(o.project,p.project)=?1 AND coalesce(f.removed,0)=0
        GROUP BY s.machine, j.value->>'Path'`, project, sid)
	fail := func() { writeJSON(w, 500, map[string]string{"error": "unavailable"}) }
	if err != nil {
		fail()
		return
	}
	defer rows.Close()
	type output struct {
		ID    string `json:"id"`
		Path  string `json:"path"`
		Saved int    `json:"saved"`
	}
	var machine string
	outputs := []output{}
	for rows.Next() {
		var x output
		if err := rows.Scan(&machine, &x.Path, &x.Saved); err != nil {
			fail()
			return
		}
		if outputLimit(x.Path) == 0 {
			continue
		}
		x.ID = projectItemID("a", project, machine, x.Path, "")
		outputs = append(outputs, x)
	}
	if rows.Err() != nil {
		fail()
		return
	}
	h, _ := s.lookupProjectDirHost(machine)
	homes := []string{h.home}
	if machine == "" {
		homes = append(homes, s.homeAliases()...)
	}
	writeJSON(w, 200, map[string]any{"outputs": outputs, "machine": machine, "homes": homes})
}

// Restrict the expensive live assignment pass to sessions that have actually
// delivered a file and could be filed in this project. An override still wins
// over a linked directory, including a manual choice of no project.
func outputCandidates(ctx context.Context, db *sql.DB, project string) (map[sessionKey]string, map[string]bool, error) {
	rs, err := db.QueryContext(ctx, `SELECT s.kind,s.machine,s.native,s.id,o.sid IS NULL FROM sessions s
        JOIN project_session_deliveries d ON d.sid=s.id LEFT JOIN project_session_overrides o ON o.sid=s.id
        WHERE d.deliveries NOT IN ('[]','null','') AND (o.project=? OR o.sid IS NULL AND
            EXISTS(SELECT 1 FROM project_directories p WHERE p.project=? AND p.machine=s.machine))`, project, project)
	if err != nil {
		return nil, nil, err
	}
	defer rs.Close()
	owners, machines := map[sessionKey]string{}, map[string]bool{}
	for rs.Next() {
		var k sessionKey
		var id string
		var automatic bool
		if err := rs.Scan(&k[0], &k[1], &k[2], &id, &automatic); err != nil {
			return nil, nil, err
		}
		owners[k] = id
		if automatic {
			machines[k[1]] = true
		}
	}
	return owners, machines, rs.Err()
}

// Recheck membership on every operation. The client names neither a file to
// read nor a blob hash: the artifact and its current version group determine
// the eligible paths, and only sessions of this project supply their history.
func (s *Server) loadOutputReview(ctx context.Context, project, id, sid string) (outputReview, error) {
	var rv outputReview
	sessions, stored, err := s.projectArtifactRows(ctx, project, false)
	if err != nil {
		return rv, err
	}
	list, err := listProjectArtifacts(s.sup.db, project, sessions, stored)
	if err != nil {
		return rv, err
	}
	i := slices.IndexFunc(list, func(a projectArtifact) bool { return a.ID == id && !a.removed && a.Path != "" })
	if i < 0 {
		return rv, errProjectArtifactNotFound
	}
	rv.selected = list[i]
	group := map[[2]string]string{}
	var paths [][2]string
	for _, a := range list {
		if !a.removed && a.Path != "" && (a.ID == id || a.Group != "" && a.Group == rv.selected.Group) {
			k := [2]string{a.Machine, a.Path}
			group[k] = a.ID
			paths = append(paths, k)
		}
	}
	owners := []string{"project:" + project}
	if sid == "" {
		rv.owner = owners[0]
	}
	sources := map[string]*projectArtifactSource{}
	for _, r := range sessions {
		if r.SID == "" {
			continue
		}
		owners = append(owners, r.SID)
		sources[r.SID] = &projectArtifactSource{Kind: r.Kind, Session: r.Session, Machine: r.Machine, Title: r.Title}
		if sid != "" {
			// Several sessions can deliver the same file. An explicit save from
			// a chat belongs to that chat, not the most recent one to deliver.
			if r.SID == sid && r.Machine == rv.selected.Machine && slices.ContainsFunc(stored[r.key()].list, func(d projectDelivery) bool { return d.Path == rv.selected.Path }) {
				rv.owner = sid
			}
		} else if src := rv.selected.Source; src != nil && r.key() == newSessionKey(src.Kind, src.Session, src.Machine) {
			rv.owner = r.SID
		}
	}
	if sid != "" && rv.owner != sid {
		return rv, errProjectArtifactNotFound
	}
	ids, _ := json.Marshal(owners)
	keys, _ := json.Marshal(paths)
	rows, err := s.sup.db.QueryContext(ctx, `SELECT v.id,v.owner,v.machine,v.path,v.hash,v.captured,v.modified,v.delivered,v.revision,v.notes,length(b.data)
        FROM project_output_versions v JOIN project_output_blobs b ON b.hash=v.hash
        WHERE v.owner IN (SELECT value FROM json_each(?))
        AND (v.machine,v.path) IN (SELECT json_extract(value,'$[0]'),json_extract(value,'$[1]') FROM json_each(?))
        ORDER BY v.id DESC`, string(ids), string(keys))
	if err != nil {
		return rv, err
	}
	defer rows.Close()
	rv.versions = []outputVersion{}
	for rows.Next() {
		var v outputVersion
		var owner, notes string
		if err = rows.Scan(&v.ID, &owner, &v.Machine, &v.Path, &v.Hash, &v.Captured, &v.Modified, &v.Delivered, &v.Revision, &notes, &v.Size); err != nil {
			return rv, err
		}
		v.Artifact = group[[2]string{v.Machine, v.Path}]
		v.Source = sources[owner]
		if err = json.Unmarshal([]byte(notes), &v.Notes); err != nil {
			return rv, err
		}
		rv.versions = append(rv.versions, v)
	}
	return rv, rows.Err()
}

func (s *Server) superProjectReview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	fail := func(status int, reason string) { writeJSON(w, status, map[string]string{"error": reason}) }
	var req struct {
		Action   string       `json:"action"`
		Capture  bool         `json:"capture"`
		Version  int64        `json:"version"`
		Revision int          `json:"revision"`
		Notes    []outputNote `json:"notes"`
	}
	if r.Method == http.MethodPost && !decode(w, r, &req) {
		return
	}
	rv, err := s.loadOutputReview(r.Context(), r.PathValue("id"), r.PathValue("artifact"), r.URL.Query().Get("sid"))
	if errors.Is(err, errHubProjectNotFound) || errors.Is(err, errProjectArtifactNotFound) {
		fail(404, "missing")
		return
	}
	if err != nil {
		fail(500, "unavailable")
		return
	}
	db := s.sup.db
	if r.Method != http.MethodPost {
		raw := r.URL.Query().Get("version")
		if raw == "" {
			writeJSON(w, 200, map[string]any{"versions": rv.versions})
			return
		}
		req.Version, _ = strconv.ParseInt(raw, 10, 64)
	} else if req.Capture {
		id, err := s.saveOutputSnapshot(r.Context(), rv.owner, rv.selected, "", 0)
		if err != nil {
			switch err {
			case errOutputSize, errOutputQuota, errOutputFormat:
				fail(422, err.Error())
			default:
				fail(422, "unavailable")
			}
			return
		}
		writeJSON(w, 200, map[string]any{"id": id})
		return
	}
	i := slices.IndexFunc(rv.versions, func(v outputVersion) bool { return v.ID == req.Version })
	if i < 0 {
		fail(404, "missing")
		return
	}
	if r.Method != http.MethodPost {
		var data []byte
		if err := db.QueryRowContext(r.Context(), `SELECT data FROM project_output_blobs WHERE hash=?`, rv.versions[i].Hash).Scan(&data); err != nil {
			fail(404, "missing")
			return
		}
		writeJSON(w, 200, map[string]any{"data": data})
		return
	}
	if !validOutputNotes(req.Notes) {
		fail(400, "invalid")
		return
	}
	// A short lease also excludes pages opened during dispatch. In case of a
	// browser crash no automatic retry is made and the drafts stay readable.
	now, until := time.Now().Unix(), int64(0)
	if req.Action == "reserve" {
		// The reservation and the warning survive a lost response, tab crash,
		// or expired lease. A human has to clear the warning before resending.
		if slices.ContainsFunc(rv.versions[i].Notes, func(n outputNote) bool { return n.Check && !n.Sent }) {
			fail(409, "conflict")
			return
		}
		for j := range req.Notes {
			if !req.Notes[j].Sent {
				req.Notes[j].Check = true
			}
		}
		until = now + 120
	}
	notes, _ := json.Marshal(req.Notes)
	res, err := db.ExecContext(r.Context(), `UPDATE project_output_versions SET notes=?,revision=revision+1,sending=?
        WHERE id=? AND revision=? AND (sending<=? OR ?='release')`, string(notes), until, req.Version, req.Revision, now, req.Action)
	if err != nil {
		fail(500, "unavailable")
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		if rv.versions[i].Revision == req.Revision {
			fail(409, "sending")
		} else {
			fail(409, "conflict")
		}
		return
	}
	writeJSON(w, 200, map[string]int{"revision": req.Revision + 1})
}
