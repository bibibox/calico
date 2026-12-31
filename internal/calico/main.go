// Package calico is the hub, node and CLI behind the calico command.
package calico

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bibibox/calico/web"
)

// version is what `calico version` prints; the main package passes it in.
var version = "dev"

type mainAction int

const (
	mainActionServe mainAction = iota
	mainActionVersion
	mainActionNode
	mainActionBridge
	mainActionHerdrGuard
	mainActionStatusLine
	mainActionAsk
	mainActionTools
	mainActionService
	mainActionCLI
	mainActionUnknown
)

func classifyMainArg(arg string) mainAction {
	switch arg {
	case "version", "--version", "-v":
		return mainActionVersion
	case "node":
		return mainActionNode
	case "_bridge":
		return mainActionBridge
	case "_herdr-guard":
		return mainActionHerdrGuard
	case "_ask":
		return mainActionAsk
	case "_tools":
		return mainActionTools
	case "_statusline":
		return mainActionStatusLine
	case "service":
		return mainActionService
	case "serve":
		return mainActionServe
	}
	if _, ok := cliCommands[arg]; ok {
		return mainActionCLI
	}
	if !strings.HasPrefix(arg, "-") {
		return mainActionUnknown
	}
	return mainActionServe
}

// Main runs the calico command with os.Args.
func Main(v string) {
	version = v
	// Every command, including CLI calls from agent panes, resolves the data
	// directory the same way; refuse unsafe values before anything is written.
	if err := checkDataDir(calicoDir()); err != nil {
		log.Fatal(err)
	}
	if len(os.Args) > 1 {
		switch classifyMainArg(os.Args[1]) {
		case mainActionService:
			fmt.Fprintln(os.Stderr, "Calico service installers are disabled.")
			os.Exit(1)
		case mainActionVersion:
			fmt.Println("calico", version)
			return
		case mainActionNode:
			runNode(os.Args[2:])
			return
		case mainActionBridge:
			runBridge(os.Args[2:])
			return
		case mainActionAsk:
			runAsk(os.Args[2:], os.Stdin, os.Stdout)
			return
		case mainActionTools:
			runTools(os.Args[2:], os.Stdin, os.Stdout)
			return
		case mainActionStatusLine:
			runStatusLine(os.Args[2:], os.Stdin)
			return
		case mainActionHerdrGuard:
			runHerdrGuard(os.Args[2:])
			return
		case mainActionCLI:
			runCLI(os.Args[1], os.Args[2:])
			return
		case mainActionUnknown:
			fmt.Fprintf(os.Stderr, "calico: unknown command %q\nrun `calico --help` for usage\n", os.Args[1])
			os.Exit(1)
		case mainActionServe:
			if os.Args[1] == "serve" {
				os.Args = append(os.Args[:1], os.Args[2:]...)
			}
		}
	}
	serve()
}

const serveUsageHeader = "usage: calico [serve] [flags]                 run the hub\n" +
	"       calico node --hub <addr> --code <c>    join this computer to a hub\n" +
	"       calico pair [--computer]               new pairing code\n" +
	"       calico plugin ls|info|add|start|stop|restart|enable|disable|logs|update|remove|doctor|validate …  local plugins\n" +
	"       calico approval consume --token <tok> --action <act> [--target <t>] [--payload-sha256 <64-hex>]  verify and consume an approval token\n" +
	"       calico memory export|import …          export or import router memory (.zip)\n" +
	"       calico prefs get|set …                read or update synced UI appearance & copy preferences\n" +
	"       calico pin [ls|--off|--topic|dismiss] …  pin/unpin messages or topics, or dismiss pending reminders\n" +
	"       calico dismiss [--all] [--thread ID] [<entry-id> ...]  dismiss pending reminders\n" +
	"       calico topic ls|close|reopen|mv|set …   list, close/reopen, merge, or reclassify topics\n" +
	"       calico quota [--machine M|--all] [--agent K] [--sync] [--json]  show subscription quota (read-only)\n" +
	"       calico engines [ls|models <kind>] [--json]  inspect installed engines and models (read-only)\n" +
	"       calico rename show|assistant|hub|machine|device …  view or update safe display names/aliases\n" +
	"       calico search [--scope all|chat|worker|topic|memory|file] [--limit 10] [--thread ID] [--json] <query>  search history\n" +
	"       calico session list [keywords] | show <id>  find or read a personal session\n" +
	"       calico reply|say|spawn|send|queue|report|subscribe|stop|show|list|search|pin|dismiss|quota|engines|rename|timer|hook|feishu|forge|plugin|prefs|approval …\n\n"

