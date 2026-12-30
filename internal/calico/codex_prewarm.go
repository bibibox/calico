package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"time"
)

// A tab supplies a random token per draft configuration. Match the project
// and checked launch options too: a directory may resolve differently, or
// the Hub's default effort change, while the person is writing.
type codexDraft struct {
	token, project string
	scratch        bool
}

func (r projectLaunchRequest) codexDraft() codexDraft {
	return codexDraft{r.Warm, r.Project, r.Cwd == ""}
}

type codexPrewarms struct {
	sync.Mutex
	m map[nativeCodexOptions]*codexPrewarm
}

type codexPrewarm struct {
	expiry *time.Timer
	cancel context.CancelFunc
	ready  chan struct{}
	// Read only after ready closes. A failed attempt leaves follow nil.
	follow *codexFollow
	reply  nativeCodexReply
	layers []string
}

// No sid, scratch directory, project record or message until the normal
// launch. The page never has to await this answer, even on a fast first send.
func (s *Server) superPrewarmCodex(w http.ResponseWriter, r *http.Request) {
	var req projectLaunchRequest
	if !decode(w, r, &req) {
		return
	}
	if req.Machine != "" || req.Kind != "codex" || !opIDRe.MatchString(req.Warm) || req.Prompt != "" || req.Title != "" {
		writeJSON(w, 400, map[string]string{"error": "无效的预热请求"})
		return
	}
	st, err := s.checkProjectLaunch(r.Context(), &req)
	if err != nil || s.node || !s.nativePersonal(st.canon, st.plugin) {
		writeJSON(w, 200, map[string]bool{"accepted": false})
		return
	}
	launch := manualLaunch(st.canon, st.canon, nil, req.Model, req.Effort, nil, s.engineDefaultEfforts())
	o := nativeCodexOptions{Cwd: st.cwd, Model: launch.model, Effort: launch.effort, Permission: req.Permission, draft: req.codexDraft()}
	writeJSON(w, 200, map[string]bool{"accepted": s.prewarmCodex(o)})
}

func (s *Server) prewarmCodex(o nativeCodexOptions) bool {
	p := &s.native.warm
	p.Lock()
	defer p.Unlock()
	w := p.m[o]
	if w != nil {
		w.expiry.Stop()
		select {
		case <-w.ready:
			if w.follow == nil || w.follow.conn.closed.Load() {
				w.cancel()
				delete(p.m, o)
				w = nil
			}
		default:
		}
	}
	if w == nil {
		if len(p.m) >= 8 { // bound abandoned tabs and rapid changes of settings
			return false
		}
		if p.m == nil {
			p.m = make(map[nativeCodexOptions]*codexPrewarm)
		}
		life, cancel := context.WithCancel(s.native.ctx)
		w = &codexPrewarm{cancel: cancel, ready: make(chan struct{})}
		p.m[o] = w
		go s.prepareCodex(life, o, w)
	}
	// Renewed only while editing. Losing the tab needs no cleanup request.
	var expiry *time.Timer
	expiry = time.AfterFunc(time.Minute, func() {
		p.Lock()
		defer p.Unlock()
		if p.m[o] == w && w.expiry == expiry {
			delete(p.m, o)
			w.cancel() // drops this private subscription, never stops the daemon
		}
	})
	w.expiry = expiry
	return true
}

// Keep only the daemon's active layer identities and versions. Even with
// identical picker settings, a new profile or config edit can change access.
func (c *codexRPC) prewarmLayers(cwd string) []string {
	var out struct {
		Layers []struct {
			Name           json.RawMessage
			Version        string
			DisabledReason *string
		}
	}
	if c.call("config/read", map[string]any{"cwd": cwd, "includeLayers": true}, &out) != nil {
		return nil
	}
	var layers []string
	for _, l := range out.Layers {
		if l.DisabledReason != nil {
			continue
		}
		if len(l.Name) == 0 || l.Version == "" {
			return nil
		}
		layers = append(layers, string(l.Name)+"\n"+l.Version)
	}
	return layers
}

