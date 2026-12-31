package calico

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Fakes for scripts/update.sh, all logging to @STATE@/calls.log. launchctl keeps
// the loaded job in @STATE@/loaded and a copy of the binary it launched in
// @STATE@/running, which curl asks for its version like the real /api/version.
// systemctl does the same for the unit, with extra serve flags from @STATE@/flags.
// codesign keeps a certificate signature in the file itself as "#cs <-dvv line>"
// lines, so it follows renames; a file without them is ad-hoc.
var updateScriptFakes = map[string]string{
	"go": `#!/bin/sh
s="@STATE@"
echo "go $*" >> "$s/calls.log"
case "$1" in
build)
  while [ $# -gt 1 ]; do [ "$1" = -o ] && out=$2; shift; done
  [ -f "$s/late" ] && mv "$s/late" "$s/flags" # the unit changes during the build
  sed "s/@REV@/$(git rev-parse HEAD)/" "$s/calico.tmpl" > "$out" && chmod 755 "$out" ;;
version)
  printf '%s: go1.25.0\n\tpath\tgithub.com/bibibox/calico\n\tbuild\tvcs.revision=%s\n\tbuild\tvcs.modified=%s\n' \
    "$3" "$(sed -n 's/^# rev=//p' "$3")" "$(cat "$s/modified" 2>/dev/null || echo false)" ;;
esac
`,
	"codesign": `#!/bin/sh
s="@STATE@"
echo "codesign $*" >> "$s/calls.log"
for f; do :; done
case "$1" in
-dvv)
  [ -f "$s/dvv-fail" ] && { echo "$f: code object is not signed at all" >&2; exit 1; }
  grep -q '^#cs ' "$f" && sed -n 's/^#cs //p' "$f" >&2 || echo Signature=adhoc >&2 ;;
--force)
  [ -f "$s/sign-fail" ] && { echo "$f: errSecInternalComponent" >&2; exit 1; }
  [ "$4" = --identifier ] && id=$5 || id=
  printf '#cs %s\n' "Identifier=$id" "Authority=$3" "Authority=Fake Root CA" >> "$f" ;;
esac
exit 0
`,
	"launchctl": `#!/bin/sh
s="@STATE@"
echo "launchctl $*" >> "$s/calls.log"
case "$1" in
print) [ -f "$s/loaded" ] || exit 113; cat "$s/loaded" ;;
bootout) rm -f "$s/loaded" ;;
bootstrap)
  cp "$HOME/.local/bin/calico" "$s/running"
  pid=$(( $(cat "$s/pid" 2>/dev/null || echo 100) + 1 )); echo "$pid" > "$s/pid"
  rev=$(sed -n 's/^# rev=//p' "$s/running")
  if [ "$rev" = "$(cat "$s/crash" 2>/dev/null)" ]; then
    # killed at first launch, respawned after ThrottleInterval and now healthy
    tail='\truns = 2\n\tpid = %s\n\tlast terminating signal = Killed: 9\n\tlast exit reason = OS_REASON_CODESIGNING\n'
  elif [ "$rev" = "$(cat "$s/noruns" 2>/dev/null)" ]; then
    # healthy, but launchd never reports runs
    tail='\tpid = %s\n\tlast exit code = (never exited)\n'
  else
    tail='\truns = 1\n\tpid = %s\n\tlast exit code = (never exited)\n'
  fi
  printf "%s/com.calico.hub = {\n\tpath = %s\n\tprogram = %s\n\tstate = running\n$tail}\n" \
    "$2" "$3" "$HOME/.local/bin/calico" "$pid" > "$s/loaded" ;;
esac
`,
	"systemctl": `#!/bin/sh
s="@STATE@"
echo "systemctl $*" >> "$s/calls.log"
bin="$HOME/.local/bin/calico"
case "$2" in
show)
  cat "$s/loaded" 2>/dev/null || printf 'ActiveState=inactive\nSubState=dead\nMainPID=0\nNRestarts=0\n'
  printf 'FragmentPath=%s\nNeedDaemonReload=%s\n' "$HOME/.config/systemd/user/calico-hub.service" "$(cat "$s/edited" 2>/dev/null || echo no)"
  printf 'ExecStart={ path=%s ; argv[]=%s serve -name Box%s ; ignore_errors=no ; pid=1 }\n' "$bin" "$bin" "$(cat "$s/flags" 2>/dev/null)"
  printf 'Environment=CALICO_HOME=%s "NOTE=a b"\n' "$HOME/.calico" ;;
stop) rm -f "$s/loaded" ;;
start)
  cp "$bin" "$s/running"
  pid=$(( $(cat "$s/pid" 2>/dev/null || echo 100) + 1 )); echo "$pid" > "$s/pid"
  # crash: died at first launch, respawned after RestartSec and now healthy
  [ "$(sed -n 's/^# rev=//p' "$s/running")" = "$(cat "$s/crash" 2>/dev/null)" ] && n=1 || n=0
  printf 'ActiveState=active\nSubState=running\nResult=success\nMainPID=%s\nNRestarts=%s\n' "$pid" "$n" > "$s/loaded" ;;
esac
`,
	"curl": `#!/bin/sh
s="@STATE@"
echo "curl $* proxy=${http_proxy:-}" >> "$s/calls.log"
cfg=$(cat)
[ -f "$s/loaded" ] || exit 7
case "$cfg" in *"Authorization: Bearer $(cat "$HOME/.calico/token")\""*) ;; *) exit 22 ;; esac
case "$cfg" in
*'url = "http://127.0.0.1:7789/api/state"'*) echo '{"ok":true}' ;;
*'url = "http://127.0.0.1:7789/api/version"'*) printf '{"version":"%s"}\n' "$("$s/running" version | cut -d' ' -f2)" ;;
*) exit 22 ;;
esac
`,
}

