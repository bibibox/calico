package calico

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Notifications can also go out as a one-way Feishu/Lark message from the hub's
// local lark-cli as a fallback when no Feishu bot WebSocket is connected: its
// bot writes to whoever is logged in to lark-cli. If lark-cli is absent or no
// user is signed in, nothing is sent.

type larkTarget struct {
	mu      sync.Mutex
	bin     string
	openID  string
	who     string
	err     string
	checked time.Time
}

var lark larkTarget

// get says who lark-cli would write to, looking again every 10 minutes (or
// at once when asked), so installing or logging in later just works.
func (l *larkTarget) get(fresh bool) (bin, openID, who, problem string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if fresh || time.Since(l.checked) > 10*time.Minute {
		l.checked = time.Now()
		l.bin, l.openID, l.who, l.err = larkLookup()
	}
	return l.bin, l.openID, l.who, l.err
}

// cachedWho returns the last cached lark-cli display name without spawning a
// subprocess or blocking HTTP handlers.
func (l *larkTarget) cachedWho() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.TrimSpace(l.who)
}

func larkLookup() (bin, openID, who, problem string) {
	home, _ := os.UserHomeDir()
	if bin = findBin("lark-cli", home); bin == "" {
		return "", "", "", "hub 上没有 lark-cli"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "auth", "status")
	if d := darwinSafeSubprocessDir(home); d != "" {
		cmd.Dir = d
	}
	out, err := cmd.Output()
	var st struct {
		Identities struct {
			Bot struct {
				Available bool `json:"available"`
			} `json:"bot"`
			User struct {
				OpenID   string `json:"openId"`
				UserName string `json:"userName"`
			} `json:"user"`
		} `json:"identities"`
	}
	if err != nil || json.Unmarshal(out, &st) != nil {
		return bin, "", "", "lark-cli 读不到登录状态"
	}
	if !st.Identities.Bot.Available {
		return bin, "", "", "lark-cli 的机器人身份不可用"
	}
	if st.Identities.User.OpenID == "" {
		return bin, "", "", "lark-cli 没有登录用户（lark-cli auth login）"
	}
	return bin, st.Identities.User.OpenID, st.Identities.User.UserName, ""
}

// larkSend writes to the logged-in user, as the bot (a message from yourself
// would not ring): a card, or plain text if the card is turned down.
func larkSend(ns []notice, link string) error {
	bin, openID, _, problem := lark.get(false)
	if problem != "" {
		return errors.New(problem)
	}
	jumpLink := larkJumpURL(link)
	send := func(args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		args = append([]string{"im", "+messages-send", "--as", "bot", "--user-id", openID}, args...)
		cmd := exec.CommandContext(ctx, bin, args...)
		if d := darwinSafeSubprocessDir(""); d != "" {
			cmd.Dir = d
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			return errors.New(clip(string(out), 300))
		}
		return nil
	}
	err := send("--msg-type", "interactive", "--content", larkCard(ns, jumpLink))
	if err == nil {
		return nil
	}
	text := noticesText(ns)
	if jumpLink != "" {
		text += "\n\n打开 Calico：" + jumpLink
	}
	if err2 := send("--text", text); err2 != nil {
		lark.get(true) // logged out, or moved: look again next time
		return err2
	}
	log.Printf("notify lark: card refused, sent as text: %v", err)
	return nil
}
