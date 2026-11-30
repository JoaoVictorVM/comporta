package demo

import (
	"context"
	"time"
)

// Clock is the time source of the simulator. The script waits on it instead
// of sleeping, so tests can run 120 seconds of agenda instantly.
type Clock interface {
	Now() time.Time
	// After fires once the duration has passed.
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// RealClock is the monotonic wall clock.
func RealClock() Clock { return realClock{} }

// agenda measures every step from one start instant.
type agenda struct {
	clock Clock
	start time.Time
}

func newAgenda(clock Clock) agenda {
	return agenda{clock: clock, start: clock.Now()}
}

// elapsed is the time since the start of the simulation.
func (a agenda) elapsed() time.Duration { return a.clock.Now().Sub(a.start) }

// until waits for an offset of the agenda; an offset already passed returns at
// once. It ends early, with the context error, on cancellation.
func (a agenda) until(ctx context.Context, offset time.Duration) error {
	wait := offset - a.elapsed()
	if wait <= 0 {
		return ctx.Err()
	}
	return a.sleep(ctx, wait)
}

func (a agenda) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-a.clock.After(d):
		return nil
	}
}
