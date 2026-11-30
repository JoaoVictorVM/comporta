package demo

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func repoFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestDemoTapeReferencesOnlyGeneratedArtifacts(t *testing.T) {
	tape := repoFile(t, "docs/recordings/demo.tape")
	var outputs, waits []string
	var sawCtrlC bool
	for _, line := range strings.Split(tape, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Output "):
			outputs = append(outputs, strings.TrimPrefix(line, "Output "))
		case strings.HasPrefix(line, "Wait"):
			if sawCtrlC {
				t.Fatal("a Wait comes after Ctrl+C")
			}
			start, end := strings.Index(line, "/"), strings.LastIndex(line, "/")
			if start < 0 || end <= start {
				t.Fatalf("Wait without a pattern: %q", line)
			}
			waits = append(waits, line[start+1:end])
		case line == "Ctrl+C":
			sawCtrlC = true
		case strings.HasPrefix(line, "Sleep "):
			delay, err := time.ParseDuration(strings.TrimPrefix(line, "Sleep "))
			if err != nil || delay > 3*time.Second {
				t.Fatalf("a Sleep used as a proof: %q", line)
			}
		case strings.HasPrefix(line, "Hide"), strings.HasPrefix(line, "Screenshot"), strings.HasPrefix(line, "Source"):
			t.Fatalf("the tape edits or imports frames: %q", line)
		}
	}
	if len(outputs) != 1 || outputs[0] != "docs/assets/demo.gif" {
		t.Fatalf("outputs %v", outputs)
	}
	if !sawCtrlC || !strings.Contains(tape, `Type "comporta demo"`) {
		t.Fatal("the tape does not run and stop the demo")
	}
	lines := []string{"Demo running. Open http://localhost:8081 (token: " + strings.Repeat("0", 64) + "). Simulation: 2 minutes. Ctrl+C to stop."}
	for _, m := range Milestones() {
		lines = append(lines, "[demo] "+string(m))
	}
	if len(waits) != len(lines) {
		t.Fatalf("%d waits for %d lines", len(waits), len(lines))
	}
	for i, pattern := range waits {
		re, err := regexp.Compile(strings.ReplaceAll(pattern, `\/`, `/`))
		if err != nil {
			t.Fatal(err)
		}
		if !re.MatchString(lines[i]) {
			t.Fatalf("wait %d %q does not match %q", i, pattern, lines[i])
		}
	}

	readme := repoFile(t, "README.md")
	if !strings.Contains(readme, "](docs/assets/demo.gif)") || !strings.Contains(readme, "task demo-recordings") {
		t.Fatal("the README does not show the generated recording")
	}
	taskfile := repoFile(t, "Taskfile.yml")
	for _, task := range []string{"demo-recordings:", "demo-recordings-check:", "scripts/demo-recordings.sh --check"} {
		if !strings.Contains(taskfile, task) {
			t.Fatalf("Taskfile without %q", task)
		}
	}
}
