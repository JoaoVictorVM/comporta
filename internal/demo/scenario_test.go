package demo

import (
	"context"
	"regexp"
	"testing"
	"time"
)

func TestScenarioHasExactlyFortyUsers(t *testing.T) {
	users := Users()
	if len(users) != UserCount || UserCount != 40 {
		t.Fatalf("%d users", len(users))
	}
	pattern := regexp.MustCompile(`^demo-user-\d{2}$`)
	perApp := map[string]int{}
	seen := map[string]bool{}
	for _, user := range users {
		if !pattern.MatchString(user.ID) || seen[user.ID] {
			t.Fatalf("user %q", user.ID)
		}
		seen[user.ID] = true
		perApp[user.App]++
	}
	if perApp[AppSupport] != 20 || perApp[AppBudget] != 10 || perApp[AppAgent] != 10 {
		t.Fatalf("distribution %v", perApp)
	}
	owner := map[string]string{BlockUser: AppSupport, FallbackUser: AppSupport, BudgetUser: AppBudget, LoopUser: AppAgent}
	for _, user := range users {
		if app, ok := owner[user.ID]; ok && app != user.App {
			t.Fatalf("%s belongs to %s", user.ID, user.App)
		}
	}
}

func TestEveryUserReceivesTraffic(t *testing.T) {
	s := newSimulation(t, nil)
	if err := s.sim.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	called := map[string]bool{}
	for _, r := range s.sent {
		called[r.user.ID] = true
	}
	for _, user := range Users() {
		if !called[user.ID] {
			t.Fatalf("%s received no traffic", user.ID)
		}
	}
	// Outside its episode no user meets the per-user limit in any minute. A
	// call during the outage counts twice, once per attempt.
	schedule := DefaultSchedule()
	for _, user := range Users() {
		if user.ID == BlockUser || user.App != AppSupport {
			continue
		}
		for _, first := range s.sent {
			if first.user.ID != user.ID {
				continue
			}
			weight := 0
			for _, r := range s.sent {
				if r.user.ID == user.ID && r.at >= first.at && r.at < first.at+time.Minute {
					weight++
					if r.at >= schedule.OutageStart && r.at < schedule.OutageEnd {
						weight++
					}
				}
			}
			if weight > PerUserRPM {
				t.Fatalf("%s sends %d attempts in the minute after %s", user.ID, weight, first.at)
			}
		}
	}
}

func TestMilestonesFitWithin120Seconds(t *testing.T) {
	for name, schedule := range map[string]Schedule{"default": DefaultSchedule(), "quick": QuickSchedule()} {
		steps := []time.Duration{0, schedule.Block, schedule.Downgrade, schedule.Loop, schedule.OutageStart, schedule.OutageEnd, schedule.End}
		for i := 1; i < len(steps); i++ {
			if steps[i] <= steps[i-1] {
				t.Fatalf("%s: step %d at %s is not after %s", name, i, steps[i], steps[i-1])
			}
		}
		if (&Simulator{Schedule: schedule}).steadyEnd() > schedule.Block {
			t.Fatalf("%s: the initial traffic overlaps the block episode", name)
		}
		if schedule.End > 120*time.Second {
			t.Fatalf("%s: the script lasts %s", name, schedule.End)
		}
	}
	d := DefaultSchedule()
	if d.End != 120*time.Second || d.OutageEnd-d.OutageStart != 30*time.Second || d.Materialize != 5*time.Second {
		t.Fatalf("default schedule %+v", d)
	}
}
