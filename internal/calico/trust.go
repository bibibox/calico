package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

var trustFileMu sync.Mutex

// Antigravity and Claude Code ask whether you trust a folder the first time
// they run in it, even with --dangerously-skip-permissions: folder trust is
// its own setting. When Calico starts an agy or claude agent with permissions
// bypassed (the human's choice in settings), it trusts the folder first, so a
// new worker doesn't sit on that dialog.

// agySettings is where agy keeps trustedWorkspaces.
func agySettings(home string) string {
	return filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
}

// claudeStateFile is where Claude Code stores per-project trust acceptance.
func claudeStateFile(home string) string {
	return filepath.Join(home, ".claude.json")
}

// trustAgyFolder adds dir (and the path it resolves to) to agy's trusted
// workspaces on this computer, keeping every other setting as it is.
func trustAgyFolder(home, dir string) error {
	if dir == "" || !filepath.IsAbs(dir) {
		return fmt.Errorf("not an absolute folder: %q", dir)
	}
	want := []string{filepath.Clean(dir)}
	if !shouldSkipMacOSBackgroundPath(home, dir) {
		if r, err := filepath.EvalSymlinks(dir); err == nil && r != "" {
			r = filepath.Clean(r)
			if !slices.Contains(want, r) {
				want = append(want, r)
			}
		}
	}
	trustFileMu.Lock()
	defer trustFileMu.Unlock()

	file := agySettings(home)
	cfg := map[string]json.RawMessage{}
	if b, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var trusted []string
	if raw, ok := cfg["trustedWorkspaces"]; ok {
		if err := json.Unmarshal(raw, &trusted); err != nil {
			return fmt.Errorf("%s: trustedWorkspaces: %w", file, err)
		}
	}
	added := false
	for _, p := range want {
		if !slices.Contains(trusted, p) {
			trusted, added = append(trusted, p), true
		}
	}
	if !added {
		return nil
	}
	cfg["trustedWorkspaces"], _ = json.Marshal(trusted)
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic0600(file, append(out, '\n'))
}

// trustClaudeFolder merges "hasTrustDialogAccepted": true into ~/.claude.json
// for dir (and its symlink target when different), preserving every other
// top-level and per-project field intact and writing atomically with mode 0600.
func trustClaudeFolder(home, dir string) error {
	if home == "" {
		return fmt.Errorf("empty home directory")
	}
	if dir == "" || !filepath.IsAbs(dir) {
		return fmt.Errorf("not an absolute folder: %q", dir)
	}
	want := []string{filepath.Clean(dir)}
	if !shouldSkipMacOSBackgroundPath(home, dir) {
		if r, err := filepath.EvalSymlinks(dir); err == nil && r != "" {
			r = filepath.Clean(r)
			if !slices.Contains(want, r) {
				want = append(want, r)
			}
		}
	}
	trustFileMu.Lock()
	defer trustFileMu.Unlock()

	file := claudeStateFile(home)
	cfg := map[string]json.RawMessage{}
	if b, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	projects := map[string]json.RawMessage{}
	if raw, ok := cfg["projects"]; ok && len(bytes.TrimSpace(raw)) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if err := json.Unmarshal(raw, &projects); err != nil {
			return fmt.Errorf("%s: projects: %w", file, err)
		}
	}
	changed := false
	for _, p := range want {
		entry := map[string]json.RawMessage{}
		if raw, ok := projects[p]; ok && len(bytes.TrimSpace(raw)) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			if err := json.Unmarshal(raw, &entry); err != nil {
				return fmt.Errorf("%s: projects[%q]: %w", file, p, err)
			}
		}
		var accepted bool
		if raw, ok := entry["hasTrustDialogAccepted"]; ok && json.Unmarshal(raw, &accepted) == nil && accepted {
			continue
		}
		entry["hasTrustDialogAccepted"] = json.RawMessage("true")
		b, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		projects[p] = b
		changed = true
	}
	if !changed {
		return nil
	}
	projRaw, err := json.Marshal(projects)
	if err != nil {
		return err
	}
	cfg["projects"] = projRaw
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic0600(file, append(out, '\n'))
}

func isPreTrustKind(kind string) bool {
	return kind == "agy" || kind == "claude"
}

func trustLocalFolder(kind, home, dir string) error {
	switch kind {
	case "agy":
		return trustAgyFolder(home, dir)
	case "claude":
		return trustClaudeFolder(home, dir)
	default:
		return fmt.Errorf("unsupported trust kind: %q", kind)
	}
}

type noFolderTrustKey struct{}

// withoutFolderTrust marks a start whose permission mode a person picked for
// that launch only (launchPermissions): it never trusts the folder for good.
func withoutFolderTrust(ctx context.Context) context.Context {
	return context.WithValue(ctx, noFolderTrustKey{}, true)
}

// trustForStart trusts cwd for an agy or claude agent about to start with
// bypassed permissions, on the machine it runs on. Strictly gated on
// --dangerously-skip-permissions so AskPermissions mode never pre-writes trust,
// and never for a start withoutFolderTrust.
// Failures only get logged: the worst case is the dialog Calico already shows
// as "needs you".
func (s *Server) trustForStart(ctx context.Context, machine, herdrKind, cwd string, args []string) {
	if !isPreTrustKind(herdrKind) || !slices.Contains(args, "--dangerously-skip-permissions") || ctx.Value(noFolderTrustKey{}) != nil {
		return
	}
	var err error
	if mc, e := s.herdr.machine(machine); e != nil {
		err = e
	} else if mc.Local {
		err = trustLocalFolder(herdrKind, s.home, s.expand(cwd))
	} else {
		err = s.trustRemote(ctx, machine, herdrKind, cwd)
	}
	if err != nil {
		log.Printf("%s 目录信任没写上（%s %s）：%v", herdrKind, machine, cwd, err)
	}
}

func (s *Server) trustRemote(ctx context.Context, machine, kind, cwd string) error {
	client, err := s.herdr.Client(machine)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	b, _ := json.Marshal(map[string]string{"kind": kind, "dir": cwd})
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://node/api/trust", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("node: %s", resp.Status) // an older node: 404
	}
	return nil
}

// trustFolder is the node side of trustRemote.
func (s *Server) trustFolder(w http.ResponseWriter, r *http.Request) {
	var body struct{ Kind, Dir string }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !isPreTrustKind(body.Kind) {
		writeJSON(w, 400, map[string]any{"error": "want {kind: agy|claude, dir}"})
		return
	}
	if err := trustLocalFolder(body.Kind, s.home, s.expand(body.Dir)); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
