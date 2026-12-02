package qualitygate

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
)

// SARIF is the subset of a SARIF 2.1.0 log read by the gate.
type SARIF struct {
	Version *string    `json:"version"`
	Runs    []SARIFRun `json:"runs"`
}

// SARIFRun is the output of one tool.
type SARIFRun struct {
	Tool struct {
		Driver struct {
			Name  string      `json:"name"`
			Rules []SARIFRule `json:"rules"`
		} `json:"driver"`
	} `json:"tool"`
	OriginalURIBaseIDs map[string]struct {
		URI string `json:"uri"`
	} `json:"originalUriBaseIds"`
	Results []SARIFResult `json:"results"`
}

// SARIFRule carries the default level of a rule.
type SARIFRule struct {
	ID                   string `json:"id"`
	DefaultConfiguration *struct {
		Level string `json:"level"`
	} `json:"defaultConfiguration"`
}

// SARIFResult is one finding.
type SARIFResult struct {
	RuleID       string                `json:"ruleId"`
	RuleIndex    *int                  `json:"ruleIndex"`
	Level        string                `json:"level"`
	Message      struct{ Text string } `json:"message"`
	Locations    []SARIFLocation       `json:"locations"`
	Suppressions []SARIFSuppression    `json:"suppressions"`
}

// SARIFLocation points at a file or, for a DAST scanner, a URL.
type SARIFLocation struct {
	PhysicalLocation *struct {
		ArtifactLocation *struct {
			URI       string `json:"uri"`
			URIBaseID string `json:"uriBaseId"`
		} `json:"artifactLocation"`
		Region *struct {
			StartLine int `json:"startLine"`
		} `json:"region"`
	} `json:"physicalLocation"`
}

// SARIFSuppression marks a reviewed exception.
type SARIFSuppression struct {
	Kind          string `json:"kind"`
	Status        string `json:"status"`
	Justification string `json:"justification"`
}

// ParseSARIF decodes a SARIF log and checks its version.
func ParseSARIF(r io.Reader) (*SARIF, error) {
	var log SARIF
	if err := json.NewDecoder(r).Decode(&log); err != nil {
		return nil, incomplete("SARIF is not JSON: %v", err)
	}
	if log.Version == nil || *log.Version != "2.1.0" {
		return nil, incomplete("SARIF version must be 2.1.0")
	}
	if log.Runs == nil {
		return nil, incomplete("SARIF has no runs")
	}
	return &log, nil
}

// CheckSARIF fails on any warning or error that does not carry an accepted,
// justified suppression, and on locations that leave the workspace. Notes stay
// informative. A missing level means warning, as the SARIF standard defines.
func CheckSARIF(log *SARIF, workspace string) *Result {
	tool := "sarif"
	if len(log.Runs) > 0 && log.Runs[0].Tool.Driver.Name != "" {
		tool = log.Runs[0].Tool.Driver.Name
	}
	res := newResult("sarif", tool)
	total := 0
	for _, run := range log.Runs {
		rules := map[string]string{}
		for _, rule := range run.Tool.Driver.Rules {
			if rule.DefaultConfiguration != nil {
				rules[rule.ID] = rule.DefaultConfiguration.Level
			}
		}
		for _, f := range run.Results {
			total++
			level := f.Level
			if level == "" && f.RuleIndex != nil && *f.RuleIndex >= 0 && *f.RuleIndex < len(run.Tool.Driver.Rules) {
				if dc := run.Tool.Driver.Rules[*f.RuleIndex].DefaultConfiguration; dc != nil {
					level = dc.Level
				}
			}
			if level == "" {
				level = rules[f.RuleID]
			}
			if level == "" {
				level = "warning"
			}
			where := ""
			for _, loc := range f.Locations {
				if loc.PhysicalLocation == nil || loc.PhysicalLocation.ArtifactLocation == nil {
					continue
				}
				uri := loc.PhysicalLocation.ArtifactLocation.URI
				if err := checkLocation(uri, workspace); err != nil {
					res.fail("%s %s: %v", run.Tool.Driver.Name, f.RuleID, err)
				}
				if where == "" {
					where = uri
					if r := loc.PhysicalLocation.Region; r != nil && r.StartLine > 0 {
						where = fmt.Sprintf("%s:%d", uri, r.StartLine)
					}
				}
			}
			label := fmt.Sprintf("%s %s %s at %s", run.Tool.Driver.Name, level, f.RuleID, where)
			switch level {
			case "error", "warning":
				if reviewedSuppression(f.Suppressions) {
					res.detail("%s: suppressed after review", label)
				} else {
					res.fail("%s: %s", label, firstLine(f.Message.Text))
				}
			case "note", "none":
				res.detail("%s: informative", label)
			default:
				res.fail("%s: unknown level", label)
			}
		}
	}
	res.detail("%d results", total)
	return res
}

// reviewedSuppression accepts only a suppression that is accepted (an empty
// status means accepted in SARIF) and explains why.
func reviewedSuppression(s []SARIFSuppression) bool {
	for _, sup := range s {
		if (sup.Status == "" || sup.Status == "accepted") && strings.TrimSpace(sup.Justification) != "" {
			return true
		}
	}
	return false
}

