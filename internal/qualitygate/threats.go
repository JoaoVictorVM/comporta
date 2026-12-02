package qualitygate

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"regexp"
	"strings"
)

// Threat is one row of the threat model.
type Threat struct {
	ID       string
	Category string
	Threat   string
	Control  string
	Tests    []TestRef
	Line     int
}

// TestRef names a test function in a repository file.
type TestRef struct {
	File string
	Func string
}

var (
	threatIDPattern = regexp.MustCompile(`^T\d{2,}$`)
	testRefPattern  = regexp.MustCompile("`([^`:]+_test\\.go):((?:Test|Fuzz|Benchmark)[A-Za-z0-9_]*)`")
)

// strideCategories are the accepted values of the STRIDE column.
var strideCategories = map[string]bool{
	"Spoofing":               true,
	"Tampering":              true,
	"Repudiation":            true,
	"Information disclosure": true,
	"Denial of service":      true,
	"Elevation of privilege": true,
}

// ParseThreatModel reads every table row whose first cell is a threat ID. The
// expected columns are ID, STRIDE category, threat, control and tests.
func ParseThreatModel(r io.Reader) ([]Threat, error) {
	sc := bufio.NewScanner(r)
	var threats []Threat
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(text, "|") || !strings.HasSuffix(text, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(text, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if len(cells) == 0 || !threatIDPattern.MatchString(cells[0]) {
			continue
		}
		if len(cells) != 5 {
			return nil, fmt.Errorf("line %d: threat %s has %d columns, expected 5", line, cells[0], len(cells))
		}
		t := Threat{ID: cells[0], Category: cells[1], Threat: cells[2], Control: cells[3], Line: line}
		for _, m := range testRefPattern.FindAllStringSubmatch(cells[4], -1) {
			t.Tests = append(t.Tests, TestRef{File: m[1], Func: m[2]})
		}
		threats = append(threats, t)
	}
	return threats, sc.Err()
}

// CheckThreats verifies the structure of the model and that every linked test
// function exists in the repository, by parsing the Go file it names.
func CheckThreats(threats []Threat, repoRoot string) *Result {
	res := newResult("threats", "qualitygate")
	if len(threats) == 0 {
		res.fail("the threat model lists no threat")
		return res
	}
	seen := map[string]int{}
	funcs := map[string]map[string]bool{}
	for _, t := range threats {
		if first, dup := seen[t.ID]; dup {
			res.fail("%s: duplicate ID on lines %d and %d", t.ID, first, t.Line)
			continue
		}
		seen[t.ID] = t.Line
		if !strideCategories[t.Category] {
			res.fail("%s: %q is not a STRIDE category", t.ID, t.Category)
		}
		if t.Threat == "" {
			res.fail("%s: missing threat description", t.ID)
		}
		if t.Control == "" || t.Control == "-" {
			res.fail("%s: missing control", t.ID)
		}
		if len(t.Tests) == 0 {
			res.fail("%s: links no test", t.ID)
			continue
		}
		for _, ref := range t.Tests {
			names, ok := funcs[ref.File]
			if !ok {
				var err error
				names, err = testFuncs(repoRoot, ref.File)
				if err != nil {
					res.fail("%s: %s: %v", t.ID, ref.File, err)
					funcs[ref.File] = nil
					continue
				}
				funcs[ref.File] = names
			}
			if names == nil {
				continue
			}
			if !names[ref.Func] {
				res.fail("%s: %s has no function %s", t.ID, ref.File, ref.Func)
			}
		}
	}
	res.detail("%d threats, %d test files", len(seen), len(funcs))
	return res
}

func testFuncs(root, file string) (map[string]bool, error) {
	full, err := ConfinedPath(root, file)
	if err != nil {
		return nil, err
	}
	f, err := parser.ParseFile(token.NewFileSet(), full, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("cannot parse: %w", err)
	}
	names := map[string]bool{}
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
			names[fn.Name.Name] = true
		}
	}
	return names, nil
}
