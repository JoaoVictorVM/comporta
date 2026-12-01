package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JoaoVictorVM/comporta/internal/telemetry"
)

func TestBlockClassification(t *testing.T) {
	user := &LimitDetail{Scope: string(telemetry.ScopeUser)}
	for _, tc := range []struct {
		code   Code
		detail *LimitDetail
		want   telemetry.Block
	}{
		{CodeRateLimited, nil, telemetry.Block{Type: telemetry.BlockRate, Scope: telemetry.ScopeApp}},
		{CodeRateLimited, user, telemetry.Block{Type: telemetry.BlockRate, Scope: telemetry.ScopeUser}},
		{CodeConcurrencyExceeded, user, telemetry.Block{Type: telemetry.BlockConcurrency, Scope: telemetry.ScopeUser}},
		{CodeBudgetExceeded, nil, telemetry.Block{Type: telemetry.BlockBudget, Scope: telemetry.ScopeApp}},
		{CodeHardCapExceeded, nil, telemetry.Block{Type: telemetry.BlockHardCap, Scope: telemetry.ScopeApp}},
		{CodeBudgetReserved, nil, telemetry.Block{Type: telemetry.BlockReservation, Scope: telemetry.ScopeApp}},
		{CodeLoopDetected, nil, telemetry.Block{Type: telemetry.BlockLoop, Scope: telemetry.ScopeUser}},
		{CodeSensitiveDataBlocked, nil, telemetry.Block{Type: telemetry.BlockSensitive, Scope: telemetry.ScopeRequest}},
		{CodeAppPaused, user, telemetry.Block{Type: telemetry.BlockPaused, Scope: telemetry.ScopeApp}},
		{CodeUserMaintenance, nil, telemetry.Block{Type: telemetry.BlockPaused, Scope: telemetry.ScopeUser}},
		{CodeModelNotAllowed, nil, telemetry.Block{Type: telemetry.BlockValidation, Scope: telemetry.ScopeRequest}},
		{CodeUserDocumentNotAllowed, nil, telemetry.Block{Type: telemetry.BlockValidation, Scope: telemetry.ScopeRequest}},
		{CodeInternalError, nil, telemetry.Block{}},
		{CodeLoopGuardUnavailable, nil, telemetry.Block{}},
	} {
		if got := blockOf(tc.code, tc.detail); got != tc.want {
			t.Fatalf("blockOf(%s) = %+v, want %+v", tc.code, got, tc.want)
		}
	}
	for status, blocked := range map[int]bool{401: true, 403: true, 429: true, 500: false, 503: false, 200: false} {
		if got := authenticationBlock(status).Type == telemetry.BlockAuthentication; got != blocked {
			t.Fatalf("authenticationBlock(%d) blocked = %v", status, got)
		}
	}
}

func TestRejectionShapes(t *testing.T) {
	if r := loopUnavailable(); r.Status != http.StatusServiceUnavailable || r.Code != CodeLoopGuardUnavailable || r.Class != ClassInternal {
		t.Fatalf("loop unavailable = %+v", r)
	}
	if r := clientLeft(); r.Status != 0 || r.Code != CodeClientDisconnected || r.Class != ClassClientCancel {
		t.Fatalf("client left = %+v", r)
	}
	if got := formatBytes(4_000_000); got != "4 MB" {
		t.Fatalf("formatBytes = %q", got)
	}
	if got := formatBytes(4_000_001); got != "4000001 bytes" {
		t.Fatalf("formatBytes = %q", got)
	}
	long := strings.Repeat("m", 300)
	if got := boundedText(long); len(got) != 120 {
		t.Fatalf("boundedText kept %d bytes", len(got))
	}
	if got := boundedText("short"); got != "short" {
		t.Fatalf("boundedText = %q", got)
	}
}

func TestTrackedWriterUnwrap(t *testing.T) {
	rec := httptest.NewRecorder()
	w := &trackedWriter{ResponseWriter: rec}
	if w.Unwrap() != rec {
		t.Fatal("Unwrap does not return the underlying writer")
	}
}

func TestSSEParserFinish(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		ok          bool
		data        string
	}{
		{"complete final event without blank line", "data: {\"a\":1}\n", true, `{"a":1}`},
		{"final line ended by carriage return", "event: done\rdata: x\r", true, "x"},
		{"only a comment", ": keepalive\n", false, ""},
		{"nothing", "", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newSSEParser()
			p.Feed([]byte(tc.input))
			for {
				_, ok, err := p.Next()
				if err != nil {
					t.Fatal(err)
				}
				if !ok {
					break
				}
			}
			event, ok := p.Finish()
			if ok != tc.ok || string(event.Data) != tc.data {
				t.Fatalf("Finish = %q, %v", event.Data, ok)
			}
		})
	}
}

func TestStreamFailureAndErrorKinds(t *testing.T) {
	f := invalidUpstream("bad frame")
	if f.Error() != "bad frame" || f.failure.Status != 502 || f.failure.Code != CodeInvalidUpstreamResponse {
		t.Fatalf("invalid upstream = %+v", f)
	}
	for raw, want := range map[string]string{
		`{"type":"server_error","code":"x"}`: "server_error",
		`{"code":"rate_limit_exceeded"}`:     "rate_limit_exceeded",
		`{}`:                                 "",
		`"just text"`:                        "",
		`not json`:                           "",
	} {
		if got := openAIErrorKind(json.RawMessage(raw)); got != want {
			t.Fatalf("openAIErrorKind(%s) = %q, want %q", raw, got, want)
		}
	}
}
