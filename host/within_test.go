package host_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"kern/v4/host"
	"kern/v4/waiting"
)

// handed is a clock whose one wait the case fires itself.
type handed struct{ fire chan time.Time }

func (h handed) Now() time.Time                       { return time.Time{} }
func (h handed) After(time.Duration) <-chan time.Time { return h.fire }

// Within ends its context once its clock passes the wait, with a cause that
// names the wait and is a deadline exceeded, and not before; cancel ends it
// as canceled. The case fires the clock and never waits on the wall clock.
func TestWithinEndsWhenItsClockPassesTheWait(t *testing.T) {
	t.Parallel()
	clk := handed{fire: make(chan time.Time, 1)}
	ctx, cancel := host.Within(context.Background(), clk, time.Hour)
	defer cancel()
	select {
	case <-ctx.Done():
		t.Fatal("the context ended before its clock passed the wait")
	default:
	}
	clk.fire <- time.Time{}
	select {
	case <-ctx.Done():
	case <-waiting.Fails(): // bounds an end that comes at once
		t.Fatal("the context did not end once its clock passed the wait")
	}
	if cause := context.Cause(ctx); !errors.Is(cause, context.DeadlineExceeded) || cause.Error() != "no answer within 1h0m0s: context deadline exceeded" {
		t.Fatalf("the context ends with %v, and wants the wait named as a deadline exceeded", cause)
	}
	ctx, cancel = host.Within(context.Background(), handed{fire: make(chan time.Time)}, time.Hour)
	cancel()
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), context.Canceled) {
		t.Fatalf("a cancelled context ends with %v, and wants canceled", context.Cause(ctx))
	}
}

// Still, an I/O module's clock where none is given, stands at its time: a
// wait of no time is over at once, and a longer one never ends, so Within on
// it ends only when cancelled.
func TestAStillClockStandsAndEndsOnlyAWaitOfNoTime(t *testing.T) {
	at := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	c := host.Still{At: at}
	if !c.Now().Equal(at) || !(host.Still{}).Now().IsZero() {
		t.Fatalf("the still clock reads %v, and wants %v", c.Now(), at)
	}
	select {
	case got := <-c.After(0):
		if !got.Equal(at) {
			t.Fatalf("a wait of no time ends at %v, and wants %v", got, at)
		}
	default:
		t.Fatal("a wait of no time is not over at once")
	}
	if c.After(time.Hour) != nil {
		t.Fatal("a wait of an hour can end on a still clock")
	}
	ctx, cancel := host.Within(context.Background(), c, time.Second)
	select {
	case <-ctx.Done():
		t.Fatalf("Within on a still clock ended by itself: %v", context.Cause(ctx))
	default:
	}
	cancel()
	<-ctx.Done()
}
