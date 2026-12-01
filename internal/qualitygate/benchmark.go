package qualitygate

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// BenchmarkThreshold is the largest accepted regression, in percent.
const BenchmarkThreshold = 10.0

// BenchmarkRow is one benchmark of one unit in a benchstat comparison.
type BenchmarkRow struct {
	Package     string
	Unit        string
	Name        string
	Base        float64
	Head        float64
	HasBase     bool
	HasHead     bool
	Significant bool
	Delta       string
	PValue      string
}

// ParseBenchstatCSV reads the output of benchstat -format csv for exactly two
// inputs, base first and head second. Geomean rows are summaries and skipped.
func ParseBenchstatCSV(r io.Reader) ([]BenchmarkRow, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	var rows []BenchmarkRow
	unit, pkg := "", ""
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, incomplete("benchstat CSV: %v", err)
		}
		if len(rec) == 0 || (len(rec) == 1 && strings.TrimSpace(rec[0]) == "") {
			continue
		}
		if len(rec) < 7 {
			// Configuration lines such as "pkg: example.com/p" have a single field.
			if v, ok := strings.CutPrefix(strings.TrimSpace(rec[0]), "pkg: "); ok {
				pkg = strings.TrimSpace(v)
			}
			continue
		}
		if rec[0] == "" {
			switch {
			case rec[2] == "CI" && rec[4] == "CI" && rec[5] == "vs base":
				if rec[1] != rec[3] || rec[1] == "" {
					return nil, incomplete("benchstat header has mismatched units %q and %q", rec[1], rec[3])
				}
				unit = rec[1]
			case rec[1] != "" && rec[3] != "":
				unit = ""
			default:
				return nil, incomplete("benchstat compares %d inputs, expected base and head", len(rec)/2)
			}
			continue
		}
		if unit == "" {
			return nil, incomplete("benchstat row %q appears before its unit header", rec[0])
		}
		if rec[0] == "geomean" {
			continue
		}
		row := BenchmarkRow{Package: pkg, Unit: unit, Name: rec[0], Delta: strings.TrimSpace(rec[5]), PValue: strings.TrimSpace(rec[6])}
		var err1, err2 error
		row.Base, row.HasBase, err1 = parseCenter(rec[1])
		row.Head, row.HasHead, err2 = parseCenter(rec[3])
		if err1 != nil || err2 != nil {
			return nil, incomplete("benchmark %s %s has an invalid value", row.Name, unit)
		}
		row.Significant = row.Delta != "" && row.Delta != "~"
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, incomplete("benchstat output has no benchmark")
	}
	return rows, nil
}

func parseCenter(s string) (float64, bool, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false, nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false, err
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false, fmt.Errorf("invalid")
	}
	return v, true, nil
}

// RequiredBenchmark is a benchmark that both sides must measure.
type RequiredBenchmark struct {
	Package string
	Name    string
	Metrics []string
}

// BenchmarkSet is the declared set of benchmarks compared on every pull request.
type BenchmarkSet struct {
	SchemaVersion int    `yaml:"schema_version"`
	Count         int    `yaml:"count"`
	Benchtime     string `yaml:"benchtime"`
	Benchmarks    []struct {
		Package string   `yaml:"package"`
		Pattern string   `yaml:"pattern"`
		Names   []string `yaml:"names"`
		Metrics []string `yaml:"metrics"`
	} `yaml:"benchmarks"`
}

// MinBenchmarkCount is the minimum number of samples per side.
const MinBenchmarkCount = 10

