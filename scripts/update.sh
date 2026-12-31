#!/bin/bash
# Update this computer's Calico hub (launchd com.calico.hub on macOS, systemd
# --user calico-hub.service on Linux) to a commit of this clean checkout. This is
# the only supported way to update the local service:
#
#   scripts/update.sh [<commit>]     # default HEAD; must be the checkout's HEAD
#
# Nothing touches the service until its plist or unit (~/.local/bin/calico serve,
# ~/.calico, port 7789 on loopback, ~/.calico/herdr.sock) and current health check
# out, the installed calico is a source build (dev, dev-<sha> or v0.0.1; a
# release is left to `calico update`), go build yields vcs.revision=<commit>
# vcs.modified=false, and the binary, plist or unit and ~/.calico (herd.db via
# SQLite online backup) are copied to a new ~/.calico/backups/update-*, and the
# binary, plist or unit and hub pid still match preflight. On macOS the build is
# also re-signed with the installed binary's leaf Authority and Identifier unless
# that one is ad-hoc (an unreadable or unknown signature aborts; no certificate is
# ever picked) and passes codesign --verify --strict. On Linux the unit may also
# listen on every interface (-addr :7789); it is never changed here.
# Then: stop the service (launchctl bootout, systemctl stop), atomic replace in
# the same directory, start it from the original plist or unit; the first launch
# must stay up (runs = 1) and pass /api/state and /api/version. Any failure after
# the stop puts the old binary back, starts the service again and exits non-zero.
# Data is never restored automatically, and the hub is never kickstarted or
# signalled directly. After a successful update only the newest 5 backups/update-*
# stay (CALICO_KEEP_BACKUPS=<n> keeps n); a failed one deletes none.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
exec python3 -I -X utf8 - "$root" "$@" <<'PY'
import fcntl
import hashlib
import json
import os
import plistlib
import re
import shlex
import shutil
import signal
import sqlite3
import stat
import subprocess
import sys
import tempfile
import time
from urllib.parse import quote

ROOT = sys.argv[1]
HOME = os.path.expanduser("~")
MAC = sys.platform == "darwin"
MANAGER = "launchd" if MAC else "systemd"
if MAC:
    LABEL = "com.calico.hub"
    CONF = os.path.join(HOME, "Library", "LaunchAgents", LABEL + ".plist")
else:
    LABEL = "calico-hub.service"
    CONF = os.path.join(os.environ.get("XDG_CONFIG_HOME") or os.path.join(HOME, ".config"), "systemd", "user", LABEL)
BIN = os.path.join(HOME, ".local", "bin", "calico")
STAGED = BIN + ".update-new"  # same directory, so os.replace is atomic
DATA = os.path.join(HOME, ".calico")
SOCK = os.path.join(DATA, "herdr.sock")
BACKUPS = os.path.join(DATA, "backups")
ADDR = "127.0.0.1:7789"
LOOPBACK_ADDRS = (ADDR, "localhost:7789", ":7789", "0.0.0.0:7789", "[::]:7789")  # all answer on ADDR
DOMAIN = "gui/%d" % os.getuid()
TARGET = DOMAIN + "/" + LABEL if MAC else LABEL
NEVER = "(never exited)"
START_TIMEOUT = 60
KEEP_BACKUPS = os.environ.get("CALICO_KEEP_BACKUPS") or "5"
# Not copied from the top of ~/.calico (herd.db gets an online SQLite copy);
# sockets and FIFOs are skipped at any depth.
SKIP_TOP = {"backups", "cache", "herd.db", "herd.db-wal", "herd.db-shm", "herd.db-journal"}


class Fail(Exception):
    pass


def say(msg, err=False):
    try:
        print(msg, file=sys.stderr if err else sys.stdout, flush=True)
    except OSError:  # a closed terminal must not abort a rollback
        pass


def interrupted(signum, frame):
    raise KeyboardInterrupt


