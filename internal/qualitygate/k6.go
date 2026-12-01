package qualitygate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
)

// Latency targets of the product: added p95 below 5 ms without streaming and
// added p95 time to first byte below 10 ms with streaming.
const (
	AddedLatencyLimitMS = 5.0
	AddedTTFBLimitMS    = 10.0
	// RequestCountTolerance is the accepted gap between expected and completed
	// iterations, as a fraction.
	RequestCountTolerance = 0.005
)

// LoadReport is the structured result of the load harness.
type LoadReport struct {
	SchemaVersion   int                     `json:"schema_version"`
	Commit          string                  `json:"commit"`
	Tool            string                  `json:"tool"`
	Environment     LoadEnvironment         `json:"environment"`
	RatePerSecond   float64                 `json:"rate_per_second"`
	DurationSeconds float64                 `json:"duration_seconds"`
	PayloadBytes    int64                   `json:"payload_bytes"`
	Scenarios       map[string]LoadScenario `json:"scenarios"`
}

// LoadEnvironment records where the numbers were measured.
type LoadEnvironment struct {
	Go     string `json:"go"`
	K6     string `json:"k6"`
	OS     string `json:"os"`
	Kernel string `json:"kernel"`
	Runner string `json:"runner"`
	CPU    string `json:"cpu"`
	Config string `json:"config"`
}

// LoadScenario compares the direct path to the provider with the gateway path.
type LoadScenario struct {
	Direct  *LoadMetrics `json:"direct"`
	Gateway *LoadMetrics `json:"gateway"`
}

// LoadMetrics are the k6 measurements of one run.
type LoadMetrics struct {
	Requests          int64    `json:"requests"`
	Expected          int64    `json:"expected"`
	Failed            int64    `json:"failed"`
	DroppedIterations int64    `json:"dropped_iterations"`
	P50DurationMS     *float64 `json:"p50_duration_ms"`
	P95DurationMS     *float64 `json:"p95_duration_ms"`
	P95WaitingMS      *float64 `json:"p95_waiting_ms"`
}

// ParseLoadReport decodes a load report, refusing unknown fields and versions.
func ParseLoadReport(r io.Reader) (*LoadReport, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var rep LoadReport
	if err := dec.Decode(&rep); err != nil {
		return nil, incomplete("load report: %v", err)
	}
	if rep.SchemaVersion != SchemaVersion {
		return nil, incomplete("load report has schema version %d, expected %d", rep.SchemaVersion, SchemaVersion)
	}
	if rep.Commit == "" || rep.Tool == "" {
		return nil, incomplete("load report misses commit or tool")
	}
	return &rep, nil
}

// CheckLoad applies the latency, rate and error targets. A negative added
// latency is kept as measured, never truncated to zero.
func CheckLoad(rep *LoadReport) *Result {
	res := newResult("k6", rep.Tool)
	res.Commit = rep.Commit
	env := rep.Environment
	if env.Go == "" || env.K6 == "" || env.OS == "" || env.Runner == "" {
		res.fail("environment is incomplete: go, k6, os and runner are required")
	}
	if !(rep.RatePerSecond > 0) || !(rep.DurationSeconds > 0) || rep.PayloadBytes <= 0 ||
		math.IsInf(rep.RatePerSecond, 0) || math.IsInf(rep.DurationSeconds, 0) {
		res.fail("rate, duration and payload must be positive finite numbers")
	}
	targets := []struct {
		scenario string
		limit    float64
		metric   func(*LoadMetrics) *float64
		label    string
	}{
		{"json", AddedLatencyLimitMS, func(m *LoadMetrics) *float64 { return m.P95DurationMS }, "added p95 latency"},
		{"stream", AddedTTFBLimitMS, func(m *LoadMetrics) *float64 { return m.P95WaitingMS }, "added p95 time to first byte"},
	}
	for _, t := range targets {
		sc, ok := rep.Scenarios[t.scenario]
		if !ok || sc.Direct == nil || sc.Gateway == nil {
			res.fail("%s: scenario missing the direct or gateway run", t.scenario)
			continue
		}
		okRuns := true
		for _, side := range []struct {
			name string
			m    *LoadMetrics
		}{{"direct", sc.Direct}, {"gateway", sc.Gateway}} {
			if !checkRun(res, t.scenario+" "+side.name, side.m) {
				okRuns = false
			}
		}
		g, d := t.metric(sc.Gateway), t.metric(sc.Direct)
		if g == nil || d == nil {
			res.fail("%s: %s is missing", t.scenario, t.label)
			continue
		}
		if finite("metric", *g) != nil || finite("metric", *d) != nil || *g < 0 || *d < 0 {
			res.fail("%s: %s is not a valid measurement", t.scenario, t.label)
			continue
		}
		added := *g - *d
		msg := fmt.Sprintf("%s: %s %.3f ms (gateway %.3f ms, direct %.3f ms, limit below %.0f ms)", t.scenario, t.label, added, *g, *d, t.limit)
		if added < t.limit && okRuns {
			res.detail("%s", msg)
		} else {
			res.fail("%s", msg)
		}
	}
	return res
}

func checkRun(res *Result, label string, m *LoadMetrics) bool {
	ok := true
	if m.Requests <= 0 || m.Expected <= 0 {
		res.fail("%s: no samples", label)
		return false
	}
	if m.Failed != 0 {
		res.fail("%s: %d failed requests", label, m.Failed)
		ok = false
	}
	if m.DroppedIterations != 0 {
		res.fail("%s: %d dropped iterations, the rate was not sustained", label, m.DroppedIterations)
		ok = false
	}
	gap := math.Abs(float64(m.Requests-m.Expected)) / float64(m.Expected)
	if gap > RequestCountTolerance {
		res.fail("%s: %d requests for %d expected (%.2f%% off)", label, m.Requests, m.Expected, gap*100)
		ok = false
	}
	for name, v := range map[string]*float64{"p50 duration": m.P50DurationMS, "p95 duration": m.P95DurationMS, "p95 waiting": m.P95WaitingMS} {
		if v != nil && finite(name, *v) != nil {
			res.fail("%s: %s is not finite", label, name)
			ok = false
		}
	}
	return ok
}
