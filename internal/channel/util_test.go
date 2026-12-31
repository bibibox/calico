package channel

import (
	"context"
	"testing"
	"time"
)

func TestTurnTimesTheSendingNotTheWait(t *testing.T) {
	turn := make(Turn, 1)
	short, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	ctx, done, err := turn.Take(short)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := turn.Take(short); err == nil {
		t.Fatal("two at a time")
	}
	if until, _ := ctx.Deadline(); ctx.Err() != nil || time.Until(until) < SendTimeout/2 {
		t.Fatalf("the sending ends with the wait: %v, until %v", ctx.Err(), until)
	}
	done()
	if _, _, err := turn.Take(context.Background()); err != nil || ctx.Err() == nil {
		t.Fatalf("after done: turn %v, sending %v; want it free and the sending over", err, ctx.Err())
	}
}
