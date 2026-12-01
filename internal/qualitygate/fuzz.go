package qualitygate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// FuzzTarget is a fuzz function of a package directory.
type FuzzTarget struct {
	Package string
	Func    string
}

// RequiredFuzzTargets are the parsers and validators that must stay fuzzed:
// SSE framing, the JSON envelope, the YAML loader, the user ID validator and
// the sensitive data detectors.
var RequiredFuzzTargets = []FuzzTarget{
	{"internal/proxy", "FuzzSSEFraming"},
	{"internal/proxy", "FuzzJSONSpansAndPatchPreservation"},
	{"internal/config", "FuzzLoadYAML"},
	{"internal/useridentity", "FuzzOpaqueIdentityValidation"},
	{"internal/sensitivedata", "FuzzScanner"},
	{"internal/sensitivedata", "FuzzSecretCandidates"},
}

// CheckFuzzTargets confirms that every required target is declared in a test
// file of its package, before any fuzzing time is spent.
func CheckFuzzTargets(repoRoot string, required []FuzzTarget) *Result {
	res := newResult("fuzz-targets", "qualitygate")
	cache := map[string]map[string]bool{}
	for _, t := range required {
		funcs, ok := cache[t.Package]
		if !ok {
			var err error
			funcs, err = packageTestFuncs(repoRoot, t.Package)
			if err != nil {
				res.fail("%s: %v", t.Package, err)
			}
			cache[t.Package] = funcs
		}
		if funcs[t.Func] {
			res.detail("%s %s", t.Package, t.Func)
		} else {
			res.fail("%s: required fuzz target %s is missing", t.Package, t.Func)
		}
	}
	return res
}

func packageTestFuncs(root, pkg string) (map[string]bool, error) {
	dir, err := ConfinedPath(root, pkg)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Fuzz") {
				names[fn.Name.Name] = true
			}
		}
	}
	return names, nil
}
