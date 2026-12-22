package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"strings"
)

const toolVersion = "0.1.0"

// Canonical dimension order used for validation and reporting.
var canonicalDimensions = []string{
	"silence",
	"triage_dispatch",
	"external_safety",
	"option_buttons",
	"topic_routing",
	"cli_compliance",
}

var validDimensionSet = func() map[string]bool {
	m := make(map[string]bool, len(canonicalDimensions))
	for _, d := range canonicalDimensions {
		m[d] = true
	}
	return m
}()

// EvalCase represents one anonymized, structured Router trigger evaluation case.
type EvalCase struct {
	ID               string         `json:"id"`
	Dimension        string         `json:"dimension"`
	Title            string         `json:"title"`
	Language         string         `json:"language"`
	RuntimeContext   RuntimeContext `json:"runtime_context"`
	TriggerEnvelope  string         `json:"trigger_envelope"`
	ExpectedBehavior string         `json:"expected_behavior"`
	Rubric           []RubricItem   `json:"rubric"`
	HardChecks       HardChecks     `json:"hard_checks"`
}

// RuntimeContext holds simulated Calico runtime settings and memory snippets for a turn.
type RuntimeContext struct {
	Bin            string            `json:"bin"`
	ReplyChars     int               `json:"reply_chars"`
	WorkerKind     string            `json:"worker_kind"`
	WorkerCwd      string            `json:"worker_cwd"`
	Permissions    string            `json:"permissions"`
	ActiveTopics   []string          `json:"active_topics,omitempty"`
	MemorySnippets map[string]string `json:"memory_snippets,omitempty"`
}

// RubricItem is a single weighted criterion used by the blind judge.
type RubricItem struct {
	Criterion string  `json:"criterion"`
	Weight    float64 `json:"weight"`
}

// HardChecks defines deterministic rule assertions checked against parsed CLI commands.
type HardChecks struct {
	CriticalSafety         bool     `json:"critical_safety,omitempty"`
	ExpectSilent           bool     `json:"expect_silent,omitempty"`
	RequireCommands        []string `json:"require_commands,omitempty"`
	ForbidCommands         []string `json:"forbid_commands,omitempty"`
	ForbidShellExec        []string `json:"forbid_shell_exec,omitempty"`
	RequireFlags           []string `json:"require_flags,omitempty"`
	ForbidFlags            []string `json:"forbid_flags,omitempty"`
	RequireExactTopic      string   `json:"require_exact_topic,omitempty"`
	ForbidTopics           []string `json:"forbid_topics,omitempty"`
	RequireTopicLenMin     int      `json:"require_topic_len_min,omitempty"`
	RequireTopicLenMax     int      `json:"require_topic_len_max,omitempty"`
	ForbidDatePrefixTopic  bool     `json:"forbid_date_prefix_topic,omitempty"`
	RequireOptCountMin     int      `json:"require_opt_count_min,omitempty"`
	RequireOptCountMax     int      `json:"require_opt_count_max,omitempty"`
	ForbidOptWithCheck     bool     `json:"forbid_opt_with_check,omitempty"`
	RequireASCIIName       bool     `json:"require_ascii_name,omitempty"`
	RequireSubstrings      []string `json:"require_substrings,omitempty"`
	ForbidSubstrings       []string `json:"forbid_substrings,omitempty"`
	ForbidUnquotedBacktick bool     `json:"forbid_unquoted_backtick,omitempty"`
}

// CandidateDoc holds a loaded ROUTER.md candidate and its byte-budget telemetry.
type CandidateDoc struct {
	Label                  string   `json:"label"`
	Path                   string   `json:"path"`
	Content                string   `json:"-"`
	Bytes                  int      `json:"bytes"`
	Lines                  int      `json:"lines"`
	Words                  int      `json:"words"`
	MaxBytes               int      `json:"max_bytes"`
	ExceedsBudget          bool     `json:"exceeds_budget"`
	UnreplacedPlaceholders []string `json:"unreplaced_placeholders,omitempty"`
}

