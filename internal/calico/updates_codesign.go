package calico

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var (
	errCodeSignFailed     = errors.New("darwin codesign failed")
	darwinCodeSignTimeout = 15 * time.Second
	codesignRunCmd        = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).CombinedOutput()
	}
)

type updateCodeSignError struct {
	authority string
	detail    string
	err       error
}

func (e *updateCodeSignError) Error() string {
	if e.detail != "" {
		return fmt.Sprintf("保留 macOS 代码签名失败（证书：%s）：%s；已中止覆盖以保留原程序签名（若钥匙串已锁定请先解锁后重试）", e.authority, e.detail)
	}
	return fmt.Sprintf("保留 macOS 代码签名失败（证书：%s）：%v；已中止覆盖以保留原程序签名（若钥匙串已锁定请先解锁后重试）", e.authority, e.err)
}

func (e *updateCodeSignError) Unwrap() error {
	return errCodeSignFailed
}

type darwinCodeSignInfo struct {
	AdHoc      bool
	Authority  string // first Authority= line (leaf certificate)
	Identifier string // Identifier= line
}

// parseDarwinCodeSignInfo parses the combined stderr/stdout output of
// `codesign -dvv <path>`. Certificate chains emit multiple `Authority=` lines
// ordered leaf-first; only the first non-empty `Authority=` is kept.
func parseDarwinCodeSignInfo(output string) darwinCodeSignInfo {
	var info darwinCodeSignInfo
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if val, ok := strings.CutPrefix(line, "Signature="); ok {
			if strings.EqualFold(strings.TrimSpace(val), "adhoc") {
				info.AdHoc = true
			}
			continue
		}
		if val, ok := strings.CutPrefix(line, "Authority="); ok {
			if info.Authority == "" {
				if auth := strings.TrimSpace(val); auth != "" {
					info.Authority = auth
				}
			}
			continue
		}
		if val, ok := strings.CutPrefix(line, "Identifier="); ok {
			if info.Identifier == "" {
				if id := strings.TrimSpace(val); id != "" {
					info.Identifier = id
				}
			}
			continue
		}
	}
	return info
}

// preserveDarwinCodeSign inspects target's macOS code signature via
// `codesign -dvv` (which writes metadata to stderr) and, when target is signed
// with a non-adhoc certificate (`Authority=`), re-signs staged with that leaf
// certificate and original `Identifier=` so macOS TCC permissions remain intact
// after binary replacement.
//
// Ad-hoc signed binaries, unsigned binaries, non-darwin platforms, or missing
// target/codesign binaries are skipped cleanly. Re-signing failures abort the
// replacement and return an error wrapping errCodeSignFailed.
func preserveDarwinCodeSign(ctx context.Context, target, staged string) error {
	if updateGOOS() != "darwin" {
		return nil
	}
	if _, err := os.Stat(target); err != nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := darwinCodeSignTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}

	inspectCtx, inspectCancel := context.WithTimeout(ctx, timeout)
	out, err := codesignRunCmd(inspectCtx, "codesign", "-dvv", target)
	inspectCancel()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			return nil
		}
	}

	info := parseDarwinCodeSignInfo(string(out))
	if info.AdHoc || info.Authority == "" {
		return nil
	}

	args := []string{"--force", "--sign", info.Authority}
	if info.Identifier != "" {
		args = append(args, "--identifier", info.Identifier)
	}
	args = append(args, staged)

	signCtx, signCancel := context.WithTimeout(ctx, timeout)
	signOut, signErr := codesignRunCmd(signCtx, "codesign", args...)
	signCancel()
	if signErr != nil {
		return &updateCodeSignError{
			authority: info.Authority,
			detail:    strings.TrimSpace(string(signOut)),
			err:       signErr,
		}
	}
	return nil
}

// replaceExecutable atomically replaces target with staged after preserving
// any non-adhoc macOS code signature on target. Callers remain responsible for
// removing staged if replaceExecutable returns an error.
func replaceExecutable(ctx context.Context, staged, target string) error {
	if err := preserveDarwinCodeSign(ctx, target, staged); err != nil {
		return err
	}
	if err := os.Rename(staged, target); err != nil {
		return &updateFileError{dir: filepath.Dir(target), err: err}
	}
	return nil
}