// Check before creating files or opening SQLite. The binding check runs after
// migrations and cannot distinguish two hubs using the same installation.
func isolatedHubPathsSafe(home, dir, sock string) bool {
	// Canonical paths catch symlinks and absent files. SameFile also catches
	// hard-linked databases and case aliases on case-insensitive filesystems.
	aliases := func(a, b string) bool {
		if sameBindingPath(a, b) {
			return true
		}
		x, errX := os.Stat(a)
		y, errY := os.Stat(b)
		return errX == nil && errY == nil && os.SameFile(x, y)
	}
	if strings.TrimSpace(sock) == "" || aliases(sock, defaultHerdrSocket(home)) {
		return false
	}
	for _, name := range []string{".calico", legacyDirName} {
		root := filepath.Join(home, name)
		if isPathWithinRoot(dir, root) || isPathWithinRoot(sock, root) ||
			aliases(dir, root) || aliases(sock, filepath.Join(root, "herdr.sock")) ||
			aliases(filepath.Join(dir, "herd.db"), filepath.Join(root, "herd.db")) {
			return false
		}
	}
	return true
}

func serve() {
	home, _ := os.UserHomeDir()
	dir := calicoDir()
	addr := flag.String("addr", envOr("CALICO_ADDR", "127.0.0.1:7789"), "listen address")
	sock := flag.String("socket", envOr("HERDR_SOCKET_PATH", filepath.Join(dir, "herdr.sock")), "herdr API socket")
	token := flag.String("token", os.Getenv("CALICO_TOKEN"), "access token (default: generated and stored in ~/.calico/token)")
	publicURL := flag.String("url", os.Getenv("CALICO_URL"), "address phones and computers should use, e.g. http://10.0.0.5:7789 (default: detected LAN addresses)")
	name := flag.String("name", os.Getenv("CALICO_NAME"), "how this hub computer is shown (default: hostname)")
	isolated := flag.Bool("isolated", envTruthy(os.Getenv(calicoIsolatedEnv)), "run with a separate CALICO_HOME and a private herdr socket, stopping auto-started herdr with this hub")
	adopt := flag.Bool("adopt", envTruthy(os.Getenv(calicoAdoptDBEnv)), "adopt an existing herd.db from a different CALICO_HOME or HERDR_SOCKET_PATH")
	exitWithParent := flag.Bool("exit-with-parent", envTruthy(os.Getenv(calicoExitWithParentEnv)), "shut down automatically when the parent process exits")
	parentPID := flag.Int("parent-pid", envInt(calicoParentPIDEnv, 0), "shut down automatically when this parent PID exits")
	flag.Usage = func() {
		fmt.Fprint(os.Stderr, serveUsageHeader)
		flag.PrintDefaults()
	}
	flag.Parse()
	// A retired or misspelled subcommand must never start a hub.
	if flag.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "calico: unknown command or argument %q (see calico --help)\n", flag.Arg(0))
		os.Exit(2)
	}

	sockFlagExplicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "socket" {
			sockFlagExplicit = true
		}
	})
	*sock = resolveIsolatedSocket(dir, *isolated, sockFlagExplicit, *sock)
	if *isolated {
		if !isolatedHubPathsSafe(home, dir, *sock) {
			log.Fatal("--isolated requires CALICO_HOME, herd.db and a herdr socket separate from the default installations")
		}
		_ = os.Setenv("HERDR_SOCKET_PATH", *sock)
		applyIsolatedTmuxEnv(dir)
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Fatal(err)
	}
	hubLock, err := acquireHubDirLock(dir, *addr)
	if err != nil {
		log.Fatal(err)
	}
	defer hubLock.Close()
	// Leave $HOME as the working directory (TCC prompts); the launchd plist
	// is scripts/update.sh's and the person's, never rewritten here (no label).
	ensureDarwinDaemonWorkdir(home, dir, "", *isolated)
	if *token == "" {
		*token = loadOrCreateToken(filepath.Join(dir, "token"), "")
	} else {
		_ = writeFileAtomic(filepath.Join(dir, "token"), []byte(*token+"\n"), 0o600)
	}

	host, _ := os.Hostname()
	localName := resolveHubLocalName(*name, host)
	herdr := newHerdrWithOptions(*sock, localName, home, herdrOptions{CalicoHome: dir, Isolated: *isolated})
	defer herdr.Close()
	srv := &Server{
		herdr:    herdr,
		token:    *token,
		home:     home,
		web:      web.FS,
		isolated: *isolated,
		adoptDB:  *adopt,
	}
	if *publicURL != "" {
		srv.publicURLs = strings.Split(*publicURL, ",")
	}
	sup, err := newSuper(srv, dir)
	if err != nil {
		log.Fatalf("open %s: %v", dir, err)
	}
	srv.sup = sup
	srv.auths = newAuth(sup.db, *token)
	if srv.auths.loadErr != nil {
		log.Fatalf("load auth devices: %v", srv.auths.loadErr)
	}
	srv.herdr.onChange = func() {
		srv.samples.dirty() // no list begun before shows the machines as they are now
		sup.markChanged()
	}
	if !sup.WorkerRecoveryBlocked() {
		loadAgentNames(sup.db, srv.herdr)
		loadAgentRuns(sup.db, srv.herdr)
		loadAgentPerms(sup.db, srv.herdr)
		loadAgentBorn(sup.db, srv.herdr)
		srv.seen.attachDB(sup.db)
		srv.seen.setOffDutyWait(sup.st.Settings.offDutyWait())
		sup.loadSessionReminders()
	}
	loadMachineAliases(sup.db, srv.herdr)
	srv.forkOriginOf("", "") // loads them: a side chat's log is read by its own (sideChatStart)

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	tcp := ln.Addr().(*net.TCPAddr)
	srv.port = tcp.Port
	srv.listenIP = tcp.IP
	srv.localAddr = localDialAddr(tcp, hasIPv4Loopback)
	hubLock.updateAddr(srv.localAddr)
	// The CLI (used by router and worker sessions) finds the server here.
	_ = writeFileAtomic(filepath.Join(dir, "addr"), []byte(srv.localAddr+"\n"), 0o600)
	log.Printf("Calico %s listening on %s", version, tcp)

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(sigCtx)
	defer cancel()
	watchPID := *parentPID
	if watchPID <= 0 && *exitWithParent {
		if ppid := os.Getppid(); ppid > 1 {
			watchPID = ppid
		}
	}
	if watchPID > 1 {
		go watchParentPID(ctx, watchPID, cancel)
	}
	go func() { _, _ = web.ReadServed(web.FS, "app.js") }() // takes half a second: ready by the first page
	srv.reapPrewarms(ctx)
	go sup.Run(ctx)
	go sup.watchLock(ctx, lockWatchEvery, lockWatchTries, restartStuck)
	go srv.broadcaster().serve(ctx, srv)
	go srv.watchEndings(ctx)
	srv.serveAsks(ctx)

	hs := &http.Server{Handler: srv.Routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.auths.save()
		sc, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		hs.Shutdown(sc)
	}()
	if err := hs.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
	sup.flush()
	os.Remove(filepath.Join(dir, "addr"))
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// resolveHubLocalName picks the hub's default display name: an explicit -name
// flag or CALICO_NAME environment value takes precedence over os.Hostname().
func resolveHubLocalName(customName, hostname string) string {
	if n := strings.TrimSpace(customName); n != "" {
		return n
	}
	return strings.TrimSuffix(strings.TrimSpace(hostname), ".local")
}