// LoadBenchmarkSet reads and validates quality/benchmarks.yaml.
func LoadBenchmarkSet(path string) (*BenchmarkSet, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the path is chosen by the operator or the CI step, reading it is the purpose
	if err != nil {
		return nil, err
	}
	var set BenchmarkSet
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&set); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if set.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("%s: schema version %d, expected %d", path, set.SchemaVersion, SchemaVersion)
	}
	if set.Count < MinBenchmarkCount {
		return nil, fmt.Errorf("%s: count %d is below %d samples", path, set.Count, MinBenchmarkCount)
	}
	if len(set.Benchmarks) == 0 {
		return nil, fmt.Errorf("%s: no benchmark declared", path)
	}
	if d, err := time.ParseDuration(set.Benchtime); err != nil || d <= 0 {
		return nil, fmt.Errorf("%s: benchtime %q is not a positive duration", path, set.Benchtime)
	}
	for i, b := range set.Benchmarks {
		if !strings.HasPrefix(b.Package, "./") || b.Pattern == "" || len(b.Names) == 0 || len(b.Metrics) == 0 {
			return nil, fmt.Errorf("%s: benchmark %d needs a ./package, a pattern, names and metrics", path, i+1)
		}
		if _, err := regexp.Compile(b.Pattern); err != nil {
			return nil, fmt.Errorf("%s: benchmark %d: %w", path, i+1, err)
		}
		for _, m := range b.Metrics {
			if m != "sec/op" && m != "B/op" && m != "allocs/op" {
				return nil, fmt.Errorf("%s: benchmark %d: unknown metric %q", path, i+1, m)
			}
		}
	}
	return &set, nil
}

// Required lists each declared benchmark name with its metrics.
func (s *BenchmarkSet) Required() []RequiredBenchmark {
	var out []RequiredBenchmark
	for _, b := range s.Benchmarks {
		for _, n := range b.Names {
			out = append(out, RequiredBenchmark{Package: strings.TrimPrefix(b.Package, "./"), Name: n, Metrics: b.Metrics})
		}
	}
	return out
}

// CheckBenchmarks fails on a missing side, on a significant time regression
// above the threshold and on any memory or allocation regression above it.
// Time noise without significance is reported but never fails.
func CheckBenchmarks(rows []BenchmarkRow, required []RequiredBenchmark, threshold float64) (*Result, error) {
	if err := finite("threshold", threshold); err != nil {
		return nil, err
	}
	res := newResult("benchmark", "benchstat")
	for _, req := range required {
		for _, unit := range req.Metrics {
			if !hasRow(rows, req, unit) {
				res.fail("%s %s %s: benchmark missing from the comparison, baseline is incompatible", req.Package, req.Name, unit)
			}
		}
	}
	for _, row := range rows {
		label := strings.TrimPrefix(row.Package+" ", " ") + row.Name + " " + row.Unit
		if !row.HasBase || !row.HasHead {
			side := "base"
			if row.HasBase {
				side = "head"
			}
			res.fail("%s: missing on the %s side, baseline is incompatible", label, side)
			continue
		}
		change := relativeChange(row.Base, row.Head)
		msg := fmt.Sprintf("%s: base %g, head %g, %+.2f%% (%s %s)", label, row.Base, row.Head, change, row.Delta, row.PValue)
		regressed := change > threshold
		switch row.Unit {
		case "sec/op":
			if regressed && row.Significant {
				res.fail("%s", msg)
				continue
			}
			if regressed {
				res.detail("%s, not significant", msg)
				continue
			}
		case "B/op", "allocs/op":
			if regressed {
				res.fail("%s", msg)
				continue
			}
		}
		res.detail("%s", msg)
	}
	return res, nil
}

func hasRow(rows []BenchmarkRow, req RequiredBenchmark, unit string) bool {
	for _, row := range rows {
		if row.Unit != unit || !row.HasBase || !row.HasHead {
			continue
		}
		if req.Package != "" && row.Package != "" && !strings.HasSuffix(row.Package, "/"+req.Package) && row.Package != req.Package {
			continue
		}
		// benchstat appends -GOMAXPROCS to the name, and sub-benchmarks extend it.
		n := row.Name
		if n == req.Name || strings.HasPrefix(n, req.Name+"-") || strings.HasPrefix(n, req.Name+"/") {
			return true
		}
	}
	return false
}

func relativeChange(base, head float64) float64 {
	if base == 0 {
		if head == 0 {
			return 0
		}
		return math.Inf(1)
	}
	return (head - base) / base * 100
}

// Plan prints one line per declared package: count, benchtime, package and
// pattern, for the script that runs base and head alternately.
func (s *BenchmarkSet) Plan(w io.Writer) error {
	for _, b := range s.Benchmarks {
		if _, err := fmt.Fprintf(w, "%d %s %s %s\n", s.Count, s.Benchtime, b.Package, b.Pattern); err != nil {
			return err
		}
	}
	return nil
}
