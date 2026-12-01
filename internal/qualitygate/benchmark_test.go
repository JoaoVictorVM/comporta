package qualitygate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const benchHeader = "goos: linux\ngoarch: amd64\npkg: example.com/m/internal/limits\n"

func benchSection(unit string, rows ...string) string {
	return ",base.txt,,head.txt,,,\n," + unit + ",CI," + unit + ",CI,vs base,P\n" + strings.Join(rows, "\n") + "\ngeomean,1,,1,,+0.00%,\n\n"
}

// benchCSV keeps the real benchstat column layout: name, base, CI, head, CI,
// delta, p-value.
func benchCSV(sections ...string) string {
	return benchHeader + strings.Join(sections, "")
}

var reserveSettle = []RequiredBenchmark{{Package: "internal/limits", Name: "ReserveSettle", Metrics: []string{"sec/op", "B/op", "allocs/op"}}}

func fixRow(name, base, head, delta, p string) string {
	return name + "," + base + ",1%," + head + ",1%," + delta + "," + p
}

func TestBenchmarkSignificantRegression(t *testing.T) {
	csv := benchCSV(
		benchSection("sec/op", fixRow("ReserveSettle-4", "1.0e-05", "1.2e-05", "+20.00%", "p=0.000 n=10")),
		benchSection("B/op", fixRow("ReserveSettle-4", "1000", "1000", "~", "p=1.000 n=10")),
		benchSection("allocs/op", fixRow("ReserveSettle-4", "10", "10", "~", "p=1.000 n=10")),
	)
	rows, err := ParseBenchstatCSV(strings.NewReader(csv))
	if err != nil {
		t.Fatal(err)
	}
	res, err := CheckBenchmarks(rows, reserveSettle, 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || len(res.Failures) != 1 || !strings.Contains(res.Failures[0], "sec/op") {
		t.Fatalf("result = %+v", res)
	}
	if rows[0].Package != "example.com/m/internal/limits" {
		t.Fatalf("package = %q", rows[0].Package)
	}

	// Memory regressions fail without significance: allocation counts are exact.
	csv = benchCSV(
		benchSection("sec/op", fixRow("ReserveSettle-4", "1.0e-05", "1.05e-05", "~", "p=0.300 n=10")),
		benchSection("B/op", fixRow("ReserveSettle-4", "1000", "1101", "~", "p=0.100 n=10")),
		benchSection("allocs/op", fixRow("ReserveSettle-4", "0", "1", "~", "p=0.100 n=10")),
	)
	rows, err = ParseBenchstatCSV(strings.NewReader(csv))
	if err != nil {
		t.Fatal(err)
	}
	res, err = CheckBenchmarks(rows, reserveSettle, 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || len(res.Failures) != 2 {
		t.Fatalf("memory regressions: %+v", res)
	}
}

func TestBenchmarkNoiseDoesNotFail(t *testing.T) {
	csv := benchCSV(
		benchSection("sec/op", fixRow("ReserveSettle-4", "1.0e-05", "1.3e-05", "~", "p=0.190 n=10")),
		benchSection("B/op", fixRow("ReserveSettle-4", "1000", "1100", "~", "p=0.100 n=10")),
		benchSection("allocs/op", fixRow("ReserveSettle-4", "10", "9", "-10.00%", "p=0.000 n=10")),
	)
	rows, err := ParseBenchstatCSV(strings.NewReader(csv))
	if err != nil {
		t.Fatal(err)
	}
	res, err := CheckBenchmarks(rows, reserveSettle, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Passed {
		t.Fatalf("noise, exactly 10%% more memory and an improvement failed: %v", res.Failures)
	}
}

func TestBenchmarkMissingSideFails(t *testing.T) {
	csv := benchCSV(
		benchSection("sec/op", fixRow("ReserveSettle-4", "1.0e-05", "", "", "")),
	)
	rows, err := ParseBenchstatCSV(strings.NewReader(csv))
	if err != nil {
		t.Fatal(err)
	}
	res, err := CheckBenchmarks(rows, reserveSettle[:1], 10)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(res.Failures, "\n")
	if res.Passed || !strings.Contains(joined, "missing on the head side") || !strings.Contains(joined, "B/op: benchmark missing") {
		t.Fatalf("result = %+v", res)
	}
	if _, err := ParseBenchstatCSV(strings.NewReader(benchHeader)); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("empty comparison err = %v", err)
	}
	three := benchHeader + ",a,,b,,c,,,\n"
	if _, err := ParseBenchstatCSV(strings.NewReader(three)); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("three inputs err = %v", err)
	}
	orphan := benchHeader + "X-4,1,1%,1,1%,~,p=1 n=10\n"
	if _, err := ParseBenchstatCSV(strings.NewReader(orphan)); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("row before header err = %v", err)
	}
	nan := benchCSV(benchSection("sec/op", fixRow("ReserveSettle-4", "NaN", "1", "~", "")))
	if _, err := ParseBenchstatCSV(strings.NewReader(nan)); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("NaN err = %v", err)
	}
}

func TestLoadBenchmarkSet(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "b.yaml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := "schema_version: 1\ncount: 10\nbenchtime: 200ms\nbenchmarks:\n  - package: ./internal/limits\n    pattern: ^BenchmarkReserveSettle$\n    names: [ReserveSettle]\n    metrics: [sec/op, B/op, allocs/op]\n"
	set, err := LoadBenchmarkSet(write(good))
	if err != nil {
		t.Fatal(err)
	}
	if req := set.Required(); len(req) != 1 || req[0].Package != "internal/limits" {
		t.Fatalf("required = %+v", req)
	}
	for _, bad := range []string{
		strings.Replace(good, "count: 10", "count: 5", 1),
		strings.Replace(good, "benchtime: 200ms", "benchtime: fast", 1),
		strings.Replace(good, "benchtime: 200ms\n", "", 1),
		strings.Replace(good, "schema_version: 1", "schema_version: 2", 1),
		strings.Replace(good, "allocs/op]", "ns/op]", 1),
		strings.Replace(good, "./internal", "internal", 1),
		strings.Replace(good, "^BenchmarkReserveSettle$", "(", 1),
		good + "extra: true\n",
		"schema_version: 1\ncount: 10\nbenchtime: 1s\nbenchmarks: []\n",
	} {
		if _, err := LoadBenchmarkSet(write(bad)); err == nil {
			t.Fatalf("accepted:\n%s", bad)
		}
	}
}
