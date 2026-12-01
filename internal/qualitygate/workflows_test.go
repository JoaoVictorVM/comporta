package qualitygate

import (
	"path/filepath"
	"strings"
	"testing"
)

const sha = "3d3c42e5aac5ba805825da76410c181273ba90b1"

func checkWF(t *testing.T, yml string) *Result {
	t.Helper()
	res := newResult("workflows", "test")
	CheckWorkflow(res, "w.yml", []byte(yml))
	return res
}

func TestActionsUseFullSHA(t *testing.T) {
	base := "on: push\npermissions:\n  contents: read\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: %s\n"
	for _, tc := range []struct {
		uses string
		pass bool
	}{
		{"actions/checkout@" + sha, true},
		{"github/codeql-action/init@" + sha, true},
		{"./.github/actions/setup", true},
		{"docker://alpine@sha256:" + strings.Repeat("a", 64), true},
		{"actions/checkout@v4", false},
		{"actions/checkout@main", false},
		{"actions/checkout@" + sha[:12], false},
		{"actions/checkout@" + strings.ToUpper(sha), false},
		{"actions/checkout", false},
		{"./../other/action", false},
		{"docker://alpine:3.20", false},
	} {
		res := checkWF(t, strings.Replace(base, "%s", tc.uses, 1))
		if res.Passed != tc.pass {
			t.Fatalf("%s: passed = %v, failures %v", tc.uses, res.Passed, res.Failures)
		}
	}
	reusable := "on: push\npermissions: {}\njobs:\n  a:\n    uses: org/repo/.github/workflows/x.yml@v1\n"
	if res := checkWF(t, reusable); res.Passed {
		t.Fatal("reusable workflow by tag passed")
	}
}

func TestPRJobsHaveReadOnlyPermissions(t *testing.T) {
	steps := "    runs-on: ubuntu-latest\n    steps:\n      - run: echo\n"
	for _, tc := range []struct {
		name, yml string
		pass      bool
	}{
		{"read only", "on: [pull_request]\npermissions:\n  contents: read\njobs:\n  a:\n" + steps, true},
		{"codeql upload", "on:\n  pull_request:\npermissions:\n  contents: read\njobs:\n  a:\n    permissions:\n      contents: read\n      security-events: write\n" + steps, true},
		{"undeclared", "on: pull_request\njobs:\n  a:\n" + steps, false},
		{"top-level write", "on: push\npermissions:\n  contents: write\njobs:\n  a:\n" + steps, false},
		{"write-all", "on: push\npermissions: write-all\njobs:\n  a:\n" + steps, false},
		{"contents write on PR", "on: pull_request\npermissions: {}\njobs:\n  a:\n    permissions:\n      contents: write\n" + steps, false},
		{"packages write on PR", "on: pull_request\npermissions: {}\njobs:\n  a:\n    permissions:\n      packages: write\n" + steps, false},
		{"OIDC on PR", "on: pull_request\npermissions: {}\njobs:\n  a:\n    permissions:\n      id-token: write\n" + steps, false},
		{"unknown level", "on: push\npermissions:\n  contents: admin\njobs:\n  a:\n" + steps, false},
		{"checkout under pull_request_target", "on: pull_request_target\npermissions: {}\njobs:\n  a:\n    runs-on: x\n    steps:\n      - uses: actions/checkout@" + sha + "\n", false},
		{"no jobs", "on: push\npermissions: {}\n", false},
		{"invalid yaml", "on: [push\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := checkWF(t, tc.yml)
			if res.Passed != tc.pass {
				t.Fatalf("passed = %v, failures %v", res.Passed, res.Failures)
			}
		})
	}
}

func TestReleasePrivilegesAreIsolated(t *testing.T) {
	head := "on:\n  push:\n    tags: ['v*']\npermissions: {}\njobs:\n"
	sign := "  sign:\n    runs-on: x\n    permissions:\n      id-token: write\n      contents: read\n    steps:\n      - uses: actions/download-artifact@" + sha + "\n      - run: cosign sign-blob x\n"
	if res := checkWF(t, head+sign); !res.Passed {
		t.Fatalf("isolated signing failed: %v", res.Failures)
	}
	build := "  sign:\n    runs-on: x\n    permissions:\n      id-token: write\n    steps:\n      - uses: actions/checkout@" + sha + "\n      - run: make\n"
	if res := checkWF(t, head+build); res.Passed {
		t.Fatal("OIDC in a job that checks out and runs code passed")
	}
	both := "  publish:\n    runs-on: x\n    permissions:\n      id-token: write\n      contents: write\n    steps:\n      - run: gh release upload\n"
	if res := checkWF(t, head+both); res.Passed {
		t.Fatal("OIDC together with contents: write passed")
	}
	scorecard := "on:\n  push:\n    branches: [main]\npermissions: read-all\njobs:\n  a:\n    runs-on: x\n    permissions:\n      id-token: write\n      security-events: write\n    steps:\n      - uses: actions/checkout@" + sha + "\n      - uses: ossf/scorecard-action@" + sha + "\n"
	if res := checkWF(t, scorecard); !res.Passed {
		t.Fatalf("scorecard shape failed: %v", res.Failures)
	}
}

func TestRepositoryWorkflows(t *testing.T) {
	res, err := CheckWorkflowDir(filepath.Join("..", "..", ".github", "workflows"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Passed {
		t.Fatalf("workflows: %s", strings.Join(res.Failures, "\n"))
	}
}

func TestRequiredFuzzTargetsExist(t *testing.T) {
	if res := CheckFuzzTargets(filepath.Join("..", ".."), RequiredFuzzTargets); !res.Passed {
		t.Fatalf("fuzz targets: %v", res.Failures)
	}
	missing := append([]FuzzTarget{{"internal/proxy", "FuzzDoesNotExist"}}, RequiredFuzzTargets...)
	if res := CheckFuzzTargets(filepath.Join("..", ".."), missing); res.Passed {
		t.Fatal("a missing target passed")
	}
	if res := CheckFuzzTargets(filepath.Join("..", ".."), []FuzzTarget{{"../escape", "FuzzX"}}); res.Passed {
		t.Fatal("an escaping package passed")
	}
}
