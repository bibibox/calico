package calico

import (
	"slices"
	"strings"
)

// Agent launch planning: what an agent starts or resumes with. Each entry
// point (router launch and self-heal, the memory dream, worker spawn and
// self-heal, the web launcher) reads its own state under its own locks and
// runs its own launcher; the plans here only decide the settings snapshot,
// inherited and default model/effort, the effort an agent can take, and
// permission and resume flags. Entry points differ on purpose, so each keeps
// its own strategy below instead of one generic path.

// ---------------------------------------------------------------- router

// routerLaunchPlan is one router launch decided from a single settings
// snapshot, quota fallback included. run and config record that snapshot;
// argv adds the session to reopen, per launch.
type routerLaunchPlan struct {
	args   []string           // RouterArgs, then model/effort/permission flags; no resume args
	run    [2]string          // recorded as router_run
	config routerLaunchConfig // recorded as router_launch
}

func (sp *Super) routerLaunchPlanFor(st Settings) routerLaunchPlan {
	return routerLaunchPlan{
		args:   sp.routerArgsFor(st),
		run:    [2]string{st.RouterModel, sp.resolveEffortForEngine(st.RouterKind, st.RouterModel, st.RouterEffort, st.EngineDefaultEfforts)},
		config: sp.routerLaunchConfigFor(st),
	}
}

// argv reopens session, if any, with the planned flags. Native resume args go
// first: codex's resume is a subcommand.
func (p routerLaunchPlan) argv(kind, session string) []string {
	return append(resumeArgs(kind, session), p.args...)
}

// routerArgsFor: the extra launch flags plus the chosen model, effort, and
// bypass flag of st's router, through a local standalone plugin's own flags
// when the router is one.
func (sp *Super) routerArgsFor(st Settings) []string {
	effort := sp.resolveEffortForEngine(st.RouterKind, st.RouterModel, st.RouterEffort, st.EngineDefaultEfforts)
	if p := sp.localStandalonePluginFor(st.RouterKind); p != nil {
		args := append(append([]string{}, st.RouterArgs...), modelArgsForPlugin(p, st.RouterModel, effort)...)
		return withBypassPlugin(args, p, st.AskPermissions)
	}
	return builtinLaunchArgs(st.RouterArgs, st.RouterKind, st.RouterModel, effort, st.AskPermissions)
}

// builtinLaunchArgs: extra (copied, never appended to), then a built-in
// agent's model/effort flags and, unless permissions are asked for, its
// bypass flag.
func builtinLaunchArgs(extra []string, kind, model, effort string, ask bool) []string {
	args := append(append([]string{}, extra...), modelArgs(kind, model, effort)...)
	return withBypass(args, kind, ask)
}

// dreamArgsLocked: the daily memory dream runs as Calico's own agent but on
// the model its workers use. Calico itself is tuned for quick routing;
// tidying memory is judgement work that runs once a day with nobody waiting.
// The worker model applies only when workers run the router's built-in kind,
// and then on the primary router's extra args and permission setting, with
// no plugin or quota fallback involved; otherwise the dream takes the router
// args, fallback included. The memory allow-list goes by the configured
// router kind, fallback or not: a Claude router may run calico and tidy its
// memory without a prompt.
func (sp *Super) dreamArgsLocked() []string {
	args := sp.dreamRunLocked()
	if kinds[sp.st.Settings.RouterKind] == "claude" && sp.dir != "" {
		args = append(args, "--allowedTools", strings.Join(calicoAllow(sp.bin, memoryRules(sp.routerDir())...), ","))
	}
	return args
}

// dreamRunLocked is the launch flags the Dream runs with: the worker's model
// and effort on the primary router's kind when the worker lends them
// (workerLendsDreamModel), otherwise the router's own launch, quota fallback
// included.
func (sp *Super) dreamRunLocked() []string {
	st := sp.st.Settings
	if workerLendsDreamModel(st) {
		effort := resolveEngineEffort(st.RouterKind, st.WorkerModel, st.WorkerEffort, st.EngineDefaultEfforts)
		return builtinLaunchArgs(st.RouterArgs, st.RouterKind, st.WorkerModel, effort, st.AskPermissions)
	}
	return sp.routerArgsFor(sp.effectiveRouterSettingsLocked())
}

// workerLendsDreamModel: the Dream runs on the worker model and effort when
// workers run the router's built-in kind with a model of their own;
// otherwise on the router's.
func workerLendsDreamModel(st Settings) bool {
	return st.WorkerModel != "" && kinds[st.RouterKind] != "" && kinds[st.WorkerKind] == kinds[st.RouterKind]
}

// ---------------------------------------------------------------- workers and manual agents

// recordedRun is the model/effort a worker was launched for: its explicit
// pair, or when neither was set, the pair it last ran with.
func recordedRun(model, effort string, run *[2]string) (string, string) {
	if model == "" && effort == "" && run != nil {
		return run[0], run[1]
	}
	return model, effort
}

