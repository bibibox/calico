package calico

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

const prefsUsageText = `usage: calico prefs <get|set> [flags]

Manage Hub-synced whitelisted UI appearance and copy preferences (real-time SSE sync
across all open desktop/mobile/tablet clients). Strictly limited to visual & copy
preferences; cannot view or modify security, permission, model, token, or engine settings.

Subcommands:
  get [--json]
      Show current Hub UI preferences.

  set [flags]
      Update one or more whitelisted UI preferences (partial update).
      --coat <id>
          Coat palette: calico | ginger | silver-shaded | russian-blue | ragdoll | black-cat
      --phrase-pack <id>
          Thinking phrase style: calico | minimal | neko | anime | worker | custom
      --phrase-custom <text>
          Custom thinking phrases (newline-separated, max 60 lines, 48 chars/line; empty clears)
      --phrase-custom-file <path>
          Read custom thinking phrases from a UTF-8 file (use '-' for stdin)
      --delegate-enabled <true|false>
          Show the quick delegate button on multi-option decision bars
      --delegate-label <text>
          Custom delegate button label (max 24 chars; empty restores locale default)
      --composer-dispatch-bar <true|false>
          Show the collapsible temporary dispatch override capsule and quota % in the composer bar
      --reset
          Reset all whitelisted UI preferences to defaults (applied before other flags)
      --json
          Print the updated preferences as JSON
`

// cliCoatSlugs maps the cat slugs shown by the CLI to the persisted coat IDs.
// The first three IDs predate the cat names and stay unchanged on the wire.
var cliCoatSlugs = []struct{ slug, id string }{
	{"calico", "border-calico"},
	{"ginger", "shiba"},
	{"silver-shaded", "husky"},
	{"russian-blue", "russian-blue"},
	{"ragdoll", "ragdoll"},
	{"black-cat", "black-cat"},
}

// cliCoatID accepts a cat slug or a legacy coat ID and returns the wire ID.
func cliCoatID(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	slugs := make([]string, 0, len(cliCoatSlugs))
	for _, c := range cliCoatSlugs {
		if v == c.slug || v == c.id {
			return c.id, nil
		}
		slugs = append(slugs, c.slug)
	}
	return "", fmt.Errorf("invalid coat %q (allowed: %s)", raw, strings.Join(slugs, ", "))
}

func cliCoatSlug(id string) string {
	for _, c := range cliCoatSlugs {
		if id == c.id {
			return c.slug
		}
	}
	return id
}

func cliPrefs(args []string) error {
	return runPrefsCLI(args, cliCall, os.Stdin, os.Stdout, os.Stderr)
}

func runPrefsCLI(
	args []string,
	call func(method, path string, body any) ([]byte, error),
	stdin io.Reader,
	stdout, stderr io.Writer,
) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		fmt.Fprint(stdout, prefsUsageText)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, prefsUsageText)
		return nil
	case "get":
		return runPrefsGetCLI(args[1:], call, stdout, stderr)
	case "set":
		return runPrefsSetCLI(args[1:], call, stdin, stdout, stderr)
	default:
		return fmt.Errorf("unknown prefs subcommand %q (supported: get, set; try: calico prefs --help)", args[0])
	}
}

func runPrefsGetCLI(
	args []string,
	call func(method, path string, body any) ([]byte, error),
	stdout, stderr io.Writer,
) error {
	fs := flag.NewFlagSet("prefs get", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: calico prefs get [--json]\n")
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
	b, err := call(http.MethodGet, "/api/ui-prefs", nil)
	if err != nil {
		return err
	}
	return writePrefsCLIOutput(stdout, b, *asJSON)
}

func parsePrefsBool(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean %q (expected true or false)", raw)
	}
}

func readPrefsCustomFile(path string, stdin io.Reader) (string, error) {
	var r io.Reader
	if path == "-" {
		if stdin == nil {
			return "", fmt.Errorf("stdin unavailable")
		}
		r = stdin
	} else {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		r = f
	}
	limited, err := io.ReadAll(io.LimitReader(r, uiPrefsMaxBodyBytes+1))
	if err != nil {
		return "", err
	}
	if len(limited) > uiPrefsMaxBodyBytes {
		return "", fmt.Errorf("phrase custom file exceeds %d bytes", uiPrefsMaxBodyBytes)
	}
	return string(limited), nil
}