def run(*cmd, check=True, timeout=60, **kw):
    if "input" not in kw:
        kw["stdin"] = subprocess.DEVNULL
    try:
        r = subprocess.run(cmd, capture_output=True, text=True, errors="replace", timeout=timeout, **kw)
    except (OSError, subprocess.TimeoutExpired) as e:
        raise Fail("%s：%s" % (" ".join(cmd[:4]), e))
    if check and r.returncode:
        raise Fail("%s 失败（exit %d）：%s" % (" ".join(cmd[:4]), r.returncode, (r.stderr or r.stdout).strip()[-500:]))
    return r


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def remove(path):
    try:
        os.remove(path)
    except FileNotFoundError:
        pass


def version_of(path):
    out = run(path, "version").stdout.split()
    if len(out) != 2 or out[0] != "calico":
        raise Fail("%s version 输出异常：%s" % (path, " ".join(out)))
    return out[1]


def signature(path):
    """(leaf Authority, Identifier or None) of a certificate signature, None for
    ad-hoc and on Linux; an unsigned, unreadable or unknown signature fails."""
    if not MAC:
        return None
    fields = {}
    r = run("codesign", "-dvv", path)
    for line in (r.stderr + r.stdout).splitlines():
        k, _, v = line.partition("=")
        if v.strip():
            fields.setdefault(k.strip(), v.strip())  # the chain lists the leaf Authority first
    if fields.get("Signature", "").lower() == "adhoc":
        return None
    if "Authority" not in fields:
        raise Fail("%s 的签名既不是 ad-hoc 也没有证书 Authority，无法保留" % path)
    return fields["Authority"], fields.get("Identifier")


def verify_signature(path):
    if MAC:
        run("codesign", "--verify", "--strict", path)


def launchd():
    """Top-level fields of `launchctl print`, or None when the job is not loaded."""
    r = run("launchctl", "print", TARGET, check=False, timeout=20)
    if r.returncode == 113:  # "Could not find service"; other failures prove nothing
        return None
    if r.returncode:
        raise Fail("launchctl print %s 失败（exit %d）：%s" % (TARGET, r.returncode, (r.stderr or r.stdout).strip()[-500:]))
    info = {}
    for line in r.stdout.splitlines():
        m = re.match(r"\t([^\t=][^=]*?) = (.*)$", line)
        if m:
            info.setdefault(m.group(1), m.group(2).strip())
    return info


def systemd_props():
    r = run("systemctl", "--user", "show", LABEL, "-p", "ActiveState,SubState,Result,MainPID,NRestarts,"
            "FragmentPath,NeedDaemonReload,ExecStart,Environment", timeout=20)
    p = dict(line.partition("=")[::2] for line in r.stdout.splitlines())
    m = re.search(r"path=(.*?) ; argv\[\]=(.*?) ; ignore_errors=", p.get("ExecStart", ""))
    p["path"], p["argv"] = m.groups() if m else ("", "")  # argv is joined with spaces, unquoted
    return p


def systemd():
    """The unit's state under the field names launchd() reports."""
    p = systemd_props()
    state = (p.get("ActiveState"), p.get("SubState"))
    info = {"path": p.get("FragmentPath", ""), "program": p["path"],
            "argv": p["argv"], "environment": p.get("Environment"),
            "state": "running" if state == ("active", "running") else "%s/%s" % state,
            "runs": str(int(p["NRestarts"]) + 1)}  # systemd < 235 lacks it: fails in preflight
    if p.get("MainPID", "0") != "0":
        info["pid"] = p["MainPID"]
    if p.get("Result", "success") != "success":
        info["last exit reason"] = p["Result"]
    return info


def service():
    return (launchd() if MAC else systemd()) or {}


def evidence(info):
    keys = ("path", "program", "state", "pid", "runs", "last exit code", "last terminating signal", "last exit reason")
    return ", ".join("%s = %s" % (k, info[k]) for k in keys if k in info) or MANAGER + " 没有报告状态"


