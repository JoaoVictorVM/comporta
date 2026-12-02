package qualitygate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func threatRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "auth")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package auth\n\nimport \"testing\"\n\nfunc TestRejectsBadKey(t *testing.T) {}\n\nfunc FuzzKey(f *testing.F) {}\n\ntype s struct{}\n\nfunc (s) TestMethod(t *testing.T) {}\n"
	if err := os.WriteFile(filepath.Join(dir, "auth_test.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

const threatHeader = "| ID | STRIDE | Threat | Control | Tests |\n|---|---|---|---|---|\n"

func checkModel(t *testing.T, root, rows string) *Result {
	t.Helper()
	threats, err := ParseThreatModel(strings.NewReader("# Model\n\n" + threatHeader + rows))
	if err != nil {
		t.Fatal(err)
	}
	return CheckThreats(threats, root)
}

func TestEveryThreatHasExistingTest(t *testing.T) {
	root := threatRepo(t)
	good := "| T01 | Spoofing | Forged key | Constant-time hash | `internal/auth/auth_test.go:TestRejectsBadKey`, `internal/auth/auth_test.go:FuzzKey` |\n"
	if res := checkModel(t, root, good); !res.Passed {
		t.Fatalf("valid model failed: %v", res.Failures)
	}
	for name, row := range map[string]string{
		"missing function":  "| T01 | Spoofing | x | y | `internal/auth/auth_test.go:TestGone` |\n",
		"method not a test": "| T01 | Spoofing | x | y | `internal/auth/auth_test.go:TestMethod` |\n",
		"missing file":      "| T01 | Spoofing | x | y | `internal/auth/gone_test.go:TestRejectsBadKey` |\n",
		"escaping path":     "| T01 | Spoofing | x | y | `../outside_test.go:TestX` |\n",
		"no test":           "| T01 | Spoofing | x | y | none yet |\n",
	} {
		if res := checkModel(t, root, row); res.Passed {
			t.Fatalf("%s passed", name)
		}
	}
}

func TestDuplicateThreatID(t *testing.T) {
	root := threatRepo(t)
	row := "| T01 | Tampering | x | y | `internal/auth/auth_test.go:TestRejectsBadKey` |\n"
	res := checkModel(t, root, row+row)
	if res.Passed || !strings.Contains(strings.Join(res.Failures, "\n"), "duplicate ID") {
		t.Fatalf("result = %+v", res)
	}
	if res := checkModel(t, root, ""); res.Passed {
		t.Fatal("an empty model passed")
	}
	if _, err := ParseThreatModel(strings.NewReader(threatHeader + "| T01 | Spoofing | x |\n")); err == nil {
		t.Fatal("a row with missing columns was accepted")
	}
}

func TestMissingControlFails(t *testing.T) {
	root := threatRepo(t)
	test := "`internal/auth/auth_test.go:TestRejectsBadKey`"
	for name, row := range map[string]string{
		"empty control":    "| T01 | Spoofing | x |  | " + test + " |\n",
		"dash control":     "| T01 | Spoofing | x | - | " + test + " |\n",
		"empty threat":     "| T01 | Spoofing |  | y | " + test + " |\n",
		"unknown category": "| T01 | Phishing | x | y | " + test + " |\n",
	} {
		if res := checkModel(t, root, row); res.Passed {
			t.Fatalf("%s passed", name)
		}
	}
}
