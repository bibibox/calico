// Package channel is what a chat service (Telegram, WeChat) and the Hub say to each other. A Channel brings Calico what
// its human writes there, and takes Calico's words back.
package channel

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/bibibox/calico/internal/integration"
)

// Channel is a two-way chat.
type Channel interface {
	Kind() string
	Meta() integration.Meta
	IsConfigured(cfg integration.Config) bool
	SecretSet(cfg integration.Config) bool
	SanitizeConfig(cfg integration.Config) map[string]any      // cfg as the page may have it
	ExtraView() map[string]any                                 // what else the page shows
	ValidateSave(raw json.RawMessage) (json.RawMessage, error) // the config to keep, once raw is saved
	Test(ctx context.Context, cfg integration.Config) integration.TestResult

	// Run takes in messages until ctx ends.
	Run(ctx context.Context, cfg integration.Config, in Inbox) error

	// Send sends cards, each option card in a message of its own, and returns the last message: the one an answer
	// without a quote is for. One Send at a time goes out.
	Send(ctx context.Context, cards []Card) (Sent, error)
	Resolved(ctx context.Context, messageID string) error // its card was answered elsewhere
	StopTyping()

	CanInstantSend() bool      // two-way, and a message would arrive now
	SyncHubMessages() bool     // also gets what was not said on any channel
	AddressedSince() time.Time // when it was pointed at whom it now talks to
}

// Hub is the Hub as one channel sees it.
type Hub interface {
	Config() integration.Config // as last saved
	Cursor() json.RawMessage
	SaveCursor(cursor json.RawMessage) error
	SaveSecrets(secrets map[string]string) error // over those of the same names
	// Bind turns the channel on for a new account, of which only secrets are known: none of the last one's stay.
	Bind(config json.RawMessage, secrets map[string]string) error
	ReportHealth(state integration.HealthState, detail string)
	ReportError(msg string)

	Remember(sent Sent)                     // before it is sent (Unsent) and after
	LastSent() *Sent                        // nil when unknown, as while one is being sent
	SentAs(messageID string) (*Sent, error) // nil when there is none
	CardClosed(entryID string) bool         // an option card that takes no answer any more
}

// Inbox takes what the human writes or taps.
type Inbox interface {
	ReportHealth(state integration.HealthState, detail string)
	// Took reports whether msg was handled before: a poll can bring it again.
	Took(ctx context.Context, msg Message) (bool, error)
	Skip(msg Message) error // took it, with nothing to do
	// Take passes msg on: as a choice (pick is nil otherwise) if it names an option of the card it answers. After an
	// error it was not taken, and can be tried again.
	Take(ctx context.Context, msg Message, answers *Sent) (pick *Pick, err error)
	// PickOption records a tap on the option at index.
	PickOption(ctx context.Context, msg Message, entryID string, index int) (Pick, error)
}

// Message is what the human wrote or tapped.
type Message struct {
	Key    string // tells it from every other on this channel
	ID     string
	ChatID string
	Group  bool // not a chat of two
	Text   string
	Entry  string // Calico's entry it quotes
	Quoted string // Calico's words it quotes, where no entry is known
}

// Card is something of Calico's to send.
type Card struct {
	EntryID string
	Text    string
	Options []string // to choose from, by number
}

// Sent is a message of Calico's in the chat.
type Sent struct {
	EntryID   string // the last one in it
	ChatID    string
	MessageID string // Unsent until delivery is confirmed
	At        int64  // Unix time
}

// Unsent stands in for the message of an entry whose delivery has not been confirmed.
const Unsent = "unsent"

// Pick is the outcome of choosing an option.
type Pick struct {
	Option  string
	Problem string // why it was not chosen, for the human
	Open    bool   // the card can still be answered
}

// ErrReaddressed ends a reply that waited for its turn while its channel was switched off or pointed at someone else.
var ErrReaddressed = errors.New("发送前接入已关闭或换了会话")
