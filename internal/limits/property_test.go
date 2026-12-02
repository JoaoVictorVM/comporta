package limits

import (
	"fmt"
	"sync"
	"testing"

	"pgregory.net/rapid"

	"github.com/JoaoVictorVM/comporta/internal/config"
)

const propBudget = 1_000_000

func budgetPolicy() Policy {
	return Policy{AppSet: Set{Budget: config.Budget{USDPerDay: propBudget}}, UserSet: Set{Budget: config.Budget{USDPerDay: propBudget / 2}}}
}

type openReservation struct {
	h        *Handle
	subject  Subject
	reserved int64
}

// TestBudgetReservationProperties runs random sequences of admissions,
// settlements and releases. At every step: nothing is negative, the reserved
// amount is exactly the sum of open reservations, the used amount is exactly
// the sum of settled costs, and spend never passes the budget by more than the
// largest reservation.
func TestBudgetReservationProperties(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		e := newEnv(t, budgetPolicy())
		var open []openReservation
		var used, largest int64
		usedBy := map[string]int64{}
		steps := rapid.IntRange(1, 60).Draw(rt, "steps")
		for i := 0; i < steps; i++ {
			switch op := rapid.IntRange(0, 3).Draw(rt, "op"); {
			case op <= 1 || len(open) == 0:
				u := user("bot", rapid.IntRange(0, 2).Draw(rt, "user"))
				cost := rapid.Int64Range(1, propBudget/3).Draw(rt, "cost")
				h, d, err := e.reserve(e.request(u, 10, config.Microusd(cost)))
				if err != nil {
					rt.Fatal(err)
				}
				if d.Allowed != (h != nil) {
					rt.Fatalf("decision allowed=%v with handle %v", d.Allowed, h)
				}
				if h != nil {
					open = append(open, openReservation{h: h, subject: u, reserved: cost})
					largest = max(largest, cost)
				}
			case op == 2:
				idx := rapid.IntRange(0, len(open)-1).Draw(rt, "settle")
				o := open[idx]
				actual := rapid.Int64Range(0, o.reserved).Draw(rt, "actual")
				if err := e.manager.Settle(o.h, Usage{Cost: config.Microusd(actual), Tokens: 10, Complete: true}, nil); err != nil {
					rt.Fatal(err)
				}
				if err := e.manager.Settle(o.h, Usage{Cost: config.Microusd(actual), Tokens: 10, Complete: true}, nil); err != nil {
					rt.Fatalf("a repeated settlement failed: %v", err)
				}
				used += actual
				usedBy[o.subject.Hash] += actual
				open = append(open[:idx], open[idx+1:]...)
			case op == 3:
				idx := rapid.IntRange(0, len(open)-1).Draw(rt, "release")
				if err := e.manager.Release(open[idx].h, ReleaseNotSent, nil); err != nil {
					rt.Fatal(err)
				}
				open = append(open[:idx], open[idx+1:]...)
			}
			var reserved int64
			reservedBy := map[string]int64{}
			for _, o := range open {
				reserved += o.reserved
				reservedBy[o.subject.Hash] += o.reserved
			}
			app := e.view(nil, "apps.bot.budget.usd_per_day")
			if app.Used < 0 || app.Reserved < 0 {
				rt.Fatalf("negative state %+v", app)
			}
			if app.Used != used || app.Reserved != reserved {
				rt.Fatalf("app state %+v, want used %d reserved %d", app, used, reserved)
			}
			if app.Used-app.Limit > largest {
				rt.Fatalf("overshoot %d beyond the largest reservation %d", app.Used-app.Limit, largest)
			}
			for n := 0; n < 3; n++ {
				u := user("bot", n)
				v := e.view(&u, "apps.bot.per_user.budget.usd_per_day")
				if v.Used != usedBy[u.Hash] || v.Reserved != reservedBy[u.Hash] {
					rt.Fatalf("user %d state %+v, want used %d reserved %d", n, v, usedBy[u.Hash], reservedBy[u.Hash])
				}
			}
		}
	})
}

