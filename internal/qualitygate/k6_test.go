package qualitygate

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func ms(v float64) *float64 { return &v }

func run(p95, waiting float64) *LoadMetrics {
	return &LoadMetrics{Requests: 60000, Expected: 60000, P50DurationMS: ms(p95 / 2), P95DurationMS: ms(p95), P95WaitingMS: ms(waiting)}
}

func loadReport(jsonAdded, streamAdded float64) *LoadReport {
	return &LoadReport{
		SchemaVersion: 1, Commit: strings.Repeat("a", 40), Tool: "k6",
		Environment:   LoadEnvironment{Go: "go1.26.11", K6: "v1.4.0", OS: "linux", Kernel: "6.8", Runner: "ubuntu-24.04", CPU: "x"},
		RatePerSecond: 200, DurationSeconds: 300, PayloadBytes: 2048,
		Scenarios: map[string]LoadScenario{
			"json":   {Direct: run(20, 19), Gateway: run(20+jsonAdded, 19)},
			"stream": {Direct: run(30, 8), Gateway: run(30, 8+streamAdded)},
		},
	}
}

func TestAddedLatencyThresholds(t *testing.T) {
	for _, tc := range []struct {
		name           string
		json, stream   float64
		pass           bool
		failureContain string
	}{
		{"within both targets", 4.999, 9.999, true, ""},
		{"json exactly at limit", 5, 1, false, "json: added p95 latency 5.000"},
		{"stream exactly at limit", 1, 10, false, "stream: added p95 time to first byte 10.000"},
		{"negative difference is kept", -1.5, -0.5, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := CheckLoad(loadReport(tc.json, tc.stream))
			if res.Passed != tc.pass {
				t.Fatalf("passed = %v, failures %v", res.Passed, res.Failures)
			}
			if tc.failureContain != "" && !strings.Contains(strings.Join(res.Failures, "\n"), tc.failureContain) {
				t.Fatalf("failures = %v", res.Failures)
			}
		})
	}
	res := CheckLoad(loadReport(-1.5, 0))
	if !strings.Contains(strings.Join(res.Details, "\n"), "-1.500 ms") {
		t.Fatalf("negative difference was truncated: %v", res.Details)
	}
}

func TestK6RejectsDroppedIterations(t *testing.T) {
	rep := loadReport(1, 1)
	rep.Scenarios["json"].Gateway.DroppedIterations = 3
	if res := CheckLoad(rep); res.Passed {
		t.Fatal("dropped iterations passed")
	}
	rep = loadReport(1, 1)
	rep.Scenarios["stream"].Direct.Failed = 1
	if res := CheckLoad(rep); res.Passed {
		t.Fatal("failed requests passed")
	}
	rep = loadReport(1, 1)
	rep.Scenarios["json"].Gateway.Requests = 59699 // 0.502% short
	if res := CheckLoad(rep); res.Passed {
		t.Fatal("a short run passed")
	}
	rep = loadReport(1, 1)
	rep.Scenarios["json"].Gateway.Requests = 59700 // exactly 0.5% short
	if res := CheckLoad(rep); !res.Passed {
		t.Fatalf("a run within tolerance failed: %v", res.Failures)
	}
	rep = loadReport(1, 1)
	delete(rep.Scenarios, "stream")
	if res := CheckLoad(rep); res.Passed {
		t.Fatal("a missing scenario passed")
	}
	rep = loadReport(1, 1)
	rep.Scenarios["json"].Gateway.Requests = 0
	if res := CheckLoad(rep); res.Passed {
		t.Fatal("a run without samples passed")
	}
	rep = loadReport(1, 1)
	rep.Environment.Runner = ""
	if res := CheckLoad(rep); res.Passed {
		t.Fatal("a report without environment passed")
	}
}

func TestK6RejectsNonFiniteMetrics(t *testing.T) {
	data, err := json.Marshal(loadReport(1, 1))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := ParseLoadReport(strings.NewReader(string(data)))
	if err != nil || !CheckLoad(rep).Passed {
		t.Fatalf("valid report: %v", err)
	}
	for _, bad := range []string{
		strings.Replace(string(data), `"p95_duration_ms":21`, `"p95_duration_ms":NaN`, 1),
		strings.Replace(string(data), `"p95_duration_ms":21`, `"p95_duration_ms":1e999`, 1),
		strings.Replace(string(data), `"schema_version":1`, `"schema_version":2`, 1),
		strings.Replace(string(data), `"commit":"`+strings.Repeat("a", 40)+`"`, `"commit":""`, 1),
		strings.Replace(string(data), `"tool":"k6"`, `"tool":"k6","extra":1`, 1),
	} {
		if bad == string(data) {
			t.Fatal("fixture replacement did not apply")
		}
		if _, err := ParseLoadReport(strings.NewReader(bad)); !errors.Is(err, ErrIncompleteReport) {
			t.Fatalf("accepted %s: %v", bad, err)
		}
	}
	rep = loadReport(1, 1)
	rep.Scenarios["json"].Gateway.P95DurationMS = nil
	if CheckLoad(rep).Passed {
		t.Fatal("a missing percentile passed")
	}
	rep = loadReport(1, 1)
	rep.Scenarios["json"].Gateway.P95DurationMS = ms(-3)
	if CheckLoad(rep).Passed {
		t.Fatal("a negative percentile passed")
	}
}
