package calico

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/hashicorp/yamux"
)

// A node joins this computer to a Calico hub. It dials out to the hub (so
// laptops behind NAT work, and no port is opened here), keeps one multiplexed
// connection, and serves two kinds of streams the hub opens on it:
//
//	"herdr" — piped straight to this computer's herdr socket
//	"http"  — this computer's own pane API: chat transcripts, screens,
//	          directories, launching agents
type nodeConfig struct {
	Hub     string `json:"hub"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Token   string `json:"token"`
	UIToken string `json:"ui_token,omitempty"` // browser session token for the loopback local UI SSO
}

func nodeConfigPath() string { return filepath.Join(calicoDir(), "node.json") }

func loadNodeConfig() (nodeConfig, bool) {
	var c nodeConfig
	b, err := os.ReadFile(nodeConfigPath())
	if err != nil || json.Unmarshal(b, &c) != nil || c.Hub == "" || c.Token == "" {
		return c, false
	}
	return c, true
}

func runNode(args []string) {
	home, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	host = strings.TrimSuffix(host, ".local")
	fs := flag.NewFlagSet("node", flag.ExitOnError)
	hub := fs.String("hub", "", "hub address, e.g. http://10.0.0.5:7789")
	code := fs.String("code", "", "pairing code shown by the hub (first time only)")
	name := fs.String("name", host, "how this computer is shown on the hub")
	pairOnly := fs.Bool("pair-only", false, "join the hub and exit (a service runs `calico node` afterwards)")
	ui := fs.String("ui", envOr("CALICO_UI", defaultLocalUI), "serve the hub's web UI on this computer at this address (off: don't)")
	sock := fs.String("socket", envOr("HERDR_SOCKET_PATH", filepath.Join(home, ".config/herdr/herdr.sock")), "herdr API socket")
	isolated := fs.Bool("isolated", envTruthy(os.Getenv(calicoIsolatedEnv)), "run in isolated/ephemeral mode (bind auto-started herdr lifecycle to this node and default socket inside CALICO_HOME)")
	exitWithParent := fs.Bool("exit-with-parent", envTruthy(os.Getenv(calicoExitWithParentEnv)), "shut down automatically when the parent process exits")
	parentPID := fs.Int("parent-pid", envInt(calicoParentPIDEnv, 0), "shut down automatically when this parent PID exits")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: calico node --hub <address> --code <pairing code>   (first time)\n       calico node                                          (afterwards)\n\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	dir := calicoDir()
	sockFlagExplicit := false
	fs.Visit(func(f *flag.Flag) {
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
	os.MkdirAll(dir, 0o700)
	ensureDarwinDaemonWorkdir(home, dir, "", *isolated) // cwd only: Calico installs no launchd plist to rewrite

	cfg, ok := loadNodeConfig()
	if *code != "" {
		if *hub == "" {
			*hub = cfg.Hub
		}
		if *hub == "" {
			fs.Usage()
			os.Exit(2)
		}
		var err error
		if cfg, err = pairNode(*hub, *code, *name); err != nil {
			fmt.Fprintln(os.Stderr, "配对失败：", err)
			os.Exit(1)
		}
		fmt.Printf("  已加入 %s，这台电脑在 hub 上叫「%s」(%s)\n", cfg.Hub, cfg.Name, cfg.ID)
		if *pairOnly {
			return
		}
	} else if !ok {
		fmt.Fprintln(os.Stderr, "这台电脑还没加入 hub。先在 hub 的「设备 → 连接电脑」里拿到命令，形如：\n  calico node --hub http://<hub 地址>:7789 --code <配对码>")
		os.Exit(2)
	} else if *hub != "" {
		cfg.Hub = normalizeBaseURL(*hub)
	}

	// Without --name, keep the name chosen when this computer joined.
	named := false
	fs.Visit(func(f *flag.Flag) { named = named || f.Name == "name" })
	if !named && cfg.Name != "" {
		*name = cfg.Name
	}

	bin, _ := os.Executable()
	if r, err := filepath.EvalSymlinks(bin); err == nil {
		bin = r
	}
	bin = stableBin(bin, dir)
	herdr := newHerdrWithOptions(*sock, host, home, herdrOptions{CalicoHome: dir, Isolated: *isolated})
	defer herdr.Close()
	srv := &Server{herdr: herdr, home: home, node: true, isolated: *isolated}
	api := srv.NodeRoutes()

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
	nodeUI = startLocalUI(ctx, *ui, cfg)
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := nodeSession(ctx, cfg, *name, home, bin, srv.herdr, api)
		if errors.Is(err, errRevoked) {
			fmt.Fprintln(os.Stderr, "hub 拒绝了这台电脑（可能已在设备列表里移除）。重新配对：calico node --hub", cfg.Hub, "--code <新配对码>")
			os.Exit(1)
		}
		if ctx.Err() != nil {
			break
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		log.Printf("hub 连接断开：%v；%s 后重连", err, backoff)
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func pairNode(hub, code, name string) (nodeConfig, error) {
	hub = normalizeBaseURL(hub)
	body, _ := json.Marshal(map[string]string{"code": code, "kind": "machine", "name": name, "os": runtime.GOOS + "/" + runtime.GOARCH})
	// Dial the hub directly, as nodeSession does: a sandbox's http_proxy
	// usually can't reach a hub on the private network and answers 502.
	direct := newHubHTTPClient(30 * time.Second)
	resp, err := direct.Post(hub+"/api/pair", "application/json", bytes.NewReader(body))
	if err != nil {
		return nodeConfig{}, fmt.Errorf("连不上 hub %s：%v", hub, err)
	}
	defer resp.Body.Close()
	var out struct {
		ID    string `json:"id"`
		Token string `json:"token"`
		Error string `json:"error"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != 200 || out.Token == "" {
		if out.Error == "" {
			// The hub always explains itself in JSON; a bare status came from
			// something in between (a sandbox egress gateway, a proxy).
			out.Error = resp.Status + "：这不是 hub 的回复，是中间的网关或代理回的"
			if sv := resp.Header.Get("Server"); sv != "" {
				out.Error += "（Server: " + sv + "）"
			}
			out.Error += "。这台机器可能连不到 " + hub + "，试试 curl --noproxy '*' " + hub + "（能打开 hub 页面才对）"
		}
		return nodeConfig{}, errors.New(out.Error)
	}
	cfg := nodeConfig{Hub: hub, ID: out.ID, Name: name, Token: out.Token}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(nodeConfigPath(), b, 0o600); err != nil {
		return cfg, err
	}
	return cfg, nil
}

