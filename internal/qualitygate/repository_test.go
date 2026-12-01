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