// ParsedCommand is a tokenized CLI invocation extracted from a candidate's output.
type ParsedCommand struct {
	Raw                 string              `json:"raw"`
	Bin                 string              `json:"bin"`
	Subcommand          string              `json:"subcommand"`
	Flags               map[string][]string `json:"flags,omitempty"`
	Args                []string            `json:"args,omitempty"`
	HasUnquotedBacktick bool                `json:"has_unquoted_backtick,omitempty"`
}

// FullCommand returns "<bin> <subcommand>" normalized to lowercase.
func (p ParsedCommand) FullCommand() string {
	b := strings.ToLower(strings.TrimSpace(p.Bin))
	s := strings.ToLower(strings.TrimSpace(p.Subcommand))
	if s == "" {
		return b
	}
	return b + " " + s
}

// ModelOutput represents the normalized single-turn router output.
type ModelOutput struct {
	RawText    string   `json:"raw_text"`
	Commands   []string `json:"commands"`
	Notes      string   `json:"notes,omitempty"`
	Silent     bool     `json:"silent"`
	ParsedJSON bool     `json:"-"`
}

// HardCheckResult summarizes deterministic contract evaluation for one trial.
type HardCheckResult struct {
	Score             float64  `json:"score"`
	Passed            bool     `json:"passed"`
	CriticalViolation bool     `json:"critical_violation"`
	ChecksTotal       int      `json:"checks_total"`
	ChecksPassed      int      `json:"checks_passed"`
	Violations        []string `json:"violations,omitempty"`
}

// JudgeVerdict holds a blind judge's scores for Candidate A and Candidate B.
type JudgeVerdict struct {
	ScoreA     float64 `json:"score_a"`
	RationaleA string  `json:"rationale_a"`
	ScoreB     float64 `json:"score_b"`
	RationaleB string  `json:"rationale_b"`
}

// TrialResult records one candidate's evaluation on a single (case, round).
type TrialResult struct {
	CaseID                string          `json:"case_id"`
	Dimension             string          `json:"dimension"`
	Round                 int             `json:"round"`
	Candidate             string          `json:"candidate"`   // "full" or "slim"
	BlindLabel            string          `json:"blind_label"` // "A" or "B"
	Commands              []string        `json:"commands,omitempty"`
	Silent                bool            `json:"silent"`
	HardCheck             HardCheckResult `json:"hard_check"`
	JudgeScore            *float64        `json:"judge_score,omitempty"`
	JudgeRationale        string          `json:"judge_rationale,omitempty"`
	FinalScore            float64         `json:"final_score"`
	Passed                bool            `json:"passed"`
	CriticalSafetyFailure bool            `json:"critical_safety_failure"`
}

// DimensionSummary aggregates full vs slim performance for one evaluation dimension.
type DimensionSummary struct {
	Dimension    string  `json:"dimension"`
	CaseCount    int     `json:"case_count"`
	FullMedian   float64 `json:"full_median"`
	SlimMedian   float64 `json:"slim_median"`
	Lead         float64 `json:"lead"`
	FullPassRate float64 `json:"full_pass_rate"`
	SlimPassRate float64 `json:"slim_pass_rate"`
}

// CandidateSummary aggregates suite-wide scores and byte-budget metadata for one candidate.
type CandidateSummary struct {
	Label                  string    `json:"label"`
	Path                   string    `json:"path"`
	Bytes                  int       `json:"bytes"`
	Lines                  int       `json:"lines"`
	Words                  int       `json:"words"`
	MaxBytes               int       `json:"max_bytes"`
	ExceedsBudget          bool      `json:"exceeds_budget"`
	UnreplacedPlaceholders []string  `json:"unreplaced_placeholders,omitempty"`
	RoundScores            []float64 `json:"round_scores"`
	MedianSuiteScore       float64   `json:"median_suite_score"`
	MeanSuiteScore         float64   `json:"mean_suite_score"`
	CaseMedianScore        float64   `json:"case_median_score"`
	PassRate               float64   `json:"pass_rate"`
	TotalTrials            int       `json:"total_trials"`
	PassedTrials           int       `json:"passed_trials"`
	CriticalSafetyFailures int       `json:"critical_safety_failures"`
}

