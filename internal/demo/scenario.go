// Package demo runs a self-contained evaluation of the gateway: a generated
// configuration, the built-in fake provider and a scripted traffic simulator
// that sends real requests through the proxy listener.
package demo

import (
	"fmt"
	"time"
)

// Apps of the demo. Each one shows a different protection.
const (
	AppSupport = "support-demo"
	AppBudget  = "budget-demo"
	AppAgent   = "agent-demo"
)

// Models of the demo, all answered by the embedded fake provider.
const (
	ModelPrimary  = "demo-primary"
	ModelFallback = "demo-fallback"
	ModelPremium  = "demo-premium"
	ModelEconomy  = "demo-economy"
	ModelAgent    = "demo-agent"
)

// UserCount is the number of synthetic end users.
const UserCount = 40

// The users that drive each episode. They belong to the same 40.
const (
	BlockUser    = "demo-user-01"
	BudgetUser   = "demo-user-21"
	LoopUser     = "demo-user-31"
	userIDFormat = "demo-user-%02d"
)

// User is a synthetic end user and the app it calls.
type User struct {
	ID  string
	App string
}

// Users returns the 40 users in a fixed order: 20 on support-demo, 10 on
// budget-demo and 10 on agent-demo.
func Users() []User {
	users := make([]User, 0, UserCount)
	for i := 1; i <= UserCount; i++ {
		app := AppSupport
		switch {
		case i > 30:
			app = AppAgent
		case i > 20:
			app = AppBudget
		}
		users = append(users, User{ID: fmt.Sprintf(userIDFormat, i), App: app})
	}
	return users
}

// Apps lists the apps in the order the configuration declares them.
func Apps() []string { return []string{AppSupport, AppBudget, AppAgent} }

// Milestone is a fixed line of the demo output.
type Milestone string

const (
	MilestoneSteady    Milestone = "steady traffic ready: 40 users active"
	MilestoneBlock     Milestone = "per-user limit blocked a request"
	MilestoneDowngrade Milestone = "daily budget selected a downgrade"
	MilestoneLoop      Milestone = "agent loop was cut"
	MilestoneFallback  Milestone = "provider outage triggered fallback"
	MilestoneComplete  Milestone = "simulation complete; panel remains available. Ctrl+C to stop."
)

// Milestones is the order in which a successful run emits its lines.
func Milestones() []Milestone {
	return []Milestone{MilestoneSteady, MilestoneBlock, MilestoneDowngrade, MilestoneLoop, MilestoneFallback, MilestoneComplete}
}

// Schedule places every episode relative to the start of the simulation.
type Schedule struct {
	// SteadyWave is the gap between waves of the initial traffic; SteadyWidth
	// users are sent per wave.
	SteadyWave  time.Duration
	SteadyWidth int
	Block       time.Duration
	Downgrade   time.Duration
	Loop        time.Duration
	OutageStart time.Duration
	OutageEnd   time.Duration
	End         time.Duration
	// Background is the gap between the low-rate requests that keep every
	// screen moving between episodes.
	Background time.Duration
	// Materialize bounds how long an expected result may take to be queryable.
	Materialize time.Duration
	// Poll is the gap between materialization queries.
	Poll time.Duration
}

// DefaultSchedule is the 120-second script of the public command.
func DefaultSchedule() Schedule {
	return Schedule{
		SteadyWave:  time.Second,
		SteadyWidth: 4,
		Block:       15 * time.Second,
		Downgrade:   25 * time.Second,
		Loop:        40 * time.Second,
		OutageStart: 60 * time.Second,
		OutageEnd:   90 * time.Second,
		End:         120 * time.Second,
		Background:  2 * time.Second,
		Materialize: 5 * time.Second,
		Poll:        100 * time.Millisecond,
	}
}

// Bounds of each episode: no retry is unbounded.
const (
	// blockArrivals is the arrival of the block user that must be refused,
	// counting its call of the initial traffic.
	blockArrivals = 4
	// maxPremiumAttempts bounds the premium calls before a downgrade.
	maxPremiumAttempts = 8
	// loopRepeats is how many repeated agent calls the fake receives before
	// the next one is cut; the initial call comes before them.
	loopRepeats = 10
	// MaxInFlight bounds the simulator's concurrent requests.
	MaxInFlight = 8
)

// backgroundUsers are the users that keep calling between episodes: everyone
// except the episode drivers, whose state each episode depends on, and the
// budget app, whose spend the downgrade episode depends on.
func backgroundUsers() []User {
	var out []User
	for _, user := range Users() {
		if user.App == AppBudget || user.ID == BlockUser || user.ID == LoopUser || user.ID == FallbackUser {
			continue
		}
		out = append(out, user)
	}
	return out
}

// modelOf is the model a user's ordinary request asks for.
func modelOf(user User) string {
	switch user.App {
	case AppBudget:
		return ModelEconomy
	case AppAgent:
		return ModelAgent
	}
	return ModelPrimary
}

// QuickSchedule keeps the order of the script in a few seconds, for tests that
// run the real gateway. Background traffic stays sparse enough that no user
// meets the per-user limit outside its episode.
func QuickSchedule() Schedule {
	return Schedule{
		SteadyWave:  50 * time.Millisecond,
		SteadyWidth: 4,
		Block:       700 * time.Millisecond,
		Downgrade:   1200 * time.Millisecond,
		Loop:        1700 * time.Millisecond,
		OutageStart: 2500 * time.Millisecond,
		OutageEnd:   3500 * time.Millisecond,
		End:         4500 * time.Millisecond,
		Background:  300 * time.Millisecond,
		Materialize: 5 * time.Second,
		Poll:        50 * time.Millisecond,
	}
}
