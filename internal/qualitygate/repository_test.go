package qualitygate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepositoryThreatModel(t *testing.T) {
	root := filepath.Join("..", "..")
	f, err := os.Open(filepath.Join(root, "docs", "security", "threat-model.md"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	threats, err := ParseThreatModel(f)
	if err != nil {
		t.Fatal(err)
	}
	if res := CheckThreats(threats, root); !res.Passed {
		t.Fatalf("threat model: %s", strings.Join(res.Failures, "\n"))
	}
}

func TestRepositoryBenchmarkSet(t *testing.T) {
	root := filepath.Join("..", "..")
	set, err := LoadBenchmarkSet(filepath.Join(root, "quality", "benchmarks.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range set.Benchmarks {
		pkg := strings.TrimPrefix(b.Package, "./")
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(pkg)))
		if err != nil {
			t.Fatalf("declared package %s: %v", b.Package, err)
		}
		funcs := map[string]bool{}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			names, err := testFuncs(root, pkg+"/"+e.Name())
			if err != nil {
				t.Fatal(err)
			}
			for n := range names {
				funcs[n] = true
			}
		}
		for _, name := range b.Names {
			if !funcs["Benchmark"+name] {
				t.Fatalf("%s declares Benchmark%s, which does not exist", b.Package, name)
			}
		}
	}
}
