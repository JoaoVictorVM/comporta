package demo

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSimulatorEmitsMilestonesInOrder(t *testing.T) {
	s := newSimulation(t, nil)
	if err := s.sim.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, m := range Milestones() {
		want = append(want, "[demo] "+string(m))
	}
	if got := s.lines(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("milestones:\n%s", strings.Join(got, "\n"))
	}
}

func TestSimulatorStopsTrafficAt120Seconds(t *testing.T) {
	s := newSimulation(t, nil)
	start := s.clock.Now()
	if err := s.sim.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := s.clock.Now().Sub(start); elapsed < 120*time.Second || elapsed > 126*time.Second {
		t.Fatalf("the script ended after %s", elapsed)
	}
	sent := len(s.sent)
	for _, r := range s.sent {
		if r.at >= 120*time.Second {
			t.Fatalf("a request was sent at %s", r.at)
		}
	}
	// Nothing keeps sending once Run returned.
	time.Sleep(50 * time.Millisecond)
	if len(s.sent) != sent {
		t.Fatal("traffic continued after the script")
	}
}

// slowProbe hides the per-user block for a few queries.
type slowProbe struct {
	inner   Probe
	mu      sync.Mutex
	hidden  int
	queries int
}

func (p *slowProbe) Count(ctx context.Context, q Query) (int, error) {
	if q.Outcome == "blocked" {
		p.mu.Lock()
		p.queries++
		hide := p.queries <= p.hidden
		p.mu.Unlock()
		if hide {
			return 0, nil
		}
	}
	return p.inner.Count(ctx, q)
}

func TestSimulatorWaitsForMaterialization(t *testing.T) {
	t.Run("late", func(t *testing.T) {
		probe := &slowProbe{hidden: 10}
		s := newSimulation(t, func(g *scriptedGateway) Probe { probe.inner = g; return probe })
		if err := s.sim.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if probe.queries <= probe.hidden {
			t.Fatalf("the milestone did not wait: %d queries", probe.queries)
		}
	})
	t.Run("never", func(t *testing.T) {
		probe := &slowProbe{hidden: 1 << 30}
		s := newSimulation(t, func(g *scriptedGateway) Probe { probe.inner = g; return probe })
		err := s.sim.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "per-user block was not recorded in time") {
			t.Fatalf("got %v", err)
		}
		if strings.Contains(s.out.String(), string(MilestoneBlock)) {
			t.Fatal("a milestone was printed without its result")
		}
	})
}

func TestUnexpectedResponseAbortsDemo(t *testing.T) {
	s := newSimulation(t, nil)
	s.gateway.failSteady = true
	err := s.sim.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "steady traffic answered 500") {
		t.Fatalf("got %v", err)
	}
	if s.out.Len() != 0 {
		t.Fatalf("output after a failure: %q", s.out.String())
	}
}

// cancelAfter cancels the run once the first milestone is printed.
type cancelAfter struct {
	cancel context.CancelFunc
	writes int
}

func (c *cancelAfter) Write(p []byte) (int, error) {
	c.writes++
	c.cancel()
	return len(p), nil
}

func TestCancellationStopsNewRequests(t *testing.T) {
	s := newSimulation(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	watcher := &cancelAfter{cancel: cancel}
	s.sim.Output = NewOutput(watcher)
	err := s.sim.Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if watcher.writes != 1 || len(s.sent) != UserCount {
		t.Fatalf("after cancellation: %d lines, %d requests", watcher.writes, len(s.sent))
	}
}

func TestConcurrencyIsBounded(t *testing.T) {
	s := newSimulation(t, nil)
	s.gateway.hold = make(chan struct{})
	client := s.sim.Client
	var group sync.WaitGroup
	for i := range 3 * MaxInFlight {
		group.Go(func() {
			_, _ = client.Ordinary(context.Background(), Users()[i%UserCount])
		})
	}
	deadline := time.Now().Add(2 * time.Second)
	for s.gateway.inFlight.Load() < MaxInFlight && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	close(s.gateway.hold)
	group.Wait()
	if got := s.gateway.maxFlight.Load(); got != MaxInFlight {
		t.Fatalf("at most %d requests in flight, got %d", MaxInFlight, got)
	}
}
