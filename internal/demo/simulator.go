package demo

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/fakeprovider"
)

// Query asks how many results of one kind an app has. Exactly one of Outcome
// and Event is set.
type Query struct {
	App     string
	Outcome string
	Event   string
}

// Probe reads what the gateway persisted, through the same typed queries the
// panel uses. The simulator never writes anything itself.
type Probe interface {
	Count(ctx context.Context, q Query) (int, error)
}

// ScenarioSetter switches the fake provider's answer for a model.
type ScenarioSetter interface {
	Set(model string, scenario fakeprovider.Scenario) error
	Clear(model string)
}

// FallbackUser drives the explicit request of the outage episode.
const FallbackUser = "demo-user-11"

// Simulator runs the script. Every milestone is printed only after the
// expected answer arrived and the matching result can be queried.
type Simulator struct {
	Client    *Client
	Probe     Probe
	Clock     Clock
	Schedule  Schedule
	Scenarios ScenarioSetter
	// Upstream counts the requests the fake provider received.
	Upstream func() int64
	Output   *Output
	// Sent observes every request the simulator sends, for tests.
	Sent func(user User, at time.Duration)
}

// Run executes the agenda and returns when the script ends, fails or the
// context is cancelled. Traffic stops when it returns.
func (s *Simulator) Run(ctx context.Context) error {
	a := newAgenda(s.Clock)
	if err := s.steady(ctx, a); err != nil {
		return err
	}
	s.Output.Milestone(MilestoneSteady)

	bg := &background{sim: s, users: backgroundUsers(), next: s.steadyEnd()}
	if err := bg.until(ctx, a, s.Schedule.Block); err != nil {
		return err
	}
	if err := s.block(ctx, a); err != nil {
		return err
	}
	s.Output.Milestone(MilestoneBlock)

	if err := bg.until(ctx, a, s.Schedule.Downgrade); err != nil {
		return err
	}
	if err := s.downgrade(ctx, a); err != nil {
		return err
	}
	s.Output.Milestone(MilestoneDowngrade)

	if err := bg.until(ctx, a, s.Schedule.Loop); err != nil {
		return err
	}
	if err := s.loop(ctx, a); err != nil {
		return err
	}
	s.Output.Milestone(MilestoneLoop)

	if err := bg.until(ctx, a, s.Schedule.OutageStart); err != nil {
		return err
	}
	if err := s.Scenarios.Set(ModelPrimary, fakeprovider.ScenarioOverload); err != nil {
		return err
	}
	if err := s.fallback(ctx, a); err != nil {
		s.Scenarios.Clear(ModelPrimary)
		return err
	}
	s.Output.Milestone(MilestoneFallback)
	err := bg.until(ctx, a, s.Schedule.OutageEnd)
	s.Scenarios.Clear(ModelPrimary)
	if err != nil {
		return err
	}

	if err := bg.until(ctx, a, s.Schedule.End); err != nil {
		return err
	}
	if err := a.until(ctx, s.Schedule.End); err != nil {
		return err
	}
	if err := s.await(ctx, a, "the final state", s.allApps("ok")); err != nil {
		return err
	}
	s.Output.Milestone(MilestoneComplete)
	return nil
}

func (s *Simulator) steadyEnd() time.Duration {
	waves := (UserCount + s.Schedule.SteadyWidth - 1) / s.Schedule.SteadyWidth
	return time.Duration(waves) * s.Schedule.SteadyWave
}

func (s *Simulator) send(ctx context.Context, a agenda, user User, call func() (Response, error)) (Response, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	if s.Sent != nil {
		s.Sent(user, a.elapsed())
	}
	return call()
}

// steady sends one accepted request per user, a few users per wave.
func (s *Simulator) steady(ctx context.Context, a agenda) error {
	users := Users()
	for wave := 0; wave*s.Schedule.SteadyWidth < len(users); wave++ {
		if err := a.until(ctx, time.Duration(wave)*s.Schedule.SteadyWave); err != nil {
			return err
		}
		batch := users[wave*s.Schedule.SteadyWidth : min(len(users), (wave+1)*s.Schedule.SteadyWidth)]
		errs := make([]error, len(batch))
		var group sync.WaitGroup
		for i, user := range batch {
			group.Go(func() {
				r, err := s.send(ctx, a, user, func() (Response, error) { return s.Client.Ordinary(ctx, user) })
				switch {
				case err != nil:
					errs[i] = err
				case r.Status != http.StatusOK:
					errs[i] = unexpected("steady traffic", r)
				}
			})
		}
		group.Wait()
		if err := errors.Join(errs...); err != nil {
			return firstError(errs)
		}
	}
	return s.await(ctx, a, "steady traffic", s.allApps("ok"))
}