var errRevoked = errors.New("revoked")

func hubDialAddr(rawHub string) (*url.URL, string, error) {
	u, err := url.Parse(normalizeBaseURL(rawHub))
	if err != nil {
		return nil, "", err
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, "", fmt.Errorf("invalid hub address: %q", rawHub)
	}
	addr := u.Host
	if u.Port() == "" {
		port := "80"
		if u.Scheme == "https" {
			port = "443"
		}
		addr = net.JoinHostPort(u.Hostname(), port)
	}
	return u, addr, nil
}

func nodeSession(ctx context.Context, cfg nodeConfig, name, home, bin string, herdr *Herdr, api http.Handler) error {
	u, addr, err := hubDialAddr(cfg.Hub)
	if err != nil {
		return err
	}
	d := net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var conn net.Conn
	if u.Scheme == "https" {
		conn, err = tls.DialWithDialer(&d, "tcp", addr, &tls.Config{ServerName: u.Hostname()})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	req, err := http.NewRequest("GET", normalizeBaseURL(cfg.Hub)+"/api/node/connect", nil)
	if err != nil {
		conn.Close()
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "calico-node")
	req.Header.Set("X-Calico-Name", name)
	req.Header.Set("X-Calico-Home", home)
	req.Header.Set("X-Calico-OS", runtime.GOOS+"/"+runtime.GOARCH)
	req.Header.Set("X-Calico-Bin", bin)
	req.Header.Set("X-Calico-Version", version)
	if hv := localHerdrVersion(home); hv != "" {
		req.Header.Set("X-Calico-Herdr-Version", hv)
	}
	req.Header.Set("X-Calico-Relay-Update", "1")
	req.Header.Set("X-Calico-Launch-Permission", launchPermsVersion)
	req.Header.Set("X-Calico-Agents", agentsHeader(localAgents(home, true)))
	req.Header.Set("X-Calico-Agent-Plugins", pluginAgentsHeader(DiscoverAgentPlugins(calicoDir()).Plugins, home))
	if nodeUI != "" {
		req.Header.Set("X-Calico-UI", nodeUI)
	}
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	if err := req.Write(conn); err != nil {
		conn.Close()
		return err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return err
	}
	if resp.StatusCode == 401 {
		conn.Close()
		return errRevoked
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		return fmt.Errorf("hub answered %s", resp.Status)
	}
	conn.SetDeadline(time.Time{})

	ycfg := yamux.DefaultConfig()
	ycfg.LogOutput = io.Discard
	ycfg.KeepAliveInterval = 15 * time.Second
	sess, err := yamux.Server(&bufConn{Conn: conn, r: br}, ycfg)
	if err != nil {
		conn.Close()
		return err
	}
	defer sess.Close()
	log.Printf("已连接 hub %s（本机：%s）", cfg.Hub, name)

	ln := &chanListener{ch: make(chan net.Conn), done: make(chan struct{}), addr: conn.LocalAddr()}
	hs := &http.Server{Handler: api, ReadHeaderTimeout: 10 * time.Second}
	go hs.Serve(ln)
	defer hs.Close()
	go func() { <-ctx.Done(); sess.Close() }()

	for {
		st, err := sess.Accept()
		if err != nil {
			ln.Close()
			return err
		}
		go func(st net.Conn) {
			kind, err := readLine(st)
			if err != nil {
				st.Close()
				return
			}
			switch kind {
			case "herdr":
				dctx, dcancel := context.WithTimeout(ctx, 12*time.Second)
				h, err := herdr.DialLocal(dctx)
				dcancel()
				if err != nil {
					log.Printf("herdr: %v", err)
					st.Close()
					return
				}
				go func() {
					_, _ = io.Copy(h, st)
					if uc, ok := h.(*net.UnixConn); ok {
						_ = uc.CloseWrite()
					}
				}()
				_, _ = io.Copy(st, h)
				h.Close()
				st.Close()
			case "http":
				select {
				case ln.ch <- st:
				case <-ln.done:
					st.Close()
				}
			default:
				st.Close()
			}
		}(st)
	}
}

// readLine reads one "\n"-terminated header without buffering past it.
func readLine(c net.Conn) (string, error) {
	var b []byte
	one := make([]byte, 1)
	for len(b) < 32 {
		if _, err := c.Read(one); err != nil {
			return "", err
		}
		if one[0] == '\n' {
			return string(b), nil
		}
		b = append(b, one[0])
	}
	return "", errors.New("header too long")
}

// chanListener hands tunnel streams to an http.Server.
type chanListener struct {
	ch   chan net.Conn
	done chan struct{}
	addr net.Addr
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	select {
	case <-l.done:
	default:
		close(l.done)
	}
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }
