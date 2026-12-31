package calico

import (
	"context"
	"encoding/json"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bibibox/calico/internal/channel"
)

// chatChannel makes a chat service one of the integrations: it says of Calico's entries and notices which go there, and
// as what.
type chatChannel struct {
	channel.Channel
	mgr *IntegrationManager
}

func newChatChannel(m *IntegrationManager, ch channel.Channel) *chatChannel {
	return &chatChannel{Channel: ch, mgr: m}
}

func (c *chatChannel) Run(ctx context.Context, cfg IntegrationConfig, sink EventSink) error {
	return c.Channel.Run(ctx, cfg, chatInbox{m: c.mgr, kind: c.Kind(), sink: sink})
}

func (c *chatChannel) Health() IntegrationHealth { return c.mgr.Health(c.Kind()) }

func (c *chatChannel) addressedSince() time.Time { return c.AddressedSince() }

// ShouldInstantSync reports whether Calico's reply goes there at once, past the
// 20s notification batch and the silence while the page is in use. A reply
// pinned to another channel, or an unpinned one of the page or a timer, is never
// hijacked onto this one.
func (c *chatChannel) ShouldInstantSync(e *Entry, fromChannel bool) bool {
	pinned := e.replyChannel == c.Kind()
	if e.replyChannel != "" && !pinned || !c.CanInstantSend() {
		return false
	}
	return fromChannel || pinned || e.instantBroadcast && c.SyncHubMessages()
}

func (c *chatChannel) SendReply(ctx context.Context, e *Entry, _ string) (OutboundReceipt, error) {
	if !c.ShouldInstantSync(e, false) {
		return OutboundReceipt{}, nil
	}
	defer c.StopTyping()
	sent, err := c.Send(ctx, []channel.Card{{EntryID: e.ID, Text: e.Text, Options: cleanOptions(e.Options)}})
	if err != nil || sent.MessageID == "" {
		return OutboundReceipt{}, err
	}
	return OutboundReceipt{Kind: c.Kind(), ChatID: sent.ChatID, ExternalID: sent.MessageID}, nil
}

func (c *chatChannel) SyncResolved(ctx context.Context, receipt OutboundReceipt, _ string) error {
	return c.Resolved(ctx, receipt.ExternalID)
}

func (c *chatChannel) CanSendNotices() bool {
	cfg := c.mgr.ConfigSnapshot(c.Kind())
	return cfg.Enabled && c.IsConfigured(cfg)
}

func (c *chatChannel) SendNotices(ctx context.Context, ns []notice, _ string) error {
	if !c.CanSendNotices() {
		return nil
	}
	var cards []channel.Card
	for _, n := range filterNoticesForChannel(ns, c.Kind(), c.SyncHubMessages()) {
		cards = append(cards, channel.Card{EntryID: n.entryID, Text: n.text, Options: cleanOptions(n.options)})
	}
	if len(cards) == 0 {
		return nil
	}
	_, err := c.Send(ctx, cards)
	return err
}

// chatHub is the channel.Hub of the channel kind.
type chatHub struct {
	m    *IntegrationManager
	kind string
}

func (h chatHub) Config() IntegrationConfig                { return h.m.ConfigSnapshot(h.kind) }
func (h chatHub) Cursor() json.RawMessage                  { return h.m.Cursor(h.kind) }
func (h chatHub) SaveCursor(cur json.RawMessage) error     { return h.m.SaveCursor(h.kind, cur) }
func (h chatHub) SaveSecrets(vals map[string]string) error { return h.m.secrets.Update(h.kind, vals) }

func (h chatHub) Bind(config json.RawMessage, secrets map[string]string) error {
	enabled := true
	_, err := h.m.Save(h.kind, SaveRequest{Enabled: &enabled, Config: config, Secrets: secrets, ClearSecret: true})
	return err
}

func (h chatHub) ReportHealth(state HealthState, detail string) {
	h.m.reportHealth(h.kind, state, detail)
}
func (h chatHub) ReportError(msg string)         { h.m.reportHealthError(h.kind, msg) }
func (h chatHub) CardClosed(entryID string) bool { return h.m.sp.optionCardClosed(entryID) }
func (h chatHub) LastSent() *channel.Sent        { return chatSent(h.m.lastSent(h.kind)) }

func (h chatHub) Remember(sent channel.Sent) {
	h.m.rememberSent(h.kind, sent.EntryID, sent.ChatID, sent.MessageID)
}

func (h chatHub) SentAs(messageID string) (*channel.Sent, error) {
	rec, err := getIntegrationMessageByExternal(h.m.db, h.kind, messageID)
	return chatSent(rec), err
}

func chatSent(rec *IntegrationMessage) *channel.Sent {
	if rec == nil {
		return nil
	}
	return &channel.Sent{EntryID: rec.EntryID, ChatID: rec.ChatID, MessageID: rec.ExternalID, At: rec.CreatedAt}
}

