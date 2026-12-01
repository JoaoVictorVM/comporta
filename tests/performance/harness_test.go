package performance

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/qualitygate"
)

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "comporta-perf-bin")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binary = filepath.Join(dir, "comporta")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	build := exec.Command("go", "build", "-o", binary, "../../cmd/comporta")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build: %v: %s\n", err, out)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func post(t *testing.T, url, key, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(data)
}

func TestHarnessMeasuresDirectAndGateway(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	stack, err := StartStack(ctx, binary, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stack.Stop() }()
	for _, stream := range []bool{false, true} {
		direct, directBody := post(t, stack.ProviderURL, "", Payload(stream))
		gateway, gatewayBody := post(t, stack.GatewayURL, stack.Key, Payload(stream))
		if direct != 200 || gateway != 200 {
			t.Fatalf("stream=%v: direct %d %s, gateway %d %s", stream, direct, directBody, gateway, gatewayBody)
		}
		if stream != strings.Contains(gatewayBody, "data: ") {
			t.Fatalf("stream=%v: the gateway answered %q", stream, gatewayBody)
		}
	}
	if status, _ := post(t, stack.GatewayURL, "", Payload(false)); status != http.StatusUnauthorized {
		t.Fatalf("a request without key got %d: the gateway path is not the authenticated one", status)
	}

	// The k6 summary becomes the report the gate reads.
	summary := `{"requests":60000,"failed":0,"dropped_iterations":0,"p50_duration_ms":1.2,"p95_duration_ms":2.5,"p95_waiting_ms":2.4}`
	m, err := ParseSummary(strings.NewReader(summary), 60000)
	if err != nil {
		t.Fatal(err)
	}
	report := &qualitygate.LoadReport{
		SchemaVersion: 1, Commit: "x", Tool: "k6", RatePerSecond: 200, DurationSeconds: 300, PayloadBytes: int64(len(Payload(false))),
		Environment: qualitygate.LoadEnvironment{Go: "go", K6: "k6", OS: "linux", Runner: "r"},
		Scenarios:   map[string]qualitygate.LoadScenario{"json": {Direct: m, Gateway: m}, "stream": {Direct: m, Gateway: m}},
	}
	if res := qualitygate.CheckLoad(report); !res.Passed {
		t.Fatalf("report from the summary failed: %v", res.Failures)
	}
	for _, bad := range []string{`{"requests":1}`, `{"requests":1,"failed":0,"dropped_iterations":0,"extra":1}`, `not json`} {
		if _, err := ParseSummary(strings.NewReader(bad), 1); err == nil {
			t.Fatalf("summary %s accepted", bad)
		}
	}
}

func TestHarnessCleansProcesses(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	stack, err := StartStack(ctx, binary, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := stack.Stop(); err != nil {
		t.Fatal(err)
	}
	if !stack.Gateway.Exited() || !stack.Provider.Exited() {
		t.Fatal("a process is still running after Stop")
	}
	for _, url := range []string{stack.GatewayURL, stack.ProviderURL} {
		port, _ := strconv.Atoi(url[strings.LastIndex(url, ":")+1:])
		var l net.Listener
		deadline := time.Now().Add(5 * time.Second)
		for {
			l, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err == nil || time.Now().After(deadline) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("port %d still held after Stop: %v", port, err)
		}
		l.Close()
	}
	if err := stack.Stop(); err != nil {
		t.Fatalf("a second Stop failed: %v", err)
	}
}

func TestReportContainsEnvironment(t *testing.T) {
	env, err := Environment(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if env.Go != runtime.Version() || env.OS == "" || env.Runner == "" || env.CPU == "" || env.Config == "" {
		t.Fatalf("environment = %+v", env)
	}
	if runtime.GOOS == "linux" && env.Kernel == "" {
		t.Fatal("the kernel is missing on Linux")
	}
	if _, err := Environment(context.Background(), filepath.Join(t.TempDir(), "no-k6")); err == nil {
		t.Fatal("a missing k6 binary was not reported")
	}
}

// TestLoadScenario runs the full measurement in CI. It needs k6 and runs only
// when COMPORTA_LOAD_REPORT names the report file to write.
func TestLoadScenario(t *testing.T) {
	out := os.Getenv("COMPORTA_LOAD_REPORT")
	if out == "" {
		t.Skip("COMPORTA_LOAD_REPORT is not set")
	}
	k6 := os.Getenv("K6")
	if k6 == "" {
		k6 = "k6"
	}
	duration, warmup := 5*time.Minute, 30*time.Second
	if v := os.Getenv("COMPORTA_LOAD_DURATION"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			t.Fatal(err)
		}
		duration = d
	}
	script, err := filepath.Abs("gateway.js")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*(duration+warmup)+5*time.Minute)
	defer cancel()
	rep, err := Measure(ctx, Options{
		Binary: binary, K6: k6, Script: script, Dir: t.TempDir(),
		Rate: 200, Warmup: warmup, Duration: duration, Commit: os.Getenv("GITHUB_SHA"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Commit == "" {
		rep.Commit = "local"
	}
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
