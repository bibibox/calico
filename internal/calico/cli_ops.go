package calico

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

const pinUsageText = `usage: calico pin <subcommand|entry-id> [flags]

Manage pinned chat:main messages, pinned topics, and pending reminders.

Subcommands & forms:
  ls | list [--json]
      List pinned messages, pinned topics, and active pending reminders.

  [--off|--unpin] [--json] <entry-id>
      Pin (default) or unpin (--off/--unpin) a chat:main message.

  unpin | rm [--topic] [--json] <entry-id | topic>
      Unpin a chat:main message, or unpin a topic with --topic.

  topic [--off|--unpin|--toggle] [--json] <topic>
  --topic [--off|--unpin|--toggle] [--json] <topic>
      Pin (default), unpin (--off/--unpin), or toggle (--toggle) a topic.

  dismiss [--all] [--thread <id>] [--json] [<entry-id> ...]
      Dismiss one or more pending reminders (--opt / --check).
`

const dismissUsageText = `usage: calico dismiss [--all] [--thread <id>] [--json] [<entry-id> ...]

Dismiss one or more active pending reminders (--opt / --check) in chat.
Accepts space- or comma-separated entry IDs (e.g. e123 e456 or e123,e456) to clear stale or resolved cards.

Flags:
  --all             Dismiss all pending reminders (optionally scoped by --thread)
  --thread <id>     Scope --all to a specific thread (default: chat:main)
  --json            Output raw JSON response
`

const quotaUsageText = `usage: calico quota [flags]

Inspect normalized, PII-free account subscription quota (strictly read-only).
Does not consume model tokens or modify any engine, model, permission, or credential config.

Flags:
  --machine <id|name|all>
      Query a specific paired computer, or "all" for hub + all online nodes (default: local hub)
  --all
      Shorthand for --machine all
  --agent <kind>
      Filter output to a single agent kind (e.g. claude, codex, agy, cursor, or plugin id)
  --kind <kind>
      Alias for --agent
  --sync
      Wait for a synchronous refresh if the cached snapshot is stale (>3m)
  --json
      Output raw JSON snapshot
`

const enginesUsageText = `usage: calico engines [ls|list|models] [flags]

Inspect installed Router-capable engines and available models (strictly read-only).
Switching engines, changing default models, permission modes, credentials, or
command overrides is intentionally not exposed via CLI; use the Web UI settings.

Subcommands:
  ls | list [--json]
      List installed Router-capable engines and show which engine is currently active (default).

  models [--machine <id|name>] [--refresh] [--json] <kind>
      Inspect available models and thinking effort levels for an engine kind.
`

const renameUsageText = `usage: calico rename <subcommand> [flags] [args]

Read or update safe display names and aliases. Strictly limited to display
nicknames/aliases; never changes routing IDs, credentials, permissions, default
models, or external allowlists.

Subcommands:
  show | ls [--json]
      Show the current assistant nickname, hub alias, and paired device aliases.

  assistant [--clear] [--json] [<name>]
      Set or --clear the assistant display nickname (max 24 chars; leaves avatar unchanged).

  hub [--clear] [--json] [<alias>]
      Set or --clear the hub computer's display alias (max 40 chars).

  machine [--clear] [--json] <id> [<alias>]
      Set or --clear a paired computer's display alias (max 40 chars; accepts "hub" for local).

  device [--clear] [--json] <id> [<alias>]
      Set or --clear a paired browser/phone/computer device display alias (max 40 chars).
`

type cliAPICaller func(method, path string, body any) ([]byte, error)
type cliAPITimeoutCaller func(method, path string, body any, timeout time.Duration) ([]byte, error)

func writeCLIJSONLine(out io.Writer, raw []byte) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		_, err := io.WriteString(out, "{}\n")
		return err
	}
	_, err := io.WriteString(out, trimmed+"\n")
	return err
}

func isCLIHelpToken(s string) bool {
	switch strings.TrimSpace(s) {
	case "-h", "--help", "help":
		return true
	default:
		return false
	}
}

// ---------------------------------------------------------------- calico pin / calico dismiss

func cliPin(args []string) error {
	return runPinCLI(args, cliCall, os.Stdout, os.Stderr)
}

func cliDismiss(args []string) error {
	return runDismissCLI(args, cliCall, os.Stdout, os.Stderr)
}

func runPinCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 || isCLIHelpToken(args[0]) {
		_, err := fmt.Fprint(stdout, pinUsageText)
		return err
	}
	switch args[0] {
	case "ls", "list":
		return runPinListCLI(args[1:], call, stdout, stderr)
	case "dismiss":
		return runDismissCLI(args[1:], call, stdout, stderr)
	case "topic":
		return runPinMutateCLI(args[1:], call, stdout, stderr, true, false)
	case "unpin", "rm", "remove":
		return runPinMutateCLI(args[1:], call, stdout, stderr, false, true)
	default:
		return runPinMutateCLI(args, call, stdout, stderr, false, false)
	}
}

func runPinListCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("pin ls", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: calico pin ls [--json]\n")
		fs.PrintDefaults()
	}
	asJSON := fs.Bool("json", false, "output raw JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	b, err := call(http.MethodGet, "/api/super/pins", nil)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeCLIJSONLine(stdout, b)
	}
	var view superPinsView
	if err := json.Unmarshal(b, &view); err != nil {
		return fmt.Errorf("decode pins response: %w", err)
	}
	return writePinListOutput(stdout, view)
}

func writePinListOutput(out io.Writer, view superPinsView) error {
	if len(view.Pinned) == 0 && len(view.PinnedTopics) == 0 && len(view.Pending) == 0 {
		_, err := fmt.Fprintln(out, "No pinned messages, pinned topics, or pending reminders.")
		return err
	}
	wroteSection := false
	if len(view.Pinned) > 0 {
		fmt.Fprintf(out, "Pinned messages (%d):\n", len(view.Pinned))
		for _, item := range view.Pinned {
			ts := "-"
			if !item.At.IsZero() {
				ts = item.At.Format("2006-01-02 15:04")
			}
			meta := item.Role
			if tp := oneLine(item.Topic); tp != "" {
				if meta != "" {
					meta += " · " + tp
				} else {
					meta = tp
				}
			}
			sum := clipWorkerSummaryRunes(oneLine(item.Summary), 100)
			if meta != "" {
				fmt.Fprintf(out, "  %s  %s  (%s)  %s\n", item.ID, ts, meta, sum)
			} else {
				fmt.Fprintf(out, "  %s  %s  %s\n", item.ID, ts, sum)
			}
		}
		wroteSection = true
	}
	if len(view.PinnedTopics) > 0 {
		if wroteSection {
			fmt.Fprintln(out)
		}
		fmt.Fprintf(out, "Pinned topics (%d):\n", len(view.PinnedTopics))
		for _, topic := range view.PinnedTopics {
			fmt.Fprintf(out, "  - %s\n", topic)
		}
		wroteSection = true
	}
	if len(view.Pending) > 0 {
		if wroteSection {
			fmt.Fprintln(out)
		}
		fmt.Fprintf(out, "Pending reminders (%d):\n", len(view.Pending))
		for _, item := range view.Pending {
			ts := "-"
			if !item.At.IsZero() {
				ts = item.At.Format("2006-01-02 15:04")
			}
			kind := item.Kind
			if kind == "" {
				if item.Check {
					kind = "check"
				} else {
					kind = "opt"
				}
			}
			sum := clipWorkerSummaryRunes(oneLine(item.Summary), 100)
			if tp := oneLine(item.Topic); tp != "" {
				fmt.Fprintf(out, "  %s  %s  [%s · %s]  %s\n", item.ID, ts, kind, tp, sum)
			} else {
				fmt.Fprintf(out, "  %s  %s  [%s]  %s\n", item.ID, ts, kind, sum)
			}
		}
	}
	return nil
}

