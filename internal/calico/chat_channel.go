package calico

import (
	"context"
	"errors"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// What the Telegram and WeChat channels share.

// channelInboundSpacing paces a backlog of messages, for EmitHuman drops what
// exceeds humanRatePerSec.
const channelInboundSpacing = 500 * time.Millisecond

var channelOptionIndexRe = regexp.MustCompile(`^(?:(?:#|选|选项)\s*)?([1-9])(?:\s*[.)、。])?$`)

// refuseRedirect keeps tokens and messages from following a redirect to
// another host.
func refuseRedirect(*http.Request, []*http.Request) error {
	return errors.New("redirects are disallowed")
}

// unsentMessage stands in for the message of an entry whose delivery has not
// been confirmed.
const unsentMessage = "unsent"

// sendTurn lets one reply or batch at a time go out on a channel, with all its
// parts: what is recorded last is then also the last one in the chat.
type sendTurn chan struct{}

const channelSendTimeout = 25 * time.Second

// take waits for the turn as long as ctx allows. What it returns is good for
// channelSendTimeout from then on, whatever the wait took.
func (s sendTurn) take(ctx context.Context) (context.Context, func(), error) {
	select {
	case s <- struct{}{}:
		sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), channelSendTimeout)
		return sendCtx, func() { cancel(); <-s }, nil
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

// errReaddressed ends a reply that waited for its turn while its channel was
// switched off or pointed at someone else.
var errReaddressed = errors.New("发送前接入已关闭或换了会话")

// rememberSent links an entry to its message on a chat channel, before sending
// it (unsentMessage) and after. The row is replaced each time, not updated, for
// lastSent goes by the order of rows: a card sent again is the last one again.
func (m *IntegrationManager) rememberSent(kind, entryID, chatID, messageID string) {
	if _, err := m.db.Exec(`REPLACE INTO integration_messages(entry_id, kind, chat_id, external_id, created_at) VALUES(?, ?, ?, ?, ?)`,
		entryID, kind, chatID, messageID, m.now().Unix()); err != nil {
		log.Printf("save integration message (%s/%s): %v", kind, entryID, err)
	}
}

// lastSent is Calico's last message on channel kind, which is what a bare "1"
// there answers. It is nil when that is unknown, as while one is being sent, or
// a day old: such a "1" is an ordinary message, never a choice on an earlier
// card.
func (m *IntegrationManager) lastSent(kind string) *IntegrationMessage {
	rec, err := lastIntegrationMessage(m.db, kind)
	if err != nil || rec == nil || rec.ExternalID == unsentMessage || m.now().Sub(time.Unix(rec.CreatedAt, 0)) > pendingMaxAge {
		return nil
	}
	return rec
}

// channelPick is the outcome of choosing an option on a chat channel.
type channelPick struct {
	option  string
	problem string // why it was not chosen, for the human
	open    bool   // the card can still be answered
}

// tookHuman reports whether a message from a chat channel was handled before. A
// poll can bring it again, and a repeated "1" must not go to the card that is
// the last one by now.
func (m *IntegrationManager) tookHuman(ctx context.Context, ev HumanEvent) (bool, error) {
	return humanKeyExists(ctx, m.db, humanKey{source: ev.Source, id: ev.DedupKey})
}

// takeTyped passes on what the human typed on a chat channel, once tookHuman
// says it is new: as a choice if it is the number or the words of an option on
// the card it answers (pick is nil otherwise). An error means it was not
// recorded and can be tried again.
func (m *IntegrationManager) takeTyped(ctx context.Context, sink EventSink, ev HumanEvent, answers *IntegrationMessage) (pick *channelPick, err error) {
	if answers != nil {
		m.sp.mu.Lock()
		card := m.sp.findEntryLocked(answers.EntryID)
		index, open, about := -1, false, ""
		if card != nil && card.Role == "calico" {
			index, open, about = typedOption(cleanOptions(card.Options), ev.Text), m.sp.optionCardOpenLocked(card), card.Text
		}
		m.sp.mu.Unlock()
		if index >= 0 && open {
			p, err := m.pickOption(ctx, sink, ev, card.ID, index)
			return &p, err
		}
		if index >= 0 {
			// Closed: the assistant sees what it was about. A quote would settle
			// the open cards which that one replied to.
			ev.ReEntryID, ev.Prompt = "", formatReplyQuoteContext(&Quote{Who: "Calico", Text: about})+"\n"+ev.Text
		}
	}
	return nil, sink.EmitHuman(ctx, ev)
}

// optionCardClosed reports whether id is an option card that is no longer open.
func (sp *Super) optionCardClosed(id string) bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	e := sp.findEntryLocked(id)
	return e != nil && len(cleanOptions(e.Options)) > 0 && !sp.optionCardOpenLocked(e)
}

