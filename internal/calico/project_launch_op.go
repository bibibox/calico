package calico

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"
)

// A first send shares the operation IDs, replay cache and durable deduplication
// of sessionCommand. There is no session to lock until this operation starts it.
func (s *Server) projectLaunchOperation(w http.ResponseWriter, r *http.Request, id string, req projectLaunchRequest) {
	if crossSite(r) || !opIDRe.MatchString(id) {
		badCommand(w, "invalid launch operation")
		return
	}
	unlock, err := s.commands.lock(r.Context(), []string{"write " + id})
	if err != nil {
		unknownOperation(w)
		return
	}
	defer unlock()
	o := &opWriter{ResponseWriter: w, note: &opNote{}}
	r = r.WithContext(context.WithValue(r.Context(), opNoteKey{}, o.note))
	input, _ := json.Marshal(req)
	s.operation(o, r, id, "project-launch", commandTarget{}, input, func(w http.ResponseWriter, r *http.Request, _ commandTarget, _ json.RawMessage) {
		s.launchProjectSession(w, r, req)
	})
	o.finish()
	if o.rec == nil { // replay, conflict or an operation from before a restart
		return
	}
	// Persist only the outcome and the run. Never store the prompt, paths or
	// the error (which may quote the prompt). Validation can fail before a
	// session is reserved. An earlier reservation follows any session merge.
	v := launchResult(o.rec)
	if v.Delivery != "" && v.Delivery != "accepted" {
		if _, err := s.sup.db.Exec(`INSERT INTO project_launch_ops (op, delivery, binding) VALUES (?, ?, ?)
			ON CONFLICT(op) DO UPDATE SET delivery=excluded.delivery, binding=excluded.binding`, id, v.Delivery, v.Binding); err != nil {
			log.Printf("record launch outcome: %v", err)
		}
	}
}

// The same final answer ends both an early (NDJSON) and a plain launch.
type projectLaunchResult struct {
	Binding, Delivery, Error, Warning string
}

func launchResult(rec *opRecord) (v projectLaunchResult) {
	b := bytes.TrimSpace(rec.body)
	json.Unmarshal(b[bytes.LastIndexByte(b, '\n')+1:], &v)
	return v
}

// superProjectLaunch only looks up a receipt. A missing operation can still
// arrive, and a launch interrupted by a Hub restart may already have sent.
// Neither is a refusal. Never point at a pane that has changed hands.
func (s *Server) superProjectLaunch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.Header.Get(opHeader)
	if crossSite(r) || r.URL.RawQuery != "" || !opIDRe.MatchString(id) {
		badCommand(w, "invalid launch operation")
		return
	}
	s.commands.mu.Lock()
	running := s.commands.m["write "+id] != nil
	s.commands.mu.Unlock()
	var sid, binding, delivery string
	err := s.sup.db.QueryRowContext(r.Context(), `SELECT coalesce(s.id,''), l.binding, l.delivery
		FROM project_launch_ops l LEFT JOIN sessions s ON s.id=l.sid WHERE l.op=?`, id).Scan(&sid, &binding, &delivery)
	v := map[string]any{}
	var result projectLaunchResult
	if err == nil {
		if rec := s.ops.get(id, time.Now()); rec != nil {
			result = launchResult(rec)
		}
		if sid != "" {
			if p := s.personalByID(personalID(sid)); p != nil && (binding == "" || p.Binding == binding) {
				v = p.reply()
			} else if pane, b := s.sessionWriter(sid, ""); pane != "" && (binding == "" || b == binding) {
				v["pane_id"], v["binding"] = pane, b
			}
			if !running || v["binding"] != nil {
				v["sid"] = sid
			}
		}
	}
	switch delivery {
	case "written", "confirmed", "held":
		v["sent"] = true
	case "rejected":
		v["sent"], v["error"] = false, cmp.Or(result.Error, result.Warning, "首条消息未发送")
	default:
		if running {
			delivery, v["starting"] = "accepted", true
		} else {
			delivery, v["error"] = "unknown", "无法确认首条消息是否送达，请先核对会话，避免重复发送"
		}
	}
	if result.Warning != "" {
		v["warning"] = result.Warning
	}
	v["delivery"] = delivery
	writeJSON(w, http.StatusOK, v)
}
