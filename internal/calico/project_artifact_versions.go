package calico

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A project's artifacts fall into groups, each the versions of one file.
// Delivered files join on their own only when one session delivered them to
// one directory of one machine under one name and extension but each with a
// distinct version number (r-v1.md, r-v2.md); nothing else is guessed. By
// hand, POST {id, linkWith} joins the groups of two shown artifacts, and
// {id, unlink} takes one out of its group, and out of joining on its own for
// good, the rest staying together. Groups are kept by artifact id within the
// project (project_artifact_groups) and hold removed members too, so removing
// or restoring one leaves the rest as they are; only shown artifacts list
// their group, and only alongside another shown one. No old version is kept:
// a file delivered before at the same path tells only when (previousAt).

var artifactVersionRe = regexp.MustCompile(`^(.+[-_ .][vV])(\d{1,9})$`)

// artifactGroupRow is how an artifact was grouped by hand: grp, the group it
// was joined to ("" none), and auto, whether it still joins on its own. One
// with no row joins on its own.
type artifactGroupRow struct {
	grp  string
	auto bool
}

// artifactVersion is the key a delivered file a joins its other versions by
// (its source session, machine, directory, name up to the version number and
// extension) and its version number; ok is false for any other artifact.
func artifactVersion(a projectArtifact) (key string, v int, ok bool) {
	if a.Source == nil || a.Path == "" {
		return "", 0, false
	}
	dir, base := path.Split(a.Path)
	ext := path.Ext(base)
	m := artifactVersionRe.FindStringSubmatch(strings.TrimSuffix(base, ext))
	if m == nil {
		return "", 0, false
	}
	v, _ = strconv.Atoi(m[2])
	s := a.Source // its machine is a's
	return strings.Join([]string{s.Kind, s.Machine, s.Session, dir, m[1], ext}, "\x00"), v, true
}

// loadArtifactGroups reads how project's artifacts were grouped by hand, by id.
func loadArtifactGroups(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, project string) (map[string]artifactGroupRow, error) {
	rows, err := q.Query(`SELECT artifact, grp, auto FROM project_artifact_groups WHERE project = ?`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]artifactGroupRow{}
	for rows.Next() {
		var id string
		var g artifactGroupRow
		if err := rows.Scan(&id, &g.grp, &g.auto); err != nil {
			return nil, err
		}
		out[id] = g
	}
	return out, rows.Err()
}

// artifactGroups names the group of each artifact of list, removed ones
// included, "" for one alone: artifacts joined by hand (manual) or on their
// own, and any joined to either, are one group.
func artifactGroups(project string, list []projectArtifact, manual map[string]artifactGroupRow) []string {
	up := make([]int, len(list)) // union-find
	for i := range up {
		up[i] = i
	}
	root := func(i int) int {
		for up[i] != i {
			up[i] = up[up[i]]
			i = up[i]
		}
		return i
	}
	names, first := make([]string, len(list)), map[string]int{}
	join := func(name string, i int) {
		if j, ok := first[name]; ok {
			up[root(i)] = root(j)
		} else {
			first[name] = i
		}
		if names[i] == "" || name < names[i] {
			names[i] = name
		}
	}
	type version struct{ i, v int }
	sets := map[string][]version{}
	for i, a := range list {
		g, has := manual[a.ID]
		if g.grp != "" {
			join(g.grp, i)
		}
		if k, v, ok := artifactVersion(a); ok && (!has || g.auto) {
			sets[k] = append(sets[k], version{i, v})
		}
	}
	for k, set := range sets {
		seen := map[int]bool{}
		for _, x := range set {
			seen[x.v] = true
		}
		if len(seen) < len(set) {
			continue // a version number twice: no telling which is which
		}
		name := projectItemID("v", project, k)
		for _, x := range set {
			join(name, x.i)
		}
	}
	size, name := map[int]int{}, map[int]string{}
	for i := range list {
		r := root(i)
		size[r]++
		if n := names[i]; n != "" && (name[r] == "" || n < name[r]) {
			name[r] = n
		}
	}
	out := make([]string, len(list))
	for i := range list {
		if r := root(i); size[r] > 1 {
			out[i] = name[r]
		}
	}
	return out
}

