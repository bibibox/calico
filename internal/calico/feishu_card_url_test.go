package calico

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func extractOpenCalicoButtonURL(t *testing.T, cardRaw string) (string, bool) {
	t.Helper()
	var doc struct {
		Body struct {
			Elements []map[string]any `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(cardRaw), &doc); err != nil {
		t.Fatalf("unmarshal feishu card: %v\n%s", err, cardRaw)
	}
	for _, el := range doc.Body.Elements {
		if el["tag"] != "button" {
			continue
		}
		txt, _ := el["text"].(map[string]any)
		if txt["content"] != "打开 Calico" {
			continue
		}
		behaviors, _ := el["behaviors"].([]any)
		for _, rawB := range behaviors {
			b, _ := rawB.(map[string]any)
			if b["type"] == "open_url" {
				u, _ := b["default_url"].(string)
				return u, true
			}
		}
	}
	return "", false
}

func TestResolveExternalWebBaseURL(t *testing.T) {
	t.Parallel()

	mixedIfaces := []lanIface{
		{
			Name:  "lo",
			Flags: net.FlagUp | net.FlagLoopback,
			IPs:   []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		},
		{
			Name:  "docker0",
			Flags: net.FlagUp,
			IPs:   []net.IP{net.ParseIP("172.17.0.1")},
		},
		{
			Name:  "br-a1b2c3",
			Flags: net.FlagUp,
			IPs:   []net.IP{net.ParseIP("10.200.0.1")},
		},
		{
			Name:  "veth99aa",
			Flags: net.FlagUp,
			IPs:   []net.IP{net.ParseIP("10.201.0.1")},
		},
		{
			Name:  "podman0",
			Flags: net.FlagUp,
			IPs:   []net.IP{net.ParseIP("10.88.0.1")},
		},
		{
			Name:  "vboxnet0",
			Flags: net.FlagUp,
			IPs:   []net.IP{net.ParseIP("192.168.56.1")},
		},
		{
			Name:  "eth1",
			Flags: 0, // down
			IPs:   []net.IP{net.ParseIP("10.99.99.99")},
		},
		{
			Name:  "utun9",
			Flags: net.FlagUp,
			IPs:   []net.IP{net.ParseIP("198.18.0.1")}, // RFC 2544 fake-IP TUN -> excluded
		},
		{
			Name:  "en0",
			Flags: net.FlagUp,
			IPs: []net.IP{
				net.ParseIP("169.254.10.20"), // link-local IPv4 -> excluded
				net.ParseIP("fe80::1"),       // link-local IPv6 -> excluded
				net.ParseIP("127.0.1.1"),     // loopback IPv4 -> excluded
				net.ParseIP("0.1.2.3"),       // 0/8 -> excluded
				net.ParseIP("203.0.113.5"),   // public IPv4
				net.ParseIP("100.64.1.2"),    // CGNAT / overlay
				net.ParseIP("172.20.1.2"),    // RFC1918 172.16/12
				net.ParseIP("192.168.1.5"),   // RFC1918 192.168/16
			},
		},
		{
			Name:  "utun3", // VPN tunnel interface -> allowed and prioritized (10/8)
			Flags: net.FlagUp,
			IPs:   []net.IP{net.ParseIP("10.20.30.40")},
		},
	}

	only192Ifaces := []lanIface{
		{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, IPs: []net.IP{net.ParseIP("127.0.0.1")}},
		{Name: "docker0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("10.0.0.1")}},
		{Name: "en0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("169.254.1.2"), net.ParseIP("172.20.5.6"), net.ParseIP("192.168.8.9")}},
	}

	only172Ifaces := []lanIface{
		{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, IPs: []net.IP{net.ParseIP("127.0.0.1")}},
		{Name: "docker0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("172.17.0.1")}},
		{Name: "en0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("169.254.1.2"), net.ParseIP("172.20.5.6"), net.ParseIP("203.0.113.9")}},
	}

	loopbackAndLinkLocalOnly := []lanIface{
		{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, IPs: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}},
		{Name: "docker0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("172.17.0.1")}},
		{Name: "en0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("169.254.10.20"), net.ParseIP("fe80::1"), net.ParseIP("198.18.0.1")}},
	}

	pureIPv6Ifaces := []lanIface{
		{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, IPs: []net.IP{net.ParseIP("::1")}},
		{Name: "eth0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("fe80::1"), net.ParseIP("2001:db8::42")}},
	}

	cases := []struct {
		name       string
		publicURLs []string
		seenURL    string
		fallback   string
		listenIP   net.IP
		port       int
		ifaces     []lanIface
		wantBase   string
		wantJump   string
	}{
		{
			name:       "explicit public URL strictly wins over seenURL and LAN",
			publicURLs: []string{"https://calico.example.com/"},
			seenURL:    "http://10.20.30.40:7788",
			listenIP:   net.IPv6unspecified,
			port:       7788,
			ifaces:     mixedIfaces,
			wantBase:   "https://calico.example.com",
			wantJump:   "https://calico.example.com/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
		{
			name:       "explicit reverse-proxy URL with subpath works even on loopback-only listen",
			publicURLs: []string{"https://proxy.example.com/calico/"},
			seenURL:    "http://127.0.0.1:17788",
			listenIP:   net.ParseIP("127.0.0.1"),
			port:       7788,
			ifaces:     mixedIfaces,
			wantBase:   "https://proxy.example.com/calico",
			wantJump:   "https://proxy.example.com/calico/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
		{
			name:       "explicit publicURLs skips loopback entry and selects next external URL",
			publicURLs: []string{"http://127.0.0.1:7788", "https://calico.example.com/team"},
			listenIP:   net.IPv6unspecified,
			port:       7788,
			ifaces:     mixedIfaces,
			wantBase:   "https://calico.example.com/team",
			wantJump:   "https://calico.example.com/team/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
		{
			name:     "unconfigured publicURL with local PWA seenURL auto-detects 10/8 VPN IPv4 on actual hub port",
			seenURL:  "http://127.0.0.1:17788",
			listenIP: net.IPv6unspecified,
			port:     7788,
			ifaces:   mixedIfaces,
			wantBase: "http://10.20.30.40:7788",
			wantJump: "http://10.20.30.40:7788/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
		{
			name:     "unseen wildcard listen auto-detects 10/8 excluding docker/virtual bridges/link-local/loopback",
			listenIP: net.IPv4zero,
			port:     8899,
			ifaces:   mixedIfaces,
			wantBase: "http://10.20.30.40:8899",
			wantJump: "http://10.20.30.40:8899/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
		{
			name:       "localhost and wildcard publicURLs rewrite to detected private IPv4 preserving port and subpath",
			publicURLs: []string{"http://0.0.0.0:8899/app/"},
			seenURL:    "http://localhost:17788",
			listenIP:   net.IPv6unspecified,
			port:       8899,
			ifaces:     only192Ifaces,
			wantBase:   "http://192.168.8.9:8899/app",
			wantJump:   "http://192.168.8.9:8899/app/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
		{
			name:       "127.0.0.1 publicURL on wildcard listen rewrites to 172.16-31/12 when only 172/public exist",
			publicURLs: []string{"http://127.0.0.1:7788"},
			listenIP:   net.IPv6unspecified,
			port:       7788,
			ifaces:     only172Ifaces,
			wantBase:   "http://172.20.5.6:7788",
			wantJump:   "http://172.20.5.6:7788/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
		{
			name:       "ipv6 wildcard publicURL [::] falls back to detected IPv4",
			publicURLs: []string{"http://[::]:7788/sub"},
			listenIP:   net.IPv6unspecified,
			port:       7788,
			ifaces:     only192Ifaces,
			wantBase:   "http://192.168.8.9:7788/sub",
			wantJump:   "http://192.168.8.9:7788/sub/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
		{
			name:     "non-loopback seenURL (e.g. reverse proxy without -url) is preserved",
			seenURL:  "https://hub.example.com",
			listenIP: net.ParseIP("127.0.0.1"),
			port:     7788,
			ifaces:   mixedIfaces,
			wantBase: "https://hub.example.com",
			wantJump: "https://hub.example.com/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
		{
			name:     "specific non-loopback listenIP advertises exact bound IP only",
			seenURL:  "http://127.0.0.1:7788",
			listenIP: net.ParseIP("192.168.1.5"),
			port:     9001,
			ifaces:   mixedIfaces,
			wantBase: "http://192.168.1.5:9001",
			wantJump: "http://192.168.1.5:9001/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
		{
			name:       "loopback-only bind without external URL omits unreachable LAN IP and 127.0.0.1",
			publicURLs: []string{"http://127.0.0.1:7788"},
			seenURL:    "http://127.0.0.1:7788",
			fallback:   "http://127.0.0.1:7788",
			listenIP:   net.ParseIP("127.0.0.1"),
			port:       7788,
			ifaces:     mixedIfaces,
			wantBase:   "",
			wantJump:   "",
		},
		{
			name:     "ipv6 loopback-only bind without external URL omits link",
			seenURL:  "http://[::1]:7788",
			listenIP: net.ParseIP("::1"),
			port:     7788,
			ifaces:   mixedIfaces,
			wantBase: "",
			wantJump: "",
		},
		{
			name:     "wildcard listen with only loopback/link-local/virtual interfaces returns empty",
			seenURL:  "http://127.0.0.1:7788",
			listenIP: net.IPv6unspecified,
			port:     7788,
			ifaces:   loopbackAndLinkLocalOnly,
			wantBase: "",
			wantJump: "",
		},
		{
			name:     "dual-stack wildcard on pure IPv6 host selects routable IPv6",
			listenIP: net.IPv6unspecified,
			port:     7788,
			ifaces:   pureIPv6Ifaces,
			wantBase: "http://[2001:db8::42]:7788",
			wantJump: "http://[2001:db8::42]:7788/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
		{
			name:     "ipv4-only wildcard on pure IPv6 host returns empty",
			listenIP: net.IPv4zero,
			port:     7788,
			ifaces:   pureIPv6Ifaces,
			wantBase: "",
			wantJump: "",
		},
		{
			name:       "non-http scheme and credentialed URLs are rejected",
			publicURLs: []string{"javascript:alert(1)", "http://user:pass@10.1.2.3:7788"},
			listenIP:   net.IPv6unspecified,
			port:       7788,
			ifaces:     only192Ifaces,
			wantBase:   "http://192.168.8.9:7788",
			wantJump:   "http://192.168.8.9:7788/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotBase := resolveExternalWebBaseURL(tc.publicURLs, tc.seenURL, tc.fallback, tc.listenIP, tc.port, tc.ifaces)
			if gotBase != tc.wantBase {
				t.Fatalf("resolveExternalWebBaseURL() = %q, want %q", gotBase, tc.wantBase)
			}
			gotJump := buildCalicoJumpURL(gotBase)
			if gotJump != tc.wantJump {
				t.Fatalf("buildCalicoJumpURL(%q) = %q, want %q", gotBase, gotJump, tc.wantJump)
			}
		})
	}
}

func TestSuperSeenDoesNotClobberExternalURLWithLoopback(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	s := &Server{
		token:    "tok-seen-test",
		home:     dir,
		port:     7788,
		listenIP: net.IPv6unspecified,
		lanIfaces: func() []lanIface {
			return []lanIface{
				{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, IPs: []net.IP{net.ParseIP("127.0.0.1")}},
				{Name: "eth0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("10.10.20.30")}},
			}
		},
	}
	sp, err := newSuper(s, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() { _ = sp.db.Close() })
	s.sup = sp

	mux := http.NewServeMux()
	s.superRoutes(mux)

	postSeen := func(origin string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/super/seen", strings.NewReader(`{"url":"`+origin+`"}`))
		req.Header.Set("Authorization", "Bearer "+s.token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/super/seen (%s) = %d: %s", origin, rec.Code, rec.Body.String())
		}
	}

	// 1. Local PWA posts 127.0.0.1:17788: seenAt must refresh, seenURL must stay empty,
	//    and jumpLink must resolve to Hub's 10.10.20.30:7788.
	postSeen("http://127.0.0.1:17788")
	sp.mu.Lock()
	seenAt1 := sp.seenAt
	seenURL1 := sp.seenURL
	sp.mu.Unlock()
	if seenAt1.IsZero() {
		t.Fatal("expected seenAt to update for loopback PWA view")
	}
	if seenURL1 != "" {
		t.Fatalf("expected loopback origin not to pollute seenURL, got %q", seenURL1)
	}
	wantLAN := "http://10.10.20.30:7788/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico"
	if got := sp.jumpLink(); got != wantLAN {
		t.Fatalf("jumpLink after loopback Seen = %q, want %q", got, wantLAN)
	}

	// 2. External browser posts reverse-proxy origin: seenURL records it.
	postSeen("https://calico.example.com/")
	wantProxy := "https://calico.example.com/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico"
	if got := sp.jumpLink(); got != wantProxy {
		t.Fatalf("jumpLink after proxy Seen = %q, want %q", got, wantProxy)
	}

	// 3. Subsequent local PWA heartbeat must NOT clobber the external seenURL.
	postSeen("http://localhost:17788")
	if got := sp.jumpLink(); got != wantProxy {
		t.Fatalf("jumpLink clobbered by localhost Seen = %q, want %q", got, wantProxy)
	}
}

func TestFeishuCardsFinalOpenButtonURL(t *testing.T) {
	newConfiguredHarness := func(t *testing.T, port int, listenIP net.IP, publicURLs []string, ifaces []lanIface) (*Server, *Super, *FeishuAdapter, *fakeFeishuServer) {
		t.Helper()
		dir := t.TempDir()
		ff := newFakeFeishuServer(t)
		s := &Server{
			token:      "tok-feishu-url",
			home:       dir,
			port:       port,
			listenIP:   listenIP,
			publicURLs: publicURLs,
			lanIfaces:  func() []lanIface { return ifaces },
		}
		sp, err := newSuper(s, dir)
		if err != nil {
			t.Fatalf("newSuper: %v", err)
		}
		t.Cleanup(func() { _ = sp.db.Close() })
		s.sup = sp

		fa := sp.feishu
		fa.baseURLOverride = ff.srv.URL
		fa.httpClient = ff.srv.Client()

		cfgJSON, _ := json.Marshal(FeishuConfig{
			Region:           "cn",
			AppID:            "cli_url_test",
			AllowOpenIDs:     []string{"ou_owner_url"},
			GroupMentionOnly: true,
			InstantChatSync:  true,
		})
		_ = sp.secrets.Update(feishuKind, map[string]string{
			"app_id":     "cli_url_test",
			"app_secret": "sec_valid_feishu_test",
		})
		rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
		_ = saveIntegration(sp.db, rec)
		sp.integrations.mu.Lock()
		sp.integrations.records[feishuKind] = rec
		sp.integrations.mu.Unlock()

		client := fa.newSDKClient("cli_url_test", "sec_valid_feishu_test", "cn")
		fa.mu.Lock()
		fa.activeCfg = parseFeishuConfig(cfgJSON)
		fa.activeSecret = "sec_valid_feishu_test"
		fa.activeClient = client
		fa.activeSink = &managerSink{mgr: sp.integrations, kind: feishuKind}
		fa.botOpenID = "ou_bot_url"
		fa.mu.Unlock()
		fa.recordInboundRoute(feishuRoute{
			at:       time.Now(),
			chatID:   "oc_p2p_url",
			chatType: "p2p",
			openID:   "ou_owner_url",
		})
		return s, sp, fa, ff
	}

	vpnIfaces := []lanIface{
		{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, IPs: []net.IP{net.ParseIP("127.0.0.1")}},
		{Name: "docker0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("172.17.0.1")}},
		{Name: "en0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("169.254.10.20"), net.ParseIP("192.168.1.5")}},
		{Name: "utun3", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("10.20.30.40")}},
	}

	t.Run("wildcard hub with loopback PWA seen emits VPN 10.x URL across all Feishu cards", func(t *testing.T) {
		_, sp, fa, ff := newConfiguredHarness(t, 7788, net.IPv6unspecified, nil, vpnIfaces)
		sp.Seen("http://127.0.0.1:17788")
		wantURL := "http://10.20.30.40:7788/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico"

		// 1. Instant Reply card pushed to Feishu WS.
		entry, _ := sp.Reply(mainThread, "部署已完成，是否继续下一阶段？", "", []string{"继续", "暂缓"}, false)
		replyCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "部署已完成")
		})
		gotReplyURL, ok := extractOpenCalicoButtonURL(t, extractCardContent(replyCall.Body))
		if !ok || gotReplyURL != wantURL {
			t.Fatalf("instant Reply card button URL = (%q, %v), want %q", gotReplyURL, ok, wantURL)
		}

		// 2. Away batch sendNotifications via Feishu WS.
		sp.mu.Lock()
		sp.st.Settings.NotifyLevel = "normal"
		sp.seenAt = time.Now().Add(-5 * time.Minute)
		sp.notifyAt = time.Time{}
		sp.queueNotifyLocked("calico", "离线汇总：构建全部通过", "", nil, false)
		sp.mu.Unlock()
		sp.sendNotifications()
		batchCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "离线汇总")
		})
		gotBatchURL, ok := extractOpenCalicoButtonURL(t, extractCardContent(batchCall.Body))
		if !ok || gotBatchURL != wantURL {
			t.Fatalf("away batch card button URL = (%q, %v), want %q", gotBatchURL, ok, wantURL)
		}

		// 3. Test card, pairing notice card, and card callback response (test_ping).
		testRaw, err := marshalCardJSON(buildFeishuTestCard(fa.jumpLink()))
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := extractOpenCalicoButtonURL(t, testRaw); !ok || got != wantURL {
			t.Fatalf("test card button URL = (%q, %v), want %q", got, ok, wantURL)
		}
		pairRaw, err := marshalCardJSON(buildFeishuNoticeCard("Calico · 配对成功", "green", "已配对", fa.jumpLink()))
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := extractOpenCalicoButtonURL(t, pairRaw); !ok || got != wantURL {
			t.Fatalf("pairing card button URL = (%q, %v), want %q", got, ok, wantURL)
		}
		cbResp, err := fa.handleCardAction(context.Background(), &larkcallback.CardActionTriggerEvent{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_ping_url"}},
			Event: &larkcallback.CardActionTriggerRequest{
				Operator: &larkcallback.Operator{OpenID: "ou_owner_url"},
				Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "test_ping"}},
			},
		}, fa.activeSink)
		if err != nil || cbResp == nil || cbResp.Card == nil {
			t.Fatalf("handleCardAction(test_ping) failed: resp=%+v err=%v", cbResp, err)
		}
		cbJSON, err := marshalJSONNoEscapeHTML(cbResp.Card.Data)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := extractOpenCalicoButtonURL(t, cbJSON); !ok || got != wantURL {
			t.Fatalf("callback test_ping card button URL = (%q, %v), want %q", got, ok, wantURL)
		}

		// 4. Direct SendReply defense-in-depth upgrades an explicit loopback link.
		if _, err := fa.SendReply(context.Background(), &Entry{ID: entry.ID + "_def", Text: "防御性检查"}, "http://127.0.0.1:7788"); err != nil {
			t.Fatalf("SendReply defense-in-depth err = %v", err)
		}
		defCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "防御性检查")
		})
		if got, ok := extractOpenCalicoButtonURL(t, extractCardContent(defCall.Body)); !ok || got != wantURL {
			t.Fatalf("SendReply defense-in-depth button URL = (%q, %v), want %q", got, ok, wantURL)
		}
	})

	t.Run("explicit publicURL with subpath strictly wins even on loopback-only listen", func(t *testing.T) {
		_, sp, _, ff := newConfiguredHarness(
			t,
			7788,
			net.ParseIP("127.0.0.1"),
			[]string{"https://proxy.example.com/calico/"},
			vpnIfaces,
		)
		sp.Seen("http://127.0.0.1:17788")
		sp.Reply(mainThread, "反代显式域名验证", "", []string{"收到"}, false)
		call := ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "反代显式域名验证")
		})
		wantURL := "https://proxy.example.com/calico/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico"
		if got, ok := extractOpenCalicoButtonURL(t, extractCardContent(call.Body)); !ok || got != wantURL {
			t.Fatalf("explicit publicURL card button URL = (%q, %v), want %q", got, ok, wantURL)
		}
	})

	t.Run("loopback-only hub without external URL omits Open Calico button cleanly", func(t *testing.T) {
		_, sp, _, ff := newConfiguredHarness(
			t,
			7788,
			net.ParseIP("127.0.0.1"),
			nil,
			vpnIfaces,
		)
		sp.Seen("http://127.0.0.1:7788")
		sp.Reply(mainThread, "仅本机监听边界验证", "", []string{"确认"}, false)
		call := ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "仅本机监听边界验证")
		})
		cardRaw := extractCardContent(call.Body)
		if got, ok := extractOpenCalicoButtonURL(t, cardRaw); ok {
			t.Fatalf("loopback-only hub without external URL should omit Open Calico button, got %q", got)
		}
		if strings.Contains(cardRaw, "127.0.0.1") || strings.Contains(cardRaw, "10.20.30.40") {
			t.Fatalf("loopback-only hub card leaked unreachable address:\n%s", cardRaw)
		}
	})
}
