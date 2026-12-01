package limits

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/config"
	"github.com/JoaoVictorVM/comporta/internal/storage"
)

type ctxKey struct{}

// TestManagerAsCoordinator drives the local manager only through the
// Coordinator interface, as the proxy does, and checks that the context reaches
// the commit and persist callbacks.
func TestManagerAsCoordinator(t *testing.T) {
	e := newEnv(t, Policy{AppSet: Set{Limits: config.Limits{MaxConcurrent: 1}}})
	var c Coordinator = e.manager
	ctx := context.WithValue(context.Background(), ctxKey{}, "tx")
	commits, persists := 0, 0
	commit := func(ctx context.Context, res storage.Reservation, _ Selection) (int64, error) {
		if ctx.Value(ctxKey{}) != "tx" {
			t.Fatal("commit did not receive the caller context")
		}
		commits++
		return e.store.commit(res)
	}
	persist := func(ctx context.Context, st storage.Settlement) (int64, error) {
		if ctx.Value(ctxKey{}) != "tx" {
			t.Fatal("persist did not receive the caller context")
		}
		persists++
		return e.store.SettleReservation(ctx, st)
	}

	r := e.request(user("bot", 1), 10, 5)
	a, d, sel, err := c.ReserveAttempt(ctx, e.policy, r, onlyOriginal(r), commit)
	if err != nil || !d.Allowed || a == nil || a.Degraded() || sel.Candidate != CandidateOriginal {
		t.Fatalf("reserve: %v %+v %+v %+v", err, d, a, sel)
	}
	if a.Selection().Candidate != CandidateOriginal {
		t.Fatalf("selection = %+v", a.Selection())
	}
	refused := e.request(user("bot", 2), 10, 5)
	a2, d, _, err := c.ReserveAttempt(ctx, e.policy, refused, onlyOriginal(refused), commit)
	if err != nil || d.Allowed || a2 != nil {
		t.Fatalf("a refusal returned an attempt: %v %+v %#v", err, d, a2)
	}
	if err := c.SettleAttempt(ctx, a, Usage{Cost: 5, Tokens: 10, Complete: true}, persist); err != nil {
		t.Fatal(err)
	}

	r = e.request(user("bot", 3), 10, 5)
	chain, a, d, _, err := c.OpenChain(ctx, e.policy, r, onlyOriginal(r), commit)
	if err != nil || !d.Allowed || chain == nil || a == nil {
		t.Fatalf("open chain: %v %+v", err, d)
	}
	if chain.RequestID() != r.RequestID {
		t.Fatalf("chain request ID = %q", chain.RequestID())
	}
	if err := c.ReleaseAttempt(ctx, a, ReleaseNotSent, nil); err != nil {
		t.Fatal(err)
	}
	r.AttemptIndex = 2
	a, d, _, err = c.ContinueChain(ctx, chain, r, onlyOriginal(r), commit)
	if err != nil || !d.Allowed || a == nil {
		t.Fatalf("continue chain: %v %+v", err, d)
	}
	if err := c.ReleaseAttempt(ctx, a, ReleaseCache, persist); err != nil {
		t.Fatal(err)
	}
	c.CloseChain(chain)
	c.CloseChain(nil)
	if commits != 3 || persists != 2 {
		t.Fatalf("commits %d, persists %d", commits, persists)
	}
	if v := e.view(nil, "apps.bot.limits.max_concurrent"); v.Used != 0 || v.Reserved != 0 {
		t.Fatalf("concurrency left held: %+v", v)
	}
}

func TestOpenChainRefusalHasNoChain(t *testing.T) {
	e := newEnv(t, Policy{AppSet: Set{Limits: config.Limits{MaxConcurrent: 1}}})
	held := e.mustReserve(e.request(user("bot", 1), 1, 1))
	r := e.request(user("bot", 2), 1, 1)
	chain, a, d, _, err := e.manager.OpenChain(context.Background(), e.policy, r, onlyOriginal(r), func(ctx context.Context, res storage.Reservation, _ Selection) (int64, error) {
		return e.store.commit(res)
	})
	if err != nil || d.Allowed || chain != nil || a != nil {
		t.Fatalf("refused chain: %#v %#v %+v %v", chain, a, d, err)
	}
	e.settle(held, 1, 1)
	e.store.set(func(s *memStore) { s.failCommit = true })
	_, _, _, _, err = e.manager.OpenChain(context.Background(), e.policy, r, onlyOriginal(r), func(ctx context.Context, res storage.Reservation, _ Selection) (int64, error) {
		return e.store.commit(res)
	})
	if !errors.Is(err, errInjected) {
		t.Fatalf("commit failure = %v", err)
	}
}

