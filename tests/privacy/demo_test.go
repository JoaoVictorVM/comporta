package privacy

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/cli"
	"github.com/JoaoVictorVM/comporta/internal/demo"
)

type demoOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *demoOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *demoOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

// appKeyPattern is the shape of an app key, whatever its random part.
var appKeyPattern = regexp.MustCompile(`cmp_[0-9A-Za-z]{20,}`)

// demoForbidden is what the demo sends or holds and must never leave behind:
// raw user IDs and the synthetic contents.
var demoForbidden = []string{"demo-user-", "demo request", "check status until complete", "status: pending"}

func TestDemoCanaryAbsentFromLogsDatabaseEventsAndRecordings(t *testing.T) {
	schedule := demo.QuickSchedule()
	stdout, stderr := &demoOutput{}, &demoOutput{}
	files := map[string][]byte{}
	var dir string
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	options := demo.Options{
		ProxyPort: freePort(t), AdminPort: freePort(t), Schedule: &schedule, TempRoot: t.TempDir(),
		OnTempDir: func(path string) { dir = path },
		BeforeCleanup: func(path string) {
			_ = filepath.WalkDir(path, func(file string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				data, err := os.ReadFile(file)
				if err != nil {
					t.Errorf("unreadable file left by the demo: %v", err)
					return nil
				}
				relative, _ := filepath.Rel(path, file)
				files[filepath.ToSlash(relative)] = data
				return nil
			})
		},
	}
	go func() { done <- cli.RunDemo(ctx, stdout, stderr, options) }()
	deadline := time.After(60 * time.Second)
	for !strings.Contains(stdout.String(), string(demo.MilestoneComplete)) {
		select {
		case code := <-done:
			t.Fatalf("the demo ended with %d", code)
		case <-deadline:
			t.Fatal("the demo did not complete")
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("exit %d", code)
	}

	if _, ok := files["data/usage.sqlite"]; !ok {
		t.Fatalf("the database was not examined; files %v", keysOf(files))
	}
	channels := map[string][]byte{"stdout": []byte(stdout.String()), "stderr": []byte(stderr.String())}
	for name, data := range files {
		if strings.HasPrefix(name, "config/") {
			continue
		}
		channels["file "+name] = data
	}
	root := repoRoot(t)
	for _, recording := range []string{"docs/recordings/demo.tape", "README.md"} {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(recording)))
		if err != nil {
			t.Fatal(err)
		}
		channels["recording "+recording] = data
	}
	for name, data := range channels {
		for _, forbidden := range demoForbidden {
			if bytes.Contains(data, []byte(forbidden)) && !(strings.HasPrefix(name, "recording") && forbidden == "demo-user-") {
				t.Errorf("%s holds %q", name, forbidden)
			}
		}
		if appKeyPattern.Match(data) {
			t.Errorf("%s holds an app key", name)
		}
		if name == "stdout" || name == "stderr" {
			if dir != "" && bytes.Contains(data, []byte(dir)) {
				t.Errorf("%s shows the temporary directory", name)
			}
			if bytes.Contains(data, []byte("127.0.0.1:")) {
				t.Errorf("%s shows a listener or the fake provider address", name)
			}
		}
	}
	// The admin token is the one credential the demo prints, once, on stdout.
	if strings.Count(stdout.String(), "token: ") != 1 {
		t.Error("the admin token is not printed exactly once")
	}
}

func keysOf(m map[string][]byte) []string {
	var out []string
	for name := range m {
		out = append(out, name)
	}
	return out
}
