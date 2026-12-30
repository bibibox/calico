package calico

import (
	"context"
	"errors"
	"log"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// paneSuggestion offers the next line the user may type into a local herdr
// Codex / Claude Code pane resting on a finished turn: Codex's own composer
// prediction from the shared daemon, or the suggestion Claude Code draws in
// its empty prompt. The session always comes from the pane itself. Nothing is
// typed into the pane and nothing joins the conversation; "" when there is none.
//
// Each ask logs one line: a req the chat view echoes back with what it did
// (paneSuggestionOutcome), the result by a fixed name and how long it took.
// Never the suggestion, the conversation or an error's text.
func (s *Server) paneSuggestion(w http.ResponseWriter, r *http.Request) {
	id, req, start := r.PathValue("id"), suggestionReqs.Add(1), time.Now()
	// A Codex Responses connection can spend 15s warming up before the
	// sample itself starts. Still bound the whole ask, including reconnects.
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	text, kind, why := s.nextLineSuggestion(ctx, id)
	if why == "" {
		why = "empty"
		if text != "" {
			why = "ok"
		}
	}
	log.Printf("pane suggestion req=%d pane=%q kind=%s result=%s %dms", req, id, kind, why, time.Since(start).Milliseconds())
	writeJSON(w, 200, map[string]any{"text": text, "req": req})
}

var suggestionReqs atomic.Uint64

// nextLineSuggestion is paneSuggestion's answer, with the agent kind (codex,
// claude or other) and the step that stopped it: "" when it got an answer,
// which may be empty.
func (s *Server) nextLineSuggestion(ctx context.Context, id string) (text, kind, why string) {
	if p := s.personalByID(id); p != nil {
		if p.Status != workerStatusIdle && p.Status != workerStatusDone {
			return "", p.Kind, "busy"
		}
		text, why = s.codexSuggestion(ctx, p.Session)
		return text, p.Kind, why
	}
	if s.node || !isHubLocalPane(id) {
		return "", "", "remote"
	}
	var info struct {
		Agent agentDetail `json:"agent"`
	}
	if s.herdr.Call(ctx, "agent.get", map[string]any{"target": id}, &info) != nil {
		return "", "", ctxReason(ctx, "no_agent")
	}
	kind = deref(info.Agent.Agent)
	if kind != "codex" && kind != "claude" {
		kind = "other"
	}
	switch st := info.Agent.Status; {
	case isHubSystemName(deref(info.Agent.Name)):
		return "", kind, "system"
	case st == "blocked":
		return "", kind, "asking"
	case st != "idle" && st != "done":
		return "", kind, "busy"
	case s.herdr.idleButAsking(ctx, id):
		return "", kind, "asking"
	}
	switch kind {
	case "codex":
		tr := s.transcriptFor("suggest:"+id, id, info.Agent, map[string]*transcript{})
		if tr == nil {
			return "", kind, "no_session"
		}
		text, why = s.codexSuggestion(ctx, codexSessionID(tr.path))
	case "claude":
		text, why = s.claudeSuggestion(ctx, id)
	default:
		why = "unsupported"
	}
	return text, kind, why
}

// What the chat view did with an answer, or why a turn end asked nothing.
var suggestionOutcomes = map[string]bool{
	"shown":   true, // drawn as the composer's placeholder
	"left":    true, // the chat was left before the answer came
	"turn":    true, // a new turn had begun
	"typed":   true, // the user had started typing
	"draft":   true, // the turn ended on a draft: nothing asked
	"blocked": true, // a question ended the turn (nothing asked) or cleared the answer
	"failed":  true, // the ask itself failed
}

// paneSuggestionOutcome puts the chat view's side of a suggestion in the hub
// log next to paneSuggestion's line. Only the names above are taken.
func (s *Server) paneSuggestionOutcome(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Outcome string `json:"outcome"`
		Req     uint64 `json:"req"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !suggestionOutcomes[body.Outcome] {
		writeJSON(w, 400, map[string]any{"error": "unknown outcome"})
		return
	}
	log.Printf("pane suggestion req=%d pane=%q view=%s", body.Req, r.PathValue("id"), body.Outcome)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ctxReason names a failure without its error text, which can quote the
// conversation: the ask's own deadline or cancel, else fallback.
func ctxReason(ctx context.Context, fallback string) string {
	switch err := ctx.Err(); {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case err != nil:
		return "canceled"
	}
	return fallback
}

const codexSuggestionPrompt = "Predict the next message the user is most likely to type in this conversation: one short, natural line in the user's language, written as the user. " +
	"Output only that line, or nothing if there is no obvious next step. Do not answer it, do not call tools."

// codexSuggestion samples Codex's composer prediction for a thread the shared
// daemon already runs. thread/sample works on a throwaway copy anchored to the
// latest completed turn, so the conversation itself is never resumed or written.
// why names the step that stopped it ("" once sampled).
func (s *Server) codexSuggestion(ctx context.Context, thread string) (text, why string) {
	sock := s.codexDaemonSock()
	switch {
	case thread == "":
		return "", "no_session"
	case sock == "":
		return "", "no_daemon"
	}
	c, err := dialCodex(ctx, sock)
	if err != nil {
		return "", ctxReason(ctx, "dial_failed")
	}
	defer c.close()
	ids, err := c.loaded()
	if err != nil {
		return "", ctxReason(ctx, "loaded_failed")
	}
	if !ids[thread] {
		return "", "not_loaded"
	}
	turn, status, err := c.lastTurn(thread)
	if err != nil {
		return "", ctxReason(ctx, "turns_failed")
	}
	if turn == "" || status != "completed" {
		return "", "turn_incomplete"
	}
	return codexPrediction(ctx, thread, turn, func() (string, string) {
		return c.sampleSuggestion(thread, turn)
	})
}

func (c *codexRPC) sampleSuggestion(thread, turn string) (string, string) {
	var out struct {
		SourceTurnID string `json:"sourceTurnId"`
		Text         string `json:"text"`
	}
	params := map[string]any{
		"threadId":          thread,
		"expectedTurnId":    turn,
		"prompt":            codexSuggestionPrompt,
		"effort":            "low",
		"threadSource":      "composer_predictions",
		"turnTrigger":       "composer_predictions",
		"disableMcp":        true,
		"interruptOnCancel": true,
	}
	if model := codexLightModel(); model != "" {
		params["model"] = model
	}
	if c.call("thread/sample", params, &out) != nil {
		return "", ctxReason(c.ctx, "sample_failed")
	}
	if out.SourceTurnID != turn {
		return "", "missed_turn"
	}
	return strings.TrimSpace(out.Text), ""
}

// Share one sample across tabs while it runs. A successful empty answer
// counts too. A failed call may be retried on a later visit.
type codexPredictionResult struct {
	turn, text, why string
	done            chan struct{}
}

var codexSuggested = struct {
	sync.Mutex
	m map[string]*codexPredictionResult
}{m: map[string]*codexPredictionResult{}}

func codexPrediction(ctx context.Context, thread, turn string, sample func() (string, string)) (string, string) {
	for {
		codexSuggested.Lock()
		prev := codexSuggested.m[thread]
		if prev == nil || prev.turn != turn {
			break
		}
		done := prev.done
		codexSuggested.Unlock()
		if done != nil {
			select {
			case <-done:
				if prev.why == "canceled" && ctx.Err() == nil {
					continue // the other tab went away, try on this one's connection
				}
			case <-ctx.Done():
				return "", ctxReason(ctx, "canceled")
			}
		}
		return prev.text, prev.why
	}
	if len(codexSuggested.m) >= 256 {
		maps.DeleteFunc(codexSuggested.m, func(_ string, v *codexPredictionResult) bool { return v.done == nil })
	}
	v := &codexPredictionResult{turn: turn, done: make(chan struct{})}
	codexSuggested.m[thread] = v
	codexSuggested.Unlock()
	text, why := sample()
	codexSuggested.Lock()
	defer codexSuggested.Unlock()
	if codexSuggested.m[thread] != v {
		text, why = "", "missed_turn"
	} else if why != "" {
		delete(codexSuggested.m, thread)
	}
	v.text, v.why = text, why
	close(v.done)
	v.done = nil
	return text, why
}

// parseClaudePromptSuggestion is the suggestion Claude Code shows dim in its
// empty input box; "" when something is typed there or it is the stock hint.
func parseClaudePromptSuggestion(screen string) string {
	typed, dim, ok := promptBox(screen)
	if !ok || typed != "" || strings.HasPrefix(dim, `Try "`) {
		return ""
	}
	return dim
}