// inheritRun: resuming old keeps a requested model/effort as is; only when
// neither was requested does it take old's recorded pair.
func inheritRun(model, effort string, old *Worker) (string, string) {
	if model != "" || effort != "" {
		return model, effort
	}
	return recordedRun(old.Model, old.Effort, old.Run)
}

// agentLaunchPlan is how one agent starts: the run it records and its flags.
type agentLaunchPlan struct {
	canon         string
	model, effort string   // the run, as recorded for the worker and pane
	flags         []string // model/effort/permission flags; a manual launch's end with the caller's args
	bypass        bool     // TUI plugins: apply the plugin's bypass env
}

// argv reopens session, if any, with the planned flags. Native resume args go
// first: codex's resume is a subcommand. Each call builds a fresh slice, so a
// retried start never stacks flags.
func (p agentLaunchPlan) argv(session string) []string {
	return append(resumeArgs(p.canon, session), p.flags...)
}

// nativeArgv is argv for a worker on the native launcher. Reporting back is
// part of the job, so a Claude worker may run bin without a permission prompt.
func (p agentLaunchPlan) nativeArgv(session, bin string) []string {
	args := p.argv(session)
	if p.canon == "claude" {
		args = append(args, "--allowedTools", strings.Join(calicoAllow(bin), ","))
	}
	return args
}

// tuiOverride is a TUI plugin's launch override with this launch's model,
// effort and, when bypassing, permission env.
func (p agentLaunchPlan) tuiOverride(spec *AgentPluginSpec) EngineLaunchOverride {
	return applyTUIPluginEnv(spec.toLaunchOverride(), spec, p.model, p.effort, p.bypass)
}

// spawnLaunch plans a spawn, new or resumed by `spawn --resume`, of kind
// (canonical canon; local or remote when a plugin). The default model and
// effort apply to the default kind of worker only, each filling its own empty
// field; the effort is then kept only where the agent takes one, falling back
// to its engine default (Settings.EngineDefaultEfforts), then a plugin's own. A
// remote TUI plugin gets no flags: its node expands model, effort and
// permissions.
func spawnLaunch(st Settings, kind, canon string, local *AgentPluginSpec, remote *AgentPluginView, model, effort string) agentLaunchPlan {
	defCanon := kinds[st.WorkerKind]
	if defCanon == "" {
		defCanon = st.WorkerKind
	}
	if canon == defCanon {
		if model == "" {
			model = st.WorkerModel
		}
		if effort == "" {
			effort = st.WorkerEffort
		}
	}
	switch {
	case local != nil:
		effort = resolvePluginEffort(kind, model, effort, local.supportsEffort(), local.DefaultEffort, st.EngineDefaultEfforts)
	case remote != nil:
		effort = resolvePluginEffort(kind, model, effort, remote.supportsEffort(), remote.DefaultEffort, st.EngineDefaultEfforts)
	default:
		effort = resolveEngineEffort(kind, model, effort, st.EngineDefaultEfforts)
	}
	ask := st.AskPermissions
	p := agentLaunchPlan{canon: canon, model: model, effort: effort, bypass: !ask}
	switch {
	case local != nil:
		p.flags = withBypassPlugin(modelArgsForPlugin(local, model, effort), local, ask)
	case remote != nil:
		if remote.Protocol == "acp" {
			if m := strings.TrimSpace(model); m != "" {
				p.flags = append(p.flags, "--model", m)
			}
			if e := strings.TrimSpace(effort); e != "" {
				p.flags = append(p.flags, "--effort", e)
			}
			if !ask {
				p.flags = append(p.flags, "-y")
			}
		}
	default:
		p.flags = withBypass(modelArgs(kind, model, effort), kind, ask)
	}
	return p
}

// selfHealLaunch plans relaunching live worker w, which lost its bypass flag:
// the model/effort it runs with, no defaults, and the bypass flag restored
// regardless of the permission setting.
func selfHealLaunch(w *Worker, canon string) agentLaunchPlan {
	model, effort := w.Model, w.Effort
	if w.Run != nil {
		model, effort = w.Run[0], w.Run[1]
	}
	return agentLaunchPlan{canon: canon, model: model, effort: effort, flags: withBypass(modelArgs(w.Kind, model, effort), w.Kind, false)}
}

