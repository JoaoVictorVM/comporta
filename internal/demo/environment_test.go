package demo

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/keys"
)

func TestStartupIsAtomic(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		var out bytes.Buffer
		err := Run(context.Background(), Options{
			Stdout: &out, TempRoot: t.TempDir(),
			Runtime: func(_ context.Context, gateway Gateway) error {
				if out.Len() != 0 {
					t.Fatal("output before the gateway is ready")
				}
				text, err := os.ReadFile(gateway.ConfigPath)
				if err != nil {
					t.Fatal(err)
				}
				listed, err := keys.NewStore(filepath.Join(filepath.Dir(filepath.Dir(gateway.ConfigPath)), dataDirName)).List()
				if err != nil || len(listed) != len(Apps()) {
					t.Fatalf("%d keys, %v", len(listed), err)
				}
				if strings.Contains(string(text), "cmp_") {
					t.Fatal("the configuration holds a key")
				}
				gateway.Ready(strings.Repeat("ab", 32))
				return nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		want := "Demo running. Open http://localhost:8081 (token: " + strings.Repeat("ab", 32) + "). Simulation: 2 minutes. Ctrl+C to stop.\n"
		if out.String() != want {
			t.Fatalf("output %q", out.String())
		}
	})
	t.Run("failure before ready", func(t *testing.T) {
		var out bytes.Buffer
		failure := errors.New("could not start demo: proxy port 8080 is already in use")
		err := Run(context.Background(), Options{
			Stdout: &out, TempRoot: t.TempDir(),
			Runtime: func(context.Context, Gateway) error { return failure },
		})
		if !errors.Is(err, failure) || out.Len() != 0 {
			t.Fatalf("got %v and output %q", err, out.String())
		}
	})
}

func TestPartialStartupCleansResources(t *testing.T) {
	t.Run("no temporary directory", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "not-a-directory")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		called := false
		err := Run(context.Background(), Options{Stdout: &bytes.Buffer{}, TempRoot: file, Runtime: func(context.Context, Gateway) error {
			called = true
			return nil
		}})
		if !errors.Is(err, errTempDir) || called {
			t.Fatalf("got %v, runtime called %v", err, called)
		}
	})
	t.Run("runtime failure", func(t *testing.T) {
		var dir string
		var fake net.Addr
		root := t.TempDir()
		err := Run(context.Background(), Options{
			Stdout: &bytes.Buffer{}, TempRoot: root,
			OnTempDir:  func(path string) { dir = path },
			OnFakeAddr: func(addr net.Addr) { fake = addr },
			Runtime:    func(context.Context, Gateway) error { return errors.New("worker failed") },
		})
		if err == nil {
			t.Fatal("the failure was lost")
		}
		if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
			t.Fatalf("directory left behind: %v", statErr)
		}
		if conn, dialErr := net.DialTimeout("tcp", fake.String(), time.Second); dialErr == nil {
			_ = conn.Close()
			t.Fatal("the fake provider still listens")
		}
	})
}

func TestSimulationCompletesButRuntimeStaysUp(t *testing.T) {
	gateway := newScriptedGateway(t)
	proxy := httptest.NewServer(gateway)
	t.Cleanup(proxy.Close)
	port := proxy.Listener.Addr().(*net.TCPAddr).Port
	gateway.keys = nil
	out := &syncBuffer{}
	err := Run(context.Background(), Options{
		Stdout: out, TempRoot: t.TempDir(), ProxyPort: port, Clock: newFakeClock(),
		OnFakeAddr: func(addr net.Addr) { gateway.fakeURL = "http://" + addr.String() },
		Runtime: func(ctx context.Context, g Gateway) error {
			checkKeys(t, filepath.Join(filepath.Dir(filepath.Dir(g.ConfigPath)), dataDirName))
			run, stop := context.WithCancel(ctx)
			defer stop()
			var group sync.WaitGroup
			errs := make(chan error, 2)
			for _, worker := range g.Workers(gateway) {
				group.Go(func() { errs <- worker(run) })
			}
			deadline := time.Now().Add(10 * time.Second)
			for !strings.Contains(out.String(), string(MilestoneComplete)) {
				if time.Now().After(deadline) {
					t.Fatalf("no completion; output %q", out.String())
				}
				select {
				case err := <-errs:
					t.Fatalf("a worker ended during the script: %v", err)
				case <-time.After(10 * time.Millisecond):
				}
			}
			select {
			case err := <-errs:
				t.Fatalf("a worker ended after the script: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			stop()
			group.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatal(err)
				}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
}

// checkKeys sees one key per app. Their values cannot be read back, since
// the store keeps digests only, so the scripted gateway accepts any key here.
func checkKeys(t *testing.T, dir string) {
	t.Helper()
	listed, err := keys.NewStore(dir).List()
	if err != nil || len(listed) != len(Apps()) {
		t.Fatalf("%d keys, %v", len(listed), err)
	}
}

func TestCleanupRemovesTemporaryDirectory(t *testing.T) {
	root := t.TempDir()
	var dir string
	err := Run(context.Background(), Options{
		Stdout: &bytes.Buffer{}, TempRoot: root, OnTempDir: func(path string) { dir = path },
		Runtime: func(context.Context, Gateway) error {
			if _, err := os.Stat(dir); err != nil {
				t.Fatal(err)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("directory left behind: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("root holds %d entries, %v", len(entries), err)
	}

	env, err := prepare(context.Background(), Options{TempRoot: root, ProxyPort: 1, AdminPort: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.cleanup(); err != nil {
		t.Fatal(err)
	}
	if err := env.cleanup(); err != nil {
		t.Fatalf("a second cleanup failed: %v", err)
	}
	if len(env.keys) != 0 {
		t.Fatal("keys kept in memory after cleanup")
	}
}

func TestFakeProviderIsLoopbackAndEphemeral(t *testing.T) {
	var fake net.Addr
	err := Run(context.Background(), Options{
		Stdout: &bytes.Buffer{}, TempRoot: t.TempDir(), OnFakeAddr: func(addr net.Addr) { fake = addr },
		Runtime: func(_ context.Context, g Gateway) error {
			text, err := os.ReadFile(g.ConfigPath)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(text), "http://"+fake.String()) {
				t.Fatal("the providers do not point to the fake")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tcp := fake.(*net.TCPAddr)
	if !tcp.IP.IsLoopback() || tcp.Port == 0 || tcp.Port == 9090 || tcp.Port == DefaultProxyPort || tcp.Port == DefaultAdminPort {
		t.Fatalf("fake provider at %s", fake)
	}
	if conn, err := net.DialTimeout("tcp", fake.String(), time.Second); err == nil {
		_ = conn.Close()
		t.Fatal("the fake provider outlived the demo")
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