func firstError(errs []error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// block completes the arrivals of the block user; the last one must be refused
// by the per-user limit without reaching the provider.
func (s *Simulator) block(ctx context.Context, a agenda) error {
	user := User{ID: BlockUser, App: AppSupport}
	for arrival := 2; arrival <= blockArrivals; arrival++ {
		before := s.Upstream()
		r, err := s.send(ctx, a, user, func() (Response, error) { return s.Client.Ordinary(ctx, user) })
		if err != nil {
			return err
		}
		if arrival < blockArrivals {
			if r.Status != http.StatusOK {
				return unexpected("the per-user episode", r)
			}
			continue
		}
		if r.Status != http.StatusTooManyRequests || r.Scope != "user" || s.Upstream() != before {
			return unexpected("the per-user limit", r)
		}
	}
	return s.await(ctx, a, "the per-user block", s.has(Query{App: AppSupport, Outcome: "blocked"}))
}

// downgrade sends premium calls until the daily budget turns one into the
// economy model.
func (s *Simulator) downgrade(ctx context.Context, a agenda) error {
	user := User{ID: BudgetUser, App: AppBudget}
	for range maxPremiumAttempts {
		r, err := s.send(ctx, a, user, func() (Response, error) { return s.Client.Model(ctx, user, ModelPremium) })
		if err != nil {
			return err
		}
		if r.Status != http.StatusOK {
			return unexpected("the budget episode", r)
		}
		if r.Downgraded == ModelPremium {
			return s.await(ctx, a, "the downgrade", s.has(Query{App: AppBudget, Outcome: "downgraded"}))
		}
	}
	return errors.New("demo stopped: the daily budget never selected a downgrade")
}

// loop runs an agent whose context grows every turn while its last messages
// repeat, until the loop guard cuts it.
func (s *Simulator) loop(ctx context.Context, a agenda) error {
	user := User{ID: LoopUser, App: AppAgent}
	agent := NewAgent()
	for turn := 0; turn <= loopRepeats; turn++ {
		r, err := s.send(ctx, a, user, func() (Response, error) { return s.Client.Agent(ctx, agent) })
		if err != nil {
			return err
		}
		if r.Status != http.StatusOK {
			return unexpected(fmt.Sprintf("agent turn %d", turn), r)
		}
		if err := agent.Advance(r.Body, fakeprovider.LoopToolResult); err != nil {
			return errors.New("demo stopped: the agent answer had no tool call")
		}
	}
	before := s.Upstream()
	r, err := s.send(ctx, a, user, func() (Response, error) { return s.Client.Agent(ctx, agent) })
	if err != nil {
		return err
	}
	if r.Status != http.StatusTooManyRequests || r.Code != "loop_detected" || s.Upstream() != before {
		return unexpected("the loop guard", r)
	}
	return s.await(ctx, a, "the loop cut", s.all(
		Query{App: AppAgent, Outcome: "loop_cut"},
		Query{App: AppAgent, Event: "loop_cut"},
	))
}

// fallback sends a request while the primary model is overloaded; the gateway
// must answer from the fallback model.
func (s *Simulator) fallback(ctx context.Context, a agenda) error {
	user := User{ID: FallbackUser, App: AppSupport}
	r, err := s.send(ctx, a, user, func() (Response, error) { return s.Client.Ordinary(ctx, user) })
	if err != nil {
		return err
	}
	if r.Status != http.StatusOK || r.Fallback == "" {
		return unexpected("the outage episode", r)
	}
	return s.await(ctx, a, "the fallback", s.all(
		Query{App: AppSupport, Outcome: "fallback"},
		Query{App: AppSupport, Event: "fallback"},
	))
}

func (s *Simulator) has(q Query) func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		n, err := s.Probe.Count(ctx, q)
		return n > 0, err
	}
}

func (s *Simulator) all(queries ...Query) func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		for _, q := range queries {
			ok, err := s.has(q)(ctx)
			if err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	}
}

func (s *Simulator) allApps(outcome string) func(context.Context) (bool, error) {
	var queries []Query
	for _, app := range Apps() {
		queries = append(queries, Query{App: app, Outcome: outcome})
	}
	return s.all(queries...)
}

// await polls until a result is queryable, within the materialization bound.
func (s *Simulator) await(ctx context.Context, a agenda, what string, check func(context.Context) (bool, error)) error {
	deadline := a.elapsed() + s.Schedule.Materialize
	for {
		ok, err := check(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && ok {
			return nil
		}
		if a.elapsed() >= deadline {
			return fmt.Errorf("demo stopped: %s was not recorded in time", what)
		}
		if err := a.sleep(ctx, s.Schedule.Poll); err != nil {
			return err
		}
	}
}

// background is the low-rate traffic between episodes. A tick missed while an
// episode ran is skipped, never sent late in a burst.
type background struct {
	sim   *Simulator
	users []User
	next  time.Duration
	count int
}

func (b *background) until(ctx context.Context, a agenda, limit time.Duration) error {
	interval := b.sim.Schedule.Background
	for ; b.next < limit; b.next += interval {
		if a.elapsed() > b.next+interval {
			continue
		}
		if err := a.until(ctx, b.next); err != nil {
			return err
		}
		user := b.users[b.count%len(b.users)]
		b.count++
		r, err := b.sim.send(ctx, a, user, func() (Response, error) { return b.sim.Client.Ordinary(ctx, user) })
		if err != nil {
			return err
		}
		if r.Status != http.StatusOK {
			return unexpected("background traffic", r)
		}
	}
	return nil
}
