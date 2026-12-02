package integration

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/JoaoVictorVM/comporta/internal/config"
	"github.com/JoaoVictorVM/comporta/internal/fakeprovider"
	"github.com/JoaoVictorVM/comporta/internal/server"
	"github.com/JoaoVictorVM/comporta/internal/telemetry"
	"github.com/JoaoVictorVM/comporta/internal/testkit"
)

// verifyNoLeaks compares the goroutines alive now with the ones alive when the
// test began. Only that snapshot is ignored: there is no global allowlist, so
// every goroutine a component starts must end when it stops.
func verifyNoLeaks(t *testing.T, before goleak.Option) {
	t.Helper()
	// Idle keep-alive connections of the test client are the client's, not the
	// gateway's.
	http.DefaultClient.CloseIdleConnections()
	if err := goleak.Find(before); err != nil {
		t.Fatal(err)
	}
}

// TestGatewayLifecycleHasNoLeaks starts the gateway with every asynchronous
// component that serve runs (metering, limits, loop guard, cache maintenance,
// telemetry and the alert worker), serves traffic and shuts it down.
func TestGatewayLifecycleHasNoLeaks(t *testing.T) {
	before := goleak.IgnoreCurrent()
	t.Run("serve", func(t *testing.T) {
		gw := startConfiguredGateway(t, fakeprovider.Options{}, gatewayOptions{
			metered: true, loop: true, sensitive: true, cache: true, alerts: true,
			telemetry: &telemetry.Options{},
		})
		key := gw.createKey("bot").Key.Reveal()
		for range 3 {
			if response, body := gw.call("/v1/chat/completions", key, testkit.OpenAIBody()); response.StatusCode != http.StatusOK {
				t.Fatalf("status %d: %s", response.StatusCode, body)
			}
		}
	})
	verifyNoLeaks(t, before)
}

// TestReloadDoesNotLeak reloads the configuration repeatedly while the gateway
// runs: each generation's watchers and workers must not pile up.
func TestReloadDoesNotLeak(t *testing.T) {
	before := goleak.IgnoreCurrent()
	t.Run("reload", func(t *testing.T) {
		gw := startConfiguredGateway(t, fakeprovider.Options{}, gatewayOptions{metered: true, cache: true, telemetry: &telemetry.Options{}})
		key := gw.createKey("bot").Key.Reveal()
		zones := []string{"timezone: UTC\n", "timezone: America/Sao_Paulo\n"}
		for i := range 6 {
			gw.reload(func(text string) string { return strings.Replace(text, zones[i%2], zones[(i+1)%2], 1) })
			if response, body := gw.call("/v1/chat/completions", key, testkit.OpenAIBody()); response.StatusCode != http.StatusOK {
				t.Fatalf("reload %d: status %d: %s", i, response.StatusCode, body)
			}
		}
	})
	verifyNoLeaks(t, before)
}

// TestWorkersStopAfterFailure makes one worker fail while the others run: the
// runtime must return the failure and every other worker and listener must end.
func TestWorkersStopAfterFailure(t *testing.T) {
	before := goleak.IgnoreCurrent()
	t.Setenv("COMPORTA_INTEGRATION_KEY", providerSecret)
	dir := t.TempDir()
	path := filepath.Join(dir, "comporta.yaml")
	if err := os.WriteFile(path, []byte(configText("http://127.0.0.1:9", freePort(t), freePort(t), "")), 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := config.NewManager(config.ManagerOptions{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("worker failed")
	stopped := make(chan struct{})
	workers := []server.Worker{
		manager.Run,
		func(ctx context.Context) error {
			<-ctx.Done()
			close(stopped)
			return nil
		},
		func(context.Context) error {
			time.Sleep(50 * time.Millisecond)
			return failure
		},
	}
	runtime, err := server.Open(context.Background(), server.Options{
		Source: manager, Proxy: http.NotFoundHandler(), Admin: http.NotFoundHandler(),
		Workers: workers, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runtime.Run(context.Background()) }()
	select {
	case err := <-done:
		if !errors.Is(err, failure) {
			t.Fatalf("runtime returned %v, want the worker failure", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the runtime kept running after a worker failed")
	}
	select {
	case <-stopped:
	default:
		t.Fatal("a healthy worker was not stopped")
	}
	verifyNoLeaks(t, before)
}