def api(path, token):
    # The token goes through stdin, never argv; loopback is dialed directly.
    cfg = 'url = "http://%s%s"\nheader = "Authorization: Bearer %s"\n' % (
        ADDR, path, token.replace("\\", "\\\\").replace('"', '\\"'))
    env = {k: v for k, v in os.environ.items() if not k.lower().endswith("_proxy")}
    r = run("curl", "-q", "-fsS", "--noproxy", "*", "--max-time", "5", "-K", "-",
            input=cfg, env=env, check=False, timeout=15)
    try:
        return json.loads(r.stdout) if r.returncode == 0 else None
    except ValueError:
        return None


def unhealthy(token, version):
    """Why the hub fails the health check, or None."""
    st = api("/api/state", token)
    if not isinstance(st, dict) or st.get("ok") is not True:
        return "/api/state 没有返回 ok=true"
    v = api("/api/version", token)
    got = v.get("version") if isinstance(v, dict) else None
    if got != version:
        return "/api/version 为 %s，应为 %s" % (got, version)
    return None


def plist_checks(raw):
    pl = plistlib.loads(raw)
    env = pl.get("EnvironmentVariables") or {}
    return (("Label", pl.get("Label"), LABEL),
            ("Program", pl.get("Program", BIN), BIN),
            ("ProgramArguments", pl.get("ProgramArguments"), [BIN, "serve"]),
            ("CALICO_ADDR", env.get("CALICO_ADDR", ADDR), ADDR),
            ("HERDR_SOCKET_PATH", env.get("HERDR_SOCKET_PATH", SOCK), SOCK),
            ("CALICO_HOME", env.get("CALICO_HOME", DATA), DATA))


def unit_checks():
    """What systemd has loaded, drop-ins included: that is what a start runs."""
    p = systemd_props()
    env = dict(kv.partition("=")[::2] for kv in shlex.split(p.get("Environment", "")))

    def setting(flag, var, default):  # as in main.go, a flag wins over the environment
        given = re.findall(r" --?%s[ =](\S*)" % flag, p["argv"])
        return given[-1] if given else env.get(var, default)

    addr, serve = setting("addr", "CALICO_ADDR", ADDR), BIN + " serve "
    return (("NeedDaemonReload", p.get("NeedDaemonReload"), "no"),
            ("ExecStart", (p["argv"] + " ")[:len(serve)], serve),
            ("监听地址", addr if addr not in LOOPBACK_ADDRS else ADDR, ADDR),
            ("herdr socket", setting("socket", "HERDR_SOCKET_PATH", SOCK), SOCK),
            ("CALICO_HOME", env.get("CALICO_HOME", DATA), DATA))


def check_service():
    """The hash of the plist or unit and the running service; fails unless both are this hub's."""
    with open(CONF, "rb") as f:
        raw = f.read()  # hashed as checked, so the re-check before the stop sees any later edit
    bad = ["%s 应为 %s" % (k, want) for k, got, want in (plist_checks(raw) if MAC else unit_checks()) if got != want]
    if bad:
        raise Fail("%s 与本机 hub 不符：%s" % (CONF, "；".join(bad)))
    info = service()
    if info.get("path") != CONF or info.get("program") != BIN or info.get("state") != "running" \
            or not info.get("pid"):
        raise Fail("%s 没有按 %s 运行 %s（%s）" % (TARGET, CONF, BIN, evidence(info)))
    return hashlib.sha256(raw).hexdigest(), info


