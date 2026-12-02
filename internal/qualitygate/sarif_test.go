package qualitygate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sarifLog(results string) string {
	return `{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"CodeQL","rules":[
		{"id":"go/high","defaultConfiguration":{"level":"error"}},
		{"id":"go/note","defaultConfiguration":{"level":"note"}}]}},
		"results":[` + results + `]}]}`
}

func checkSARIFString(t *testing.T, s string) *Result {
	t.Helper()
	log, err := ParseSARIF(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return CheckSARIF(log, t.TempDir())
}

func TestBlockingFindings(t *testing.T) {
	loc := `"locations":[{"physicalLocation":{"artifactLocation":{"uri":"internal/proxy/handler.go"},"region":{"startLine":3}}}]`
	for _, tc := range []struct {
		name, result string
		pass         bool
	}{
		{"error level", `{"ruleId":"x","level":"error","message":{"text":"bad"},` + loc + `}`, false},
		{"warning level", `{"ruleId":"x","level":"warning","message":{"text":"bad"},` + loc + `}`, false},
		{"missing level defaults to warning", `{"ruleId":"x","message":{"text":"bad"}}`, false},
		{"rule default error", `{"ruleId":"go/high","message":{"text":"bad"}}`, false},
		{"rule index default", `{"ruleId":"other","ruleIndex":0,"message":{"text":"bad"}}`, false},
		{"note is informative", `{"ruleId":"go/note","message":{"text":"fyi"},` + loc + `}`, true},
		{"explicit note", `{"ruleId":"x","level":"note","message":{"text":"fyi"}}`, true},
		{"unknown level", `{"ruleId":"x","level":"critical","message":{"text":"?"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := checkSARIFString(t, sarifLog(tc.result))
			if res.Passed != tc.pass {
				t.Fatalf("passed = %v, failures %v", res.Passed, res.Failures)
			}
		})
	}
	if res := checkSARIFString(t, sarifLog("")); !res.Passed {
		t.Fatalf("clean log failed: %v", res.Failures)
	}
	for _, bad := range []string{`{"runs":[]}`, `{"version":"2.0.0","runs":[]}`, `{"version":"2.1.0"}`, `[`} {
		if _, err := ParseSARIF(strings.NewReader(bad)); !errors.Is(err, ErrIncompleteReport) {
			t.Fatalf("accepted %s: %v", bad, err)
		}
	}
}

func TestReviewedSuppression(t *testing.T) {
	for _, tc := range []struct {
		name, sup string
		pass      bool
	}{
		{"accepted with justification", `{"kind":"inSource","status":"accepted","justification":"constant-time compare is intended"}`, true},
		{"implicit accepted", `{"kind":"external","justification":"false positive, covered by TestX"}`, true},
		{"without justification", `{"kind":"inSource","status":"accepted"}`, false},
		{"blank justification", `{"kind":"inSource","justification":"   "}`, false},
		{"under review", `{"kind":"external","status":"underReview","justification":"pending"}`, false},
		{"rejected", `{"kind":"external","status":"rejected","justification":"no"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := checkSARIFString(t, sarifLog(`{"ruleId":"x","level":"error","message":{"text":"bad"},"suppressions":[`+tc.sup+`]}`))
			if res.Passed != tc.pass {
				t.Fatalf("passed = %v, failures %v", res.Passed, res.Failures)
			}
		})
	}
}

func TestPathConfinement(t *testing.T) {
	note := func(uri string) string {
		return sarifLog(`{"ruleId":"go/note","message":{"text":"fyi"},"locations":[{"physicalLocation":{"artifactLocation":{"uri":"` + uri + `"}}}]}`)
	}
	for _, tc := range []struct {
		uri  string
		pass bool
	}{
		{"internal/proxy/handler.go", true},
		{"http://127.0.0.1:40123/panel/apps", true},
		{"http://localhost:8081/panel", true},
		{"../../etc/passwd", false},
		{"internal/%2e%2e/%2e%2e/%2e%2e/x", false},
		{"/etc/passwd", false},
		{"file:///etc/passwd", false},
		{"C:/Windows/win.ini", false},
		{"https://example.com/panel", false},
		{"ftp://127.0.0.1/x", false},
	} {
		res := checkSARIFString(t, note(tc.uri))
		if res.Passed != tc.pass {
			t.Fatalf("%s: passed = %v, failures %v", tc.uri, res.Passed, res.Failures)
		}
	}
	root := t.TempDir()
	for _, p := range []string{"", "a\x00b", "..", "a/../../b", `a\..\..\b`, `C:\Windows\win.ini`, "d:x", `\\server\share`} {
		if _, err := ConfinedPath(root, p); err == nil {
			t.Fatalf("ConfinedPath accepted %q", p)
		}
	}
	if _, err := ConfinedPath(root, "a/./b/../c"); err == nil {
		t.Fatal("dot-dot inside a path was accepted")
	}
	if got, err := ConfinedPath(root, "a/b.go"); err != nil || !strings.HasSuffix(got, "b.go") {
		t.Fatalf("ConfinedPath = %q, %v", got, err)
	}
}

func TestRuleOverridesNeedCompensatingTest(t *testing.T) {
	root := threatRepo(t)
	conf := "# comment\n10038\tWARN\tCSP checked by internal/auth/auth_test.go:TestRejectsBadKey\n10020 FAIL\n"
	overrides, err := ParseRuleOverrides(strings.NewReader(conf), root)
	if err != nil {
		t.Fatal(err)
	}
	log, err := ParseSARIF(strings.NewReader(`{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"ZAP"}},"results":[
		{"ruleId":"10038","level":"warning","message":{"text":"csp"}},
		{"ruleId":"10020","level":"warning","message":{"text":"frame"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	ApplyOverrides(log, overrides)
	res := CheckSARIF(log, root)
	if res.Passed || len(res.Failures) != 1 || !strings.Contains(res.Failures[0], "10020") {
		t.Fatalf("result = %+v", res)
	}
	for _, bad := range []string{
		"10038 WARN no test named\n",
		"10038 IGNORE see internal/auth/auth_test.go:TestGone\n",
		"10038 IGNORE see internal/auth/missing_test.go:TestX\n",
		"10038 MAYBE x\n",
		"10038\n",
		"1 FAIL\n1 FAIL\n",
	} {
		if _, err := ParseRuleOverrides(strings.NewReader(bad), root); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestSuppressGeneratedOnlyHonoursTheStandardHeader(t *testing.T) {
	ws := t.TempDir()
	files := map[string]string{
		"gen.go":  "// Code generated by templ - DO NOT EDIT.\n\npackage ui\n",
		"hand.go": "// Package ui renders pages.\npackage ui\n",
		"late.go": "package ui\n\n// Code generated by templ - DO NOT EDIT.\n",
		"gen.txt": "// Code generated by x - DO NOT EDIT.\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(ws, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]bool{"gen.go": true, "hand.go": false, "late.go": false, "gen.txt": false, "missing.go": false, "../gen.go": false} {
		log, err := ParseSARIF(strings.NewReader(`{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"CodeQL"}},"results":[{"ruleId":"go/x","level":"warning","message":{"text":"m"},"locations":[{"physicalLocation":{"artifactLocation":{"uri":"` + name + `"}}}]}]}]}`))
		if err != nil {
			t.Fatal(err)
		}
		SuppressGenerated(log, ws)
		if got := CheckSARIF(log, ws).Passed; got != want {
			t.Fatalf("%s: passed = %v, want %v", name, got, want)
		}
	}
}