// chatInbox is the channel.Inbox of one run of the channel kind.
type chatInbox struct {
	m    *IntegrationManager
	kind string
	sink EventSink
}

func (in chatInbox) event(msg channel.Message) HumanEvent {
	ev := HumanEvent{Source: in.kind, DedupKey: msg.Key, Thread: mainThread, From: in.kind, Text: msg.Text, ReEntryID: msg.Entry,
		ChatID: msg.ChatID, MessageID: msg.ID, ChatType: "p2p"}
	if msg.Group {
		ev.ChatType = "group"
	}
	if msg.Quoted != "" {
		ev.Prompt = formatReplyQuoteContext(&Quote{Who: "Calico", Text: msg.Quoted}) + "\n" + msg.Text
	}
	return ev
}

func (in chatInbox) ReportHealth(state HealthState, detail string) {
	in.sink.ReportHealth(state, detail)
}

func (in chatInbox) Took(ctx context.Context, msg channel.Message) (bool, error) {
	return in.m.tookHuman(ctx, in.event(msg))
}

func (in chatInbox) Skip(msg channel.Message) error {
	_, err := dedupInsert(in.m.db, in.kind, msg.Key, time.Now())
	return err
}

func (in chatInbox) Take(ctx context.Context, msg channel.Message, answers *channel.Sent) (*channel.Pick, error) {
	card := ""
	if answers != nil {
		card = answers.EntryID
	}
	return in.m.takeTyped(ctx, in.sink, in.event(msg), card)
}

func (in chatInbox) PickOption(ctx context.Context, msg channel.Message, entryID string, index int) (channel.Pick, error) {
	return in.m.pickOption(ctx, in.sink, in.event(msg), entryID, index)
}

var channelOptionIndexRe = regexp.MustCompile(`^(?:(?:#|选|选项)\s*)?([1-9])(?:\s*[.)、。])?$`)

// rememberSent links an entry to its message on a chat channel, before sending
// it (channel.Unsent) and after. The row is replaced each time, not updated, for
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
	if err != nil || rec == nil || rec.ExternalID == channel.Unsent || m.now().Sub(time.Unix(rec.CreatedAt, 0)) > pendingMaxAge {
		return nil
	}
	return rec
}

// tookHuman reports whether a message from a chat channel was handled before. A
// poll can bring it again, and a repeated "1" must not go to the card that is
// the last one by now.
func (m *IntegrationManager) tookHuman(ctx context.Context, ev HumanEvent) (bool, error) {
	return humanKeyExists(ctx, m.db, humanKey{source: ev.Source, id: ev.DedupKey})
}

// takeTyped passes on what the human typed on a chat channel, once tookHuman
// says it is new: as a choice if it is the number or the words of an option on
// answers, the card it answers if any (pick is nil otherwise). An error means it was not
// recorded and can be tried again.
func (m *IntegrationManager) takeTyped(ctx context.Context, sink EventSink, ev HumanEvent, answers string) (pick *channel.Pick, err error) {
	if answers != "" {
		m.sp.mu.Lock()
		card := m.sp.findEntryLocked(answers)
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
func (m *IntegrationManager) pickOption(ctx context.Context, sink EventSink, ev HumanEvent, entryID string, index int) (channel.Pick, error) {
	m.sp.mu.Lock()
	card := m.sp.findEntryLocked(entryID)
	var opts []string
	if card != nil && card.Role == "calico" {
		opts = cleanOptions(card.Options)
	}
	quota := card != nil && len(card.SwitchOptions) > 0
	m.sp.mu.Unlock()
	if index < 0 || index >= len(opts) {
		return channel.Pick{Problem: "这张卡片已过期"}, nil
	}
	ev.ReEntryID, ev.Text = entryID, opts[index]
	if quota {
		fresh, err := dedupInsert(m.db, ev.Source, ev.DedupKey, m.now())
		if err != nil {
			return channel.Pick{Open: true}, err
		}
		if fresh {
			if _, _, err := m.sp.ApplyQuotaSwitchRecovery(ctx, entryID, index); err != nil {
				return channel.Pick{Problem: "切换失败：" + clip(m.redact(err.Error()), 120), Open: true}, nil
			}
			_, _, _ = m.sp.MarkRead(ctx, chatReadReport{EntryID: entryID, Topic: true, AdvanceGlobal: true})
		}
	} else {
		ev.Pick, ev.cardAction = true, true
		if err := sink.EmitHuman(ctx, ev); err != nil {
			return channel.Pick{Open: true}, err
		}
	}
	// Someone may have answered it elsewhere first.
	m.sp.mu.Lock()
	card = m.sp.findEntryLocked(entryID)
	chosen := card != nil && card.Pick != nil && card.Pick.Text == opts[index]
	m.sp.mu.Unlock()
	if !chosen {
		return channel.Pick{Problem: "这张卡片已经处理过了"}, nil
	}
	return channel.Pick{Option: opts[index]}, nil
}
