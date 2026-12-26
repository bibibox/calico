package calico

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultTimerCheckTimeout  = 15 * time.Second
	timerCheckCmdMaxBytes     = 4096
	timerCheckStreamCapBytes  = 32 * 1024
	timerCheckExcerptMaxRunes = 1500
	timerCheckBlockMaxBytes   = 4096
)

type dueTimerCheck struct {
	timerID  string
	thread   string
	target   string
	targetID string // the worker run `--to` addressed, if any
	topic    string
	text     string
	checkCmd string
	firedAt  time.Time
}

// timerTriggerMeta addresses a timer's trigger to the worker run it names
// (`timer add --to w59`), if any.
func timerTriggerMeta(targetID string) []map[string]string {
	if targetID == "" {
		return nil
	}
	return []map[string]string{{triggerMetaToWorker: targetID}}
}

type timerCheckResult struct {
	exitCode        int
	timedOut        bool
	stdout          string
	stderr          string
	stdoutTruncated bool
	stderrTruncated bool
	err             error
}

// limitedBuffer caps captured subprocess output in memory while discarding
// excess bytes cleanly so a noisy command can neither stall nor OOM the Hub.
type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		b.truncated = true
		return len(p), nil
	}
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:rem])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

func executeTimerCheckCmd(parent context.Context, command, workDir string, timeout time.Duration) timerCheckResult {
	if timeout <= 0 {
		timeout = defaultTimerCheckTimeout
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	configureCLIProcGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	if workDir != "" {
		if fi, err := os.Stat(workDir); err == nil && fi.IsDir() {
			cmd.Dir = workDir
		}
	}
	stdout := &limitedBuffer{limit: timerCheckStreamCapBytes}
	stderr := &limitedBuffer{limit: timerCheckStreamCapBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	res := timerCheckResult{
		stdout:          strings.ToValidUTF8(stdout.String(), "\ufffd"),
		stderr:          strings.ToValidUTF8(stderr.String(), "\ufffd"),
		stdoutTruncated: stdout.truncated,
		stderrTruncated: stderr.truncated,
		err:             err,
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			res.timedOut = true
			res.exitCode = -1
		} else {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				res.exitCode = ee.ExitCode()
			} else {
				res.exitCode = -1
			}
		}
	}
	return res
}

func formatTimerCheckStream(raw string, truncated bool, secrets *SecretStore, maxRunes int) string {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n"))
	if s == "" {
		return ""
	}
	s = redactPluginText(secrets, s)
	clipped := false
	if maxRunes > 0 && utf8.RuneCountInString(s) > maxRunes {
		s = clipRunesPreserveLines(s, maxRunes)
		clipped = true
	}
	if truncated && !clipped {
		s += "\n… (truncated)"
	}
	return s
}

func formatTimerCheckWakeText(baseText string, res timerCheckResult, secrets *SecretStore) string {
	var hdr string
	if res.timedOut {
		hdr = "[check_cmd timed out]"
	} else {
		hdr = fmt.Sprintf("[check_cmd exit=%d]", res.exitCode)
	}
	outEx := formatTimerCheckStream(res.stdout, res.stdoutTruncated, secrets, timerCheckExcerptMaxRunes)
	errEx := formatTimerCheckStream(res.stderr, res.stderrTruncated, secrets, timerCheckExcerptMaxRunes)

	var block strings.Builder
	block.WriteString(hdr)
	if outEx != "" {
		block.WriteString("\nstdout:\n")
		block.WriteString(outEx)
	}
	if errEx != "" {
		block.WriteString("\nstderr:\n")
		block.WriteString(errEx)
	}
	if outEx == "" && errEx == "" && res.err != nil && !res.timedOut {
		block.WriteString("\nerror: ")
		block.WriteString(clip(redactPluginText(secrets, res.err.Error()), 400))
	}
	summary := block.String()
	if len(summary) > timerCheckBlockMaxBytes {
		summary = clipRunesPreserveLines(summary, timerCheckBlockMaxBytes/2)
	}
	return strings.TrimRight(baseText, "\n") + "\n\n" + summary
}

func (sp *Super) timerCheckWorkDirLocked() string {
	if sp.s != nil && strings.TrimSpace(sp.s.home) != "" {
		return sp.s.home
	}
	return sp.dir
}

func (sp *Super) timerCheckTimeoutLocked() time.Duration {
	if sp.timerCheckTimeout > 0 {
		return sp.timerCheckTimeout
	}
	return defaultTimerCheckTimeout
}

func (sp *Super) runDueTimerCheck(parent context.Context, chk dueTimerCheck) {
	if sp == nil {
		return
	}
	defer func() {
		sp.mu.Lock()
		delete(sp.timerCheckInFlight, chk.timerID)
		sp.mu.Unlock()
	}()

	sp.mu.Lock()
	workDir := sp.timerCheckWorkDirLocked()
	timeout := sp.timerCheckTimeoutLocked()
	secrets := sp.secrets
	sp.mu.Unlock()

	res := executeTimerCheckCmd(parent, chk.checkCmd, workDir, timeout)
	// Skip waking router if Hub shutdown canceled the parent context (not a check timeout).
	if parent != nil && parent.Err() != nil && !res.timedOut {
		return
	}

	silent := res.err == nil && res.exitCode == 0 && strings.TrimSpace(res.stdout) == ""
	now := sp.now()
	sp.mu.Lock()
	defer sp.mu.Unlock()

	tm := sp.findTimerLocked(chk.timerID)
	if tm == nil {
		return
	}
	if forID := normalizeEntryIDToken(tm.For); forID != "" && sp.liveAnchorLocked(forID) == "" {
		end := now
		tm.Enabled = false
		tm.Runs = prependTimerRun(tm.Runs, TimerRun{
			FiredAt: chk.firedAt,
			EndedAt: &end,
			Status:  timerRunStatusSilent,
			Summary: "linked card closed",
		})
		sp.changedLocked()
		return
	}
	if silent {
		end := now
		tm.FireCount++
		tm.Runs = prependTimerRun(tm.Runs, TimerRun{
			FiredAt: chk.firedAt,
			EndedAt: &end,
			Status:  timerRunStatusSilent,
			Summary: "check_cmd 静默通过（退出码 0，无输出）",
		})
		sp.changedLocked()
		return
	}

	wakeText := formatTimerCheckWakeText(chk.text, res, secrets)
	trig := sp.ingestLocked("timer", chk.thread, chk.timerID, wakeText, "", chk.target, chk.timerID, timerTriggerMeta(chk.targetID)...)
	if trig != nil {
		if tp := cleanTopic(chk.topic); tp != "" {
			trig.Topic = tp
		}
		tm.FireCount++
		run := TimerRun{
			TriggerID: trig.ID,
			FiredAt:   chk.firedAt,
			Status:    timerRunStatusRunning,
		}
		if trig.Status == "ignored" {
			end := now
			run.EndedAt = &end
			run.Status = timerRunStatusSilent
		}
		tm.Runs = prependTimerRun(tm.Runs, run)
		sp.changedLocked()
		sp.wakeRouterLoop()
	}
}

func (sp *Super) startDueTimerChecks(parent context.Context, checks []dueTimerCheck) {
	if sp == nil || len(checks) == 0 {
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	for _, chk := range checks {
		sp.timerCheckWG.Add(1)
		go func(c dueTimerCheck) {
			defer sp.timerCheckWG.Done()
			sp.runDueTimerCheck(parent, c)
		}(chk)
	}
}

func (sp *Super) waitTimerChecks() {
	if sp == nil {
		return
	}
	sp.timerCheckWG.Wait()
}
