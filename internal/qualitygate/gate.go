// Package qualitygate decides the quality, security and performance gates of CI
// from structured reports, never from human-oriented output.
package qualitygate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"sort"
	"strings"
)

// SchemaVersion is the version of every report this package writes and of the
// reports it reads that are defined by this project.
const SchemaVersion = 1

// Result is the outcome of one gate.
type Result struct {
	SchemaVersion int      `json:"schema_version"`
	Check         string   `json:"check"`
	Commit        string   `json:"commit,omitempty"`
	Tool          string   `json:"tool"`
	Passed        bool     `json:"passed"`
	Failures      []string `json:"failures,omitempty"`
	Details       []string `json:"details,omitempty"`
}

func newResult(check, tool string) *Result {
	return &Result{SchemaVersion: SchemaVersion, Check: check, Tool: tool, Passed: true}
}

func (r *Result) fail(format string, args ...any) {
	r.Passed = false
	r.Failures = append(r.Failures, fmt.Sprintf(format, args...))
}

func (r *Result) detail(format string, args ...any) {
	r.Details = append(r.Details, fmt.Sprintf(format, args...))
}

// Write prints the result as indented JSON.
func (r *Result) Write(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// ErrIncompleteReport marks a report that cannot be trusted as evidence.
var ErrIncompleteReport = errors.New("incomplete report")

func incomplete(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrIncompleteReport, fmt.Sprintf(format, args...))
}

// finite rejects NaN and infinities, which a broken tool can emit as numbers.
func finite(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return incomplete("%s is not a finite number", name)
	}
	return nil
}

// percentToBasisPoints turns a floor such as 90 or 70.5 into hundredths of a
// percent, so that the comparison itself is exact integer arithmetic.
func percentToBasisPoints(p float64) (int64, error) {
	if err := finite("floor", p); err != nil {
		return 0, err
	}
	if p < 0 || p > 100 {
		return 0, fmt.Errorf("floor %.2f is outside 0 to 100", p)
	}
	return int64(math.Round(p * 100)), nil
}

// meetsFloor reports whether num/den is at least floorBP hundredths of a percent.
func meetsFloor(num, den, floorBP int64) bool {
	return num*10000 >= floorBP*den
}

func percent(num, den int64) float64 {
	if den == 0 {
		return 0
	}
	return float64(num) * 100 / float64(den)
}

// ConfinedPath resolves p against root and refuses anything that escapes it.
// Reports and threat links are read from CI workspaces, where a crafted path
// must not reach other files of the runner.
func ConfinedPath(root, p string) (string, error) {
	if p == "" {
		return "", errors.New("empty path")
	}
	if strings.ContainsRune(p, 0) {
		return "", errors.New("path contains a NUL byte")
	}
	// Reports may come from another OS, so Windows forms are refused on every
	// platform, not only where filepath recognizes them.
	slashed := strings.ReplaceAll(p, `\`, "/")
	driveLetter := len(slashed) >= 2 && slashed[1] == ':' && ('a' <= slashed[0]|0x20 && slashed[0]|0x20 <= 'z')
	if filepath.IsAbs(p) || strings.HasPrefix(slashed, "/") || filepath.VolumeName(p) != "" || driveLetter {
		return "", fmt.Errorf("path %q is absolute", p)
	}
	for _, part := range strings.Split(slashed, "/") {
		if part == ".." {
			return "", fmt.Errorf("path %q leaves the workspace", p)
		}
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	full := filepath.Join(absRoot, filepath.FromSlash(slashed))
	rel, err := filepath.Rel(absRoot, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q leaves the workspace", p)
	}
	return full, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