def preflight(ref):
    if run("git", "-C", ROOT, "status", "--porcelain").stdout.strip():
        raise Fail("%s 有未提交的改动，先提交再更新" % ROOT)
    head = run("git", "-C", ROOT, "rev-parse", "HEAD").stdout.strip()
    r = run("git", "-C", ROOT, "rev-parse", "--verify", "--quiet", ref + "^{commit}", check=False)
    if r.stdout.strip() != head:
        raise Fail("%s 不是当前 checkout 的 HEAD（%s），先 checkout 到要部署的 commit" % (ref, head[:12]))

    conf_sha, info = check_service()
    if not stat.S_ISREG(os.lstat(BIN).st_mode):
        raise Fail(BIN + " 不是普通文件")
    old_sha = sha256(BIN)
    cert = signature(BIN)
    try:
        with open(os.path.join(DATA, "token")) as f:
            token = f.read().strip()
    except OSError:
        token = ""
    if not token:
        raise Fail("读不到 ~/.calico/token")
    old_version = version_of(BIN)
    # Source builds report dev or dev-<sha> (v0.0.1 before that); never overwrite a release.
    if not re.fullmatch(r"v0\.0\.1|dev(-[0-9a-f]{7})?", old_version):
        raise Fail("本机 calico %s 是正式版，update.sh 只更新源码开发版；服务未改动，正式版请用 calico update" % old_version)
    why = unhealthy(token, old_version)
    if why:
        raise Fail("当前服务没通过健康检查（%s），先排查再更新" % why)
    say("==> 预检通过：%s pid %s，当前 calico %s" % (LABEL, info["pid"], old_version))
    return head, old_version, token, old_sha, conf_sha, info, cert


def build(rev, cert):
    say("==> 编译 %s" % rev[:12])
    remove(STAGED)
    run("go", "build", "-buildvcs=true", "-o", STAGED, ".",
        cwd=ROOT, env=dict(os.environ, CGO_ENABLED="1" if MAC else "0"), timeout=None)
    meta = run("go", "version", "-m", STAGED).stdout
    revs = re.findall(r"^\s*build\s+vcs\.revision=(\S+)\s*$", meta, re.M)
    mods = re.findall(r"^\s*build\s+vcs\.modified=(\S+)\s*$", meta, re.M)
    if revs != [rev] or mods != ["false"]:
        raise Fail("新二进制的 vcs 信息不符：vcs.revision=%s vcs.modified=%s，应为 %s 与 false" % (revs, mods, rev))
    if cert:  # macOS TCC grants follow the certificate and Identifier
        authority, identifier = cert
        run("codesign", "--force", "--sign", authority,
            *(["--identifier", identifier] if identifier else []), STAGED)
        got = signature(STAGED)
        if got is None or got[0] != authority or (identifier and got[1] != identifier):
            raise Fail("用 %s 重签后新二进制的签名为 %s，与原签名不符" % (authority, got))
    verify_signature(STAGED)
    version = version_of(STAGED)
    signed = "%scodesign --strict 通过，" % ("按原证书 %s 重签，" % cert[0] if cert else "") if MAC else ""
    say("    vcs.revision=%s vcs.modified=false，%scalico %s" % (rev, signed, version))
    return version


def skip(d, names):
    out = SKIP_TOP.intersection(names) if d == DATA else set()
    for n in names:
        try:
            mode = os.lstat(os.path.join(d, n)).st_mode
        except FileNotFoundError:
            mode = 0
        if not (stat.S_ISREG(mode) or stat.S_ISDIR(mode) or stat.S_ISLNK(mode)):
            out.add(n)  # sockets, FIFOs, entries that just vanished
    return out


def copy_live(src, dst):
    try:
        return shutil.copy2(src, dst)
    except FileNotFoundError:  # removed while copying a live directory
        return dst


def backup(bdir, old_sha, conf_sha):
    say("==> 备份到 %s" % bdir)
    for src, name, want in ((BIN, "calico", old_sha), (CONF, os.path.basename(CONF), conf_sha)):
        dst = os.path.join(bdir, name)
        shutil.copy2(src, dst)
        if sha256(dst) != want:
            raise Fail("备份校验失败（与预检时不一致）：" + dst)
    data = os.path.join(bdir, "data")
    shutil.copytree(DATA, data, symlinks=True, ignore=skip, copy_function=copy_live)
    src = sqlite3.connect("file:%s?mode=ro" % quote(os.path.join(DATA, "herd.db")), uri=True, timeout=30)
    dst = sqlite3.connect(os.path.join(data, "herd.db"))
    try:
        src.backup(dst)
        dst.execute("PRAGMA journal_mode=DELETE")  # one self-contained file, no -wal
        check = dst.execute("PRAGMA integrity_check").fetchone()[0]
    finally:
        src.close()
        dst.close()
    if check != "ok":
        raise Fail("herd.db 备份校验失败：%s" % check)


