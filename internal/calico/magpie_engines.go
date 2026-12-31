package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Magpie engines: Claude Code through a Magpie other than the one its own
// settings.json reaches. Every Magpie this machine finds (listMagpieSources:
// the gateways Claude Code and Codex use, and magpie.json's) that answers as
// Magpie is an engine of the new-session page, "Claude Code · <name>", with
// that Magpie's tool-calling models; Claude Code's own Magpie (by its
// address, whatever key reaches it) is none, its models list under Claude
// Code itself (claudeModels).
//
// An engine's model carries its Magpie: Calico keeps it as
// "<model>@<source id>" (magpieModelID), so a session keeps the Magpie it
// started on wherever its model is kept (the launch, its pane, history, a
// worker, the router) and reopens there, whatever the catalogs say by then.
// Claude Code gets the model alone and that Magpie's settings
// (claudeSettingsArgs); a Magpie no longer configured here starts nothing,
// rather than anywhere else.

const (
	magpieCatalogTTL     = 10 * time.Minute
	magpieCatalogRetry   = time.Minute // a source that failed is asked again no sooner
	magpieCatalogTimeout = 3 * time.Second
)

// claudeEfforts are the thinking efforts Claude Code takes.
var claudeEfforts = []string{"low", "medium", "high", "xhigh", "max"}

// magpieAtRe splits a model Calico keeps with its Magpie: the suffix is a
// source id's shape (magpieSourceID), which no model's own "@" (a Vertex
// date, say) has.
var magpieAtRe = regexp.MustCompile(`^(.+)@([a-z0-9][a-z0-9-]*-[0-9a-f]{10})$`)

func magpieModelID(model, source string) string { return model + "@" + source }

// magpieModel is one model a Magpie lists, as Claude Code can run it.
type magpieModel struct {
	opt       ModelOpt
	maxOutput int
}

// magpieCatalog is a source's models as last listed (nil: never, as when it is
// no Magpie), when it was last asked and whether that went well, and while it
// is being asked, the channel that closes then.
type magpieCatalog struct {
	models []magpieModel
	at     time.Time
	ok     bool
	asking chan struct{}
}

type magpieEngine struct {
	id, label string
	models    []ModelOpt // their IDs carry the engine's Magpie
}

type magpieListing struct {
	src    magpieSource
	models []magpieModel
}

// The picker needs Claude Code's own gateway; the engine list needs only
// the others. Ask just that set, together on a cold cache, in source order.
func (s *Server) magpieCatalogs(ctx context.Context, own bool) []magpieListing {
	qm := s.quotaMgr()
	if qm == nil {
		return nil
	}
	srcs := qm.listMagpieSources()
	claudes := map[string]bool{}
	for _, src := range srcs {
		claudes[src.baseURL] = claudes[src.baseURL] || src.claudeGateway
	}
	var lists []magpieListing
	for _, src := range srcs {
		if claudes[src.baseURL] == own {
			lists = append(lists, magpieListing{src: src})
		}
	}
	var wg sync.WaitGroup
	for i := range lists {
		wg.Go(func() { lists[i].models = qm.magpieModels(ctx, lists[i].src) })
	}
	wg.Wait()
	return lists
}

func (s *Server) magpieEngines(ctx context.Context) []magpieEngine {
	var engines []magpieEngine
	for _, list := range s.magpieCatalogs(ctx, false) {
		src := list.src
		e := magpieEngine{id: "claude-" + src.id, label: "Claude Code · " + src.name}
		for _, m := range list.models {
			opt := m.opt
			opt.ID = magpieModelID(opt.ID, src.id)
			e.models = append(e.models, opt)
		}
		if len(e.models) > 0 {
			engines = append(engines, e)
		}
	}
	return engines
}

func (s *Server) magpieEngine(ctx context.Context, id string) *magpieEngine {
	for _, e := range s.magpieEngines(ctx) {
		if e.id == id {
			return &e
		}
	}
	return nil
}

func (e *magpieEngine) serves(model string) bool {
	return slices.ContainsFunc(e.models, func(m ModelOpt) bool { return m.ID == model })
}

// info is the engine's catalog as /api/models gives one, its first model the default.
func (e *magpieEngine) info() *ModelInfo {
	return &ModelInfo{Kind: e.id, Models: e.models, Efforts: claudeEfforts, Default: e.models[0].ID}
}

// magpieLaunch is what a Claude Code launch on model id starts with: the
// model itself and its Magpie's settings when id carries one (env nil when
// it does not), or why it can't start, its Magpie gone from this machine.
// The source's address and credential come from configuration alone; its
// catalog, when known, adds the model's limits.
func (s *Server) magpieLaunch(ctx context.Context, id string) (model string, env map[string]string, err error) {
	m := magpieAtRe.FindStringSubmatch(id)
	if m == nil {
		return id, nil, nil
	}
	model, srcID := m[1], m[2]
	qm := s.quotaMgr()
	if qm == nil {
		return "", nil, fmt.Errorf("模型 %s 要经 Magpie %s 启动，这里读不到 Magpie 配置", model, srcID)
	}
	srcs := qm.listMagpieSources()
	i := slices.IndexFunc(srcs, func(src magpieSource) bool { return src.id == srcID })
	if i < 0 {
		return "", nil, fmt.Errorf("模型 %s 所在的 Magpie（%s）已不在这台电脑的配置里，没有启动；改回原来的 Magpie 配置后即可继续", model, srcID)
	}
	mm := magpieModel{opt: ModelOpt{ID: model}}
	for _, c := range qm.magpieModels(ctx, srcs[i]) {
		if c.opt.ID == model {
			mm = c
		}
	}
	return model, claudeMagpieEnv(srcs[i], mm), nil
}

