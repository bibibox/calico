package channel

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// InboundSpacing paces a backlog of messages: the Hub drops what comes faster.
const InboundSpacing = 500 * time.Millisecond

// RefuseRedirect keeps tokens and messages from following a redirect to
// another host.
func RefuseRedirect(*http.Request, []*http.Request) error {
	return errors.New("redirects are disallowed")
}

// Turn lets one reply or batch at a time go out on a channel, with all its
// parts: what is recorded last is then also the last one in the chat.
type Turn chan struct{}

// SendTimeout is for one reply or batch, all its parts.
const SendTimeout = 25 * time.Second

// Take waits for the turn as long as ctx allows. What it returns is good for
// SendTimeout from then on, whatever the wait took.
func (s Turn) Take(ctx context.Context) (context.Context, func(), error) {
	select {
	case s <- struct{}{}:
		sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), SendTimeout)
		return sendCtx, func() { cancel(); <-s }, nil
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

var errTypingRestarted = errors.New("typing restarted")

// Typing keeps a chat's typing hint alive while Calico works on a reply.
type Typing struct {
	mu     sync.Mutex
	cancel context.CancelCauseFunc
	wg     sync.WaitGroup
}

// Start calls on right away and then at every interval, until stop, ttl or the
// end of parent; off, if any, clears the hint unless a new start replaced it.
func (l *Typing) Start(parent context.Context, every, ttl time.Duration, on func(context.Context), off func()) {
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

// Wait returns once the hint is no longer kept up.
func (l *Typing) Wait() { l.wg.Wait() }

// Stop does not wait, so it is safe under locks.
func (l *Typing) Stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancel != nil {
		l.cancel(nil)
		l.cancel = nil
	}
}

// Split splits text into parts of at most maxRunes, at a blank line,
// a line end or a space in the second half of each part if there is one.
func Split(text string, maxRunes int) []string {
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
