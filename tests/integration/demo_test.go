package integration

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/cli"
	"github.com/JoaoVictorVM/comporta/internal/demo"
)

// demoBuffer is written by the demo and read by the test at once.
type demoBuffer struct {
	mu   sync.Mutex
	data strings.Builder
}

func (b *demoBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(p)
}

func (b *demoBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

// dialRecorder sees every connection the simulator opens.
type dialRecorder struct {
	mu        sync.Mutex
	addresses []string
}

func (d *dialRecorder) dial(ctx context.Context, network, address string) (net.Conn, error) {
	d.mu.Lock()
	d.addresses = append(d.addresses, address)
	d.mu.Unlock()
	var dialer net.Dialer
	return dialer.DialContext(ctx, network, address)
}

func (d *dialRecorder) snapshot() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.addresses...)
}

// runningDemo is the real demo command on free ports.
type runningDemo struct {
	t       *testing.T
	stdout  *demoBuffer
	stderr  *demoBuffer
	dials   *dialRecorder
	admin   int
	token   string
	stop    func() int
	started time.Time
}

var demoTokenLine = regexp.MustCompile(`\(token: ([0-9a-f]{64})\)`)

func startDemo(t *testing.T, schedule demo.Schedule) *runningDemo {
	t.Helper()
	d := &runningDemo{t: t, stdout: &demoBuffer{}, stderr: &demoBuffer{}, dials: &dialRecorder{}, admin: freePort(t), started: time.Now()}
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, DialContext: d.dials.dial}}
	// The root is created before the stop below is registered, so cleanups
	// stop the demo before removing it.
	options := demo.Options{ProxyPort: freePort(t), AdminPort: d.admin, Schedule: &schedule, TempRoot: t.TempDir(), HTTPClient: client}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- cli.RunDemo(ctx, d.stdout, d.stderr, options) }()
	var once sync.Once
	code := 0
	d.stop = func() int {
		once.Do(func() {
			cancel()
			select {
			case code = <-done:
			case <-time.After(30 * time.Second):
				t.Error("the demo did not stop")
			}
		})
		return code
	}
	t.Cleanup(func() { d.stop() })
	d.waitFor(demo.MilestoneComplete, schedule.End+30*time.Second, done)
	match := demoTokenLine.FindStringSubmatch(d.stdout.String())
	if match == nil {
		t.Fatalf("no token in %q", d.stdout.String())
	}
	d.token = match[1]
	return d
}