func runPrefsSetCLI(
	args []string,
	call func(method, path string, body any) ([]byte, error),
	stdin io.Reader,
	stdout, stderr io.Writer,
) error {
	fs := flag.NewFlagSet("prefs set", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, prefsUsageText)
	}
	coat := fs.String("coat", "", "coat palette (calico | ginger | silver-shaded | russian-blue | ragdoll | black-cat)")
	phrasePack := fs.String("phrase-pack", "", "thinking phrase style (calico | minimal | neko | anime | worker | custom)")
	phraseCustom := fs.String("phrase-custom", "", "custom thinking phrases (newline-separated, max 60 lines, 48 chars/line)")
	phraseCustomFile := fs.String("phrase-custom-file", "", "read custom thinking phrases from file ('-' for stdin)")
	delegateEnabled := fs.String("delegate-enabled", "", "show decision-bar delegate button (true | false)")
	delegateLabel := fs.String("delegate-label", "", "custom delegate button label (max 24 chars; empty restores default)")
	composerDispatchBar := fs.String("composer-dispatch-bar", "", "show composer temporary dispatch override capsule and quota % (true | false)")
	reset := fs.Bool("reset", false, "reset all whitelisted UI preferences to defaults")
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

	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		seen[f.Name] = true
	})

	if seen["phrase-custom"] && seen["phrase-custom-file"] {
		return fmt.Errorf("--phrase-custom and --phrase-custom-file cannot be used together")
	}

	payload := map[string]any{}
	if *reset {
		payload["reset"] = true
	}
	if seen["coat"] {
		norm, err := cliCoatID(*coat)
		if err != nil {
			return err
		}
		payload["coat"] = norm
	}
	if seen["phrase-pack"] {
		norm, err := NormalizeThinkingPhrasePack(*phrasePack)
		if err != nil {
			return err
		}
		payload["phrase_pack"] = norm
	}
	if seen["phrase-custom"] {
		payload["phrase_custom"] = NormalizeThinkingPhraseCustom(*phraseCustom)
	} else if seen["phrase-custom-file"] {
		raw, err := readPrefsCustomFile(*phraseCustomFile, stdin)
		if err != nil {
			return fmt.Errorf("read --phrase-custom-file: %w", err)
		}
		payload["phrase_custom"] = NormalizeThinkingPhraseCustom(raw)
	}
	if seen["delegate-enabled"] {
		on, err := parsePrefsBool(*delegateEnabled)
		if err != nil {
			return fmt.Errorf("--delegate-enabled: %w", err)
		}
		payload["delegate_decision_enabled"] = on
	}
	if seen["delegate-label"] {
		norm, err := NormalizeDelegateDecisionLabel(*delegateLabel)
		if err != nil {
			return fmt.Errorf("--delegate-label: %w", err)
		}
		payload["delegate_decision_label"] = norm
	}
	if seen["composer-dispatch-bar"] {
		on, err := parsePrefsBool(*composerDispatchBar)
		if err != nil {
			return fmt.Errorf("--composer-dispatch-bar: %w", err)
		}
		payload["composer_dispatch_bar_enabled"] = on
	}

	if len(payload) == 0 {
		return fmt.Errorf("no preference flags specified (try: calico prefs set --help)")
	}

	b, err := call(http.MethodPatch, "/api/ui-prefs", payload)
	if err != nil {
		return err
	}
	return writePrefsCLIOutput(stdout, b, *asJSON)
}

func writePrefsCLIOutput(out io.Writer, raw []byte, asJSON bool) error {
	var view UIPrefsView
	if err := json.Unmarshal(raw, &view); err != nil {
		return fmt.Errorf("parse ui-prefs response: %w", err)
	}
	if asJSON {
		enc, err := json.Marshal(view)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, string(enc))
		return err
	}
	labelDisplay := view.DelegateDecisionLabel
	if labelDisplay == "" {
		labelDisplay = "(default)"
	}
	fmt.Fprintf(out, "coat:                          %s\n", cliCoatSlug(view.Coat))
	fmt.Fprintf(out, "phrase_pack:                   %s\n", view.PhrasePack)
	if view.PhraseCustom == "" {
		fmt.Fprintf(out, "phrase_custom:                 (empty)\n")
	} else {
		lines := strings.Split(view.PhraseCustom, "\n")
		fmt.Fprintf(out, "phrase_custom:                 (%d %s)\n", len(lines), pluralWord(len(lines), "line", "lines"))
		for _, ln := range lines {
			fmt.Fprintf(out, "  - %s\n", ln)
		}
	}
	fmt.Fprintf(out, "delegate_decision_enabled:     %t\n", view.DelegateDecisionEnabled)
	fmt.Fprintf(out, "delegate_decision_label:       %s\n", labelDisplay)
	fmt.Fprintf(out, "composer_dispatch_bar_enabled: %t\n", view.ComposerDispatchBarEnabled)
	fmt.Fprintf(out, "updated_at:                    %d\n", view.UpdatedAt)
	return nil
}

func pluralWord(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}
