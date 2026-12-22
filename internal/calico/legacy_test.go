package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestLegacyNamesMapToCurrentSessions(t *testing.T) {
	if routerName != "calico" || dreamName != "calico-dream" {
		t.Fatalf("router/dream names = %q/%q; legacy mappings assume calico/calico-dream", routerName, dreamName)
	}
	for name, want := range map[string]string{legacyName: routerName, legacyDreamName: dreamName, legacyName + "2": legacyName + "2", "other": "other", routerName: routerName} {
		if got := currentHubSystemName(name, "w1:p1"); got != want {
			t.Fatalf("currentHubSystemName(%q) = %q, want %q", name, got, want)
		}
	}
	if got := currentHubSystemName(legacyName, "w1:p1@mac"); got != legacyName {
		t.Fatalf("remote pane renamed to %q", got)
	}
}

func TestCheckDataDirRefusesLegacyHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	legacy := filepath.Join(home, legacyDirName)
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "linked")
	if err := os.Symlink(legacy, link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(home, ".calico"), filepath.Join(t.TempDir(), "data")} {
		if err := checkDataDir(dir); err != nil {
			t.Fatalf("checkDataDir(%q): %v", dir, err)
		}
	}
	for _, dir := range []string{"relative/data", legacy, filepath.Join(legacy, "sub"), link} {
		if err := checkDataDir(dir); err == nil {
			t.Fatalf("checkDataDir(%q) accepted a relative or legacy directory", dir)
		}
	}
}

func TestIsolatedHubRejectsBothDefaultHomes(t *testing.T) {
	home := t.TempDir()
	isoDir := filepath.Join(t.TempDir(), "iso")
	isoSock := filepath.Join(t.TempDir(), "herdr.sock")
	if !isolatedHubPathsSafe(home, isoDir, isoSock) {
		t.Fatal("separate isolated paths rejected")
	}
	if isolatedHubPathsSafe(home, isoDir, defaultHerdrSocket(home)) {
		t.Fatal("isolated hub accepted the default herdr socket")
	}
	for _, base := range []string{".calico", legacyDirName} {
		root := filepath.Join(home, base)
		for _, c := range []struct{ dir, sock string }{
			{root, isoSock},
			{filepath.Join(root, "nested"), isoSock},
			{isoDir, filepath.Join(root, "herdr.sock")},
		} {
			if isolatedHubPathsSafe(home, c.dir, c.sock) {
				t.Fatalf("isolated hub accepted dir=%q sock=%q inside ~/%s", c.dir, c.sock, base)
			}
		}
	}
}

func fakeHerdrDial(agents []map[string]any) func(context.Context) (net.Conn, error) {
	return func(context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			line, err := bufio.NewReader(server).ReadBytes('\n')
			if err != nil {
				return
			}
			var req struct {
				ID     string         `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(line, &req)
			result := map[string]any{}
			switch req.Method {
			case "agent.list":
				result["agents"] = agents
			case "agent.get":
				for _, a := range agents {
					if a["pane_id"] == req.Params["pane_id"] {
						result["agent"] = a
					}
				}
			}
			b, _ := json.Marshal(map[string]any{"id": req.ID, "result": result})
			_, _ = server.Write(append(b, '\n'))
		}()
		return client, nil
	}
}

func TestHerdrAdoptsSessionsStartedBeforeRename(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	newFake := func(agents ...map[string]any) *Herdr {
		h := newHerdr(filepath.Join(t.TempDir(), "herdr.sock"), "test-hub", t.TempDir())
		h.local.conn = &herdrConn{dial: fakeHerdrDial(agents)}
		return h
	}
	agent := func(name, pane string) map[string]any {
		return map[string]any{"name": name, "pane_id": pane, "workspace_id": "w", "agent_status": "idle"}
	}

	h := newFake(agent(legacyName, "w1:p1"), agent(legacyDreamName, "w2:p1"), agent(legacyName, "w3:p1@mac"))
	list, err := h.Agents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range list {
		got = append(got, *a.Name)
	}
	if want := []string{routerName, dreamName, legacyName}; !reflect.DeepEqual(got, want) {
		t.Fatalf("agent names %v, want %v", got, want)
	}
	if p := h.paneOfName(ctx, routerName); p != "w1:p1" {
		t.Fatalf("router pane %q, want the running pre-rename session", p)
	}
	if p := h.paneOfName(ctx, dreamName); p != "w2:p1" {
		t.Fatalf("dream pane %q", p)
	}
	var one struct {
		Agent Agent `json:"agent"`
	}
	if err := h.Call(ctx, "agent.get", map[string]any{"pane_id": "w1:p1"}, &one); err != nil {
		t.Fatal(err)
	}
	if one.Agent.Name == nil || *one.Agent.Name != routerName {
		t.Fatalf("agent.get name %v", one.Agent.Name)
	}

	// A session that already carries the current name wins, in either order.
	for _, agents := range [][]map[string]any{
		{agent(legacyName, "w1:p1"), agent(routerName, "w2:p1")},
		{agent(routerName, "w2:p1"), agent(legacyName, "w1:p1")},
	} {
		h := newFake(agents...)
		if _, err := h.Agents(ctx); err != nil {
			t.Fatal(err)
		}
		if p := h.paneOfName(ctx, routerName); p != "w2:p1" {
			t.Fatalf("router pane %q, want the current session", p)
		}
	}
}
