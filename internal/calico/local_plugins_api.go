package calico

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *Server) localPluginRoutes(mux *http.ServeMux) {
	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.auth(h)) }
	api("GET /api/super/plugins", s.superPluginsList)
	api("GET /api/super/plugins/doctor", s.superPluginsDoctor)
	api("POST /api/super/plugins/install/preview", s.superPluginsInstallPreview)
	api("POST /api/super/plugins/install", s.superPluginsInstallConfirm)
	api("POST /api/super/plugins/update", s.superPluginsUpdateAll)
	api("POST /api/super/plugins/{id}/action", s.superPluginAction)
	api("POST /api/super/plugins/{id}/autostart", s.superPluginAutoStart)
	api("GET /api/super/plugins/{id}/config", s.superPluginGetConfig)
	api("POST /api/super/plugins/{id}/config", s.superPluginSaveConfig)
	api("GET /api/super/plugins/{id}/logs", s.superPluginLogs)
	api("POST /api/super/plugins/{id}/update", s.superPluginUpdate)
	api("DELETE /api/super/plugins/{id}", s.superPluginDelete)

	// Authenticated Hub reverse proxy for local loopback plugin web UIs.
	for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		mux.Handle(m+" /plugins/{id}", s.pluginAuth(http.HandlerFunc(s.pluginProxyRedirect)))
		mux.Handle(m+" /plugins/{id}/", s.pluginAuth(http.HandlerFunc(s.pluginProxy)))
	}
}

func (s *Server) writeLocalPluginError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	sec := s.sup.secretStore()
	msg := redactPluginText(sec, err.Error())
	var bad *localPluginBadRequestError
	var nf *localPluginNotFoundError
	var conf *localPluginConflictError
	switch {
	case errors.As(err, &bad):
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg})
	case errors.As(err, &nf):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": msg})
	case errors.As(err, &conf):
		writeJSON(w, http.StatusConflict, map[string]any{"error": msg})
	default:
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": msg})
	}
}

func (s *Server) superPluginsList(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	timeout := localPluginStatusMaxTimeout + 5*time.Second
	if refresh {
		timeout = localPluginStatusMaxTimeout*2 + 5*time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	resp := pm.List(ctx, refresh)
	if refresh {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	writeJSONETag(w, r, resp)
}

func (s *Server) superPluginAction(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Action string `json:"action"`
	}
	if !decode(w, r, &body) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), localPluginActionTimeout+localPluginStatusMaxTimeout)
	defer cancel()
	view, out, err := pm.Action(ctx, id, body.Action)
	if err != nil {
		s.writeLocalPluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"plugin": view,
		"output": out,
	})
}

func (s *Server) superPluginAutoStart(w http.ResponseWriter, r *http.Request) {
	if s.sup == nil || s.sup.plugins == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		AutoStart bool `json:"auto_start"`
	}
	if !decode(w, r, &body) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), localPluginStatusMaxTimeout+5*time.Second)
	defer cancel()
	view, err := s.sup.plugins.SetAutoStart(ctx, id, body.AutoStart)
	if err != nil {
		s.writeLocalPluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"plugin": view,
	})
}

func (s *Server) superPluginGetConfig(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	resp, err := pm.GetConfig(id)
	if err != nil {
		s.writeLocalPluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) superPluginSaveConfig(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var req LocalPluginConfigSaveRequest
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), localPluginActionTimeout+localPluginStatusMaxTimeout)
	defer cancel()
	cfgResp, view, err := pm.SaveConfig(ctx, id, req)
	if err != nil {
		s.writeLocalPluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"schema":      cfgResp.Schema,
		"values":      cfgResp.Values,
		"secret_set":  cfgResp.SecretSet,
		"config_path": cfgResp.ConfigPath,
		"plugin":      view,
	})
}

func (s *Server) superPluginLogs(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	lines := 0
	if q := strings.TrimSpace(r.URL.Query().Get("lines")); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 {
			lines = n
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	resp, err := pm.GetLogs(ctx, id, lines)
	if err != nil {
		s.writeLocalPluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) superPluginsInstallPreview(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	var req struct {
		Source string `json:"source"`
		Ref    string `json:"ref"`
	}
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), localPluginInstallTimeout+5*time.Second)
	defer cancel()
	resp, err := pm.PreviewInstall(ctx, req.Source, req.Ref)
	if err != nil {
		s.writeLocalPluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) superPluginsInstallConfirm(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	var req LocalPluginInstallRequest
	if !decode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), localPluginInstallTimeout+10*time.Second)
	defer cancel()
	installed, out, err := pm.ConfirmInstall(ctx, req)
	if err != nil {
		s.writeLocalPluginError(w, err)
		return
	}
	if installed == nil {
		installed = []LocalPluginView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"plugins": installed,
		"output":  out,
	})
}

func (s *Server) superPluginUpdate(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var req LocalPluginUpdateRequest
	raw, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), localPluginInstallTimeout+10*time.Second)
	defer cancel()
	resp, err := pm.Update(ctx, id, req)
	if err != nil {
		s.writeLocalPluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) superPluginsUpdateAll(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	var req LocalPluginBatchUpdateRequest
	raw, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 32768))
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), localPluginBatchUpdateTimeout+10*time.Second)
	defer cancel()
	resp, err := pm.UpdateAll(ctx, req)
	if err != nil {
		s.writeLocalPluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) superPluginDelete(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	keepConfig := true
	if q := strings.TrimSpace(r.URL.Query().Get("keep_config")); q != "" {
		keepConfig = q != "0" && !strings.EqualFold(q, "false")
	}
	ctx, cancel := context.WithTimeout(r.Context(), localPluginInstallTimeout+5*time.Second)
	defer cancel()
	if err := pm.Uninstall(ctx, id, keepConfig); err != nil {
		s.writeLocalPluginError(w, err)
		return
	}
	s.sup.mu.Lock()
	if strings.EqualFold(strings.TrimSpace(s.sup.st.Settings.DefaultWebPlugin), id) {
		s.sup.st.Settings.DefaultWebPlugin = ""
		s.sup.changedLocked()
	}
	s.sup.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"id":          id,
		"keep_config": keepConfig,
	})
}

func (s *Server) superPluginsDoctor(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	ctx, cancel := context.WithTimeout(r.Context(), localPluginActionTimeout+localPluginStatusMaxTimeout)
	defer cancel()
	resp, err := pm.Doctor(ctx, id)
	if err != nil {
		s.writeLocalPluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
