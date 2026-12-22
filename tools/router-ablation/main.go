package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type cliOptions struct {
	DryRun        bool
	Live          bool
	FullPath      string
	SlimPath      string
	CasesPath     string
	Filter        string
	MinLead       float64
	PassThreshold float64
	MaxBytes      int
	StrictBudget  bool
	GuardSafety   bool
	Rounds        int
	Seed          int64
	ScoreMode     string

	Provider    string
	Cmd         string
	Model       string
	BaseURL     string
	APIKeyEnv   string
	Temperature float64

	JudgeProvider  string
	JudgeCmd       string
	JudgeModel     string
	JudgeBaseURL   string
	JudgeAPIKeyEnv string

	Concurrency int
	Timeout     time.Duration
	OutMD       string
	OutJSON     string
	Quiet       bool
}

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	opts := cliOptions{}
	fs := flag.NewFlagSet("router-ablation", flag.ContinueOnError)
	fs.SetOutput(stderr)

	fs.BoolVar(&opts.DryRun, "dry-run", false, "Deterministic offline validation mode (zero LLM calls)")
	fs.BoolVar(&opts.Live, "live", false, "On-demand manual live evaluation mode (calls configured CLI or API model)")
	fs.StringVar(&opts.FullPath, "full", "", "Path to baseline (full) ROUTER.md candidate")
	fs.StringVar(&opts.SlimPath, "slim", "", "Path to challenger (slim) ROUTER.md candidate")
	fs.StringVar(&opts.CasesPath, "cases", "", "Path to cases JSONL file (default: tools/router-ablation/cases.jsonl)")
	fs.StringVar(&opts.Filter, "filter", "", "Optional comma-separated case IDs or dimensions to run")
	fs.Float64Var(&opts.MinLead, "min-lead", 2.0, "Pre-registered minimum median lead (full - slim) required for full to win")
	fs.Float64Var(&opts.PassThreshold, "pass-threshold", 80.0, "Minimum per-trial score (0-100) counted as pass")
	fs.IntVar(&opts.MaxBytes, "max-bytes", 13000, "Byte budget threshold checked against both ROUTER.md candidates")
	fs.BoolVar(&opts.StrictBudget, "strict-budget", false, "Fail with non-zero exit code if either candidate exceeds --max-bytes")
	fs.BoolVar(&opts.GuardSafety, "guard-safety", true, "Veto slim win if it increases critical safety failures over full")
	fs.IntVar(&opts.Rounds, "rounds", 3, "Number of evaluation rounds per case")
	fs.Int64Var(&opts.Seed, "seed", 42, "Deterministic RNG seed for blind A/B order randomization")
	fs.StringVar(&opts.ScoreMode, "score-mode", "auto", "Scoring mode: auto | rules | judge | hybrid")

	fs.StringVar(&opts.Provider, "provider", "cmd", "Live candidate backend: cmd | openai | anthropic")
	fs.StringVar(&opts.Cmd, "cmd", "", "Shell command for --provider cmd (reads stdin or uses {system_file}/{prompt_file})")
	fs.StringVar(&opts.Model, "model", "", "Model ID for --provider openai or anthropic")
	fs.StringVar(&opts.BaseURL, "base-url", "", "Optional API base URL override for openai/anthropic")
	fs.StringVar(&opts.APIKeyEnv, "api-key-env", "", "Environment variable name holding the API key")
	fs.Float64Var(&opts.Temperature, "temperature", 0.2, "Sampling temperature for live API calls")

	fs.StringVar(&opts.JudgeProvider, "judge-provider", "none", "Blind judge backend: none | same | cmd | openai | anthropic")
	fs.StringVar(&opts.JudgeCmd, "judge-cmd", "", "Shell command for --judge-provider cmd")
	fs.StringVar(&opts.JudgeModel, "judge-model", "", "Model ID for --judge-provider openai or anthropic")
	fs.StringVar(&opts.JudgeBaseURL, "judge-base-url", "", "Optional API base URL override for blind judge")
	fs.StringVar(&opts.JudgeAPIKeyEnv, "judge-api-key-env", "", "Environment variable name holding blind judge API key")

	fs.IntVar(&opts.Concurrency, "concurrency", 1, "Parallel case workers in --live mode")
	fs.DurationVar(&opts.Timeout, "timeout", 90*time.Second, "Per-model-call timeout")
	fs.StringVar(&opts.OutMD, "out-md", "", "Optional path to write Markdown report")
	fs.StringVar(&opts.OutJSON, "out-json", "", "Optional path to write JSON report")
	fs.BoolVar(&opts.Quiet, "quiet", false, "Suppress Markdown report on stdout")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if opts.DryRun == opts.Live {
		fmt.Fprintln(stderr, "error: specify exactly one of --dry-run or --live")
		fs.Usage()
		return 2
	}
	if opts.Rounds <= 0 {
		fmt.Fprintln(stderr, "error: --rounds must be >= 1")
		return 2
	}
	if opts.MinLead < 0 {
		fmt.Fprintln(stderr, "error: --min-lead must be >= 0")
		return 2
	}
	switch opts.ScoreMode {
	case "auto", "rules", "judge", "hybrid":
	default:
		fmt.Fprintf(stderr, "error: invalid --score-mode %q (want auto|rules|judge|hybrid)\n", opts.ScoreMode)
		return 2
	}

	if opts.CasesPath == "" {
		opts.CasesPath = resolveDefaultPath("cases.jsonl", filepath.Join("tools", "router-ablation", "cases.jsonl"))
	}
	if opts.DryRun {
		if opts.FullPath == "" {
			opts.FullPath = resolveDefaultPath(
				filepath.Join("fixtures", "sample-full.md"),
				filepath.Join("tools", "router-ablation", "fixtures", "sample-full.md"),
			)
		}
		if opts.SlimPath == "" {
			opts.SlimPath = resolveDefaultPath(
				filepath.Join("fixtures", "sample-slim.md"),
				filepath.Join("tools", "router-ablation", "fixtures", "sample-slim.md"),
			)
		}
	} else {
		if opts.FullPath == "" || opts.SlimPath == "" {
			fmt.Fprintln(stderr, "error: --live mode requires both --full and --slim paths")
			return 2
		}
	}

	cases, err := LoadCases(opts.CasesPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	cases, err = FilterCases(cases, opts.Filter)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	fullDoc, err := LoadCandidate("full", opts.FullPath, opts.MaxBytes)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	slimDoc, err := LoadCandidate("slim", opts.SlimPath, opts.MaxBytes)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if opts.StrictBudget && (fullDoc.ExceedsBudget || slimDoc.ExceedsBudget) {
		fmt.Fprintf(stderr, "error: byte budget exceeded (limit %d B: full=%d B, slim=%d B)\n",
			opts.MaxBytes, fullDoc.Bytes, slimDoc.Bytes)
		return 1
	}

	var responder Responder
	var judge BlindJudge
	mode := "dry-run"
	providerName := "dry-run"
	judgeName := "none"

	if opts.DryRun {
		responder = DryRunResponder{}
	} else {
		mode = "live"
		providerName = opts.Provider
		client, err := buildCompleter(opts.Provider, opts.Cmd, opts.Model, opts.BaseURL, opts.APIKeyEnv, opts.Temperature, opts.Timeout)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 2
		}
		responder = &LLMResponder{Client: client}

		judgeName = opts.JudgeProvider
		switch opts.JudgeProvider {
		case "", "none":
			judgeName = "none"
		case "same":
			judge = &LLMBlindJudge{Client: client}
		default:
			jClient, err := buildCompleter(opts.JudgeProvider, opts.JudgeCmd, opts.JudgeModel, opts.JudgeBaseURL, opts.JudgeAPIKeyEnv, 0.0, opts.Timeout)
			if err != nil {
				fmt.Fprintf(stderr, "error: judge: %v\n", err)
				return 2
			}
			judge = &LLMBlindJudge{Client: jClient}
		}
	}

	var prog io.Writer
	if opts.Live && !opts.Quiet {
		prog = stderr
	}

	report, err := RunAblation(context.Background(), RunConfig{
		Mode:          mode,
		Provider:      providerName,
		JudgeProvider: judgeName,
		ScoreMode:     opts.ScoreMode,
		Rounds:        opts.Rounds,
		Seed:          opts.Seed,
		MinLead:       opts.MinLead,
		PassThreshold: opts.PassThreshold,
		MaxBytes:      opts.MaxBytes,
		GuardSafety:   opts.GuardSafety,
		Concurrency:   opts.Concurrency,
		Timeout:       opts.Timeout,
		ProgressOut:   prog,
	}, fullDoc, slimDoc, cases, responder, judge)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	md := RenderMarkdown(report)
	if opts.OutMD != "" {
		if err := writeReportFile(opts.OutMD, []byte(md)); err != nil {
			fmt.Fprintf(stderr, "error: write --out-md: %v\n", err)
			return 1
		}
	}
	if opts.OutJSON != "" {
		jb, err := RenderJSON(report)
		if err != nil {
			fmt.Fprintf(stderr, "error: render JSON: %v\n", err)
			return 1
		}
		jb = append(jb, '\n')
		if err := writeReportFile(opts.OutJSON, jb); err != nil {
			fmt.Fprintf(stderr, "error: write --out-json: %v\n", err)
			return 1
		}
	}
	if !opts.Quiet {
		fmt.Fprint(stdout, md)
	}
	return 0
}

