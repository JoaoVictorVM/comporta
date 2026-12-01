package qualitygate

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func gremlinsJSON(statuses map[string]int, totals map[string]int) string {
	var muts []string
	for status, n := range statuses {
		for i := 0; i < n; i++ {
			muts = append(muts, fmt.Sprintf(`{"type":"CONDITIONALS_NEGATION","status":%q,"line":%d,"column":1}`, status, i+1))
		}
	}
	get := func(k string, status string) int {
		if v, ok := totals[k]; ok {
			return v
		}
		return statuses[status]
	}
	return fmt.Sprintf(`{"go_module":"m","files":[{"file_name":"a.go","mutations":[%s]}],"mutants_killed":%d,"mutants_lived":%d,"mutants_not_covered":%d,"mutants_not_viable":%d}`,
		strings.Join(muts, ","), get("killed", "KILLED"), get("lived", "LIVED"), get("not_covered", "NOT COVERED"), get("not_viable", "NOT VIABLE"))
}

func TestMutationScorePerPackage(t *testing.T) {
	strong, err := ParseGremlins(strings.NewReader(gremlinsJSON(map[string]int{"KILLED": 9, "LIVED": 1}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	weak, err := ParseGremlins(strings.NewReader(gremlinsJSON(map[string]int{"KILLED": 69, "LIVED": 31, "NOT COVERED": 50}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	edge, err := ParseGremlins(strings.NewReader(gremlinsJSON(map[string]int{"KILLED": 70, "LIVED": 30, "TIMED OUT": 4}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	res, err := CheckMutation(map[string]MutationCounts{"a": strong, "b": weak, "c": edge}, []string{"a", "b", "c"}, 70)
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || len(res.Failures) != 1 || !strings.HasPrefix(res.Failures[0], "b: 69 killed / 100") {
		t.Fatalf("result = %+v", res)
	}
	res, err = CheckMutation(map[string]MutationCounts{"a": strong}, []string{"a", "b"}, 70)
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed {
		t.Fatal("a package without report passed")
	}
	res, err = CheckMutation(map[string]MutationCounts{"a": strong, "z": strong}, []string{"a"}, 70)
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed {
		t.Fatal("a report for an ungated package passed silently")
	}
}

func TestMutationDenominator(t *testing.T) {
	c, err := ParseGremlins(strings.NewReader(gremlinsJSON(map[string]int{"KILLED": 3, "LIVED": 1, "NOT COVERED": 10, "NOT VIABLE": 2, "TIMED OUT": 5}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if c.Killed+c.Lived != 4 || c.Score() != 75 {
		t.Fatalf("counts = %+v, score %.2f", c, c.Score())
	}
	if _, err := ParseGremlins(strings.NewReader(gremlinsJSON(map[string]int{"KILLED": 3}, map[string]int{"killed": 30}))); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("totals mismatch err = %v", err)
	}
	if _, err := ParseGremlins(strings.NewReader(`{"files":[]}`)); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("missing fields err = %v", err)
	}
	empty, err := ParseGremlins(strings.NewReader(gremlinsJSON(map[string]int{"NOT COVERED": 3}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	res, err := CheckMutation(map[string]MutationCounts{"a": empty}, []string{"a"}, 70)
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed {
		t.Fatal("a package with no killed or survived mutant passed")
	}
}

func TestMutationRejectsUnknownStatus(t *testing.T) {
	if _, err := ParseGremlins(strings.NewReader(gremlinsJSON(map[string]int{"PROBABLY KILLED": 1}, nil))); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("unknown status err = %v", err)
	}
	if _, err := ParseGremlins(strings.NewReader("not json")); !errors.Is(err, ErrIncompleteReport) {
		t.Fatalf("invalid JSON err = %v", err)
	}
	if _, err := CheckMutation(nil, []string{"a"}, 101); err == nil {
		t.Fatal("floor above 100 accepted")
	}
}