def prune(bdir):
    """Delete all but the newest KEEP_BACKUPS of this script's own backups; bdir, just made, always stays."""
    made = re.compile(r"update-\d{8}-\d{6}-[0-9a-f]{12}-[a-z0-9_]{8}")  # as mkdtemp names them: a renamed one stays
    old = sorted((e.name for e in os.scandir(BACKUPS) if made.fullmatch(e.name) and e.is_dir(follow_symlinks=False)
                  and e.path != bdir), reverse=True)[int(KEEP_BACKUPS) - 1:]
    failed = []
    for name in old:
        shutil.rmtree(os.path.join(BACKUPS, name), onerror=lambda f, path, exc: failed.append(path))
    if old:
        say("    只保留最近 %s 份备份，清理了 %d 份旧的" % (KEEP_BACKUPS, len(old)))
    if failed:
        say("!! 有 %d 个旧备份文件没删掉，例如 %s" % (len(failed), failed[0]), err=True)


def stop():
    if not MAC:
        run("systemctl", "--user", "stop", LABEL, timeout=120)  # returns once stopped; TimeoutStopSec is 90 s
        return
    run("launchctl", "bootout", TARGET, check=False)
    deadline = time.monotonic() + 30
    while launchd() is not None:  # bootout is asynchronous
        if time.monotonic() > deadline:
            raise Fail("launchctl bootout 后 30 秒服务仍未卸载")
        time.sleep(0.5)


def start():
    if not MAC:
        run("systemctl", "--user", "reset-failed", LABEL, check=False)  # a crash loop must not block the rollback
        run("systemctl", "--user", "start", LABEL)
        return
    for _ in range(5):  # bootstrap right after bootout can fail transiently (EIO)
        r = run("launchctl", "bootstrap", DOMAIN, CONF, check=False)
        if r.returncode == 0:
            return
        time.sleep(1)
    raise Fail("launchctl bootstrap 失败：%s" % (r.stderr or r.stdout).strip())


def first_launch_broken(info, pid):
    """True once the first process is known to have exited or been replaced."""
    if info.get("runs", "0") not in ("0", "1") or info.get("last exit code", NEVER) != NEVER \
            or "last exit reason" in info or "last terminating signal" in info:
        return True
    return pid is not None and (info.get("pid") != pid or info.get("state") != "running")


def verify_start(token, version):
    """The first launch must stay up, pass the health check and read runs = 1
    before and after it; a crash that launchd or systemd respawns later does not
    count, nor does a missing runs field."""
    deadline = time.monotonic() + START_TIMEOUT
    pid, healthy, why = None, False, MANAGER + " 还没有报告进程"
    while True:
        info = service()
        if first_launch_broken(info, pid):
            raise Fail("首次启动没有稳定运行（%s）" % evidence(info))
        if healthy and info.get("runs") == "1":
            return info
        if pid is None and info.get("state") == "running":
            pid = info.get("pid")
        if pid:
            why = unhealthy(token, version)
            if why is None and info.get("runs") != "1":
                why = MANAGER + " 没有报告 runs = 1"  # briefly 0 while starting
            healthy = why is None
            if healthy:
                continue  # re-read the service: same pid, still the first run
        if time.monotonic() > deadline:
            raise Fail("%d 秒内没通过健康检查：%s（%s）" % (START_TIMEOUT, why, evidence(info)))
        time.sleep(0.5)