// TestConcurrentOvershootProperty fires a random number of concurrent
// admissions with random reservations at one budget, settles every admitted
// one at a random actual cost no larger than its reservation, and checks that
// the final spend respects the budget and that nothing stays reserved.
func TestConcurrentOvershootProperty(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		e := newEnv(t, Policy{AppSet: Set{Budget: config.Budget{USDPerDay: propBudget}, Limits: config.Limits{MaxConcurrent: 64}}})
		n := rapid.IntRange(2, 64).Draw(rt, "clients")
		costs := rapid.SliceOfN(rapid.Int64Range(1, propBudget/4), n, n).Draw(rt, "costs")
		actuals := make([]int64, n)
		for i := range actuals {
			actuals[i] = rapid.Int64Range(0, costs[i]).Draw(rt, fmt.Sprintf("actual %d", i))
		}
		requests := make([]Request, n)
		for i := range requests {
			requests[i] = e.request(user("bot", i), 10, config.Microusd(costs[i]))
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		var errs []error
		var spent, largest int64
		gate := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Go(func() {
				<-gate
				h, d, err := e.manager.Reserve(e.policy, requests[i], e.store.commit)
				if err == nil && d.Allowed {
					err = e.manager.Settle(h, Usage{Cost: config.Microusd(actuals[i]), Tokens: 10, Complete: true}, nil)
				}
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					errs = append(errs, err)
					return
				}
				if d.Allowed {
					spent += actuals[i]
					largest = max(largest, costs[i])
				}
			})
		}
		close(gate)
		wg.Wait()
		if len(errs) > 0 {
			rt.Fatal(errs[0])
		}
		v := e.view(nil, "apps.bot.budget.usd_per_day")
		if v.Reserved != 0 || v.Used != spent {
			rt.Fatalf("final state %+v, want used %d and nothing reserved", v, spent)
		}
		if v.Used-v.Limit > largest {
			rt.Fatalf("overshoot %d beyond the largest reservation %d", v.Used-v.Limit, largest)
		}
		c := e.view(nil, "apps.bot.limits.max_concurrent")
		if c.Used != 0 || c.Reserved != 0 {
			t.Fatalf("concurrency slots left held: %+v", c)
		}
	})
}

// TestReleaseSettlementConservation replays the journal: the spent and
// reserved deltas of every admission, settlement and release add up to the
// state the manager reports, and a restart conserves the total obligation.
func TestReleaseSettlementConservation(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		e := newEnv(t, budgetPolicy())
		var open []*Handle
		steps := rapid.IntRange(1, 40).Draw(rt, "steps")
		for i := 0; i < steps; i++ {
			if len(open) == 0 || rapid.Bool().Draw(rt, "admit") {
				r := e.request(user("bot", rapid.IntRange(0, 1).Draw(rt, "user")), 10, config.Microusd(rapid.Int64Range(1, 100_000).Draw(rt, "cost")))
				if h, d, err := e.reserve(r); err == nil && d.Allowed {
					open = append(open, h)
				}
				continue
			}
			idx := rapid.IntRange(0, len(open)-1).Draw(rt, "finish")
			h := open[idx]
			open = append(open[:idx], open[idx+1:]...)
			var err error
			if rapid.Bool().Draw(rt, "settle") {
				err = e.manager.Settle(h, Usage{Cost: config.Microusd(rapid.Int64Range(0, int64(h.request.ReservedCost)).Draw(rt, "actual")), Tokens: 10, Complete: true}, nil)
			} else {
				err = e.manager.Release(h, ReleaseCache, nil)
			}
			if err != nil {
				rt.Fatal(err)
			}
		}
		var spent, reserved int64
		e.store.mu.Lock()
		for _, entry := range e.store.ledger {
			for _, d := range entry.Deltas {
				if d.Scope == string(ScopeApp) && d.Dimension == string(USDPerDay) {
					spent += d.Spent
					reserved += d.Reserved
				}
			}
		}
		e.store.mu.Unlock()
		v := e.view(nil, "apps.bot.budget.usd_per_day")
		if v.Used != spent || v.Reserved != reserved {
			rt.Fatalf("state %+v disagrees with the journal: spent %d reserved %d", v, spent, reserved)
		}
		// A restart cannot know how an open reservation ended, so it counts it as
		// spent: the total obligation is conserved and never shrinks.
		e.restart()
		after := e.view(nil, "apps.bot.budget.usd_per_day")
		if after.Used+after.Reserved != v.Used+v.Reserved || after.Used < v.Used {
			rt.Fatalf("restart rebuilt %+v from %+v", after, v)
		}
	})
}