// A SessionEnd hook can run on unload and materialize an otherwise empty
// thread. If we cannot rule it out, prepare only the connection. A scratch
// folder also needs to wait: its name comes from the actual first prompt.
func (c *codexRPC) canPrewarmThread(cwd string) bool {
	var out struct {
		Data []struct {
			Cwd      string
			Errors   []struct{}
			Warnings []string
			Hooks    []struct{ EventName string }
		}
	}
	if cwd == "" || c.call("hooks/list", map[string]any{"cwds": []string{cwd}}, &out) != nil || len(out.Data) != 1 {
		return false
	}
	d := out.Data[0]
	if d.Cwd != cwd || d.Errors == nil || len(d.Errors) > 0 || d.Warnings == nil || len(d.Warnings) > 0 || d.Hooks == nil {
		return false
	}
	for _, h := range d.Hooks {
		if h.EventName == "" || h.EventName == "sessionEnd" {
			return false
		}
	}
	return true
}

// Leave an ordinary thread unnamed until launch. An ephemeral one cannot
// become a persistent conversation.
func (s *Server) prepareCodex(life context.Context, o nativeCodexOptions, w *codexPrewarm) {
	defer close(w.ready)
	// A launch that gives up waiting still needs the shared daemon. Let
	// that start finish under its lock, cancel only this private connection.
	ctx, end := context.WithTimeout(s.native.ctx, codexDriveWait)
	defer end()
	defer context.AfterFunc(ctx, w.cancel)()
	c, err := s.dialNativeCodex(ctx, life, true)
	if err != nil {
		w.cancel()
		return
	}
	f := s.newCodexFollow(c, w.cancel, 256)
	if c.canPrewarmThread(o.Cwd) {
		w.layers = c.prewarmLayers(o.Cwd)
	}
	if len(w.layers) > 0 {
		method, params, err := o.params("")
		if err != nil || c.call(method, params, &w.reply) != nil || w.reply.Thread.ID == "" || w.reply.Thread.Status.Type != "idle" {
			w.cancel()
			return
		}
	}
	w.follow = f
}

func (w *codexPrewarm) usable(ctx context.Context, cwd string) bool {
	c, id := w.follow.conn, w.reply.Thread.ID
	if id == "" {
		return c.ws.Ping(ctx) == nil
	}
	var now struct {
		Thread struct {
			ID, Name, Preview string
			Status            codexThreadStatus
		}
	}
	if c.call("thread/read", map[string]any{"threadId": id, "includeTurns": false}, &now) != nil {
		return false
	}
	t := now.Thread
	return t.ID == id && t.Status.Type == "idle" && t.Name == "" && t.Preview == "" && slices.Equal(w.layers, c.prewarmLayers(cwd))
}

// Remove the reservation before waiting: neither a second launch nor a
// racing expiry can take its connection. No name or message has been sent,
// so a failed prewarm can still use the ordinary launch path.
func (p *codexPrewarms) take(caller context.Context, o nativeCodexOptions) (*codexFollow, nativeCodexReply) {
	o.Name = ""
	if o.draft.scratch {
		o.Cwd = ""
	}
	p.Lock()
	w := p.m[o]
	if w != nil {
		delete(p.m, o)
		w.expiry.Stop()
	}
	p.Unlock()
	if w == nil {
		return nil, nativeCodexReply{}
	}
	// Bound both the wait for speculative work and the liveness checks.
	ctx, end := context.WithTimeout(caller, time.Second)
	defer end()
	stop := context.AfterFunc(ctx, w.cancel)
	select {
	case <-ctx.Done():
	case <-w.ready:
		if w.follow != nil && w.usable(ctx, o.Cwd) && stop() {
			return w.follow, w.reply
		}
	}
	w.cancel()
	return nil, nativeCodexReply{}
}