// claudeSuggestion reads the suggestion Claude Code shows (it appears about
// a second after the turn ends) without touching the terminal. why is
// read_failed when the screen never could be read.
func (s *Server) claudeSuggestion(ctx context.Context, pane string) (text, why string) {
	why = "read_failed"
	for i := 0; i < 8; i++ {
		if rr, err := s.herdr.Read(ctx, pane, "visible", "ansi", 0); err == nil {
			why = ""
			if t := parseClaudePromptSuggestion(rr.Text); t != "" {
				return t, ""
			}
		}
		select {
		case <-ctx.Done():
			return "", ctxReason(ctx, why)
		case <-time.After(500 * time.Millisecond):
		}
	}
	return "", why
}

// freshNativeLaunch prepares a user's new local Codex / Claude Code terminal
// for next-line suggestions. Codex joins the shared daemon, where
// thread/sample can reach it, but only when that daemon answers: an explicit
// --remote turns off Codex's own fallback. Its title then names its thread,
// which pairs the pane with its rollout (codex_title.go). Claude Code gets its
// native prompt suggestions unless the user already set them either way.
func (s *Server) freshNativeLaunch(ctx context.Context, kind string, args []string) ([]string, map[string]string) {
	switch kind {
	case "codex":
		if sock := s.codexDaemonSock(); sock != "" {
			dctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if c, err := dialCodex(dctx, sock); err == nil {
				c.close()
				return append(args, "--remote", "unix://"+sock, "-c", codexThreadTitleArg), nil
			}
		}
	case "claude":
		if cfg := s.readClaudeSettings(); cfg.PromptSuggestion == nil && cfg.env(claudePromptSuggestionEnv) == "" {
			return args, map[string]string{claudePromptSuggestionEnv: "true"}
		}
	}
	return args, nil
}

const claudePromptSuggestionEnv = "CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION"
