// Package channeltest is a Hub in memory, for the tests of a channel.
package channeltest

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sync"

	"github.com/bibibox/calico/internal/channel"
	"github.com/bibibox/calico/internal/integration"
)

// Hub is both what a channel is made with and the Inbox of its runs.
type Hub struct {
	Channel channel.Channel                 // whose configs it keeps
	OnTake  func(msg channel.Message) error // decides on each message, if set

	mu   sync.Mutex
	cfg  integration.Config
	sent []channel.Sent
	took []channel.Message
}

// Save saves what the page sends: a config, with what it leaves out as it was, and secrets.
func (h *Hub) Save(config string, secrets map[string]string) error {
	raw, err := h.Channel.ValidateSave(json.RawMessage(config))
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cfg.Kind, h.cfg.Enabled, h.cfg.Config = h.Channel.Kind(), true, raw
	h.cfg.Secrets = maps.Clone(h.cfg.Secrets)
	if h.cfg.Secrets == nil {
		h.cfg.Secrets = map[string]string{}
	}
	maps.Copy(h.cfg.Secrets, secrets)
	return nil
}

func (h *Hub) Bind(config json.RawMessage, secrets map[string]string) error {
	if err := h.Save(string(config), nil); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cfg.Secrets, h.cfg.Cursor = maps.Clone(secrets), nil
	return nil
}

func (h *Hub) Config() integration.Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg
}

func (h *Hub) Cursor() json.RawMessage { return h.Config().Cursor }

func (h *Hub) SaveCursor(cursor json.RawMessage) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cfg.Cursor = cursor
	return nil
}

func (h *Hub) SaveSecrets(secrets map[string]string) error {
	return h.Save(string(h.Config().Config), secrets)
}

func (h *Hub) ReportHealth(integration.HealthState, string) {}
func (h *Hub) ReportError(string)                           {}
func (h *Hub) CardClosed(string) bool                       { return false }

func (h *Hub) Remember(sent channel.Sent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sent = append(h.sent, sent)
}

func (h *Hub) LastSent() *channel.Sent {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.sent) == 0 || h.sent[len(h.sent)-1].MessageID == channel.Unsent {
		return nil
	}
	last := h.sent[len(h.sent)-1]
	return &last
}

func (h *Hub) SentAs(messageID string) (*channel.Sent, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if i := slices.IndexFunc(h.sent, func(s channel.Sent) bool { return s.MessageID == messageID }); i >= 0 {
		sent := h.sent[i]
		return &sent, nil
	}
	return nil, nil
}

func (h *Hub) Took(_ context.Context, msg channel.Message) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.ContainsFunc(h.took, func(m channel.Message) bool { return m.Key == msg.Key }), nil
}

func (h *Hub) Skip(msg channel.Message) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.took = append(h.took, msg)
	return nil
}

func (h *Hub) Take(_ context.Context, msg channel.Message, _ *channel.Sent) (*channel.Pick, error) {
	if h.OnTake != nil {
		if err := h.OnTake(msg); err != nil {
			return nil, err
		}
	}
	return nil, h.Skip(msg)
}

func (h *Hub) PickOption(context.Context, channel.Message, string, int) (channel.Pick, error) {
	return channel.Pick{}, nil
}
