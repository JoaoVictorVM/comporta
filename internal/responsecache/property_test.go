package responsecache

import (
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"
)

var (
	propApps       = []string{"bot", "other"}
	propNamespaces = []string{"u1", "u2", Shared, "anonymous"}
)

func drawParts(t *rapid.T, generation int64) KeyParts {
	var digest [32]byte
	digest[0] = byte(rapid.IntRange(0, 2).Draw(t, "body"))
	return KeyParts{
		Generation: generation,
		App:        rapid.SampledFrom(propApps).Draw(t, "app"),
		Namespace:  rapid.SampledFrom(propNamespaces).Draw(t, "namespace"),
		Anonymous:  rapid.Bool().Draw(t, "anonymous"),
		Format:     "openai",
		Endpoint:   "/v1/chat/completions",
		Provider:   "p",
		Model:      rapid.SampledFrom([]string{"m1", "m2"}).Draw(t, "model"),
		Stream:     rapid.Bool().Draw(t, "stream"),
		BodyDigest: digest,
	}
}

func publish(c *Cache, k Key, generation int64, body string) bool {
	b := c.Begin(k, generation, KindJSON, "application/json")
	if b == nil || !b.Append([]byte(body)) {
		return false
	}
	return b.Publish(time.Minute)
}

// TestCacheIsolationProperty: a lookup only ever returns the body published
// for exactly the same app, user namespace, model and generation. A newer
// generation forgets everything published before it.
func TestCacheIsolationProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		c := New(Options{MaxBytes: MaxCapacity})
		generation := int64(1)
		c.Sync(Settings{Generation: generation, MaxBytes: MaxCapacity, Apps: propApps})
		model := map[KeyParts]string{}
		steps := rapid.IntRange(1, 60).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			switch rapid.IntRange(0, 9).Draw(t, "op") {
			case 0:
				generation++
				c.Sync(Settings{Generation: generation, MaxBytes: MaxCapacity, Apps: propApps})
				model = map[KeyParts]string{}
			case 1, 2, 3, 4:
				p := drawParts(t, generation)
				body := fmt.Sprintf("body-%d", i)
				if !publish(c, NewKey(p), generation, body) {
					t.Fatalf("publish failed with an unlimited budget")
				}
				model[p] = body
			default:
				p := drawParts(t, rapid.Int64Range(generation-1, generation).Draw(t, "lookup generation"))
				lease, ok := c.Lookup(NewKey(p), p.Generation)
				want, stored := model[p]
				if p.Generation != generation {
					stored = false
				}
				if ok != stored {
					t.Fatalf("lookup hit=%v, stored=%v for %+v", ok, stored, p)
				}
				if ok {
					if got := string(lease.Body()); got != want {
						t.Fatalf("lookup returned %q, want %q: another key's response leaked", got, want)
					}
					lease.Release()
				}
			}
		}
	})
}

// TestPurgePreventsLatePublishProperty: a capture that began before its app was
// purged can never be published, whatever else happens in between.
func TestPurgePreventsLatePublishProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		c := New(Options{MaxBytes: MaxCapacity})
		c.Sync(Settings{Generation: 1, MaxBytes: MaxCapacity, Apps: propApps})
		type capture struct {
			builder *Builder
			key     Key
			app     string
			body    string
			purged  bool
		}
		var open []*capture
		steps := rapid.IntRange(1, 40).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			switch rapid.IntRange(0, 2).Draw(t, "op") {
			case 0:
				p := drawParts(t, 1)
				k := NewKey(p)
				body := fmt.Sprintf("capture-%d", i)
				b := c.Begin(k, 1, KindJSON, "application/json")
				if b == nil || !b.Append([]byte(body)) {
					t.Fatal("begin failed with an unlimited budget")
				}
				open = append(open, &capture{builder: b, key: k, app: p.App, body: body})
			case 1:
				apps := rapid.SliceOfDistinct(rapid.SampledFrom(propApps), rapid.ID[string]).Draw(t, "purge")
				c.PurgeApps(apps)
				for _, cp := range open {
					for _, app := range apps {
						if cp.app == app {
							cp.purged = true
						}
					}
				}
			case 2:
				if len(open) == 0 {
					continue
				}
				idx := rapid.IntRange(0, len(open)-1).Draw(t, "publish")
				cp := open[idx]
				open = append(open[:idx], open[idx+1:]...)
				published := cp.builder.Publish(time.Minute)
				if published == cp.purged {
					t.Fatalf("publish=%v after purged=%v", published, cp.purged)
				}
				// Another capture of the same key may have been published; only
				// the purged capture's own body must never be visible.
				lease, hit := c.Lookup(cp.key, 1)
				if hit && cp.purged && string(lease.Body()) == cp.body {
					t.Fatal("a purged capture is visible")
				}
				if published && (!hit || string(lease.Body()) != cp.body) {
					t.Fatal("a published capture is not the visible entry of its key")
				}
				lease.Release()
			}
		}
		for _, cp := range open {
			cp.builder.Abort()
		}
		if s := c.Stats(); s.Builders != 0 {
			t.Fatalf("builders left open: %+v", s)
		}
	})
}

// TestCapacityProperty: charged bytes never exceed the budget, whatever mix of
// captures, leases, releases and purges happens, and drop to zero once nothing
// is held.
func TestCapacityProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		max := rapid.Int64Range(entryOverhead+64, 8*1024).Draw(t, "max")
		c := New(Options{MaxBytes: max})
		c.Sync(Settings{Generation: 1, MaxBytes: max, Apps: propApps})
		var leases []*Lease
		steps := rapid.IntRange(1, 80).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			switch rapid.IntRange(0, 4).Draw(t, "op") {
			case 0, 1:
				p := drawParts(t, 1)
				size := rapid.IntRange(1, int(max)).Draw(t, "size")
				b := c.Begin(NewKey(p), 1, KindSSE, "text/event-stream")
				for n := 0; n < rapid.IntRange(1, 3).Draw(t, "events"); n++ {
					b.Append(make([]byte, size/3+1))
				}
				b.Publish(time.Minute)
			case 2:
				p := drawParts(t, 1)
				if lease, ok := c.Lookup(NewKey(p), 1); ok {
					leases = append(leases, lease)
				}
			case 3:
				if len(leases) > 0 {
					idx := rapid.IntRange(0, len(leases)-1).Draw(t, "release")
					leases[idx].Release()
					leases[idx].Release()
					leases = append(leases[:idx], leases[idx+1:]...)
				}
			case 4:
				c.PurgeApps([]string{rapid.SampledFrom(propApps).Draw(t, "purge")})
			}
			s := c.Stats()
			if s.UsedBytes < 0 || s.UsedBytes > s.MaxBytes {
				t.Fatalf("used %d bytes of %d", s.UsedBytes, s.MaxBytes)
			}
			if s.Leases != len(leases) {
				t.Fatalf("leases %d, held %d", s.Leases, len(leases))
			}
		}
		for _, l := range leases {
			l.Release()
		}
		c.PurgeApps(propApps)
		if s := c.Stats(); s.UsedBytes != 0 || s.Entries != 0 || s.Leases != 0 {
			t.Fatalf("memory left after everything was released: %+v", s)
		}
	})
}