// claudeMagpieEnv starts Claude Code on m through src: its own credential or
// a placeholder and no custom headers, never what Claude Code sends its own
// Magpie; every model Claude Code would pick by itself (aliases, background
// and subagent work) is m too, with m's window and output limits when known,
// and no Anthropic beta goes to a model that takes none.
func claudeMagpieEnv(src magpieSource, m magpieModel) map[string]string {
	env := map[string]string{
		"ANTHROPIC_BASE_URL":                     src.baseURL,
		"ANTHROPIC_AUTH_TOKEN":                   cmp.Or(src.key, "calico"),
		"ANTHROPIC_API_KEY":                      "",
		"ANTHROPIC_CUSTOM_HEADERS":               "",
		"ANTHROPIC_MODEL":                        "",
		"CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS": "1",
		"CLAUDE_CODE_MODEL_CAPABILITIES":         claudeCapabilities(m.opt),
	}
	for _, k := range []string{"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL",
		"ANTHROPIC_DEFAULT_FABLE_MODEL", "ANTHROPIC_SMALL_FAST_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL"} {
		env[k] = m.opt.ID
	}
	if m.opt.ContextWindow > 0 {
		env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = strconv.Itoa(m.opt.ContextWindow)
	}
	if m.maxOutput > 0 {
		env["CLAUDE_CODE_MAX_OUTPUT_TOKENS"] = strconv.Itoa(m.maxOutput)
	}
	return env
}

// claudeCapabilities declares m's efforts as CLAUDE_CODE_MODEL_CAPABILITIES does
// (claudeModels reads the same): "id=effort,xhigh_effort,max_effort".
func claudeCapabilities(m ModelOpt) string {
	var caps []string
	if slices.ContainsFunc(m.Efforts, func(e string) bool { return e == "low" || e == "medium" || e == "high" }) {
		caps = append(caps, "effort")
	}
	if slices.Contains(m.Efforts, "xhigh") {
		caps = append(caps, "xhigh_effort")
	}
	if slices.Contains(m.Efforts, "max") {
		caps = append(caps, "max_effort")
	}
	return m.ID + "=" + strings.Join(caps, ",")
}

// magpieModels is src's tool-calling models as last listed, nil until it
// lists them as a Magpie. Once that is magpieCatalogTTL old
// (magpieCatalogRetry after a failure, which keeps it) one ask at a time
// refreshes it, apart from whoever wants it; only the very first ask is
// waited for, as long as ctx lasts.
func (qm *quotaManager) magpieModels(ctx context.Context, src magpieSource) []magpieModel {
	qm.catalogMu.Lock()
	if qm.catalogs == nil {
		qm.catalogs = map[string]*magpieCatalog{}
	}
	c := qm.catalogs[src.id]
	if c == nil {
		c = &magpieCatalog{}
		qm.catalogs[src.id] = c
	}
	every := magpieCatalogRetry
	if c.ok {
		every = magpieCatalogTTL
	}
	if c.asking == nil && time.Since(c.at) >= every {
		c.asking = make(chan struct{})
		go qm.askMagpieModels(src, c)
	}
	asking := c.asking
	first := c.at.IsZero()
	qm.catalogMu.Unlock()
	if first && asking != nil {
		select {
		case <-asking:
		case <-ctx.Done():
		}
	}
	qm.catalogMu.Lock()
	defer qm.catalogMu.Unlock()
	return c.models
}

func (qm *quotaManager) askMagpieModels(src magpieSource, c *magpieCatalog) {
	models, err := qm.fetchMagpieModels(src)
	qm.catalogMu.Lock()
	defer qm.catalogMu.Unlock()
	if err == nil {
		c.models = models
	}
	c.at, c.ok = time.Now(), err == nil
	close(c.asking)
	c.asking = nil
}

func (qm *quotaManager) fetchMagpieModels(src magpieSource) ([]magpieModel, error) {
	ctx, cancel := context.WithTimeout(context.Background(), magpieCatalogTimeout)
	defer cancel()
	client := &http.Client{
		Transport:     qm.magpieTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if ok, err := magpieProbe(ctx, client, src); err != nil || !ok {
		return nil, cmp.Or(err, error(errMagpieNotMagpie))
	}
	code, body, err := magpieDo(ctx, client, src, http.MethodGet, "/v1/models")
	if err != nil || code != http.StatusOK {
		return nil, cmp.Or(err, error(errMagpieBadData))
	}
	var res struct {
		Data []struct {
			ID              string   `json:"id"`
			DisplayName     string   `json:"display_name"`
			ContextWindow   int      `json:"context_window"`
			MaxOutputTokens int      `json:"max_output_tokens"`
			ReasoningLevels []string `json:"reasoning_levels"`
			ToolCall        *bool    `json:"tool_call"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &res) != nil {
		return nil, errMagpieBadData
	}
	models := []magpieModel{}
	for _, d := range res.Data {
		if d.ID == "" || !launchModelOK(d.ID, "") || d.ToolCall != nil && !*d.ToolCall { // an agent runs on its tools
			continue
		}
		efforts := []string{} // none: it takes no effort of its own
		for _, e := range d.ReasoningLevels {
			if slices.Contains(claudeEfforts, e) {
				efforts = append(efforts, e)
			}
		}
		models = append(models, magpieModel{
			opt:       ModelOpt{ID: d.ID, Label: d.DisplayName, Efforts: efforts, ContextWindow: d.ContextWindow},
			maxOutput: d.MaxOutputTokens,
		})
	}
	return models, nil
}
