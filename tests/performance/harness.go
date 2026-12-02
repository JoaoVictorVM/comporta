// Package performance measures the latency the gateway adds. It starts the
// fake provider and a real comporta serve process on loopback ports, with
// durable metering on a temporary data directory, runs the same k6 scenario
// straight at the provider and through the gateway, and builds the report the
// quality gate reads. No real provider and no real credential is involved.
package performance

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/qualitygate"
)

// Options configures one measurement.
type Options struct {
	Binary   string // comporta binary
	K6       string // k6 binary
	Script   string // tests/performance/gateway.js
	Dir      string // temporary working directory
	Rate     float64
	Warmup   time.Duration
	Duration time.Duration
	Commit   string
}

// Payload is the request body of every iteration: a short chat completion,
// without streaming or with streaming depending on the mode.
func Payload(stream bool) string {
	return fmt.Sprintf(`{"model":"fake-gpt","max_tokens":64,"stream":%t,"messages":[{"role":"system","content":"You are a helpful assistant for an internal support tool."},{"role":"user","content":"Summarize the status of ticket 4821 in two sentences for the weekly report."}]}`, stream)
}

// Config is the gateway configuration: one app with limits far above the
// load, so every request runs the full admission and metering path without
// being refused.
func Config(dataDir string, providerPort, proxyPort, adminPort int) string {
	return fmt.Sprintf(`timezone: UTC
data_dir: %q
providers:
  openai:
    api_format: openai
    base_url: http://127.0.0.1:%d/v1
    api_key: ${COMPORTA_LOAD_PROVIDER_KEY}
    models: [fake-gpt]
pricing:
  fake-gpt: {input: 2, output: 6, cache_write: 2.5, cache_read: 0.2}
apps:
  load:
    allowed_models: [fake-gpt]
    limits: {requests_per_minute: 1000000, tokens_per_minute: 1000000000, max_concurrent: 10000}
    budget: {usd_per_day: 1000000}
listeners:
  proxy: {port: %d}
  admin: {port: %d}
`, filepath.ToSlash(dataDir), providerPort, proxyPort, adminPort)
}