func checkLocation(uri, workspace string) error {
	if uri == "" {
		return nil
	}
	u, err := url.Parse(uri)
	if err == nil && u.Scheme != "" && len(u.Scheme) > 1 {
		switch u.Scheme {
		case "http", "https":
			host := u.Hostname()
			ip := net.ParseIP(host)
			if host == "localhost" || (ip != nil && ip.IsLoopback()) {
				return nil
			}
			return fmt.Errorf("URL %q is not a loopback address", uri)
		case "file":
			return fmt.Errorf("absolute file URI %q", uri)
		default:
			return fmt.Errorf("unsupported URI scheme in %q", uri)
		}
	}
	decoded, err := url.PathUnescape(uri)
	if err != nil {
		return fmt.Errorf("invalid URI %q", uri)
	}
	_, err = ConfinedPath(workspace, decoded)
	return err
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}

// RuleOverride lowers a scanner rule from failing to informative after review.
type RuleOverride struct {
	Action        string
	Justification string
	Test          TestRef
}

var overrideTestPattern = regexp.MustCompile(`([A-Za-z0-9_./-]+_test\.go):((?:Test|Fuzz)[A-Za-z0-9_]*)`)

// ParseRuleOverrides reads lines of "<rule id> <WARN|IGNORE|FAIL> <justification>",
// separated by tabs or spaces. Lowering a rule requires a justification that
// names a compensating test as path_test.go:TestName, and that test must exist.
func ParseRuleOverrides(r io.Reader, repoRoot string) (map[string]RuleOverride, error) {
	out := map[string]RuleOverride{}
	sc := bufio.NewScanner(r)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		fields := strings.Fields(text)
		if len(fields) < 2 {
			return nil, fmt.Errorf("line %d: expected rule ID and action", line)
		}
		id, action := fields[0], fields[1]
		if _, dup := out[id]; dup {
			return nil, fmt.Errorf("line %d: rule %s listed twice", line, id)
		}
		justification := strings.TrimSpace(strings.Join(fields[2:], " "))
		switch action {
		case "FAIL":
			out[id] = RuleOverride{Action: action, Justification: justification}
			continue
		case "WARN", "IGNORE":
		default:
			return nil, fmt.Errorf("line %d: unknown action %q", line, action)
		}
		m := overrideTestPattern.FindStringSubmatch(justification)
		if m == nil {
			return nil, fmt.Errorf("line %d: lowering rule %s needs a justification naming a compensating test", line, id)
		}
		names, err := testFuncs(repoRoot, m[1])
		if err != nil {
			return nil, fmt.Errorf("line %d: %s: %w", line, m[1], err)
		}
		if !names[m[2]] {
			return nil, fmt.Errorf("line %d: %s has no function %s", line, m[1], m[2])
		}
		out[id] = RuleOverride{Action: action, Justification: justification, Test: TestRef{File: m[1], Func: m[2]}}
	}
	return out, sc.Err()
}

// ApplyOverrides turns failures of reviewed rules into details. It works on
// the log before CheckSARIF by marking matching results as suppressed.
func ApplyOverrides(log *SARIF, overrides map[string]RuleOverride) {
	for i := range log.Runs {
		for j := range log.Runs[i].Results {
			res := &log.Runs[i].Results[j]
			o, ok := overrides[res.RuleID]
			if !ok || o.Action == "FAIL" {
				continue
			}
			res.Suppressions = append(res.Suppressions, SARIFSuppression{Kind: "external", Status: "accepted", Justification: o.Justification})
		}
	}
}

var generatedHeader = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)

// SuppressGenerated marks results located in generated Go files as reviewed:
// the fix belongs to the generator, and its source is scanned instead. A file
// counts as generated only with the standard header before its package clause.
func SuppressGenerated(log *SARIF, workspace string) {
	generated := map[string]bool{}
	for i := range log.Runs {
		for j := range log.Runs[i].Results {
			res := &log.Runs[i].Results[j]
			if len(res.Locations) == 0 || res.Locations[0].PhysicalLocation == nil || res.Locations[0].PhysicalLocation.ArtifactLocation == nil {
				continue
			}
			uri := res.Locations[0].PhysicalLocation.ArtifactLocation.URI
			is, seen := generated[uri]
			if !seen {
				is = isGeneratedGo(workspace, uri)
				generated[uri] = is
			}
			if is {
				res.Suppressions = append(res.Suppressions, SARIFSuppression{Kind: "external", Status: "accepted", Justification: "generated file"})
			}
		}
	}
}

func isGeneratedGo(workspace, uri string) bool {
	if !strings.HasSuffix(uri, ".go") || checkLocation(uri, workspace) != nil {
		return false
	}
	decoded, err := url.PathUnescape(uri)
	if err != nil {
		return false
	}
	path, err := ConfinedPath(workspace, decoded)
	if err != nil {
		return false
	}
	f, err := os.Open(path) // #nosec G304 -- confined to the workspace by ConfinedPath
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "package ") {
			return false
		}
		if generatedHeader.MatchString(line) {
			return true
		}
	}
	return false
}
