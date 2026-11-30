package demo

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// syntheticTexts are every text the simulator may send.
var syntheticTexts = map[string]bool{requestText: true, agentTask: true}

func collectTexts(value any, out *[]string) {
	switch v := value.(type) {
	case map[string]any:
		for key, inner := range v {
			if key == "content" || key == "text" {
				if s, ok := inner.(string); ok {
					*out = append(*out, s)
					continue
				}
			}
			collectTexts(inner, out)
		}
	case []any:
		for _, inner := range v {
			collectTexts(inner, out)
		}
	}
}

func TestRequestsCarryOnlySyntheticContent(t *testing.T) {
	s := newSimulation(t, nil)
	if err := s.sim.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(s.gateway.bodies) == 0 {
		t.Fatal("no request")
	}
	for _, body := range s.gateway.bodies {
		var parsed any
		if err := json.Unmarshal(body, &parsed); err != nil {
			t.Fatal(err)
		}
		var texts []string
		collectTexts(parsed, &texts)
		for _, text := range texts {
			if !syntheticTexts[text] && text != "status: pending" {
				t.Fatalf("unexpected content %q", text)
			}
		}
	}
}

func TestKeysNeverReachOutput(t *testing.T) {
	s := newSimulation(t, nil)
	if err := s.sim.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"key-support", "key-budget", "key-agent"} {
		if strings.Contains(s.out.String(), key) {
			t.Fatalf("output shows the key of an app")
		}
	}
	for _, user := range Users() {
		if strings.Contains(s.out.String(), user.ID) {
			t.Fatalf("output shows %s", user.ID)
		}
	}
	// A failure message is built from the status and code only.
	s.gateway.keys = map[string]bool{}
	_, err := s.sim.Client.Ordinary(context.Background(), Users()[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := unexpected("x", Response{Status: 401}); strings.Contains(err.Error(), "key-") {
		t.Fatal("the error names a key")
	}
}

func TestAgentContextGrows(t *testing.T) {
	s := newSimulation(t, nil)
	agent := NewAgent()
	var sizes []int
	for range 4 {
		r, err := s.sim.Client.Agent(context.Background(), agent)
		if err != nil || r.Status != 200 {
			t.Fatalf("%v %d", err, r.Status)
		}
		sizes = append(sizes, len(agent.Body(false)))
		if err := agent.Advance(r.Body, "status: pending"); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i < len(sizes); i++ {
		if sizes[i] <= sizes[i-1] {
			t.Fatalf("context sizes %v", sizes)
		}
	}
	if agent.Turns() != 4 {
		t.Fatalf("%d turns", agent.Turns())
	}
}