func TestSystemClock(t *testing.T) {
	c := SystemClock()
	before := time.Now().UTC()
	now := c.Now()
	if now.Location() != time.UTC || now.Before(before.Add(-time.Second)) {
		t.Fatalf("now = %v", now)
	}
	if c.Elapsed() < 0 {
		t.Fatal("negative elapsed time")
	}
	timer := c.NewTimer(time.Hour)
	timer.Reset(time.Millisecond)
	select {
	case <-timer.C():
	case <-time.After(5 * time.Second):
		t.Fatal("timer did not fire after reset")
	}
	timer.Stop()
}

func TestFormatUSDAndAmounts(t *testing.T) {
	for micros, want := range map[int64]string{
		0:          "$0.00",
		1_500_000:  "$1.50",
		-2_000_000: "-$2.00",
		1_234_567:  "$1.234567",
		10_000:     "$0.01",
		1_001:      "$0.001001",
	} {
		if got := FormatUSD(micros); got != want {
			t.Fatalf("FormatUSD(%d) = %q, want %q", micros, got, want)
		}
	}
	if got := FormatAmount(TokensPerDay, 1500); got != "1500" {
		t.Fatalf("tokens = %q", got)
	}
	if got := FormatAmount(USDPerMonth, 1500); got != "$0.0015" {
		t.Fatalf("usd = %q", got)
	}
	for d, want := range map[time.Duration]string{0: "0h1m", 61 * time.Minute: "1h1m", 25*time.Hour + 30*time.Second: "1d1h1m"} {
		if got := formatWait(d); got != want {
			t.Fatalf("formatWait(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestViolationMessages(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	renews := now.Add(90 * time.Minute)
	monthly := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		v    Violation
		want []string
	}{
		{Violation{Kind: KindConcurrency, Scope: ScopeUser, Limit: 4}, []string{"too many concurrent requests for this user (limit 4)"}},
		{Violation{Kind: KindRate, Scope: ScopeApp, Dimension: RequestsPerMinute, Limit: 60, RetryAfter: 7}, []string{"request rate limit of 60 per minute for app bot exceeded", "retry in 7s"}},
		{Violation{Kind: KindRate, Scope: ScopeApp, Dimension: TokensPerMinute, Reason: ReasonReservation, Limit: 1000}, []string{"token rate limit of 1000 tokens per minute", "by tokens of requests still in flight"}},
		{Violation{Kind: KindBudget, Scope: ScopeApp, Dimension: USDPerDay, Limit: 5_000_000, Used: 4_000_000, Reserved: 500_000, Reason: ReasonReservation, RenewsAt: &renews, Timezone: "America/Sao_Paulo"},
			[]string{"daily budget of $5.00 for app bot would be exceeded by pending reservations", "(spent $4.00, reserved $0.50)", "renews at 10:30 America/Sao_Paulo (in 1h30m)"}},
		{Violation{Kind: KindBudget, Scope: ScopeUser, Dimension: TokensPerMonth, Limit: 900, TooLarge: true, RenewsAt: &monthly, Timezone: "Invalid/Zone"},
			[]string{"monthly token budget of 900 tokens for this user", "the request alone exceeds this limit", "renews at 2026-12-01 03:00 Invalid/Zone"}},
		{Violation{Kind: KindHardCap, Scope: ScopeApp, Dimension: USDPerMonth, Limit: 1_000_000, hardCap: true}, []string{"monthly hard cap of $1.00"}},
		{Violation{Kind: KindHardCap, Scope: ScopeApp, Dimension: TokensPerDay, Limit: 10, hardCap: true}, []string{"daily token hard cap of 10 tokens"}},
	} {
		got := Message(tc.v, "bot", now)
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Fatalf("message %q lacks %q", got, w)
			}
		}
		if strings.Contains(got, "0000") && tc.v.Scope == ScopeUser {
			t.Fatalf("user message leaks an identifier: %q", got)
		}
	}
}
