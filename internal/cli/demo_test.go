package cli

import (
	"bytes"
	"context"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/demo"
)

func TestDemoRejectsArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Execute(context.Background(), []string{"demo", "extra"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if stdout.Len() != 0 || strings.Contains(stderr.String(), "token") {
		t.Fatalf("stdout %q stderr %q", stdout.String(), stderr.String())
	}
}

func TestDemoRejectsExplicitConfig(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Execute(context.Background(), []string{"--config", "comporta.yaml", "demo"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(stderr.String(), "demo always uses a temporary configuration") || stdout.Len() != 0 {
		t.Fatalf("stdout %q stderr %q", stdout.String(), stderr.String())
	}
}

type demoRun struct {
	code           int
	stdout, stderr string
	dir            string
	proxy, admin   int
	tokenAtReady   bool
}

// runQuickDemo runs the real command on free ports with the short schedule,
// and stops it, as Ctrl+C would, once stop reports true for the output.
func runQuickDemo(t *testing.T, stop func(output string) bool) demoRun {
	t.Helper()
	run := demoRun{proxy: freePort(t), admin: freePort(t)}
	schedule := demo.QuickSchedule()
	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- RunDemo(ctx, stdout, stderr, demo.Options{
			ProxyPort: run.proxy, AdminPort: run.admin, Schedule: &schedule, TempRoot: t.TempDir(),
			OnTempDir: func(path string) { run.dir = path },
		})
	}()
	deadline := time.After(60 * time.Second)
	for !stop(stdout.String()) {
		select {
		case code := <-done:
			t.Fatalf("the demo ended with %d before the expected output: %q %q", code, stdout.String(), stderr.String())
		case <-deadline:
			t.Fatalf("output so far: %q, errors: %q", stdout.String(), stderr.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
	// Both listeners answer while the demo runs.
	for _, port := range []int{run.proxy, run.admin} {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
		if err != nil {
			t.Fatalf("port %d is not served: %v", port, err)
		}
		_ = conn.Close()
	}
	cancel()
	select {
	case run.code = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the demo did not stop")
	}
	run.stdout, run.stderr = stdout.String(), stderr.String()
	return run
}

var (
	completedOnce sync.Once
	completed     demoRun
)

func completedDemo(t *testing.T) demoRun {
	t.Helper()
	completedOnce.Do(func() {
		completed = runQuickDemo(t, func(output string) bool { return strings.Contains(output, string(demo.MilestoneComplete)) })
	})
	if completed.stdout == "" {
		t.Fatal("the shared demo run failed")
	}
	return completed
}

var readyLine = regexp.MustCompile(`^Demo running\. Open http://localhost:(\d+) \(token: ([0-9a-f]{64})\)\. Simulation: 2 minutes\. Ctrl\+C to stop\.$`)

func TestDemoPrintsTokenOnlyAfterReady(t *testing.T) {
	run := completedDemo(t)
	lines := strings.Split(strings.TrimSpace(run.stdout), "\n")
	match := readyLine.FindStringSubmatch(lines[0])
	if match == nil || match[1] != strconv.Itoa(run.admin) {
		t.Fatalf("first line %q", lines[0])
	}
	if strings.Count(run.stdout, match[2]) != 1 || strings.Contains(run.stderr, match[2]) {
		t.Fatal("the token appears more than once")
	}
}

func TestDemoCtrlCExitsZero(t *testing.T) {
	t.Run("after the script", func(t *testing.T) {
		run := completedDemo(t)
		if run.code != 0 {
			t.Fatalf("exit %d, stderr %q", run.code, run.stderr)
		}
		assertStopped(t, run)
	})
	t.Run("during the simulation", func(t *testing.T) {
		run := runQuickDemo(t, func(output string) bool { return strings.Contains(output, string(demo.MilestoneSteady)) })
		if run.code != 0 {
			t.Fatalf("exit %d, stderr %q", run.code, run.stderr)
		}
		if strings.Contains(run.stdout, string(demo.MilestoneComplete)) {
			t.Fatal("the script completed after Ctrl+C")
		}
		assertStopped(t, run)
	})
}

// assertStopped checks that nothing outlives the command: the directory is
// removed and both ports are free again.
func assertStopped(t *testing.T, run demoRun) {
	t.Helper()
	if _, err := os.Stat(run.dir); !os.IsNotExist(err) {
		t.Fatalf("temporary directory left behind: %v", err)
	}
	for _, port := range []int{run.proxy, run.admin} {
		listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			t.Fatalf("port %d still in use: %v", port, err)
		}
		_ = listener.Close()
	}
}

func TestDemoPortCollisionExitsOne(t *testing.T) {
	for _, which := range []string{"proxy", "admin"} {
		t.Run(which, func(t *testing.T) {
			proxy, admin := freePort(t), freePort(t)
			busy := proxy
			if which == "admin" {
				busy = admin
			}
			holder, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(busy)))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = holder.Close() }()
			var dir string
			var stdout, stderr bytes.Buffer
			code := RunDemo(context.Background(), &stdout, &stderr, demo.Options{
				ProxyPort: proxy, AdminPort: admin, TempRoot: t.TempDir(), OnTempDir: func(path string) { dir = path },
			})
			want := "could not start demo: " + which + " port " + strconv.Itoa(busy) + " is already in use"
			if code != 1 || !strings.Contains(stderr.String(), want) || stdout.Len() != 0 {
				t.Fatalf("exit %d stdout %q stderr %q", code, stdout.String(), stderr.String())
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("temporary directory left behind: %v", err)
			}
			if which == "admin" {
				listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(proxy)))
				if err != nil {
					t.Fatal("the proxy listener stayed open")
				}
				_ = listener.Close()
			}
		})
	}
}

func TestDemoOutputHasStableVocabulary(t *testing.T) {
	run := completedDemo(t)
	lines := strings.Split(strings.TrimSpace(run.stdout), "\n")
	var want []string
	for _, m := range demo.Milestones() {
		want = append(want, "[demo] "+string(m))
	}
	if strings.Join(lines[1:], "\n") != strings.Join(want, "\n") {
		t.Fatalf("milestones:\n%s", strings.Join(lines[1:], "\n"))
	}
	for _, forbidden := range []string{"demo-user-", "cmp_", run.dir, "127.0.0.1", "request_id", "comporta-demo-"} {
		if strings.Contains(run.stdout, forbidden) {
			t.Fatalf("stdout shows %q", forbidden)
		}
	}
	for _, forbidden := range []string{"demo-user-", run.dir, "comporta-demo-"} {
		if strings.Contains(run.stderr, forbidden) {
			t.Fatalf("stderr shows %q: %s", forbidden, run.stderr)
		}
	}
}
