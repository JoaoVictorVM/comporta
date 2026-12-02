// Command qualitygate decides the CI gates from structured reports. It is an
// internal tool and is never part of a release archive.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/JoaoVictorVM/comporta/internal/qualitygate"
)

const usage = `usage: qualitygate <check> [flags]

checks:
  coverage   -profile cover.out [-floor 90] [-packages a,b]
  mutation   -report pkg=gremlins.json ... [-floor 70]
  benchmark  -benchstat result.csv -config quality/benchmarks.yaml [-threshold 10] | -plan
  k6         -report load.json
  sarif      -report results.sarif [-workspace .] [-rules quality/zap-rules.conf]
  threats    [-model docs/security/threat-model.md] [-root .]
  workflows  [-dir .github/workflows]
  fuzz       [-root .] [-list]
  release-manifest -dir dist -version 1.2.3 -commit SHA -workflow ID -image ghcr.io/o/comporta -digest sha256:... [-check]
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	check, rest := args[0], args[1:]
	fs := flag.NewFlagSet(check, flag.ContinueOnError)
	fs.SetOutput(stderr)
	commit := fs.String("commit", os.Getenv("GITHUB_SHA"), "commit the reports belong to")
	var res *qualitygate.Result
	var err error
	switch check {
	case "coverage":
		profile := fs.String("profile", "", "Go cover profile")
		floor := fs.Float64("floor", qualitygate.CoverageFloor, "minimum percent per package")
		pkgs := fs.String("packages", strings.Join(qualitygate.CriticalPackages, ","), "comma-separated packages")
		if fs.Parse(rest) != nil {
			return 2
		}
		res, err = coverage(*profile, *floor, splitList(*pkgs))
	case "mutation":
		var reports multiFlag
		fs.Var(&reports, "report", "package=gremlins.json, repeated")
		floor := fs.Float64("floor", qualitygate.MutationFloor, "minimum score per package")
		pkgs := fs.String("packages", strings.Join(qualitygate.CriticalPackages, ","), "comma-separated packages")
		if fs.Parse(rest) != nil {
			return 2
		}
		res, err = mutation(reports, *floor, splitList(*pkgs))
	case "benchmark":
		csvPath := fs.String("benchstat", "", "benchstat -format csv output")
		cfg := fs.String("config", "quality/benchmarks.yaml", "declared benchmarks")
		threshold := fs.Float64("threshold", qualitygate.BenchmarkThreshold, "largest accepted regression in percent")
		plan := fs.Bool("plan", false, "print 'count benchtime package pattern' per declared package")
		if fs.Parse(rest) != nil {
			return 2
		}
		if *plan {
			set, err := qualitygate.LoadBenchmarkSet(*cfg)
			if err == nil {
				err = set.Plan(stdout)
			}
			if err != nil {
				fmt.Fprintf(stderr, "qualitygate benchmark: %v\n", err)
				return 1
			}
			return 0
		}
		res, err = benchmark(*csvPath, *cfg, *threshold)
	case "k6":
		report := fs.String("report", "", "load harness report")
		if fs.Parse(rest) != nil {
			return 2
		}
		res, err = load(*report)
	case "sarif":
		var reports multiFlag
		fs.Var(&reports, "report", "SARIF file, repeated")
		workspace := fs.String("workspace", ".", "workspace root of the analysed code")
		rules := fs.String("rules", "", "reviewed rule overrides, such as quality/zap-rules.conf")
		if fs.Parse(rest) != nil {
			return 2
		}
		res, err = sarif(reports, *workspace, *rules)
	case "threats":
		model := fs.String("model", "docs/security/threat-model.md", "threat model")
		root := fs.String("root", ".", "repository root")
		if fs.Parse(rest) != nil {
			return 2
		}
		res, err = threats(*model, *root)
	case "workflows":
		dir := fs.String("dir", ".github/workflows", "workflow directory")
		if fs.Parse(rest) != nil {
			return 2
		}
		res, err = qualitygate.CheckWorkflowDir(*dir)
	case "release-manifest":
		dir := fs.String("dir", "dist", "directory with the release files")
		version := fs.String("version", "", "version without the v prefix")
		workflow := fs.String("workflow", "", "identity of the release workflow")
		image := fs.String("image", "", "image repository")
		digest := fs.String("digest", "", "digest of the image manifest list")
		check := fs.Bool("check", false, "also require every SBOM and Sigstore bundle to be present")
		if fs.Parse(rest) != nil {
			return 2
		}
		if err := releaseManifest(stdout, *dir, *version, *commit, *workflow, *image, *digest, *check); err != nil {
			fmt.Fprintf(stderr, "qualitygate release-manifest: %v\n", err)
			return 1
		}
		return 0
	case "fuzz":
		root := fs.String("root", ".", "repository root")
		list := fs.Bool("list", false, "print one 'package target' line per required target")
		if fs.Parse(rest) != nil {
			return 2
		}
		res = qualitygate.CheckFuzzTargets(*root, qualitygate.RequiredFuzzTargets)
		if *list && res.Passed {
			for _, t := range qualitygate.RequiredFuzzTargets {
				fmt.Fprintf(stdout, "%s %s\n", t.Package, t.Func)
			}
			return 0
		}
	default:
		fmt.Fprint(stderr, usage)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "qualitygate %s: %v\n", check, err)
		return 1
	}
	if res.Commit == "" {
		res.Commit = *commit
	}
	if werr := res.Write(stdout); werr != nil {
		fmt.Fprintf(stderr, "qualitygate %s: %v\n", check, werr)
		return 1
	}
	if !res.Passed {
		return 1
	}
	return 0
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func open(path string) (*os.File, error) {
	if path == "" {
		return nil, errors.New("missing report path")
	}
	return os.Open(path) // #nosec G304,G703 -- the path is chosen by the operator or the CI step, reading it is the purpose
}

func coverage(path string, floor float64, pkgs []string) (*qualitygate.Result, error) {
	f, err := open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	profile, err := qualitygate.ParseCoverProfile(f)
	if err != nil {
		return nil, err
	}
	return qualitygate.CheckCoverage(profile, pkgs, floor)
}

func mutation(reports []string, floor float64, pkgs []string) (*qualitygate.Result, error) {
	counts := map[string]qualitygate.MutationCounts{}
	for _, r := range reports {
		pkg, path, ok := strings.Cut(r, "=")
		if !ok {
			return nil, fmt.Errorf("report %q must be package=path", r)
		}
		f, err := open(path)
		if err != nil {
			return nil, err
		}
		c, err := qualitygate.ParseGremlins(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", pkg, err)
		}
		counts[pkg] = c
	}
	return qualitygate.CheckMutation(counts, pkgs, floor)
}

func benchmark(csvPath, cfg string, threshold float64) (*qualitygate.Result, error) {
	set, err := qualitygate.LoadBenchmarkSet(cfg)
	if err != nil {
		return nil, err
	}
	f, err := open(csvPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := qualitygate.ParseBenchstatCSV(f)
	if err != nil {
		return nil, err
	}
	return qualitygate.CheckBenchmarks(rows, set.Required(), threshold)
}

func load(path string) (*qualitygate.Result, error) {
	f, err := open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rep, err := qualitygate.ParseLoadReport(f)
	if err != nil {
		return nil, err
	}
	return qualitygate.CheckLoad(rep), nil
}

func sarif(paths []string, workspace, rules string) (*qualitygate.Result, error) {
	if len(paths) == 0 {
		return nil, errors.New("missing report path")
	}
	var overrides map[string]qualitygate.RuleOverride
	if rules != "" {
		f, err := os.Open(rules) // #nosec G304,G703 -- the path is chosen by the operator or the CI step, reading it is the purpose
		if err != nil {
			return nil, err
		}
		overrides, err = qualitygate.ParseRuleOverrides(f, ".")
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rules, err)
		}
	}
	merged := &qualitygate.Result{SchemaVersion: qualitygate.SchemaVersion, Check: "sarif", Passed: true}
	var tools []string
	for _, p := range paths {
		f, err := open(p)
		if err != nil {
			return nil, err
		}
		log, err := qualitygate.ParseSARIF(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		qualitygate.ApplyOverrides(log, overrides)
		qualitygate.SuppressGenerated(log, workspace)
		r := qualitygate.CheckSARIF(log, workspace)
		tools = append(tools, r.Tool)
		merged.Passed = merged.Passed && r.Passed
		merged.Failures = append(merged.Failures, r.Failures...)
		merged.Details = append(merged.Details, r.Details...)
	}
	merged.Tool = strings.Join(tools, ",")
	return merged, nil
}

func threats(model, root string) (*qualitygate.Result, error) {
	f, err := open(model)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	list, err := qualitygate.ParseThreatModel(f)
	if err != nil {
		return nil, err
	}
	return qualitygate.CheckThreats(list, root), nil
}

func releaseManifest(stdout io.Writer, dir, version, commit, workflow, image, digest string, check bool) error {
	f, err := os.Open(filepath.Join(dir, qualitygate.ChecksumsName(version))) // #nosec G304,G703 -- the release directory is chosen by the workflow step
	if err != nil {
		return err
	}
	checksums, err := qualitygate.ParseChecksums(f)
	f.Close()
	if err != nil {
		return err
	}
	m, err := qualitygate.BuildManifest(version, commit, workflow, checksums,
		qualitygate.ManifestImage{Repository: image, Digest: digest, Platforms: qualitygate.ImagePlatforms})
	if err != nil {
		return err
	}
	if check {
		if err := qualitygate.CheckReleaseDir(m, dir, checksums); err != nil {
			return err
		}
	}
	data, err := qualitygate.EncodeManifest(m)
	if err != nil {
		return err
	}
	_, err = stdout.Write(data)
	return err
}