// updateScriptEnv is a throwaway HOME, git checkout and fake toolchain/launchd/systemd;
// nothing reaches the real service, ~/.calico or ~/.local/bin.
type updateScriptEnv struct {
	home, state, repo, fake, bin, plist, rev string
}

func updateScriptPlist(bin, addr, sock string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>com.calico.hub</string>
  <key>ProgramArguments</key><array><string>` + bin + `</string><string>serve</string></array>
  <key>EnvironmentVariables</key><dict>
    <key>CALICO_ADDR</key><string>` + addr + `</string>
    <key>HERDR_SOCKET_PATH</key><string>` + sock + `</string>
  </dict>
</dict></plist>
`
}

func newUpdateScriptEnv(t *testing.T) *updateScriptEnv { return newUpdateScriptEnvOn(t, true) }

// newUpdateScriptEnvOn picks the script's macOS or Linux path, whatever runs the test.
func newUpdateScriptEnvOn(t *testing.T, mac bool) *updateScriptEnv {
	t.Helper()
	for _, tool := range []string{"bash", "python3", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found", tool)
		}
	}
	tmp := t.TempDir()
	e := &updateScriptEnv{home: filepath.Join(tmp, "home"), state: filepath.Join(tmp, "state"),
		repo: filepath.Join(tmp, "repo"), fake: filepath.Join(tmp, "fake")}
	e.bin = filepath.Join(e.home, ".local", "bin", "calico")
	e.plist = filepath.Join(e.home, "Library", "LaunchAgents", "com.calico.hub.plist")
	data := filepath.Join(e.home, ".calico")
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "update.sh"))
	if err != nil {
		t.Fatal(err)
	}
	platform, start := "MAC = True", []string{"launchctl", "bootstrap", "gui/501", e.plist}
	if !mac {
		platform, start = "MAC = False", []string{"systemctl", "--user", "start", "calico-hub.service"}
	}
	const calico = "#!/bin/sh\n# rev=@REV@\n[ \"$1\" = version ] && echo 'calico v0.0.1'\n"
	files := map[string]string{
		// A short start timeout keeps the never-runs=1 rollback test fast.
		filepath.Join(e.repo, "scripts", "update.sh"): strings.NewReplacer("START_TIMEOUT = 60", "START_TIMEOUT = 2",
			`MAC = sys.platform == "darwin"`, platform).Replace(string(script)),
		filepath.Join(e.state, "calico.tmpl"): calico,
		e.bin:                                 strings.ReplaceAll(calico, "@REV@", "old"),
		e.plist:                               updateScriptPlist(e.bin, "127.0.0.1:7789", filepath.Join(data, "herdr.sock")),
		filepath.Join(e.home, ".config", "systemd", "user", "calico-hub.service"): "[Service]\n",
		filepath.Join(data, "token"):               "tok-secret-42\n",
		filepath.Join(data, "router", "ROUTER.md"): "notes\n",
		filepath.Join(data, "cache", "quota.json"): "{}\n",
	}
	for name, body := range updateScriptFakes {
		files[filepath.Join(e.fake, name)] = strings.ReplaceAll(body, "@STATE@", e.state)
	}
	for p, body := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeExecFile(p, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("ROUTER.md", filepath.Join(data, "router", "link.md")); err != nil {
		t.Fatal(err)
	}
	// A FIFO stands in for herdr.sock: unix socket paths are too short for TempDir.
	if err := syscall.Mkfifo(filepath.Join(data, "herdr.sock"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A live WAL database: its row reaches the backup only through SQLite's backup API.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(data, "herd.db")+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{`CREATE TABLE t(x TEXT)`, `INSERT INTO t VALUES ('live')`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	e.git(t, "init", "-q")
	e.git(t, "add", "-A")
	e.git(t, "commit", "-qm", "init")
	e.rev = e.git(t, "rev-parse", "HEAD")
	// The old hub is running.
	cmd := exec.Command(filepath.Join(e.fake, start[0]), start[1:]...)
	cmd.Env = e.env()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fake start: %v\n%s", err, out)
	}
	os.Remove(filepath.Join(e.state, "calls.log"))
	return e
}

func (e *updateScriptEnv) env() []string {
	return []string{"PATH=" + e.fake + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + e.home, "GIT_CONFIG_NOSYSTEM=1"}
}

func (e *updateScriptEnv) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", e.repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = e.env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// update runs scripts/update.sh with a proxy set, which the health check must bypass.
func (e *updateScriptEnv) update(t *testing.T) (out, calls string, ok bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(e.repo, "scripts", "update.sh"))
	cmd.Env = append(e.env(), "http_proxy=http://127.0.0.1:9")
	b, err := cmd.CombinedOutput()
	return string(b), readUpdateFile(filepath.Join(e.state, "calls.log")), err == nil
}

func (e *updateScriptEnv) backups(t *testing.T) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(e.home, ".calico", "backups", "update-*"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func readUpdateFile(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

const (
	updateScriptLeaf = "Developer ID Application: Jane Doe (TEAM12345)"
	updateScriptID   = "com.example.calico hub"
)

// certSign gives the installed binary a certificate chain, leaf first after an
// empty Authority line, and an Identifier with spaces.
func (e *updateScriptEnv) certSign() error {
	sig := "#cs Identifier=" + updateScriptID + "\n#cs Signature size=9000\n#cs Authority=\n#cs Authority=" + updateScriptLeaf +
		"\n#cs Authority=Developer ID Certification Authority\n#cs Authority=Apple Root CA\n#cs TeamIdentifier=TEAM12345\n"
	return writeExecFile(e.bin, []byte(readUpdateFile(e.bin)+sig), 0o700)
}

func TestUpdateScriptFirstLaunch(t *testing.T) {
	e := newUpdateScriptEnv(t)
	out, calls, ok := e.update(t)
	if !ok || !strings.Contains(readUpdateFile(e.bin), "# rev="+e.rev) || !strings.Contains(out, "runs = 1") {
		t.Fatalf("update to %s did not land:\n%s\n%s", e.rev, out, calls)
	}
	if strings.Count(calls, "launchctl bootout") != 1 || strings.Count(calls, "launchctl bootstrap") != 1 || strings.Contains(calls, "kickstart") {
		t.Fatalf("want one bootout and one bootstrap, no kickstart:\n%s", calls)
	}
	if !strings.Contains(calls, "--noproxy") || strings.Contains(calls, "proxy=http") || strings.Contains(out+calls, "tok-secret-42") {
		t.Fatalf("health check must go direct, token kept off argv and output:\n%s\n%s", out, calls)
	}
	if strings.Contains(calls, "--sign") {
		t.Fatalf("an ad-hoc hub must not be re-signed:\n%s", calls)
	}

	b := e.backups(t)
	if len(b) != 1 || !strings.Contains(out, b[0]) {
		t.Fatalf("want one reported backup, got %v:\n%s", b, out)
	}
	if !strings.Contains(readUpdateFile(filepath.Join(b[0], "calico")), "# rev=old") || readUpdateFile(filepath.Join(b[0], "com.calico.hub.plist")) == "" {
		t.Fatal("backup must hold the old binary and the plist")
	}
	if l, err := os.Readlink(filepath.Join(b[0], "data", "router", "link.md")); err != nil || l != "ROUTER.md" {
		t.Fatalf("symlink not kept: %q %v", l, err)
	}
	for _, name := range []string{"cache", "herdr.sock", "backups", "herd.db-wal"} {
		if _, err := os.Lstat(filepath.Join(b[0], "data", name)); err == nil {
			t.Errorf("backup should skip %s", name)
		}
	}
	db, err := sql.Open("sqlite", filepath.Join(b[0], "data", "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var x string
	if err := db.QueryRow(`SELECT x FROM t`).Scan(&x); err != nil || x != "live" {
		t.Fatalf("herd.db backup missing the live row: %q %v", x, err)
	}
}

// Only this script's own backups are thinned out, and only once an update landed.
func TestUpdateScriptKeepsNewestBackups(t *testing.T) {
	e := newUpdateScriptEnvOn(t, false)
	dir := filepath.Join(e.home, ".calico", "backups")
	stamp := func(day int) string { return fmt.Sprintf("update-202001%02d-000000-0123456789ab-abcd_%03d", day, day) }
	mine := []string{"lan-20200101-000000-x", "update-before-the-move", stamp(1) + "_keep"}
	for day := 1; day <= 7; day++ {
		mine = append(mine, stamp(day))
	}
	for _, name := range mine {
		if err := os.MkdirAll(filepath.Join(dir, name, "data"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	left := func() (names []string) {
		entries, _ := os.ReadDir(dir)
		for _, en := range entries {
			if en.IsDir() {
				names = append(names, en.Name())
			}
		}
		return names
	}

	crash := filepath.Join(e.state, "crash")
	if err := os.WriteFile(crash, []byte(e.rev), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, ok := e.update(t); ok || len(left()) != len(mine)+1 {
		t.Fatalf("a failed update must delete no backup, left %v:\n%s", left(), out)
	}
	if err := os.Remove(crash); err != nil {
		t.Fatal(err)
	}
	out, _, ok := e.update(t)
	if !ok {
		t.Fatalf("update failed:\n%s", out)
	}
	got := left()
	for _, name := range append(mine[:3:3], stamp(5), stamp(6), stamp(7)) {
		if !slices.Contains(got, name) {
			t.Errorf("%s is gone", name)
		}
	}
	if len(got) != 3+5 { // three days, the failed update's and this one's
		t.Errorf("left %v, want the newest five and what the script did not make:\n%s", got, out)
	}
}

// A certificate-signed hub keeps its leaf certificate and Identifier: the staged
// binary is re-signed with them, each as one argument, and strictly verified
// before the hub is stopped.
func TestUpdateScriptKeepsCertificate(t *testing.T) {
	e := newUpdateScriptEnv(t)
	if err := e.certSign(); err != nil {
		t.Fatal(err)
	}
	out, calls, ok := e.update(t)
	got := readUpdateFile(e.bin)
	if !ok || !strings.Contains(got, "# rev="+e.rev) || !strings.Contains(got, "#cs Authority="+updateScriptLeaf+"\n") ||
		!strings.Contains(got, "#cs Identifier="+updateScriptID+"\n") {
		t.Fatalf("want the new binary installed with the original identity:\n%s\n%s\n%s", got, out, calls)
	}
	sign := strings.Index(calls, "codesign --force --sign")
	verify := strings.Index(calls, "codesign --verify --strict "+e.bin+".update-new")
	if sign < 0 || sign > verify || verify > strings.Index(calls, "launchctl bootout") {
		t.Fatalf("want re-sign, strict verify, then bootout:\n%s", calls)
	}
}

// A first launch that dies and is respawned by launchd later, or that launchd
// never reports as runs = 1 though healthy, must not count: the script rolls
// back to the old binary and original plist and fails.
func TestUpdateScriptBadFirstLaunchRollsBack(t *testing.T) {
	for _, tc := range []struct{ mode, want string }{
		{"crash", "runs = 2"},
		{"noruns", "没有报告 runs = 1"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			e := newUpdateScriptEnv(t)
			if err := os.WriteFile(filepath.Join(e.state, tc.mode), []byte(e.rev), 0o600); err != nil {
				t.Fatal(err)
			}
			out, calls, ok := e.update(t)
			if ok || !strings.Contains(out, tc.want) || !strings.Contains(out, "已回滚") {
				t.Fatalf("want a failed update rolled back:\n%s\n%s", out, calls)
			}
			if !strings.Contains(readUpdateFile(e.bin), "# rev=old") || !strings.Contains(readUpdateFile(filepath.Join(e.state, "running")), "# rev=old") {
				t.Fatal("old binary must be back in place and running")
			}
			if strings.Count(calls, "launchctl bootstrap") != 2 || strings.Contains(calls, "kickstart") {
				t.Fatalf("want bootstrap of new then old, no kickstart:\n%s", calls)
			}
			if b := e.backups(t); len(b) != 1 || !strings.Contains(out, b[0]) {
				t.Fatalf("backup must be kept and reported, got %v", b)
			}
		})
	}
}

func TestUpdateScriptPreflightKeepsService(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		breakIt    func(e *updateScriptEnv) error
	}{
		{"plist_target", "CALICO_ADDR 应为", func(e *updateScriptEnv) error {
			return os.WriteFile(e.plist, []byte(updateScriptPlist(e.bin, "0.0.0.0:7788", filepath.Join(e.home, ".calico", "herdr.sock"))), 0o600)
		}},
		{"release_install", "calico v0.1.0 是正式版", func(e *updateScriptEnv) error {
			return writeExecFile(e.bin, []byte(strings.Replace(readUpdateFile(e.bin), "v0.0.1", "v0.1.0", 1)), 0o700)
		}},
		{"modified_build", "vcs.modified", func(e *updateScriptEnv) error {
			return os.WriteFile(filepath.Join(e.state, "modified"), []byte("true"), 0o600)
		}},
		{"unreadable_signature", "not signed at all", func(e *updateScriptEnv) error {
			return os.WriteFile(filepath.Join(e.state, "dvv-fail"), nil, 0o600)
		}},
		{"resign_fails", "errSecInternalComponent", func(e *updateScriptEnv) error {
			if err := os.WriteFile(filepath.Join(e.state, "sign-fail"), nil, 0o600); err != nil {
				return err
			}
			return e.certSign()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newUpdateScriptEnv(t)
			if err := tc.breakIt(e); err != nil {
				t.Fatal(err)
			}
			out, calls, ok := e.update(t)
			if ok || !strings.Contains(out, tc.want) || strings.Contains(calls, "bootout") || strings.Contains(calls, "bootstrap") {
				t.Fatalf("want failure %q before any bootout/bootstrap:\n%s\n%s", tc.want, out, calls)
			}
			if !strings.Contains(readUpdateFile(e.bin), "# rev=old") || len(e.backups(t)) != 0 {
				t.Fatal("binary must be untouched and no backup left")
			}
			if _, err := os.Stat(e.bin + ".update-new"); !os.IsNotExist(err) {
				t.Fatalf("staged binary left behind: %v", err)
			}
		})
	}
}

// On Linux the hub is a systemd user unit, which may also listen on every
// interface: same build, backup, checks and rollback, without codesign.
func TestUpdateScriptSystemd(t *testing.T) {
	for _, tc := range []struct {
		name, file, body string // a file in the fakes' state directory
		ok               bool
		stops            int
		want             string
	}{
		{"default_addr", "", "", true, 1, "runs = 1"},
		{"all_interfaces", "flags", " -addr :7789", true, 1, "runs = 1"},
		{"crash_rolls_back", "crash", "@REV@", false, 2, "已回滚"},
		{"args_changed_while_building", "late", " -name Other", false, 0, "已变化"},
		{"other_port", "flags", " --addr=:7789 --addr=:7788", false, 0, "监听地址 应为 127.0.0.1:7789"},
		{"changed_while_building", "late", " -addr :7788", false, 0, "监听地址 应为 127.0.0.1:7789"},
		{"other_socket", "flags", " -socket /tmp/other.sock", false, 0, "herdr socket 应为"},
		{"one_interface", "flags", " -addr 10.0.0.5:7789", false, 0, "监听地址 应为 127.0.0.1:7789"},
		{"unit_not_reloaded", "edited", "yes", false, 0, "NeedDaemonReload 应为 no"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newUpdateScriptEnvOn(t, false)
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(e.state, tc.file), []byte(strings.ReplaceAll(tc.body, "@REV@", e.rev)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			out, calls, ok := e.update(t)
			if ok != tc.ok || !strings.Contains(out, tc.want) {
				t.Fatalf("ok = %v, want %v with %q:\n%s\n%s", ok, tc.ok, tc.want, out, calls)
			}
			if n := strings.Count(calls, "systemctl --user stop"); n != tc.stops || strings.Count(calls, "systemctl --user start") != n {
				t.Fatalf("want %d stops, each followed by a start:\n%s", tc.stops, calls)
			}
			if strings.Contains(calls, "codesign") || strings.Contains(calls, "launchctl") || strings.Contains(calls, "systemctl --user restart") {
				t.Fatalf("unexpected service or signing command:\n%s", calls)
			}
			rev := "# rev=old"
			if tc.ok {
				rev = "# rev=" + e.rev
			}
			if !strings.Contains(readUpdateFile(e.bin), rev) || !strings.Contains(readUpdateFile(filepath.Join(e.state, "running")), rev) {
				t.Fatalf("want %q installed and running:\n%s", rev, out)
			}
			b := e.backups(t)
			if len(b) != min(tc.stops, 1) || len(b) == 1 && readUpdateFile(filepath.Join(b[0], "calico-hub.service")) == "" {
				t.Fatalf("want a backup with the unit only once the hub is stopped, got %v", b)
			}
		})
	}
}