// showArtifactGroups lists the group of each shown artifact of list that
// shares it with another shown one.
func showArtifactGroups(list []projectArtifact, groups []string) {
	shown := map[string]int{}
	for i, a := range list {
		if !a.removed && groups[i] != "" {
			shown[groups[i]]++
		}
	}
	for i := range list {
		if g := groups[i]; !list[i].removed && shown[g] > 1 {
			list[i].Group = g
		}
	}
}

// saveProjectArtifactGroup joins the groups of project's shown artifacts
// req.ID and req.LinkWith, or takes req.ID out of its group for good, all of
// list, in one transaction with the groups as stored by then. The rest of the
// group it leaves is kept together by hand, should req.ID have held it. One
// of them removed since list was read is not found, and nothing is written.
func saveProjectArtifactGroup(db *sql.DB, project string, req *projectArtifactRequest, list []projectArtifact) error {
	at := func(id string) int {
		return slices.IndexFunc(list, func(a projectArtifact) bool { return a.ID == id && !a.removed })
	}
	i, j := at(req.ID), at(req.LinkWith) // no artifact's id is ""
	if i < 0 || req.LinkWith != "" && j < 0 {
		return errProjectArtifactNotFound
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, k := range []int{i, j} {
		if k < 0 {
			continue
		}
		var removed bool // a delivery never pinned nor removed has no row
		err := tx.QueryRow(`SELECT removed FROM project_artifacts WHERE project = ? AND machine = ? AND path = ? AND url = ?`,
			project, list[k].Machine, list[k].Path, list[k].URL).Scan(&removed)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		} else if removed {
			return errProjectArtifactNotFound
		}
	}
	manual, err := loadArtifactGroups(tx, project)
	if err != nil {
		return err
	}
	groups := artifactGroups(project, list, manual)
	members := func(k int) []string {
		var ids []string
		for m, a := range list {
			if m == k || groups[k] != "" && groups[m] == groups[k] {
				ids = append(ids, a.ID)
			}
		}
		return ids
	}
	if j >= 0 {
		err = joinArtifacts(tx, project, slices.Concat(members(i), members(j)), manual)
	} else {
		if rest := slices.DeleteFunc(members(i), func(id string) bool { return id == req.ID }); len(rest) > 1 {
			err = joinArtifacts(tx, project, rest, manual)
		}
		if err == nil {
			_, err = tx.Exec(`INSERT INTO project_artifact_groups (project, artifact, grp, auto) VALUES (?, ?, '', 0)
				ON CONFLICT (project, artifact) DO UPDATE SET grp = '', auto = 0`, project, req.ID)
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// joinArtifacts puts ids into one group by hand, with every other artifact
// already in a group by hand with any of them. Whether each joins on its own
// stays as it was.
func joinArtifacts(tx *sql.Tx, project string, ids []string, manual map[string]artifactGroupRow) error {
	var grps []string
	for _, id := range ids {
		if g := manual[id].grp; g != "" {
			grps = append(grps, g)
		}
	}
	slices.Sort(grps)
	to := rand.Text()
	if grps = slices.Compact(grps); len(grps) > 0 {
		to, grps = grps[0], grps[1:]
	}
	for _, g := range grps {
		if _, err := tx.Exec(`UPDATE project_artifact_groups SET grp = ? WHERE project = ? AND grp = ?`, to, project, g); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if _, err := tx.Exec(`INSERT INTO project_artifact_groups (project, artifact, grp, auto) VALUES (?, ?, ?, 1)
			ON CONFLICT (project, artifact) DO UPDATE SET grp = excluded.grp`, project, id, to); err != nil {
			return err
		}
	}
	return nil
}