// typedOption is the index of the option that text names, or -1.
func typedOption(opts []string, text string) int {
	text = strings.TrimSpace(text)
	if match := channelOptionIndexRe.FindStringSubmatch(text); match != nil {
		if n, _ := strconv.Atoi(match[1]); n <= len(opts) {
			return n - 1
		}
	}
	return slices.IndexFunc(opts, func(opt string) bool { return strings.EqualFold(text, opt) })
}

// pickOption records a choice made on a chat channel. The assistant cannot
// answer a quota card, so that one switches its engine. An error means nothing
// was recorded and it can be tried again.
func (m *IntegrationManager) pickOption(ctx context.Context, sink EventSink, ev HumanEvent, entryID string, index int) (channelPick, error) {
	m.sp.mu.Lock()
	card := m.sp.findEntryLocked(entryID)
	var opts []string
	if card != nil && card.Role == "calico" {
		opts = cleanOptions(card.Options)
	}
	quota := card != nil && len(card.SwitchOptions) > 0
	m.sp.mu.Unlock()
	if index < 0 || index >= len(opts) {
		return channelPick{problem: "这张卡片已过期"}, nil
	}
	ev.ReEntryID, ev.Text = entryID, opts[index]
	if quota {
		fresh, err := dedupInsert(m.db, ev.Source, ev.DedupKey, m.now())
		if err != nil {
			return channelPick{open: true}, err
		}
		if fresh {
			if _, _, err := m.sp.ApplyQuotaSwitchRecovery(ctx, entryID, index); err != nil {
				return channelPick{problem: "切换失败：" + clip(m.redact(err.Error()), 120), open: true}, nil
			}
			_, _, _ = m.sp.MarkRead(ctx, chatReadReport{EntryID: entryID, Topic: true, AdvanceGlobal: true})
		}
	} else {
		ev.Pick, ev.cardAction = true, true
		if err := sink.EmitHuman(ctx, ev); err != nil {
			return channelPick{open: true}, err
		}
	}
	// Someone may have answered it elsewhere first.
	m.sp.mu.Lock()
	card = m.sp.findEntryLocked(entryID)
	chosen := card != nil && card.Pick != nil && card.Pick.Text == opts[index]
	m.sp.mu.Unlock()
	if !chosen {
		return channelPick{problem: "这张卡片已经处理过了"}, nil
	}
	return channelPick{option: opts[index]}, nil
}

var errTypingRestarted = errors.New("typing restarted")

// typingLoop keeps a chat's typing hint alive while Calico works on a reply.
type typingLoop struct {
	mu     sync.Mutex
	cancel context.CancelCauseFunc
	wg     sync.WaitGroup
}

// start calls on right away and then at every interval, until stop, ttl or the
// end of parent; off, if any, clears the hint unless a new start replaced it.
func (l *typingLoop) start(parent context.Context, every, ttl time.Duration, on func(context.Context), off func()) {
	cctx, cancel := context.WithCancelCause(parent)
	ctx, cancelTTL := context.WithTimeout(cctx, ttl)
	l.mu.Lock()
	if l.cancel != nil {
		l.cancel(errTypingRestarted)
	}
	l.cancel = cancel
	l.wg.Add(1)
	l.mu.Unlock()
	go func() {
		defer l.wg.Done()
		defer cancel(nil)
		defer cancelTTL()
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			on(ctx)
			select {
			case <-ctx.Done():
				if off != nil && context.Cause(ctx) != errTypingRestarted {
					off()
				}
				return
			case <-tick.C:
			}
		}
	}()
}

// stop does not wait, so it is safe under locks.
func (l *typingLoop) stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancel != nil {
		l.cancel(nil)
		l.cancel = nil
	}
}

// splitTextByRunes splits text into parts of at most maxRunes, at a blank line,
// a line end or a space in the second half of each part if there is one.
func splitTextByRunes(text string, maxRunes int) []string {
	var out []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	text = strings.TrimSpace(text)
	for utf8.RuneCountInString(text) > maxRunes {
		head := string([]rune(text)[:maxRunes])
		cut := len(head)
		half := len(string([]rune(head)[:maxRunes/2]))
		for _, sep := range []string{"\n\n", "\n", " ", "\t"} {
			if i := strings.LastIndex(head, sep); i > half {
				cut = i
				break
			}
		}
		add(text[:cut])
		text = strings.TrimSpace(text[cut:])
	}
	add(text)
	return out
}