func loadOrCreateToken(path, legacy string) string {
	for _, p := range []string{path, legacy} {
		if b, err := os.ReadFile(p); err == nil {
			if t := strings.TrimSpace(string(b)); t != "" {
				if p != path {
					os.WriteFile(path, []byte(t+"\n"), 0o600)
				}
				return t
			}
		}
	}
	buf := make([]byte, 16)
	rand.Read(buf)
	t := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(t+"\n"), 0o600); err != nil {
		log.Printf("warning: could not persist token: %v", err)
	}
	return t
}

func bannerAddresses(s *Server, a *net.TCPAddr) []string {
	if a == nil {
		return nil
	}
	if a.IP == nil || a.IP.IsUnspecified() {
		return s.addresses(nil)
	}
	return []string{"http://" + formatTCPHostPort(a)}
}

func printBanner(s *Server, a *net.TCPAddr, token string) {
	fmt.Println()
	fmt.Println("  calico · a calico cat minding your agents")
	fmt.Println()
	addrs := bannerAddresses(s, a)
	for _, h := range addrs {
		fmt.Printf("  %s/?t=%s\n", h, token)
	}
	if a != nil && a.IP != nil && a.IP.IsLoopback() {
		fmt.Println("\n  只监听本机。要让手机和其他电脑连进来，用 -addr :7789")
		fmt.Println()
		return
	}
	if len(addrs) == 0 {
		fmt.Println()
		return
	}
	code, _ := s.auths.newCode("browser")
	u := pairURL(addrs[0], code)
	fmt.Println("\n  手机扫码连接（10 分钟内有效；之后用 `calico pair` 再生成）：")
	fmt.Println()
	printQR(os.Stdout, u)
	fmt.Printf("\n  %s\n\n", u)
}