func (d *runningDemo) waitFor(m demo.Milestone, limit time.Duration, done <-chan int) {
	d.t.Helper()
	deadline := time.After(limit)
	for !strings.Contains(d.stdout.String(), string(m)) {
		select {
		case code := <-done:
			d.t.Fatalf("the demo ended with %d: %q %q", code, d.stdout.String(), d.stderr.String())
		case <-deadline:
			d.t.Fatalf("%q not printed; output %q errors %q", m, d.stdout.String(), d.stderr.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (d *runningDemo) adminURL(path string) string {
	return "http://localhost:" + strconv.Itoa(d.admin) + path
}

func (d *runningDemo) login() *http.Cookie {
	d.t.Helper()
	request, _ := http.NewRequest(http.MethodPost, d.adminURL("/login"), strings.NewReader(url.Values{"token": {d.token}}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Origin", d.adminURL(""))
	response, err := panelNoRedirect.Do(request)
	if err != nil {
		d.t.Fatal(err)
	}
	_ = response.Body.Close()
	for _, c := range response.Cookies() {
		if c.Name == "comporta_admin_session" {
			return c
		}
	}
	d.t.Fatalf("the printed token opened no session: %d", response.StatusCode)
	return nil
}

func (d *runningDemo) page(cookie *http.Cookie, path string) (int, string) {
	d.t.Helper()
	return d.do(cookie, path, nil)
}

// filter posts a panel filter form, as the page does.
func (d *runningDemo) filter(cookie *http.Cookie, path string, form url.Values) (int, string) {
	d.t.Helper()
	return d.do(cookie, path, form)
}

func (d *runningDemo) do(cookie *http.Cookie, path string, form url.Values) (int, string) {
	d.t.Helper()
	method, body := http.MethodGet, io.Reader(nil)
	if form != nil {
		method, body = http.MethodPost, strings.NewReader(form.Encode())
	}
	request, _ := http.NewRequest(method, d.adminURL(path), body)
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", d.adminURL(""))
		request.Header.Set("HX-Request", "true")
	}
	request.AddCookie(cookie)
	response, err := panelNoRedirect.Do(request)
	if err != nil {
		d.t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	data, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(data)
}

func TestDemoPopulatesAllPanelScreens(t *testing.T) {
	d := startDemo(t, demo.QuickSchedule())
	cookie := d.login()
	for path, phrase := range map[string]string{
		"/":                        demo.AppSupport,
		"/apps":                    demo.AppBudget,
		"/apps/" + demo.AppSupport: "Policy on limit",
		"/users":                   "End user ID",
		"/requests":                demo.ModelPrimary,
		"/events":                  "loop_cut",
		"/providers":               "demo-openai",
		"/configuration":           demo.AppAgent,
	} {
		status, page := d.page(cookie, path)
		if status != http.StatusOK || !strings.Contains(page, phrase) {
			t.Fatalf("%s: %d without %q", path, status, phrase)
		}
		if strings.Contains(page, "No requests yet") {
			t.Fatalf("%s shows an empty state", path)
		}
	}
}

func TestDemoProducesUserBlockDowngradeLoopAndFallback(t *testing.T) {
	d := startDemo(t, demo.QuickSchedule())
	for _, m := range demo.Milestones() {
		if !strings.Contains(d.stdout.String(), "[demo] "+string(m)) {
			t.Fatalf("missing %q", m)
		}
	}
	cookie := d.login()
	for _, filter := range []struct{ app, outcome, phrase string }{
		{demo.AppSupport, "blocked", demo.ModelPrimary},
		{demo.AppBudget, "downgraded", demo.ModelEconomy},
		{demo.AppAgent, "loop_cut", demo.ModelAgent},
		{demo.AppSupport, "fallback", demo.ModelPrimary},
	} {
		status, page := d.filter(cookie, "/panel/requests/filter", url.Values{"app": {filter.app}, "outcome": {filter.outcome}})
		if status != http.StatusOK || !strings.Contains(page, filter.phrase) {
			t.Fatalf("%s %s: %d without %q", filter.app, filter.outcome, status, filter.phrase)
		}
	}
	for event, label := range map[string]string{"loop_cut": "Loop cut", "fallback": "Fallback"} {
		status, page := d.filter(cookie, "/panel/events/filter", url.Values{"type": {event}})
		if status != http.StatusOK || !strings.Contains(page, label) || strings.Contains(page, "No events") {
			t.Fatalf("event %s: %d", event, status)
		}
	}
}

func TestDemoMakesNoExternalConnection(t *testing.T) {
	for _, name := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY"} {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	d := startDemo(t, demo.QuickSchedule())
	dials := d.dials.snapshot()
	if len(dials) == 0 {
		t.Fatal("the recorder saw no connection")
	}
	for _, address := range dials {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			t.Fatal(err)
		}
		if addr, err := netip.ParseAddr(host); err != nil || !addr.IsLoopback() {
			t.Fatalf("connection to %s", address)
		}
	}
	// The gateway's own upstream connections go where the configuration
	// points, and every provider there is the loopback fake.
	status, page := d.page(d.login(), "/configuration")
	if status != http.StatusOK {
		t.Fatalf("configuration %d", status)
	}
	urls := regexp.MustCompile(`https?://[^\s"<&]+`).FindAllString(page, -1)
	providers := 0
	for _, found := range urls {
		parsed, err := url.Parse(found)
		if err != nil || parsed.Hostname() == "" {
			continue
		}
		if parsed.Hostname() == "127.0.0.1" {
			providers++
			continue
		}
		if addr, err := netip.ParseAddr(parsed.Hostname()); err != nil || !addr.IsLoopback() {
			if !strings.HasPrefix(found, "http://www.w3.org/") {
				t.Fatalf("configuration names %s", found)
			}
		}
	}
	if providers < 2 {
		t.Fatalf("%d provider URLs on loopback", providers)
	}
}

func TestDemoFreezesAfterScriptAndPanelRemainsAvailable(t *testing.T) {
	d := startDemo(t, demo.QuickSchedule())
	before := len(d.dials.snapshot())
	cookie := d.login()
	time.Sleep(time.Second)
	if after := len(d.dials.snapshot()); after != before {
		t.Fatalf("%d requests after the script ended", after-before)
	}
	for _, screen := range []string{"/", "/requests", "/providers"} {
		if status, _ := d.page(cookie, screen); status != http.StatusOK {
			t.Fatalf("%s answered %d after the script", screen, status)
		}
	}
	if code := d.stop(); code != 0 {
		t.Fatalf("Ctrl+C exited %d", code)
	}
	if conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(d.admin), time.Second); err == nil {
		_ = conn.Close()
		t.Fatal("the panel outlived the demo")
	}
}

// TestDemoRealScheduleWithin120Seconds runs the public two-minute script. It is
// long, so it runs only where COMPORTA_DEMO_REALTIME is set, as in Linux CI.
func TestDemoRealScheduleWithin120Seconds(t *testing.T) {
	if os.Getenv("COMPORTA_DEMO_REALTIME") == "" {
		t.Skip("set COMPORTA_DEMO_REALTIME=1 to run the 120-second script")
	}
	d := startDemo(t, demo.DefaultSchedule())
	if elapsed := time.Since(d.started); elapsed > 125*time.Second {
		t.Fatalf("the script took %s", elapsed)
	}
	cookie := d.login()
	for _, screen := range []string{"/", "/apps", "/users", "/requests", "/events", "/providers", "/configuration"} {
		if status, _ := d.page(cookie, screen); status != http.StatusOK {
			t.Fatalf("%s answered %d", screen, status)
		}
	}
}
