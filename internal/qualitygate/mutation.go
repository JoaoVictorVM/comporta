package qualitygate

import (
	"encoding/json"
	"fmt"
	"io"
)

// MutationFloor is the minimum mutation score of each critical package.
const MutationFloor = 70.0

// GremlinsReport is the machine-readable output of gremlins unleash --output.
type GremlinsReport struct {
	GoModule          *string        `json:"go_module"`
	Files             []GremlinsFile `json:"files"`
	MutantsKilled     *int64         `json:"mutants_killed"`
	MutantsLived      *int64         `json:"mutants_lived"`
	MutantsNotCovered *int64         `json:"mutants_not_covered"`
	MutantsNotViable  *int64         `json:"mutants_not_viable"`
}

// GremlinsFile lists the mutants of one source file.
type GremlinsFile struct {
	FileName  string             `json:"file_name"`
	Mutations []GremlinsMutation `json:"mutations"`
}

// GremlinsMutation is one mutant and its final status.
type GremlinsMutation struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
}

// MutationCounts are the mutants of one package by status.
type MutationCounts struct {
	Killed, Lived, NotCovered, NotViable, TimedOut, Skipped int64
}

// Score is killed / (killed + survived), as a percentage.
func (c MutationCounts) Score() float64 { return percent(c.Killed, c.Killed+c.Lived) }

// ParseGremlins reads a gremlins report and recounts its mutants from the
// per-file list, refusing a report whose totals disagree with that list.
func ParseGremlins(r io.Reader) (MutationCounts, error) {
	var rep GremlinsReport
	dec := json.NewDecoder(r)
	if err := dec.Decode(&rep); err != nil {
		return MutationCounts{}, incomplete("gremlins report is not JSON: %v", err)
	}
	if rep.GoModule == nil || rep.Files == nil || rep.MutantsKilled == nil || rep.MutantsLived == nil || rep.MutantsNotCovered == nil || rep.MutantsNotViable == nil {
		return MutationCounts{}, incomplete("gremlins report misses a required field")
	}
	var c MutationCounts
	for _, f := range rep.Files {
		for _, m := range f.Mutations {
			switch m.Status {
			case "KILLED":
				c.Killed++
			case "LIVED":
				c.Lived++
			case "NOT COVERED":
				c.NotCovered++
			case "NOT VIABLE":
				c.NotViable++
			// A timeout is neither a kill nor a survivor unless gremlins itself
			// classified it as killed, so it stays out of the denominator.
			case "TIMED OUT":
				c.TimedOut++
			case "SKIPPED":
				c.Skipped++
			default:
				return MutationCounts{}, incomplete("unknown mutant status %q in %s:%d", m.Status, f.FileName, m.Line)
			}
		}
	}
	if c.Killed != *rep.MutantsKilled || c.Lived != *rep.MutantsLived || c.NotCovered != *rep.MutantsNotCovered || c.NotViable != *rep.MutantsNotViable {
		return MutationCounts{}, incomplete("gremlins totals do not match the listed mutants")
	}
	return c, nil
}

// CheckMutation gates each package by its own score. reports maps a package to
// its parsed counts; a required package without a report fails.
func CheckMutation(reports map[string]MutationCounts, required []string, floor float64) (*Result, error) {
	floorBP, err := percentToBasisPoints(floor)
	if err != nil {
		return nil, err
	}
	if len(required) == 0 {
		return nil, fmt.Errorf("no package to check")
	}
	res := newResult("mutation", "gremlins")
	for _, pkg := range required {
		c, ok := reports[pkg]
		if !ok {
			res.fail("%s: no mutation report", pkg)
			continue
		}
		den := c.Killed + c.Lived
		if den == 0 {
			res.fail("%s: no mutant was killed or survived, so the score has no evidence", pkg)
			continue
		}
		msg := fmt.Sprintf("%s: %d killed / %d killed+survived = %.2f%% (floor %.2f%%); not covered %d, not viable %d, timed out %d, skipped %d",
			pkg, c.Killed, den, c.Score(), floor, c.NotCovered, c.NotViable, c.TimedOut, c.Skipped)
		if meetsFloor(c.Killed, den, floorBP) {
			res.detail("%s", msg)
		} else {
			res.fail("%s", msg)
		}
	}
	for _, pkg := range sortedKeys(reports) {
		if !contains(required, pkg) {
			res.fail("%s: report for a package that is not gated", pkg)
		}
	}
	return res, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