func runPinMutateCLI(args []string, call cliAPICaller, stdout, stderr io.Writer, forceTopic, forceOff bool) error {
	fs := flag.NewFlagSet("pin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, pinUsageText)
	}
	off := fs.Bool("off", false, "unpin the message or topic")
	unpin := fs.Bool("unpin", false, "alias for --off")
	topicMode := fs.Bool("topic", false, "target a topic name instead of a message entry id")
	toggle := fs.Bool("toggle", false, "toggle pinned state (valid with --topic / pin topic)")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(
		args,
		nil,
		map[string]bool{"off": true, "unpin": true, "topic": true, "toggle": true, "json": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	isTopic := forceTopic || *topicMode
	wantOff := forceOff || *off || *unpin
	if *toggle && !isTopic {
		return fmt.Errorf("--toggle is only supported with --topic (try: calico pin --help)")
	}
	if *toggle && wantOff {
		return fmt.Errorf("--toggle cannot be combined with --off/--unpin")
	}

	if isTopic {
		topic := cleanPinnedTopicName(strings.Join(fs.Args(), " "))
		if topic == "" {
			return fmt.Errorf("topic name is required (usage: calico pin --topic [--off|--toggle] <topic>)")
		}
		body := map[string]any{"topic": topic}
		if !*toggle {
			body["pinned"] = !wantOff
		}
		b, err := call(http.MethodPost, "/api/super/topics/pin", body)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeCLIJSONLine(stdout, b)
		}
		var res struct {
			Topic        string   `json:"topic"`
			Pinned       bool     `json:"pinned"`
			PinnedTopics []string `json:"pinned_topics"`
		}
		if err := json.Unmarshal(b, &res); err != nil {
			return fmt.Errorf("decode topic pin response: %w", err)
		}
		name := orStr(res.Topic, topic)
		if res.Pinned {
			fmt.Fprintf(stdout, "pinned topic: %s (total: %d)\n", name, len(res.PinnedTopics))
		} else {
			fmt.Fprintf(stdout, "unpinned topic: %s (total: %d)\n", name, len(res.PinnedTopics))
		}
		return nil
	}

	if fs.NArg() != 1 {
		return fmt.Errorf("entry id is required (usage: calico pin [--off] <entry-id>)")
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" {
		return fmt.Errorf("entry id is required")
	}
	wantPinned := !wantOff
	b, err := call(http.MethodPost, "/api/super/pin", map[string]any{
		"id":     id,
		"pinned": wantPinned,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeCLIJSONLine(stdout, b)
	}
	if wantPinned {
		fmt.Fprintf(stdout, "pinned message: %s\n", id)
	} else {
		fmt.Fprintf(stdout, "unpinned message: %s\n", id)
	}
	return nil
}

func runDismissCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 || isCLIHelpToken(args[0]) {
		_, err := fmt.Fprint(stdout, dismissUsageText)
		return err
	}
	fs := flag.NewFlagSet("dismiss", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, dismissUsageText)
	}
	all := fs.Bool("all", false, "dismiss all active pending reminders")
	thread := fs.String("thread", "", "scope --all to a specific thread (default: chat:main)")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(
		args,
		map[string]bool{"thread": true},
		map[string]bool{"all": true, "json": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	ids := cleanEntryIDList(fs.Args())
	th := strings.TrimSpace(*thread)
	if *all && len(ids) > 0 {
		return fmt.Errorf("--all cannot be combined with explicit entry ids")
	}
	if !*all && len(ids) == 0 {
		return fmt.Errorf("entry id or --all is required (try: calico dismiss --help)")
	}
	if th != "" && !*all && len(ids) == 1 {
		// Single-id dismiss operates by exact entry id; keep --thread scoped to batch/all.
		return fmt.Errorf("--thread is only used with --all or multiple entry ids")
	}

	if !*all && len(ids) == 1 {
		b, err := call(http.MethodPost, "/api/super/dismiss", map[string]any{"id": ids[0]})
		if err != nil {
			return err
		}
		if *asJSON {
			return writeCLIJSONLine(stdout, b)
		}
		fmt.Fprintf(stdout, "dismissed reminder: %s\n", ids[0])
		return nil
	}

	payload := map[string]any{}
	if th != "" {
		payload["thread"] = th
	}
	if len(ids) > 0 {
		payload["ids"] = ids
	}
	b, err := call(http.MethodPost, "/api/super/dismiss-all", payload)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeCLIJSONLine(stdout, b)
	}
	var res struct {
		Dismissed []string `json:"dismissed"`
		Count     int      `json:"count"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return fmt.Errorf("decode dismiss-all response: %w", err)
	}
	n := res.Count
	if n == 0 && len(res.Dismissed) > 0 {
		n = len(res.Dismissed)
	}
	if n == 0 {
		fmt.Fprintln(stdout, "no pending reminders to dismiss")
		return nil
	}
	fmt.Fprintf(stdout, "dismissed %d %s: %s\n", n, pluralWord(n, "reminder", "reminders"), strings.Join(res.Dismissed, ", "))
	return nil
}

// ---------------------------------------------------------------- calico quota (read-only)

func cliQuota(args []string) error {
	return runQuotaCLI(args, cliCallWithTimeout, os.Stdout, os.Stderr)
}

func normalizeCLIQuotaAgentFilter(raw string) string {
	k := strings.ToLower(strings.TrimSpace(raw))
	if k == "" {
		return ""
	}
	if canon, ok := kinds[k]; ok {
		return canon
	}
	return k
}

func matchesQuotaAgentFilter(ag AgentQuota, filter string) bool {
	if filter == "" {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(ag.Kind), filter) ||
		strings.EqualFold(normalizeCLIQuotaAgentFilter(ag.Kind), filter) {
		return true
	}
	for _, ak := range ag.AgentKinds {
		if strings.EqualFold(strings.TrimSpace(ak), filter) ||
			strings.EqualFold(normalizeCLIQuotaAgentFilter(ak), filter) {
			return true
		}
	}
	return false
}

func filterQuotaSnapshot(snap QuotaSnapshot, filter string) QuotaSnapshot {
	if filter == "" {
		return snap
	}
	out := snap
	if len(snap.Agents) > 0 {
		filtered := make([]AgentQuota, 0, len(snap.Agents))
		for _, ag := range snap.Agents {
			if matchesQuotaAgentFilter(ag, filter) {
				filtered = append(filtered, ag)
			}
		}
		out.Agents = filtered
	} else {
		out.Agents = []AgentQuota{}
	}
	if len(snap.Machines) > 0 {
		machines := make([]MachineQuota, 0, len(snap.Machines))
		for _, m := range snap.Machines {
			mc := m
			filtered := make([]AgentQuota, 0, len(m.Agents))
			for _, ag := range m.Agents {
				if matchesQuotaAgentFilter(ag, filter) {
					filtered = append(filtered, ag)
				}
			}
			mc.Agents = filtered
			machines = append(machines, mc)
		}
		out.Machines = machines
	}
	return out
}

func runQuotaCLI(args []string, call cliAPITimeoutCaller, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) > 0 && isCLIHelpToken(args[0]) {
		_, err := fmt.Fprint(stdout, quotaUsageText)
		return err
	}
	fs := flag.NewFlagSet("quota", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, quotaUsageText)
	}
	machine := fs.String("machine", "", `target machine id/name or "all"`)
	all := fs.Bool("all", false, `shorthand for --machine all`)
	agent := fs.String("agent", "", "filter by agent kind (e.g. claude, codex, agy, cursor)")
	kind := fs.String("kind", "", "alias for --agent")
	syncMode := fs.Bool("sync", false, "synchronously refresh stale quota before returning")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(
		args,
		map[string]bool{"machine": true, "agent": true, "kind": true},
		map[string]bool{"all": true, "sync": true, "json": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("calico quota is read-only and accepts flags only; unexpected arguments: %s (try: calico quota --help)", strings.Join(fs.Args(), " "))
	}

	mach := strings.TrimSpace(*machine)
	if strings.EqualFold(mach, "hub") || strings.EqualFold(mach, "local") {
		mach = ""
	}
	if *all {
		if mach != "" && !strings.EqualFold(mach, "all") {
			return fmt.Errorf("--all cannot be combined with --machine %q", mach)
		}
		mach = "all"
	}
	agentFilter := normalizeCLIQuotaAgentFilter(*agent)
	kindFilter := normalizeCLIQuotaAgentFilter(*kind)
	if agentFilter != "" && kindFilter != "" && agentFilter != kindFilter {
		return fmt.Errorf("--agent %q conflicts with --kind %q", *agent, *kind)
	}
	if agentFilter == "" {
		agentFilter = kindFilter
	}

	q := url.Values{}
	if mach != "" {
		q.Set("machine", mach)
	}
	if *syncMode {
		q.Set("sync", "1")
	}
	path := "/api/quota"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	timeout := 30 * time.Second
	if *syncMode {
		timeout = quotaAllRefreshTimeout + 10*time.Second
	}
	b, err := call(http.MethodGet, path, nil, timeout)
	if err != nil {
		return err
	}
	var snap QuotaSnapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		return fmt.Errorf("decode quota response: %w", err)
	}
	if agentFilter != "" {
		snap = filterQuotaSnapshot(snap, agentFilter)
	}
	if *asJSON {
		enc, err := json.Marshal(snap)
		if err != nil {
			return err
		}
		return writeCLIJSONLine(stdout, enc)
	}
	return writeQuotaCLIOutput(stdout, snap)
}

func formatCompactTokenCount(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", float64(n)/1_000_000_000)
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func writeQuotaAgents(out io.Writer, agents []AgentQuota, indent string) {
	if len(agents) == 0 {
		fmt.Fprintf(out, "%s(no quota agents)\n", indent)
		return
	}
	for _, ag := range agents {
		title := orStr(strings.TrimSpace(ag.Name), strings.TrimSpace(ag.Kind))
		header := fmt.Sprintf("%s%s", indent, title)
		if ag.Kind != "" && !strings.EqualFold(title, ag.Kind) {
			header += fmt.Sprintf(" (%s)", ag.Kind)
		}
		var meta []string
		if ag.Status != "" {
			meta = append(meta, ag.Status)
		}
		if ag.Plan != "" {
			meta = append(meta, "plan="+ag.Plan)
		}
		if ag.Source != "" {
			meta = append(meta, "source="+ag.Source)
		}
		if ag.Stale {
			meta = append(meta, "stale")
		}
		if len(meta) > 0 {
			header += "  [" + strings.Join(meta, " · ") + "]"
		}
		fmt.Fprintln(out, header)
		for _, pool := range ag.Pools {
			poolIndent := indent + "  "
			if pool.Group != "" || len(pool.Models) > 0 {
				lbl := pool.Group
				if len(pool.Models) > 0 {
					modelsStr := strings.Join(pool.Models, ", ")
					if lbl != "" {
						lbl += " (" + modelsStr + ")"
					} else {
						lbl = modelsStr
					}
				}
				fmt.Fprintf(out, "%s%s:\n", poolIndent, lbl)
				poolIndent += "  "
			}
			for _, w := range pool.Windows {
				lbl := orStr(strings.TrimSpace(w.Label), strings.TrimSpace(w.ID))
				line := fmt.Sprintf("%s- %s: %d%% remaining", poolIndent, lbl, w.RemainingPct)
				if w.Over {
					line += " [OVER]"
				}
				if w.Enforcing {
					line += " [enforcing]"
				}
				if w.ResetsAt != nil && strings.TrimSpace(*w.ResetsAt) != "" {
					line += " (resets " + strings.TrimSpace(*w.ResetsAt) + ")"
				}
				fmt.Fprintln(out, line)
			}
		}
		if note := oneLine(ag.Note); note != "" {
			fmt.Fprintf(out, "%s  note: %s\n", indent, note)
		}
	}
}

func writeQuotaTokenUsage(out io.Writer, u *QuotaTokenUsage, indent string) {
	if u == nil || (u.TodayTokens <= 0 && u.WeekTokens <= 0) {
		return
	}
	fmt.Fprintf(out, "%sToken usage: today %s · week %s\n", indent, formatCompactTokenCount(u.TodayTokens), formatCompactTokenCount(u.WeekTokens))
}

func writeQuotaCLIOutput(out io.Writer, snap QuotaSnapshot) error {
	if len(snap.Machines) > 0 {
		for i, m := range snap.Machines {
			if i > 0 {
				fmt.Fprintln(out)
			}
			var tags []string
			if m.Local {
				tags = append(tags, "local")
			}
			if m.Online {
				tags = append(tags, "online")
			} else {
				tags = append(tags, "offline")
			}
			if m.Stale {
				tags = append(tags, "stale")
			}
			if m.Refreshing {
				tags = append(tags, "refreshing")
			}
			name := orStr(strings.TrimSpace(m.Name), orStr(strings.TrimSpace(m.Machine), "hub"))
			fmt.Fprintf(out, "=== %s (%s) ===\n", name, strings.Join(tags, ", "))
			if m.UpdatedAt != "" {
				fmt.Fprintf(out, "  updated_at: %s\n", m.UpdatedAt)
			}
			if m.Error != "" {
				fmt.Fprintf(out, "  error: %s\n", oneLine(m.Error))
			}
			writeQuotaAgents(out, m.Agents, "  ")
			writeQuotaTokenUsage(out, m.TokenUsage, "  ")
		}
		return nil
	}
	var hdr []string
	if snap.UpdatedAt != "" {
		hdr = append(hdr, "updated_at="+snap.UpdatedAt)
	}
	if snap.Stale {
		hdr = append(hdr, "stale")
	}
	if snap.Refreshing {
		hdr = append(hdr, "refreshing")
	}
	if len(hdr) > 0 {
		fmt.Fprintf(out, "Quota (%s):\n", strings.Join(hdr, " · "))
	}
	writeQuotaAgents(out, snap.Agents, "")
	writeQuotaTokenUsage(out, snap.TokenUsage, "")
	return nil
}

// ---------------------------------------------------------------- calico engines (read-only)

func cliEngines(args []string) error {
	return runEnginesCLI(args, cliCall, os.Stdout, os.Stderr)
}

type routerEnginesResponse struct {
	Engines []RouterEngineView `json:"engines"`
	Current string             `json:"current"`
}

func runEnginesCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) > 0 && isCLIHelpToken(args[0]) {
		_, err := fmt.Fprint(stdout, enginesUsageText)
		return err
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return runEnginesListCLI(args, call, stdout, stderr)
	}
	switch args[0] {
	case "ls", "list":
		return runEnginesListCLI(args[1:], call, stdout, stderr)
	case "models":
		return runEnginesModelsCLI(args[1:], call, stdout, stderr)
	case "switch", "set", "use", "default", "override", "config", "edit", "enable", "disable", "add", "remove":
		return fmt.Errorf("calico engines is strictly read-only; %q is not permitted via CLI (use Web UI settings)", args[0])
	default:
		return fmt.Errorf("unknown engines subcommand %q (supported: ls, models; try: calico engines --help)", args[0])
	}
}

func runEnginesListCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("engines ls", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: calico engines [ls|list] [--json]\n")
		fs.PrintDefaults()
	}
	asJSON := fs.Bool("json", false, "output raw JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s (try: calico engines --help)", strings.Join(fs.Args(), " "))
	}
	b, err := call(http.MethodGet, "/api/super/engines", nil)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeCLIJSONLine(stdout, b)
	}
	var resp routerEnginesResponse
	if err := json.Unmarshal(b, &resp); err != nil {
		return fmt.Errorf("decode engines response: %w", err)
	}
	if len(resp.Engines) == 0 {
		if resp.Current != "" {
			fmt.Fprintf(stdout, "Current router engine: %s\n", resp.Current)
		}
		fmt.Fprintln(stdout, "No installed Router-capable engines detected.")
		return nil
	}
	if resp.Current != "" {
		fmt.Fprintf(stdout, "Active router engine: %s\n", resp.Current)
	}
	for _, eng := range resp.Engines {
		mark := " "
		if strings.EqualFold(eng.Kind, resp.Current) {
			mark = "*"
		}
		kindType := "builtin"
		switch {
		case eng.Plugin:
			if eng.Protocol != "" {
				kindType = "plugin/" + eng.Protocol
			} else {
				kindType = "plugin"
			}
		case eng.Custom:
			kindType = "custom"
		}
		detail := eng.Bin
		if eng.OverrideCommand != "" {
			if detail != "" {
				detail = fmt.Sprintf("override=%s (%s)", eng.OverrideCommand, detail)
			} else {
				detail = "override=" + eng.OverrideCommand
			}
		}
		label := orStr(strings.TrimSpace(eng.Label), eng.Kind)
		if detail != "" {
			fmt.Fprintf(stdout, "%s %-14s %-16s [%s]  %s\n", mark, eng.Kind, label, kindType, detail)
		} else {
			fmt.Fprintf(stdout, "%s %-14s %-16s [%s]\n", mark, eng.Kind, label, kindType)
		}
	}
	return nil
}

func runEnginesModelsCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("engines models", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: calico engines models [--machine <id|name>] [--refresh] [--json] <kind>\n")
		fs.PrintDefaults()
	}
	kindFlag := fs.String("kind", "", "engine kind (e.g. claude, codex, antigravity, cursor, pi, omp, or plugin id)")
	machine := fs.String("machine", "", "optional paired machine id")
	refresh := fs.Bool("refresh", false, "bypass model catalog cache and re-probe")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(
		args,
		map[string]bool{"kind": true, "machine": true},
		map[string]bool{"refresh": true, "json": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	kind := strings.TrimSpace(*kindFlag)
	if kind != "" && fs.NArg() > 0 {
		return fmt.Errorf("specify engine kind either as --kind or as a positional argument, not both")
	}
	if kind == "" {
		if fs.NArg() != 1 {
			return fmt.Errorf("engine kind is required (usage: calico engines models [--machine <id>] [--refresh] [--json] <kind>)")
		}
		kind = strings.TrimSpace(fs.Arg(0))
	}
	if kind == "" {
		return fmt.Errorf("engine kind is required")
	}
	q := url.Values{}
	q.Set("kind", kind)
	if m := strings.TrimSpace(*machine); m != "" && !strings.EqualFold(m, "hub") && !strings.EqualFold(m, "local") {
		q.Set("machine", m)
	}
	if *refresh {
		q.Set("refresh", "1")
	}
	b, err := call(http.MethodGet, "/api/models?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeCLIJSONLine(stdout, b)
	}
	var info ModelInfo
	if err := json.Unmarshal(b, &info); err != nil {
		return fmt.Errorf("decode models response: %w", err)
	}
	fmt.Fprintf(stdout, "Engine: %s\n", orStr(info.Kind, kind))
	if info.Default != "" {
		fmt.Fprintf(stdout, "Default model: %s\n", info.Default)
	}
	if info.DefaultEffort != "" {
		fmt.Fprintf(stdout, "Default effort: %s\n", info.DefaultEffort)
	}
	if len(info.Efforts) > 0 {
		fmt.Fprintf(stdout, "Efforts: %s\n", strings.Join(info.Efforts, ", "))
	}
	if len(info.Models) == 0 {
		fmt.Fprintln(stdout, "Models: (none reported)")
		return nil
	}
	fmt.Fprintf(stdout, "Models (%d):\n", len(info.Models))
	for _, m := range info.Models {
		mark := " "
		if info.Default != "" && m.ID == info.Default {
			mark = "*"
		}
		var extras []string
		if m.Label != "" && !strings.EqualFold(m.Label, m.ID) {
			extras = append(extras, m.Label)
		}
		if m.Note != "" {
			extras = append(extras, oneLine(m.Note))
		}
		if m.Efforts != nil {
			if len(m.Efforts) == 0 {
				extras = append(extras, "efforts=none")
			} else if !slices.Equal(m.Efforts, info.Efforts) {
				extras = append(extras, "efforts="+strings.Join(m.Efforts, "/"))
			}
		}
		if m.ContextWindow > 0 {
			extras = append(extras, fmt.Sprintf("ctx=%dk", m.ContextWindow/1000))
		}
		if len(extras) > 0 {
			fmt.Fprintf(stdout, " %s %s  (%s)\n", mark, m.ID, strings.Join(extras, " · "))
		} else {
			fmt.Fprintf(stdout, " %s %s\n", mark, m.ID)
		}
	}
	return nil
}

// ---------------------------------------------------------------- calico rename (safe display names only)

func cliRename(args []string) error {
	return runRenameCLI(args, cliCall, os.Stdout, os.Stderr)
}

func runRenameCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 || isCLIHelpToken(args[0]) {
		_, err := fmt.Fprint(stdout, renameUsageText)
		return err
	}
	switch args[0] {
	case "show", "ls", "list", "get":
		return runRenameShowCLI(args[1:], call, stdout, stderr)
	case "assistant":
		return runRenameAssistantCLI(args[1:], call, stdout, stderr)
	case "hub":
		return runRenameHubCLI(args[1:], call, stdout, stderr)
	case "machine":
		return runRenameMachineCLI(args[1:], call, stdout, stderr)
	case "device":
		return runRenameDeviceCLI(args[1:], call, stdout, stderr)
	default:
		return fmt.Errorf("unknown rename target %q (supported: show, assistant, hub, machine, device; try: calico rename --help)", args[0])
	}
}

type renameShowDevice struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Alias  string `json:"alias,omitempty"`
	OS     string `json:"os,omitempty"`
	Online bool   `json:"online,omitempty"`
}

type renameShowDevicesResponse struct {
	Hub struct {
		Name  string `json:"name"`
		Alias string `json:"alias,omitempty"`
	} `json:"hub"`
	Devices []renameShowDevice `json:"devices"`
}

func runRenameShowCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("rename show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: calico rename show [--json]\n")
		fs.PrintDefaults()
	}
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	idBytes, err := call(http.MethodGet, "/api/identity", nil)
	if err != nil {
		return err
	}
	var ident IdentityView
	if err := json.Unmarshal(idBytes, &ident); err != nil {
		return fmt.Errorf("decode identity response: %w", err)
	}
	devBytes, err := call(http.MethodGet, "/api/devices", nil)
	if err != nil {
		return err
	}
	var devs renameShowDevicesResponse
	if err := json.Unmarshal(devBytes, &devs); err != nil {
		return fmt.Errorf("decode devices response: %w", err)
	}
	if *asJSON {
		out := map[string]any{
			"assistant": map[string]any{
				"name":           ident.Name,
				"assistant_name": ident.AssistantName,
				"default_name":   ident.DefaultName,
				"max_name_runes": ident.MaxNameRunes,
			},
			"hub": map[string]any{
				"name":  devs.Hub.Name,
				"alias": devs.Hub.Alias,
			},
			"devices": devs.Devices,
		}
		enc, err := json.Marshal(out)
		if err != nil {
			return err
		}
		return writeCLIJSONLine(stdout, enc)
	}
	assistantDisplay := orStr(ident.Name, DefaultAssistantName)
	if ident.AssistantName != "" {
		fmt.Fprintf(stdout, "Assistant: %s (custom)\n", assistantDisplay)
	} else {
		fmt.Fprintf(stdout, "Assistant: %s (default)\n", assistantDisplay)
	}
	if devs.Hub.Alias != "" {
		fmt.Fprintf(stdout, "Hub:       %s (hostname: %s)\n", devs.Hub.Alias, orStr(devs.Hub.Name, "local"))
	} else {
		fmt.Fprintf(stdout, "Hub:       %s (default)\n", orStr(devs.Hub.Name, "local"))
	}
	if len(devs.Devices) == 0 {
		fmt.Fprintln(stdout, "Devices:   (none paired)")
		return nil
	}
	fmt.Fprintf(stdout, "Devices (%d):\n", len(devs.Devices))
	for _, d := range devs.Devices {
		status := ""
		if d.Kind == "machine" {
			if d.Online {
				status = ", online"
			} else {
				status = ", offline"
			}
		} else if d.OS != "" {
			status = ", " + d.OS
		}
		if d.Alias != "" {
			fmt.Fprintf(stdout, "  %-16s [%s%s]  %s (default: %s)\n", d.ID, d.Kind, status, d.Alias, d.Name)
		} else {
			fmt.Fprintf(stdout, "  %-16s [%s%s]  %s\n", d.ID, d.Kind, status, d.Name)
		}
	}
	return nil
}

func runRenameAssistantCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("rename assistant", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: calico rename assistant [--clear] [--json] [<name>]\n")
		fs.PrintDefaults()
	}
	clearFlag := fs.Bool("clear", false, "clear custom nickname and restore built-in default")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(
		args,
		nil,
		map[string]bool{"clear": true, "json": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	rawName := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if *clearFlag && rawName != "" {
		return fmt.Errorf("--clear cannot be combined with a name")
	}
	if !*clearFlag && rawName == "" {
		return fmt.Errorf("name is required (or pass --clear to restore default)")
	}
	norm, err := NormalizeAssistantName(rawName)
	if err != nil {
		return err
	}
	b, err := call(http.MethodPost, "/api/identity", map[string]any{
		"assistant_name": norm,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeCLIJSONLine(stdout, b)
	}
	var ident IdentityView
	if err := json.Unmarshal(b, &ident); err != nil {
		return fmt.Errorf("decode identity response: %w", err)
	}
	if ident.AssistantName == "" {
		fmt.Fprintf(stdout, "assistant name reset to default (%s)\n", orStr(ident.Name, DefaultAssistantName))
	} else {
		fmt.Fprintf(stdout, "assistant name set to %q\n", ident.Name)
	}
	return nil
}

func runRenameHubCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("rename hub", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: calico rename hub [--clear] [--json] [<alias>]\n")
		fs.PrintDefaults()
	}
	clearFlag := fs.Bool("clear", false, "clear custom hub display alias and restore hostname")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(
		args,
		nil,
		map[string]bool{"clear": true, "json": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	rawAlias := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if *clearFlag && rawAlias != "" {
		return fmt.Errorf("--clear cannot be combined with an alias")
	}
	if !*clearFlag && rawAlias == "" {
		return fmt.Errorf("alias is required (or pass --clear to restore hostname)")
	}
	alias, ok := NormalizeDeviceAlias(rawAlias)
	if !ok {
		return fmt.Errorf("alias exceeds %d characters", MaxDeviceAliasRunes)
	}
	b, err := call(http.MethodPost, "/api/machine/rename", map[string]any{
		"id":    "",
		"alias": alias,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeCLIJSONLine(stdout, b)
	}
	if alias == "" {
		fmt.Fprintln(stdout, "hub display alias cleared (using hostname)")
	} else {
		fmt.Fprintf(stdout, "hub display alias set to %q\n", alias)
	}
	return nil
}

func runRenameMachineCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("rename machine", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: calico rename machine [--clear] [--json] <id> [<alias>]\n")
		fs.PrintDefaults()
	}
	clearFlag := fs.Bool("clear", false, "clear custom computer display alias")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(
		args,
		nil,
		map[string]bool{"clear": true, "json": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("machine id is required (usage: calico rename machine [--clear] <id> [<alias>])")
	}
	targetID := strings.TrimSpace(fs.Arg(0))
	if targetID == "" {
		return fmt.Errorf("machine id is required")
	}
	rawAlias := strings.TrimSpace(strings.Join(fs.Args()[1:], " "))
	if *clearFlag && rawAlias != "" {
		return fmt.Errorf("--clear cannot be combined with an alias")
	}
	if !*clearFlag && rawAlias == "" {
		return fmt.Errorf("alias is required (or pass --clear to restore default)")
	}
	alias, ok := NormalizeDeviceAlias(rawAlias)
	if !ok {
		return fmt.Errorf("alias exceeds %d characters", MaxDeviceAliasRunes)
	}
	apiID := targetID
	if strings.EqualFold(targetID, "hub") || strings.EqualFold(targetID, "local") {
		apiID = ""
	}
	b, err := call(http.MethodPost, "/api/machine/rename", map[string]any{
		"id":    apiID,
		"alias": alias,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeCLIJSONLine(stdout, b)
	}
	label := targetID
	if apiID == "" {
		label = "hub"
	}
	if alias == "" {
		fmt.Fprintf(stdout, "machine %s display alias cleared\n", label)
	} else {
		fmt.Fprintf(stdout, "machine %s display alias set to %q\n", label, alias)
	}
	return nil
}

func runRenameDeviceCLI(args []string, call cliAPICaller, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("rename device", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: calico rename device [--clear] [--json] <id> [<alias>]\n")
		fs.PrintDefaults()
	}
	clearFlag := fs.Bool("clear", false, "clear custom device display alias")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(
		args,
		nil,
		map[string]bool{"clear": true, "json": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("device id is required (usage: calico rename device [--clear] <id> [<alias>])")
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" {
		return fmt.Errorf("device id is required")
	}
	rawAlias := strings.TrimSpace(strings.Join(fs.Args()[1:], " "))
	if *clearFlag && rawAlias != "" {
		return fmt.Errorf("--clear cannot be combined with an alias")
	}
	if !*clearFlag && rawAlias == "" {
		return fmt.Errorf("alias is required (or pass --clear to restore default)")
	}
	alias, ok := NormalizeDeviceAlias(rawAlias)
	if !ok {
		return fmt.Errorf("alias exceeds %d characters", MaxDeviceAliasRunes)
	}
	b, err := call(http.MethodPost, "/api/devices/"+url.PathEscape(id)+"/rename", map[string]any{
		"alias": alias,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeCLIJSONLine(stdout, b)
	}
	if alias == "" {
		fmt.Fprintf(stdout, "device %s display alias cleared\n", id)
	} else {
		fmt.Fprintf(stdout, "device %s display alias set to %q\n", id, alias)
	}
	return nil
}
