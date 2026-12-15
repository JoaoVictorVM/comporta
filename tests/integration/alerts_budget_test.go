package integration

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/alerts"
	"github.com/JoaoVictorVM/comporta/internal/fakeprovider"
	"github.com/JoaoVictorVM/comporta/internal/limits"
	"github.com/JoaoVictorVM/comporta/internal/storage"
	"github.com/JoaoVictorVM/comporta/internal/storage/sqlite"
)

// spend sends one small request and waits for its accounting, which ends after
// the client has the answer. Without the wait the next request competes with a
// reservation still open and can be refused before the threshold is reached.
func spend(t *testing.T, g *gateway, key string) (int, string) {
	t.Helper()
	before := g.results.count()
	response, body := g.call("/v1/messages", key, smallBody)
	if response.StatusCode == http.StatusOK {
		g.results.waitCount(t, before+1)
	}
	return response.StatusCode, body
}

// spendUntil sends small requests until an alert of the trigger arrives or the
// spent budget refuses one.
func spendUntil(t *testing.T, g *gateway, key string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for !done() {
		status, body := spend(t, g, key)
		switch {
		case status == http.StatusOK:
		case status == http.StatusTooManyRequests && strings.Contains(body, `"budget_reserved"`) && time.Now().Before(deadline):
			// A settlement that a slow disk refused is retried by the limit worker.
			time.Sleep(50 * time.Millisecond)
		case status == http.StatusTooManyRequests && strings.Contains(body, `"budget_exceeded"`):
			return
		default:
			t.Fatalf("status %d %s", status, body)
		}
	}
}

func eighty(h *hookReceiver) func() bool {
	return func() bool { return len(h.payloads(alerts.TriggerBudget)) > 0 }
}

func TestDailyBudgetEightyPercentOncePerChannel(t *testing.T) {
	h := newHookReceiver(t)
	g := startAlertGateway(t, h, "[80]", gatewayOptions{edit: withBot("    budget: {usd_per_day: 0.001}\n")}, fakeprovider.Options{})
	key := g.createKey("bot").Key.Reveal()
	// Below 80% nothing is sent.
	spend(t, g, key)
	time.Sleep(300 * time.Millisecond)
	if h.count("/hook") != 0 {
		t.Fatal("alert below the threshold")
	}
	spendUntil(t, g, key, eighty(h))
	eventually(t, 60*time.Second, "80% alert on both channels", func() bool {
		return len(h.payloads(alerts.TriggerBudget)) == 1 && h.texts("reached 80% of its daily budget") == 1
	})
	// More traffic in the same day, admitted or refused, adds nothing.
	for range 5 {
		g.call("/v1/messages", key, smallBody)
	}
	time.Sleep(500 * time.Millisecond)
	p := h.payloads(alerts.TriggerBudget)
	if len(p) != 1 || h.texts("reached 80%") != 1 || p[0].ThresholdPercent != 80 || p[0].Scope != "app" || p[0].Dimension != "usd_per_day" || *p[0].Limit != 1000 || *p[0].Used < 800 {
		t.Fatalf("budget alerts %+v, slack %d", p, h.texts("reached 80%"))
	}
}