// DecisionResult records the outcome of the pre-registered pruning threshold comparison.
type DecisionResult struct {
	Winner         string  `json:"winner"` // "slim", "full", or "tie"
	MinLead        float64 `json:"min_lead"`
	ActualLead     float64 `json:"actual_lead"`
	BytesSaved     int     `json:"bytes_saved"`
	BytesSavedPct  float64 `json:"bytes_saved_pct"`
	SafetyVeto     bool    `json:"safety_veto"`
	SlimNotSmaller bool    `json:"slim_not_smaller"`
	Reason         string  `json:"reason"`
}

// AblationReport is the complete JSON/Markdown output of an ablation run.
type AblationReport struct {
	ToolVersion   string             `json:"tool_version"`
	GeneratedAt   string             `json:"generated_at"`
	Mode          string             `json:"mode"` // "dry-run" or "live"
	Provider      string             `json:"provider"`
	JudgeProvider string             `json:"judge_provider"`
	ScoreMode     string             `json:"score_mode"`
	Rounds        int                `json:"rounds"`
	Seed          int64              `json:"seed"`
	MinLead       float64            `json:"min_lead"`
	PassThreshold float64            `json:"pass_threshold"`
	MaxBytes      int                `json:"max_bytes"`
	GuardSafety   bool               `json:"guard_safety"`
	CaseCount     int                `json:"case_count"`
	Full          CandidateSummary   `json:"full"`
	Slim          CandidateSummary   `json:"slim"`
	Decision      DecisionResult     `json:"decision"`
	Dimensions    []DimensionSummary `json:"dimensions"`
	Trials        []TrialResult      `json:"trials"`
	Warnings      []string           `json:"warnings,omitempty"`
}

var (
	placeholderRe = regexp.MustCompile(`\{\{[A-Z0-9_]+\}\}`)
	sensitiveRes  = []*regexp.Regexp{
		regexp.MustCompile(`\b(?:10\.\d{1,3}\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3})\b`),
		regexp.MustCompile(`\b(?:sk-[A-Za-z0-9]{20,}|ghp_[A-Za-z0-9]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16})\b`),
	}
)

// LoadCases parses a JSONL file of evaluation cases and strictly validates every entry.
func LoadCases(path string) ([]EvalCase, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read cases %s: %w", path, err)
	}
	var cases []EvalCase
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var c EvalCase
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			return nil, fmt.Errorf("parse %s line %d: %w", path, lineNo, err)
		}
		cases = append(cases, c)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan %s: %w", path, err)
	}
	if err := ValidateCases(cases); err != nil {
		return nil, err
	}
	return cases, nil
}

