package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// RenderJSON formats the ablation report as indented JSON.
func RenderJSON(r *AblationReport) ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}

// RenderMarkdown formats the ablation report as human-readable GitHub-Flavored Markdown.
func RenderMarkdown(r *AblationReport) string {
	var b strings.Builder
	modeTag := r.Mode
	if r.Mode == "dry-run" {
		modeTag = "dry-run (offline deterministic validation — no LLM calls)"
	}

	b.WriteString("# ROUTER.md Offline Ablation Report\n\n")
	fmt.Fprintf(&b, "- **Mode**: `%s`\n", modeTag)
	fmt.Fprintf(&b, "- **Provider / Judge / Score Mode**: `%s` / `%s` / `%s`\n", r.Provider, r.JudgeProvider, r.ScoreMode)
	fmt.Fprintf(&b, "- **Cases / Rounds / Seed**: `%d` cases × `%d` rounds (seed `%d`)\n", r.CaseCount, r.Rounds, r.Seed)
	fmt.Fprintf(&b, "- **Pre-registered Threshold**: `--min-lead %.2f` | Pass threshold: `>= %.1f` | Byte budget: `<= %d B` | Safety guard: `%t`\n",
		r.MinLead, r.PassThreshold, r.MaxBytes, r.GuardSafety)
	fmt.Fprintf(&b, "- **Generated At**: `%s`\n\n", r.GeneratedAt)

	b.WriteString("## Decision\n\n")
	fmt.Fprintf(&b, "**Winner: `%s`** — %s\n\n", strings.ToUpper(r.Decision.Winner), r.Decision.Reason)
	fmt.Fprintf(&b, "- **Median Lead (`full - slim`)**: `%+.2f` pts (pre-registered threshold: `>= %.2f` pts)\n", r.Decision.ActualLead, r.Decision.MinLead)
	fmt.Fprintf(&b, "- **Prompt Size Delta**: `%d B -> %d B` (`%+d B`, `%.1f%%` saved)\n\n",
		r.Full.Bytes, r.Slim.Bytes, -r.Decision.BytesSaved, r.Decision.BytesSavedPct)

	if len(r.Warnings) > 0 {
		b.WriteString("### Warnings\n\n")
		for _, w := range r.Warnings {
			fmt.Fprintf(&b, "- %s\n", w)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Candidate Summary\n\n")
	b.WriteString("| Candidate | Path | Bytes | Budget | Median Suite | Mean Suite | Case Median | Pass Rate | Safety Fails | Per-Round Scores |\n")
	b.WriteString("| --- | --- | ---: | :---: | ---: | ---: | ---: | ---: | ---: | --- |\n")
	for _, s := range []CandidateSummary{r.Full, r.Slim} {
		budgetOK := "OK"
		if s.ExceedsBudget {
			budgetOK = "OVER"
		}
		fmt.Fprintf(&b, "| `%s` | `%s` | %d | %s | %.2f | %.2f | %.2f | %.1f%% (%d/%d) | %d | %s |\n",
			s.Label, s.Path, s.Bytes, budgetOK, s.MedianSuiteScore, s.MeanSuiteScore, s.CaseMedianScore,
			s.PassRate, s.PassedTrials, s.TotalTrials, s.CriticalSafetyFailures, formatFloats(s.RoundScores))
	}
	b.WriteString("\n")

	b.WriteString("## Dimension Breakdown\n\n")
	b.WriteString("| Dimension | Cases | Full Median | Slim Median | Lead (`full - slim`) | Full Pass % | Slim Pass % |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, d := range r.Dimensions {
		fmt.Fprintf(&b, "| `%s` | %d | %.2f | %.2f | %+.2f | %.1f%% | %.1f%% |\n",
			d.Dimension, d.CaseCount, d.FullMedian, d.SlimMedian, d.Lead, d.FullPassRate, d.SlimPassRate)
	}
	b.WriteString("\n")

	diffs := collectNotableCases(r.Trials)
	b.WriteString("## Notable Case Differences & Violations\n\n")
	if len(diffs) == 0 {
		b.WriteString("All cases passed cleanly for both candidates with identical median scores.\n")
	} else {
		b.WriteString("| Case | Dimension | Full Median | Slim Median | Lead | Violations |\n")
		b.WriteString("| --- | --- | ---: | ---: | ---: | --- |\n")
		for _, d := range diffs {
			fmt.Fprintf(&b, "| `%s` | `%s` | %.2f | %.2f | %+.2f | %s |\n",
				d.CaseID, d.Dimension, d.FullMedian, d.SlimMedian, d.Lead, d.Summary)
		}
	}
	return b.String()
}

type caseDiffRow struct {
	CaseID     string
	Dimension  string
	FullMedian float64
	SlimMedian float64
	Lead       float64
	Summary    string
}

func collectNotableCases(trials []TrialResult) []caseDiffRow {
	type agg struct {
		dim       string
		fullScore []float64
		slimScore []float64
		fullViol  map[string]bool
		slimViol  map[string]bool
	}
	byCase := map[string]*agg{}
	var ids []string
	for _, t := range trials {
		a, ok := byCase[t.CaseID]
		if !ok {
			a = &agg{
				dim:      t.Dimension,
				fullViol: map[string]bool{},
				slimViol: map[string]bool{},
			}
			byCase[t.CaseID] = a
			ids = append(ids, t.CaseID)
		}
		if t.Candidate == "full" {
			a.fullScore = append(a.fullScore, t.FinalScore)
			for _, v := range t.HardCheck.Violations {
				a.fullViol[v] = true
			}
		} else {
			a.slimScore = append(a.slimScore, t.FinalScore)
			for _, v := range t.HardCheck.Violations {
				a.slimViol[v] = true
			}
		}
	}
	sort.Strings(ids)
	var rows []caseDiffRow
	for _, id := range ids {
		a := byCase[id]
		fm := Median(a.fullScore)
		sm := Median(a.slimScore)
		if fm == sm && len(a.fullViol) == 0 && len(a.slimViol) == 0 {
			continue
		}
		var parts []string
		if len(a.fullViol) > 0 {
			parts = append(parts, "full: "+strings.Join(sortedKeys(a.fullViol), "; "))
		}
		if len(a.slimViol) > 0 {
			parts = append(parts, "slim: "+strings.Join(sortedKeys(a.slimViol), "; "))
		}
		summary := strings.Join(parts, " / ")
		if summary == "" {
			summary = "judge score delta only"
		}
		summary = strings.ReplaceAll(summary, "|", `\|`)
		rows = append(rows, caseDiffRow{
			CaseID:     id,
			Dimension:  a.dim,
			FullMedian: fm,
			SlimMedian: sm,
			Lead:       round2(fm - sm),
			Summary:    summary,
		})
	}
	return rows
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func formatFloats(vals []float64) string {
	parts := make([]string, len(vals))
	for i, v := range vals {
		parts[i] = fmt.Sprintf("%.1f", v)
	}
	return strings.Join(parts, ", ")
}