func TestPerUserBudgetUsesHash(t *testing.T) {
	h := newHookReceiver(t)
	g := startAlertGateway(t, h, "[80]", gatewayOptions{edit: withBot("    per_user:\n      budget: {usd_per_day: 0.001}\n")}, fakeprovider.Options{})
	key := g.createKey("bot").Key.Reveal()
	const raw = "customer-4242"
	g.userHeader = raw
	spendUntil(t, g, key, eighty(h))
	eventually(t, 60*time.Second, "per-user 80% alert", func() bool { return len(h.payloads(alerts.TriggerBudget)) == 1 })
	hash, err := g.identity.LookupHash("bot", raw)
	if err != nil {
		t.Fatal(err)
	}
	p := h.payloads(alerts.TriggerBudget)[0]
	if p.Scope != "user" || p.UserHash != hash.Hex() {
		t.Fatalf("payload %+v, want the pseudonym %s", p, hash.Hex())
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.calls {
		if strings.Contains(string(c.body), raw) || (c.path == "/slack" && strings.Contains(string(c.body), hash.Hex())) {
			t.Fatalf("%s body carries the raw ID or the full pseudonym: %s", c.path, c.body)
		}
	}
}

func TestBudgetRestartDoesNotRepeat(t *testing.T) {
	h := newHookReceiver(t)
	g := startAlertGateway(t, h, "[50, 80]", gatewayOptions{edit: withBot("    budget: {usd_per_day: 0.001}\n")}, fakeprovider.Options{})
	key := g.createKey("bot").Key.Reveal()
	spendUntil(t, g, key, func() bool { return len(h.payloads(alerts.TriggerBudget)) >= 2 })
	eventually(t, 60*time.Second, "50% and 80% alerts", func() bool { return len(h.payloads(alerts.TriggerBudget)) == 2 })
	// Another life of the worker over the same store: inputs, the budget sweep
	// and deliveries find nothing new.
	ctx := context.Background()
	again := alerts.New(alerts.Options{Store: g.usage, Source: g.config, Logger: slog.New(slog.DiscardHandler)})
	if _, err := again.ProcessInputs(ctx); err != nil {
		t.Fatal(err)
	}
	if err := again.EvaluateBudgets(ctx); err != nil {
		t.Fatal(err)
	}
	again.DeliverOnce(ctx)
	time.Sleep(300 * time.Millisecond)
	if n := len(h.payloads(alerts.TriggerBudget)); n != 2 || h.texts("of its daily budget") != 2 {
		t.Fatalf("budget alerts %d after restart", n)
	}
}

// blockedSettlement refuses every settlement while blocked, as a storage outage
// would: the completion is recorded and its reservation stays open.
type blockedSettlement struct {
	storage.LimitStore
	blocked atomic.Bool
}

func (b *blockedSettlement) CompleteSettled(ctx context.Context, r storage.Record, st storage.Settlement) (int64, error) {
	if b.blocked.Load() {
		return 0, storage.ErrUnavailable
	}
	return b.LimitStore.CompleteSettled(ctx, r, st)
}

func (b *blockedSettlement) SettleReservation(ctx context.Context, st storage.Settlement) (int64, error) {
	if b.blocked.Load() {
		return 0, storage.ErrUnavailable
	}
	return b.LimitStore.SettleReservation(ctx, st)
}

// TestPerUserBudgetAlertSurvivesLateSettlement crosses the threshold with a call
// whose settlement only becomes durable after its completion was read, and
// sends nothing else: no later request of the user can trigger the alert.
func TestPerUserBudgetAlertSurvivesLateSettlement(t *testing.T) {
	h := newHookReceiver(t)
	store := &blockedSettlement{}
	var ahead atomic.Int64
	g := startAlertGateway(t, h, "[80]", gatewayOptions{
		edit: withBot("    per_user:\n      budget: {usd_per_day: 0.001}\n"),
		wrap: func(s *sqlite.Store) storage.LimitStore { store.LimitStore = s; return store },
		alertOptions: func(o *alerts.Options) {
			o.Now = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
		},
	}, fakeprovider.Options{})
	key := g.createKey("bot").Key.Reveal()
	const raw = "customer-4242"
	g.userHeader = raw
	view := func() limits.LimitView {
		return g.limitView(g.userSubject(raw), "apps.bot.per_user.budget.usd_per_day")
	}
	calls := 0
	send := func() {
		if status, body := spend(t, g, key); status != http.StatusOK {
			t.Fatalf("status %d %s", status, body)
		}
		calls++
	}
	send()
	cost := view().Used
	for view().Used+cost < 800 {
		send()
	}
	store.blocked.Store(true)
	send()
	if n := len(g.waitRecords(t, calls)); n != calls {
		t.Fatalf("%d of %d records", n, calls)
	}
	// Long enough for the worker, which polls every 50 ms, to read the completion.
	time.Sleep(time.Second)
	if v := view(); v.Used >= 800 || v.Reserved == 0 || len(h.payloads(alerts.TriggerBudget)) != 0 {
		t.Fatalf("the settlement was not held back: %+v", v)
	}
	store.blocked.Store(false)
	eventually(t, 30*time.Second, "retried settlement", func() bool { return view().Reserved == 0 })
	ahead.Store(int64(alerts.ClaimLease))
	eventually(t, 20*time.Second, "per-user alert after the settlement", func() bool { return len(h.payloads(alerts.TriggerBudget)) == 1 })
	if p := h.payloads(alerts.TriggerBudget)[0]; p.Scope != "user" || *p.Used != view().Used {
		t.Fatalf("payload %+v", p)
	}
}
