package web

import (
	"os"
	"strings"
	"testing"
)

// A personal session goes by its agent's own title, "新会话" until it has one: never its internal handle
// (a project launch's "ps-…", herdr's "claude-3") or a name typed when it was started. Workers keep theirs;
// one the Hub marks personal (duty) or a linked Hub's pane keeps its own under a worker's handle (02's isCalicoOwned).
func TestSessionTitleIsTheAgents(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("js/01-auth-state-notify.js")
	if err != nil {
		t.Fatal(err)
	}
	side, err := os.ReadFile("js/02-sidebar-routing.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw) + string(side)
	cut := func(start, end string) string {
		t.Helper()
		i := strings.Index(src, start)
		if i < 0 {
			t.Fatalf("missing %q", start)
		}
		j := strings.Index(src[i:], end)
		if j < 0 {
			t.Fatalf("unterminated %q", start)
		}
		return src[i : i+j+len(end)]
	}
	script := `const ROUTER = "__router__", pluginById = new Map(), identityDisplayName = () => "me", workerHandleHere = (v) => v.name === "wk", agentLabelOf = () => "修 CI";
const tx = (k, zh) => zh, cleanLabel = (s) => (typeof s === "string" ? s.replace(/\s+/g, " ").trim() : ""), liveWorkerOf = () => null;
` + cut("const autoName = (n) => {", "\n  };") + "\n" + cut("function title(v) {", "\n  }\n") + cut("  const isCalicoOwned = ", ";\n") + `
const h = "ps-abcdefgh2345";
process.stdout.write(JSON.stringify([
  autoName(h), autoName("ps-abc"), autoName("ps-ABCDEFGH2345"),
  title({ name: h, workspace_label: "修复登录", cwd: "/r/app" }),
  title({ name: h, workspace_label: "修复登录", topic: " 整理  目录识别 ", cwd: "/r/app" }),
  title({ name: "my-pane", workspace_label: "ws", cwd: "/r/app" }),
  title({ name: "claude-3", cwd: "/r/app", pane_id: "w1" }),
  title({ name: "wk", label: "x", topic: "y" }),
  title({ name: "__router__", topic: "y" }),
  title({ name: "wk", duty: "on", topic: "我的修复" }),
  title({ name: "wk", hub: "b", label: "远端任务", topic: "y" }),
]));`
	got, err := runNodeScriptOutput(t, "", script)
	if err != nil {
		t.Fatalf("node: %v\n%s", err, got)
	}
	const want = `[true,false,false,"新会话","整理 目录识别","新会话","新会话","修 CI","me","我的修复","远端任务"]`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