// FreePort returns a loopback port that was free a moment ago.
func FreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Process is a child process stopped together with its output reader.
type Process struct {
	cmd    *exec.Cmd
	done   chan struct{}
	output *lockedBuffer
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() < 64*1024 {
		b.buf.Write(p)
	}
	return len(p), nil
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func start(name string, args []string, env []string) (*Process, error) {
	cmd := exec.Command(name, args...) // #nosec G204 -- the harness runs the comporta binary it built and the pinned k6, with fixed arguments
	cmd.Env = append(os.Environ(), env...)
	out := &lockedBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &Process{cmd: cmd, done: make(chan struct{}), output: out}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

// Stop ends the process and waits for it, killing it after a grace period.
func (p *Process) Stop() error {
	if p == nil {
		return nil
	}
	select {
	case <-p.done:
		return nil
	default:
	}
	if err := p.cmd.Process.Signal(os.Interrupt); err != nil {
		_ = p.cmd.Process.Kill()
	}
	select {
	case <-p.done:
		return nil
	case <-time.After(15 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
		return errors.New("process did not stop within 15s and was killed")
	}
}

// Exited reports whether the process has ended.
func (p *Process) Exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// Output returns the first 64 KiB the process wrote, for diagnostics.
func (p *Process) Output() string { return p.output.String() }

func waitHTTP(ctx context.Context, url string, p *Process) error {
	client := &http.Client{Timeout: time.Second}
	for {
		res, err := client.Get(url)
		if err == nil {
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
			return nil
		}
		if p.Exited() {
			return fmt.Errorf("process exited before %s answered: %s", url, p.Output())
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s did not answer: %w", url, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Stack is the fake provider and the gateway in front of it.
type Stack struct {
	Provider    *Process
	Gateway     *Process
	ProviderURL string
	GatewayURL  string
	Key         string
}

var keyPattern = regexp.MustCompile(`cmp_[0-9A-Za-z]{43}`)

// StartStack starts the fake provider and the gateway, creates an app key and
// waits until both answer.
func StartStack(ctx context.Context, binary, dir string) (*Stack, error) {
	ports := make([]int, 3)
	seen := map[int]bool{}
	for i := range ports {
		for {
			p, err := FreePort()
			if err != nil {
				return nil, err
			}
			if !seen[p] {
				seen[p], ports[i] = true, p
				break
			}
		}
	}
	provider, proxy, admin := ports[0], ports[1], ports[2]
	s := &Stack{ProviderURL: fmt.Sprintf("http://127.0.0.1:%d", provider), GatewayURL: fmt.Sprintf("http://127.0.0.1:%d", proxy)}
	var err error
	s.Provider, err = start(binary, []string{"fake-provider", "--port", fmt.Sprint(provider), "--bind", "127.0.0.1"}, nil)
	if err != nil {
		return nil, err
	}
	if err := waitHTTP(ctx, s.ProviderURL+"/v1/models", s.Provider); err != nil {
		_ = s.Stop()
		return nil, err
	}
	config := filepath.Join(dir, "comporta.yaml")
	if err := os.WriteFile(config, []byte(Config(filepath.Join(dir, "data"), provider, proxy, admin)), 0o600); err != nil {
		_ = s.Stop()
		return nil, err
	}
	env := []string{"COMPORTA_LOAD_PROVIDER_KEY=synthetic-load-provider-key"}
	out, err := exec.CommandContext(ctx, binary, "keys", "create", "load", "--config", config).CombinedOutput() // #nosec G204 -- the harness runs the comporta binary it built and the pinned k6, with fixed arguments
	if err != nil {
		_ = s.Stop()
		return nil, fmt.Errorf("keys create: %v: %s", err, out)
	}
	s.Key = keyPattern.FindString(string(out))
	if s.Key == "" {
		_ = s.Stop()
		return nil, errors.New("keys create printed no key")
	}
	s.Gateway, err = start(binary, []string{"serve", "--config", config}, env)
	if err != nil {
		_ = s.Stop()
		return nil, err
	}
	if err := waitHTTP(ctx, fmt.Sprintf("http://127.0.0.1:%d/healthz", admin), s.Gateway); err != nil {
		_ = s.Stop()
		return nil, err
	}
	return s, nil
}

// Stop ends both processes.
func (s *Stack) Stop() error {
	return errors.Join(s.Gateway.Stop(), s.Provider.Stop())
}

// summary is what gateway.js writes through handleSummary.
type summary struct {
	Requests          *float64 `json:"requests"`
	Failed            *float64 `json:"failed"`
	DroppedIterations *float64 `json:"dropped_iterations"`
	P50DurationMS     *float64 `json:"p50_duration_ms"`
	P95DurationMS     *float64 `json:"p95_duration_ms"`
	P95WaitingMS      *float64 `json:"p95_waiting_ms"`
}

// ParseSummary turns the k6 summary of one run into metrics. expected is the
// number of iterations the measured phase must complete.
func ParseSummary(r io.Reader, expected int64) (*qualitygate.LoadMetrics, error) {
	var s summary
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("k6 summary: %w", err)
	}
	if s.Requests == nil || s.Failed == nil || s.DroppedIterations == nil {
		return nil, errors.New("k6 summary misses counters")
	}
	return &qualitygate.LoadMetrics{
		Requests: int64(*s.Requests), Expected: expected, Failed: int64(*s.Failed), DroppedIterations: int64(*s.DroppedIterations),
		P50DurationMS: s.P50DurationMS, P95DurationMS: s.P95DurationMS, P95WaitingMS: s.P95WaitingMS,
	}, nil
}

// RunK6 runs the scenario once against target and returns its metrics.
func RunK6(ctx context.Context, o Options, mode, target, key string) (*qualitygate.LoadMetrics, error) {
	payload := filepath.Join(o.Dir, mode+"-payload.json")
	if err := os.WriteFile(payload, []byte(Payload(mode == "stream")), 0o600); err != nil {
		return nil, err
	}
	out := filepath.Join(o.Dir, fmt.Sprintf("%s-%d.json", mode, time.Now().UnixNano()))
	cmd := exec.CommandContext(ctx, o.K6, "run", "--quiet", "--no-usage-report", o.Script) // #nosec G204 -- the harness runs the comporta binary it built and the pinned k6, with fixed arguments
	cmd.Env = append(os.Environ(),
		"TARGET="+target, "API_KEY="+key, "MODE="+mode, "PAYLOAD="+payload, "SUMMARY="+out,
		fmt.Sprintf("RATE=%g", o.Rate), "WARMUP="+o.Warmup.String(), "DURATION="+o.Duration.String())
	if output, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("k6 %s %s: %v: %s", mode, target, err, tail(string(output), 2000))
	}
	f, err := os.Open(out) // #nosec G304 -- the summary k6 wrote in the harness directory
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseSummary(f, int64(o.Rate*o.Duration.Seconds()))
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// Measure runs json and stream, each straight at the provider and through the
// gateway, and stops every process before returning.
func Measure(ctx context.Context, o Options) (rep *qualitygate.LoadReport, err error) {
	stack, err := StartStack(ctx, o.Binary, o.Dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if stopErr := stack.Stop(); err == nil {
			err = stopErr
		}
	}()
	env, err := Environment(ctx, o.K6)
	if err != nil {
		return nil, err
	}
	rep = &qualitygate.LoadReport{
		SchemaVersion: qualitygate.SchemaVersion, Commit: o.Commit, Tool: "k6", Environment: env,
		RatePerSecond: o.Rate, DurationSeconds: o.Duration.Seconds(), PayloadBytes: int64(len(Payload(false))),
		Scenarios: map[string]qualitygate.LoadScenario{},
	}
	for _, mode := range []string{"json", "stream"} {
		direct, err := RunK6(ctx, o, mode, stack.ProviderURL, "")
		if err != nil {
			return nil, err
		}
		gateway, err := RunK6(ctx, o, mode, stack.GatewayURL, stack.Key)
		if err != nil {
			return nil, err
		}
		if stack.Gateway.Exited() || stack.Provider.Exited() {
			return nil, fmt.Errorf("a process died during the %s run: %s", mode, stack.Gateway.Output())
		}
		rep.Scenarios[mode] = qualitygate.LoadScenario{Direct: direct, Gateway: gateway}
	}
	return rep, nil
}

// Environment records where the measurement ran.
func Environment(ctx context.Context, k6 string) (qualitygate.LoadEnvironment, error) {
	env := qualitygate.LoadEnvironment{
		Go: runtime.Version(), OS: runtime.GOOS + "/" + runtime.GOARCH,
		Runner: os.Getenv("RUNNER_NAME"), Config: "one app, durable SQLite metering, limits above the load, detection at its default",
	}
	if env.Runner == "" {
		env.Runner = "local"
	}
	if image := os.Getenv("ImageOS"); image != "" {
		env.Runner += " (" + image + " " + os.Getenv("ImageVersion") + ")"
	}
	if data, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		env.Kernel = strings.TrimSpace(string(data))
	}
	env.CPU = fmt.Sprintf("%d logical CPUs", runtime.NumCPU())
	if f, err := os.Open("/proc/cpuinfo"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if name, ok := strings.CutPrefix(sc.Text(), "model name"); ok {
				env.CPU = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), ":")) + ", " + env.CPU
				break
			}
		}
		f.Close()
	}
	if k6 != "" {
		out, err := exec.CommandContext(ctx, k6, "version").Output()
		if err != nil {
			return env, fmt.Errorf("k6 version: %w", err)
		}
		env.K6 = strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	}
	return env, nil
}