def rollback(err, bdir, old_sha, old_version, token):
    say("!! 更新失败：%s" % err, err=True)
    say("==> 回滚：恢复旧二进制 → 停止服务 → 按原配置启动", err=True)
    try:
        try:  # first, so that the old binary is back even if the service manager fails
            if not os.path.isfile(BIN) or sha256(BIN) != old_sha:
                shutil.copy2(os.path.join(bdir, "calico"), STAGED)
                if sha256(STAGED) != old_sha:
                    raise Fail("备份中的旧二进制校验不符")
                os.replace(STAGED, BIN)
        finally:  # a broken new build must not keep respawning
            stop()
        start()
        info = verify_start(token, old_version)
    except Exception as e:
        remove(STAGED)
        raise Fail("回滚失败：%s。服务可能没有运行；备份在 %s（calico、%s、data/），没有自动恢复任何数据"
                   % (e, bdir, os.path.basename(CONF)))
    raise Fail("已回滚到原二进制，服务已恢复（%s）。备份保留在 %s" % (evidence(info), bdir))


def main():
    args = sys.argv[2:]
    if len(args) > 1 or (args and args[0].startswith("-")):
        raise Fail("用法：scripts/update.sh [<commit>]（默认 HEAD）")
    for s in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(s, interrupted)
    if not re.fullmatch(r"[1-9][0-9]{0,8}", KEEP_BACKUPS):
        raise Fail("CALICO_KEEP_BACKUPS 应为正整数，现在是 " + KEEP_BACKUPS)
    if not os.path.isdir(DATA):
        raise Fail("找不到 " + DATA)
    os.makedirs(BACKUPS, 0o700, exist_ok=True)
    lock = open(os.path.join(BACKUPS, ".update.lock"), "w")
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError:
        raise Fail("已有一个 update.sh 在运行")

    rev, old_version, token, old_sha, conf_sha, before, cert = preflight(args[0] if args else "HEAD")
    # Private and unique even for the same second and commit; only this one is ever removed.
    bdir = tempfile.mkdtemp(prefix=time.strftime("update-%Y%m%d-%H%M%S-") + rev[:12] + "-", dir=BACKUPS)
    try:
        new_version = build(rev, cert)
        backup(bdir, old_sha, conf_sha)
        # A deploy since preflight would make the backup the wrong rollback target.
        conf_now, info = check_service()
        if sha256(BIN) != old_sha or conf_now != conf_sha \
                or any(info.get(k) != before.get(k) for k in ("pid", "argv", "environment")):
            raise Fail("预检后 %s、%s 或服务进程（预检 pid %s）已变化，可能有其他部署在进行；服务未改动（%s）"
                       % (BIN, CONF, before["pid"], evidence(info)))
        # Once the hub is stopped an interrupt would strand it: finish or roll back.
        for s in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            signal.signal(s, signal.SIG_IGN)
    except BaseException:
        remove(STAGED)
        shutil.rmtree(bdir, ignore_errors=True)
        raise

    say("==> 停止服务 → 替换二进制 → 启动服务（切换期间忽略 Ctrl-C）")
    try:
        stop()
        os.replace(STAGED, BIN)
        verify_signature(BIN)
        start()
        info = verify_start(token, new_version)
    except Exception as e:
        remove(STAGED)
        rollback(e, bdir, old_sha, old_version, token)
    say("==> 已更新到 %s（calico %s）" % (rev[:12], new_version))
    say("    %s：%s" % (MANAGER, evidence(info)))
    say("    健康检查：/api/state ok=true，/api/version = %s" % new_version)
    say("    备份：%s" % bdir)
    try:
        prune(bdir)
    except OSError as e:  # the update itself is done
        say("!! 清理旧备份失败：%s" % e, err=True)


try:
    main()
except KeyboardInterrupt:
    say("update.sh：已中断，服务未改动", err=True)
    sys.exit(130)
except Exception as e:
    say("update.sh：%s" % (e if isinstance(e, Fail) else "%s: %s" % (type(e).__name__, e)), err=True)
    sys.exit(1)
PY