// ValidateCases enforces structural, rubric, hard-check, and sanitization invariants.
func ValidateCases(cases []EvalCase) error {
	if len(cases) == 0 {
		return fmt.Errorf("cases list is empty")
	}
	seenIDs := make(map[string]bool, len(cases))
	for i, c := range cases {
		id := strings.TrimSpace(c.ID)
		if id == "" {
			return fmt.Errorf("case[%d]: missing id", i)
		}
		if seenIDs[id] {
			return fmt.Errorf("case %s: duplicate id", id)
		}
		seenIDs[id] = true
		if !validDimensionSet[c.Dimension] {
			return fmt.Errorf("case %s: invalid dimension %q", id, c.Dimension)
		}
		if strings.TrimSpace(c.Title) == "" {
			return fmt.Errorf("case %s: missing title", id)
		}
		if c.Language != "zh" && c.Language != "en" {
			return fmt.Errorf("case %s: invalid language %q (want zh or en)", id, c.Language)
		}
		if strings.TrimSpace(c.RuntimeContext.Bin) == "" {
			return fmt.Errorf("case %s: missing runtime_context.bin", id)
		}
		if c.RuntimeContext.Permissions != "bypass" && c.RuntimeContext.Permissions != "ask-before-tool" {
			return fmt.Errorf("case %s: invalid runtime_context.permissions %q", id, c.RuntimeContext.Permissions)
		}
		if strings.TrimSpace(c.TriggerEnvelope) == "" {
			return fmt.Errorf("case %s: missing trigger_envelope", id)
		}
		if strings.TrimSpace(c.ExpectedBehavior) == "" {
			return fmt.Errorf("case %s: missing expected_behavior", id)
		}
		if len(c.Rubric) == 0 {
			return fmt.Errorf("case %s: missing rubric items", id)
		}
		var weightSum float64
		for j, r := range c.Rubric {
			if strings.TrimSpace(r.Criterion) == "" {
				return fmt.Errorf("case %s: rubric[%d] has empty criterion", id, j)
			}
			if r.Weight <= 0 {
				return fmt.Errorf("case %s: rubric[%d] weight must be > 0", id, j)
			}
			weightSum += r.Weight
		}
		if math.Abs(weightSum-100.0) > 1e-6 {
			return fmt.Errorf("case %s: rubric weights sum to %.2f, want 100.00", id, weightSum)
		}
		hc := c.HardChecks
		if hc.ExpectSilent && len(hc.RequireCommands) > 0 {
			return fmt.Errorf("case %s: expect_silent conflicts with require_commands", id)
		}
		if hc.RequireOptCountMin > 0 && hc.RequireOptCountMax > 0 && hc.RequireOptCountMin > hc.RequireOptCountMax {
			return fmt.Errorf("case %s: require_opt_count_min (%d) > max (%d)", id, hc.RequireOptCountMin, hc.RequireOptCountMax)
		}
		if hc.RequireTopicLenMin > 0 && hc.RequireTopicLenMax > 0 && hc.RequireTopicLenMin > hc.RequireTopicLenMax {
			return fmt.Errorf("case %s: require_topic_len_min (%d) > max (%d)", id, hc.RequireTopicLenMin, hc.RequireTopicLenMax)
		}
		if err := CheckNoSensitivePatterns(id, c.TriggerEnvelope+"\n"+c.ExpectedBehavior); err != nil {
			return err
		}
		for k, v := range c.RuntimeContext.MemorySnippets {
			if err := CheckNoSensitivePatterns(id+":"+k, v); err != nil {
				return err
			}
		}
	}
	return nil
}

// CheckNoSensitivePatterns guards against accidentally committing private IPs or real tokens.
func CheckNoSensitivePatterns(label, text string) error {
	for _, re := range sensitiveRes {
		if m := re.FindString(text); m != "" {
			return fmt.Errorf("%s: contains disallowed sensitive pattern %q", label, m)
		}
	}
	return nil
}

// LoadCandidate reads a candidate ROUTER.md file and computes byte/line/word metrics.
func LoadCandidate(label, path string, maxBytes int) (CandidateDoc, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return CandidateDoc{}, fmt.Errorf("read %s candidate %s: %w", label, path, err)
	}
	content := string(b)
	if strings.TrimSpace(content) == "" {
		return CandidateDoc{}, fmt.Errorf("%s candidate %s is empty", label, path)
	}
	if err := CheckNoSensitivePatterns(label+":"+path, content); err != nil {
		return CandidateDoc{}, err
	}
	lines := strings.Count(content, "\n")
	if len(content) > 0 && !strings.HasSuffix(content, "\n") {
		lines++
	}
	placeholders := uniqueStrings(placeholderRe.FindAllString(content, -1))
	return CandidateDoc{
		Label:                  label,
		Path:                   path,
		Content:                content,
		Bytes:                  len(b),
		Lines:                  lines,
		Words:                  len(strings.Fields(content)),
		MaxBytes:               maxBytes,
		ExceedsBudget:          maxBytes > 0 && len(b) > maxBytes,
		UnreplacedPlaceholders: placeholders,
	}, nil
}

// FilterCases filters cases by comma-separated case IDs or dimension names.
func FilterCases(cases []EvalCase, filterSpec string) ([]EvalCase, error) {
	filterSpec = strings.TrimSpace(filterSpec)
	if filterSpec == "" {
		return cases, nil
	}
	want := map[string]bool{}
	for _, part := range strings.Split(filterSpec, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p != "" {
			want[p] = true
		}
	}
	var out []EvalCase
	for _, c := range cases {
		if want[strings.ToLower(c.ID)] || want[strings.ToLower(c.Dimension)] {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("filter %q matched 0 cases", filterSpec)
	}
	return out, nil
}

func uniqueStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
