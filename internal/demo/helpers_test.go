package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/fakeprovider"
)

// fakeClock moves forward by exactly the time waited, at once.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Unix(1_000_000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	fired := make(chan time.Time, 1)
	fired <- c.now
	return fired
}

// scriptedGateway answers like the gateway would for the demo configuration,
// and counts what reached its pretend provider.
type scriptedGateway struct {
	t          testing.TB
	mu         sync.Mutex
	arrivals   map[string]int
	scenario   *fakeprovider.Controller
	upstream   atomic.Int64
	results    map[Query]int
	bodies     [][]byte
	keys       map[string]bool
	inFlight   atomic.Int64
	maxFlight  atomic.Int64
	hold       chan struct{}
	failSteady bool
	agent      http.Handler
	// fakeURL, when set, asks the environment's own fake provider whether
	// the primary model is overloaded.
	fakeURL string
}

func newScriptedGateway(t testing.TB) *scriptedGateway {
	return &scriptedGateway{
		t: t, arrivals: map[string]int{}, scenario: fakeprovider.NewController(), results: map[Query]int{},
		keys:  map[string]bool{"key-support": true, "key-budget": true, "key-agent": true},
		agent: fakeprovider.New(fakeprovider.Options{Scenario: fakeprovider.ScenarioAgentLoop}),
	}
}

func (g *scriptedGateway) record(q Query) {
	g.results[q]++
}

func (g *scriptedGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	current := g.inFlight.Add(1)
	defer g.inFlight.Add(-1)
	for {
		seen := g.maxFlight.Load()
		if current <= seen || g.maxFlight.CompareAndSwap(seen, current) {
			break
		}
	}
	if g.hold != nil {
		<-g.hold
	}
	body, _ := io.ReadAll(r.Body)
	key := r.Header.Get("X-Api-Key")
	if key == "" {
		key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.keys != nil && !g.keys[key] {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	g.bodies = append(g.bodies, body)
	var parsed struct {
		Model    string            `json:"model"`
		User     string            `json:"user"`
		Metadata map[string]string `json:"metadata"`
	}
	_ = json.Unmarshal(body, &parsed)
	user := parsed.User
	if user == "" {
		user = parsed.Metadata["user_id"]
	}
	g.arrivals[user]++
	n := g.arrivals[user]
	switch {
	case g.failSteady:
		w.WriteHeader(http.StatusInternalServerError)
	case user == BlockUser && n >= blockArrivals:
		g.record(Query{App: AppSupport, Outcome: "blocked"})
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"comporta_code":"rate_limited","scope":"user"}}`)
	// The loop user also sent one call of the initial traffic.
	case user == LoopUser && n > loopRepeats+2:
		g.record(Query{App: AppAgent, Outcome: "loop_cut"})
		g.record(Query{App: AppAgent, Event: "loop_cut"})
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"type":"error","error":{"comporta_code":"loop_detected"}}`)
	case r.URL.Path == "/v1/messages":
		g.upstream.Add(1)
		g.record(Query{App: AppAgent, Outcome: "ok"})
		recorder := httptest.NewRecorder()
		g.agent.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body)))
		_, _ = w.Write(recorder.Body.Bytes())
	case parsed.Model == ModelPremium && n >= 3:
		g.upstream.Add(1)
		g.record(Query{App: AppBudget, Outcome: "downgraded"})
		w.Header().Set("X-Comporta-Downgraded-From", ModelPremium)
		_, _ = io.WriteString(w, `{"model":"demo-economy"}`)
	case parsed.Model == ModelPrimary:
		g.upstream.Add(1)
		if g.primaryOverloaded() {
			g.upstream.Add(1)
			g.record(Query{App: AppSupport, Outcome: "fallback"})
			g.record(Query{App: AppSupport, Event: "fallback"})
			w.Header().Set("X-Comporta-Fallback", "demo-primary->demo-fallback (529)")
		}
		g.record(Query{App: AppSupport, Outcome: "ok"})
		_, _ = io.WriteString(w, `{"model":"demo-primary"}`)
	default:
		g.upstream.Add(1)
		g.record(Query{App: AppBudget, Outcome: "ok"})
		_, _ = io.WriteString(w, `{"model":"`+parsed.Model+`"}`)
	}
}

func (g *scriptedGateway) primaryOverloaded() bool {
	if g.fakeURL == "" {
		scenario, ok := g.scenario.ScenarioFor(ModelPrimary)
		return ok && scenario == fakeprovider.ScenarioOverload
	}
	response, err := http.Post(g.fakeURL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"demo-primary"}`))
	if err != nil {
		g.t.Error(err)
		return false
	}
	_ = response.Body.Close()
	return response.StatusCode == 529
}

func (g *scriptedGateway) Count(_ context.Context, q Query) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.results[q], nil
}

// simulation is a simulator wired to a scripted gateway and a fake clock.
type simulation struct {
	sim     *Simulator
	gateway *scriptedGateway
	clock   *fakeClock
	out     *bytes.Buffer
	sentMu  sync.Mutex
	sent    []sentRequest
}

type sentRequest struct {
	user User
	at   time.Duration
}

func newSimulation(t testing.TB, probe func(*scriptedGateway) Probe) *simulation {
	t.Helper()
	gateway := newScriptedGateway(t)
	server := httptest.NewServer(gateway)
	t.Cleanup(server.Close)
	s := &simulation{gateway: gateway, clock: newFakeClock(), out: &bytes.Buffer{}}
	var p Probe = gateway
	if probe != nil {
		p = probe(gateway)
	}
	s.sim = &Simulator{
		Client:    NewClient(server.URL, server.Client(), map[string]string{AppSupport: "key-support", AppBudget: "key-budget", AppAgent: "key-agent"}),
		Probe:     p,
		Clock:     s.clock,
		Schedule:  DefaultSchedule(),
		Scenarios: gateway.scenario,
		Upstream:  gateway.upstream.Load,
		Output:    NewOutput(s.out),
		Sent: func(user User, at time.Duration) {
			s.sentMu.Lock()
			defer s.sentMu.Unlock()
			s.sent = append(s.sent, sentRequest{user, at})
		},
	}
	return s
}

func (s *simulation) lines() []string {
	return strings.Split(strings.TrimSpace(s.out.String()), "\n")
}