// manualLaunch plans a web launcher start of kind (canonical canon, plugin
// when local standalone), fresh or reopening a history session whose resume
// args come in extra. flags are the final launch args: the model/effort
// flags, then extra. Effort is kept only where the agent takes it. A
// bridge/ACP agent reopening a session with no model or effort chosen gets no
// model flags, keeping the session's own; a built-in bridge counts any
// requested effort as a choice, an ACP plugin only one it takes. No
// permission flags or bypass env: whoever is at the launcher answers the
// prompts. With no effort chosen a fresh launch takes the engine default
// (defaults: Settings.EngineDefaultEfforts), then a plugin's own.
func manualLaunch(kind, canon string, plugin *AgentPluginSpec, model, effort string, extra []string, defaults map[string]string) agentLaunchPlan {
	p := agentLaunchPlan{canon: canon, model: model}
	if plugin != nil {
		if plugin.supportsEffort() {
			p.effort = strings.TrimSpace(effort)
		}
		if !(plugin.Protocol == "acp" && model == "" && p.effort == "" && contains(extra, "--resume")) {
			p.effort = resolvePluginEffort(kind, model, effort, plugin.supportsEffort(), plugin.DefaultEffort, defaults)
			p.flags = modelArgsForPlugin(plugin, model, p.effort)
		}
	} else {
		reopen := isBridgeKind(canon) && model == "" && effort == "" && contains(extra, "--resume")
		if reopen {
			p.effort = effectiveEffort(kind, model, effort)
		} else {
			p.effort = resolveEngineEffort(kind, model, effort, defaults)
			p.flags = modelArgs(kind, model, p.effort)
		}
	}
	p.flags = append(p.flags, extra...)
	return p
}

// ---------------------------------------------------------------- permissions a person picks

// launchPermissions are the permission modes a person may start a fresh
// agent in, or change a session here to (changeModel), by canonical kind: the
// ones its own desktop app offers, in its order, each as the flags that set
// it. "" (no flags, the agent's own setting) is always allowed and the
// default. Nothing else is passed through, and the mode holds for that run
// only. An old one is no longer offered, but a session in it reopens in it.
// Codex's that ask say whom (approvals_reviewer) too: left out, the user's
// config.toml would. Claude Code's bypass goes by
// --permission-mode, which leaves folder trust alone; agy's only flag for it
// is --dangerously-skip-permissions, so a launch with a mode skips
// trustForStart (withoutFolderTrust), and its --mode has no name for the one
// that asks.
var launchPermissions = map[string][]struct {
	id   string
	args []string
	old  bool
}{
	"claude": {
		{id: "default", args: []string{"--permission-mode", "default"}},
		{id: "acceptEdits", args: []string{"--permission-mode", "acceptEdits"}},
		{id: "plan", args: []string{"--permission-mode", "plan"}},
		{id: "auto", args: []string{"--permission-mode", "auto"}},
		{id: "bypassPermissions", args: []string{"--permission-mode", "bypassPermissions"}},
		{id: "dontAsk", args: []string{"--permission-mode", "dontAsk"}, old: true},
	},
	"codex": {
		{id: "auto", args: []string{"--sandbox", "workspace-write", "--ask-for-approval", "on-request", "-c", "approvals_reviewer=user"}},
		{id: "auto-review", args: []string{"--sandbox", "workspace-write", "--ask-for-approval", "on-request", "-c", "approvals_reviewer=auto_review"}},
		{id: "full-access", args: []string{"--sandbox", "danger-full-access", "--ask-for-approval", "never"}},
		{id: "read-only", args: []string{"--sandbox", "read-only", "--ask-for-approval", "on-request", "-c", "approvals_reviewer=user"}, old: true},
	},
	"agy": {
		{id: "request-review", args: []string{"--settings", `{"agentMode":"","toolPermission":"request-review"}`}},
		{id: "auto", args: []string{"--mode", "auto"}},
		{id: "bypass", args: []string{"--dangerously-skip-permissions"}},
	},
}

// launchPermsVersion is what a node says to be offered launchPermissions
// (X-Calico-Launch-Permission): raised when a mode is added, goes or changes,
// as an older node would refuse it or start another.
const launchPermsVersion = "2"

// launchPermissionArgs: the flags for mode on canon, or false when canon has
// no such mode.
func launchPermissionArgs(canon, mode string) ([]string, bool) {
	if mode == "" {
		return nil, true
	}
	for _, p := range launchPermissions[canon] {
		if p.id == mode {
			return slices.Clone(p.args), true
		}
	}
	return nil, false
}

// launchModelOK: a model and effort picked for a launch, each one argument
// (modelNameRe) that can't pass for a flag either, as
// --dangerously-skip-permissions would, which trustForStart takes for a bypass.
func launchModelOK(model, effort string) bool {
	return modelNameRe.MatchString(model) && modelNameRe.MatchString(effort) &&
		!strings.HasPrefix(model, "-") && !strings.HasPrefix(effort, "-")
}

// launchPermissionIDs lists the modes each kind offers on the page.
func launchPermissionIDs() map[string][]string {
	out := map[string][]string{}
	for k, ps := range launchPermissions {
		for _, p := range ps {
			if !p.old {
				out[k] = append(out[k], p.id)
			}
		}
	}
	return out
}
