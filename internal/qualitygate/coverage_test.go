package qualitygate

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const mod = "github.com/JoaoVictorVM/comporta/"

// profileWith builds a profile where pkg has covered out of total statements,
// one statement per block.
func profileWith(t *testing.T, counts map[string][2]int) map[string]PackageCoverage {
	t.Helper()
	var b strings.Builder
	b.WriteString("mode: atomic\n")
	for pkg, c := range counts {
		for i := 0; i < c[1]; i++ {
			hit := 0
			if i < c[0] {
				hit = 3
			}
			fmt.Fprintf(&b, "%s%s/f.go:%d.1,%d.10 1 %d\n", mod, pkg, i+1, i+1, hit)
		}
	}
	p, err := ParseCoverProfile(strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCoveragePerPackage(t *testing.T) {
	p := profileWith(t, map[string][2]int{
		"internal/limits": {100, 100},
		"internal/auth":   {80, 100},
	})
	res, err := CheckCoverage(p, []string{"internal/limits", "internal/auth"}, 90)
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed {
		t.Fatal("a weak package passed because another one is strong")
	}
	if len(res.Failures) != 1 || !strings.Contains(res.Failures[0], "internal/auth: 80/100") {
		t.Fatalf("failures = %v", res.Failures)
	}
}

func TestCoverageRejectsMissingPackage(t *testing.T) {
	p := profileWith(t, map[string][2]int{"internal/limits": {10, 10}})
	res, err := CheckCoverage(p, []string{"internal/limits", "internal/proxy"}, 90)
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || !strings.Contains(strings.Join(res.Failures, "\n"), "internal/proxy: package missing") {
		t.Fatalf("missing package was not refused: %+v", res)
	}
	if _, err := ParseCoverProfile(strings.NewReader("")); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("empty profile err = %v", err)
	}
	if _, err := ParseCoverProfile(strings.NewReader("mode: atomic\nnot a block\n")); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("malformed profile err = %v", err)
	}
	if _, err := ParseCoverProfile(strings.NewReader("x.go:1.1,2.1 1 1\n")); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("profile without mode err = %v", err)
	}
	if _, err := ParseCoverProfile(strings.NewReader("mode: weird\n")); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("unknown mode err = %v", err)
	}
}

func TestCoverageBoundary(t *testing.T) {
	for _, tc := range []struct {
		covered int
		pass    bool
	}{{8999, false}, {9000, true}, {9001, true}} {
		p := profileWith(t, map[string][2]int{"internal/limits": {tc.covered, 10000}})
		res, err := CheckCoverage(p, []string{"internal/limits"}, 90)
		if err != nil {
			t.Fatal(err)
		}
		if res.Passed != tc.pass {
			t.Fatalf("%d/10000 passed=%v, want %v: %v", tc.covered, res.Passed, tc.pass, res.Failures)
		}
	}
}

func TestCoverageMergesRepeatedBlocksAndSkipsTempl(t *testing.T) {
	profile := "mode: atomic\n" +
		mod + "internal/proxy/a.go:1.1,2.1 4 0\n" +
		mod + "internal/proxy/a.go:1.1,2.1 4 2\n" +
		mod + "internal/proxy/a.go:3.1,4.1 1 0\n" +
		mod + "internal/proxy/view_templ.go:1.1,2.1 50 0\n"
	p, err := ParseCoverProfile(strings.NewReader(profile))
	if err != nil {
		t.Fatal(err)
	}
	pc := p[mod+"internal/proxy"]
	if pc.Covered != 4 || pc.Statements != 5 {
		t.Fatalf("coverage = %+v, want 4/5", pc)
	}
	bad := "mode: atomic\n" + mod + "p/a.go:1.1,2.1 4 0\n" + mod + "p/a.go:1.1,2.1 5 1\n"
	if _, err := ParseCoverProfile(strings.NewReader(bad)); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("inconsistent block err = %v", err)
	}
}

func TestCoverageRejectsInvalidFloor(t *testing.T) {
	for _, f := range []float64{-1, 100.5} {
		if _, err := CheckCoverage(nil, []string{"x"}, f); err == nil {
			t.Fatalf("floor %v accepted", f)
		}
	}
	if _, err := CheckCoverage(nil, nil, 90); err == nil {
		t.Fatal("empty package list accepted")
	}
}