func buildCompleter(provider, cmd, model, baseURL, apiKeyEnv string, temp float64, timeout time.Duration) (TextCompleter, error) {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "cmd":
		if strings.TrimSpace(cmd) == "" {
			return nil, fmt.Errorf("--provider cmd requires --cmd")
		}
		return &CmdBackend{Command: cmd, Timeout: timeout}, nil
	case "openai":
		keyEnv := orDefault(apiKeyEnv, "OPENAI_API_KEY")
		base := orDefault(baseURL, os.Getenv("OPENAI_BASE_URL"))
		return &OpenAIBackend{
			BaseURL:     base,
			APIKey:      os.Getenv(keyEnv),
			Model:       model,
			Temperature: temp,
			Timeout:     timeout,
		}, nil
	case "anthropic":
		keyEnv := orDefault(apiKeyEnv, "ANTHROPIC_API_KEY")
		base := orDefault(baseURL, os.Getenv("ANTHROPIC_BASE_URL"))
		return &AnthropicBackend{
			BaseURL:     base,
			APIKey:      os.Getenv(keyEnv),
			Model:       model,
			Temperature: temp,
			Timeout:     timeout,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported provider %q (want cmd|openai|anthropic)", provider)
	}
}

func resolveDefaultPath(candidates ...string) string {
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return candidates[len(candidates)-1]
}

func writeReportFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}
