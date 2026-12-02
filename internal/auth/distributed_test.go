package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// memoryWindows is an in-memory SharedWindows that serializes updates like the
// database lock does, and records which origins it saw.
type memoryWindows struct {
	mu      sync.Mutex
	rows    map[[32]byte]SharedWindow
	fail    error
	origins [][32]byte
}

func newMemoryWindows() *memoryWindows {
	return &memoryWindows{rows: map[[32]byte]SharedWindow{}}
}

func (m *memoryWindows) Read(_ context.Context, _ string, origin [32]byte) (SharedWindow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return SharedWindow{}, m.fail
	}
	m.origins = append(m.origins, origin)
	return m.rows[origin], nil
}

func (m *memoryWindows) Update(_ context.Context, _ string, origin [32]byte, _ time.Time, fn func(SharedWindow) (SharedWindow, bool)) (SharedWindow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return SharedWindow{}, m.fail
	}
	m.origins = append(m.origins, origin)
	current := m.rows[origin]
	current.Failures = append([]int64(nil), current.Failures...)
	next, write := fn(current)
	if write {
		m.rows[origin] = next
	}
	return m.rows[origin], nil
}

func newSharedGuardAt(windows SharedWindows, surface string, clock *fakeClock, options GuardOptions, logger *slog.Logger) *SharedGuard {
	g := NewSharedGuard(windows, surface, []byte("derived-guard-key"), logger, options)
	g.clock = clock
	return g
}

func TestSharedGuardBlocksAfterThreshold(t *testing.T) {
	clock := newFakeClock()
	windows := newMemoryWindows()
	g := newSharedGuardAt(windows, "proxy", clock, GuardOptions{MaxFailures: 3, Window: time.Minute, Cooldown: 5 * time.Minute}, nil)
	addr := netip.MustParseAddr("203.0.113.7")
	for i := 0; i < 2; i++ {
		if d := g.Failure(addr); !d.Allowed {
			t.Fatalf("failure %d refused: %+v", i+1, d)
		}
		clock.advance(time.Second)
	}
	if d := g.Admit(addr); !d.Allowed {
		t.Fatalf("admit before threshold: %+v", d)
	}
	if d := g.Failure(addr); !d.Allowed {
		t.Fatalf("the failure that reaches the threshold is still answered: %+v", d)
	}
	d := g.Admit(addr)
	if d.Allowed || d.RetryAfter != 5*time.Minute {
		t.Fatalf("admit during cooldown = %+v", d)
	}
	clock.advance(time.Minute)
	d = g.Failure(addr)
	if d.Allowed || d.RetryAfter != 4*time.Minute {
		t.Fatalf("failure during cooldown = %+v", d)
	}
	clock.advance(4 * time.Minute)
	if d := g.Admit(addr); !d.Allowed {
		t.Fatalf("admit after cooldown: %+v", d)
	}
}

func TestSharedGuardWindowForgetsOldFailures(t *testing.T) {
	clock := newFakeClock()
	windows := newMemoryWindows()
	g := newSharedGuardAt(windows, "admin", clock, GuardOptions{MaxFailures: 2, Window: time.Minute, Cooldown: time.Minute}, nil)
	addr := netip.MustParseAddr("2001:db8::1")
	g.Failure(addr)
	clock.advance(time.Minute)
	g.Failure(addr)
	if d := g.Admit(addr); !d.Allowed {
		t.Fatalf("a failure outside the window still counted: %+v", d)
	}
	g.Failure(addr)
	if d := g.Admit(addr); d.Allowed {
		t.Fatal("two failures inside the window did not block")
	}
}

func TestSharedGuardDefaultsAndOrigins(t *testing.T) {
	g := NewSharedGuard(newMemoryWindows(), "proxy", []byte("k"), nil, GuardOptions{})
	if g.maxFailures != guardMaxFailures || g.window != guardWindow || g.cooldown != guardCooldown || g.logger == nil {
		t.Fatalf("defaults not applied: %+v", g)
	}
	mapped := netip.MustParseAddr("::ffff:192.0.2.1")
	plain := netip.MustParseAddr("192.0.2.1")
	if g.origin(mapped) != g.origin(plain) {
		t.Fatal("a mapped IPv4 address got a different origin")
	}
	admin := NewSharedGuard(newMemoryWindows(), "admin", []byte("k"), nil, GuardOptions{})
	if g.origin(plain) == admin.origin(plain) {
		t.Fatal("the surfaces share an origin")
	}
	other := NewSharedGuard(newMemoryWindows(), "proxy", []byte("other"), nil, GuardOptions{})
	if g.origin(plain) == other.origin(plain) {
		t.Fatal("the origin does not depend on the key")
	}
	windows := newMemoryWindows()
	g = NewSharedGuard(windows, "proxy", []byte("k"), nil, GuardOptions{})
	g.Failure(plain)
	for _, o := range windows.origins {
		if bytes.Contains(o[:], plain.AsSlice()) {
			t.Fatal("the stored origin contains the address")
		}
	}
}

func TestSharedGuardRefusesWhenStorageFails(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	windows := newMemoryWindows()
	windows.fail = errors.New("database down")
	g := newSharedGuardAt(windows, "proxy", newFakeClock(), GuardOptions{}, logger)
	addr := netip.MustParseAddr("198.51.100.9")
	for name, d := range map[string]Decision{"admit": g.Admit(addr), "failure": g.Failure(addr)} {
		if d.Allowed || d.RetryAfter != time.Second {
			t.Fatalf("%s with storage down = %+v", name, d)
		}
	}
	if !strings.Contains(logs.String(), "storage unavailable") || strings.Contains(logs.String(), addr.String()) {
		t.Fatalf("logs = %q", logs.String())
	}
}

func TestSharedGuardLogsBlockWithoutAddress(t *testing.T) {
	var logs bytes.Buffer
	g := newSharedGuardAt(newMemoryWindows(), "proxy", newFakeClock(), GuardOptions{MaxFailures: 1}, slog.New(slog.NewTextHandler(&logs, nil)))
	addr := netip.MustParseAddr("192.0.2.44")
	g.Failure(addr)
	if !strings.Contains(logs.String(), "blocks_started=1") || strings.Contains(logs.String(), addr.String()) {
		t.Fatalf("logs = %q", logs.String())
	}
}

func TestConnectionAddressIgnoresForwardedHeaders(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "[::ffff:192.0.2.5]:4321"
	r.Header.Set("X-Forwarded-For", "10.0.0.1")
	addr, ok := ConnectionAddress(r)
	if !ok || addr != netip.MustParseAddr("192.0.2.5") {
		t.Fatalf("address = %v, %v", addr, ok)
	}
	r.RemoteAddr = "[fe80::1%eth0]:80"
	if addr, ok := ConnectionAddress(r); !ok || addr.Zone() != "" {
		t.Fatalf("zoned address = %v, %v", addr, ok)
	}
	r.RemoteAddr = "pipe"
	if _, ok := ConnectionAddress(r); ok {
		t.Fatal("a non-IP remote address was accepted")
	}
}
