package limits

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type captureHandler struct{ values *[]string }

func (h captureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h captureHandler) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h captureHandler) WithGroup(string) slog.Handler            { return h }
func (h captureHandler) Handle(_ context.Context, r slog.Record) error {
	r.Attrs(func(a slog.Attr) bool {
		*h.values = append(*h.values, a.Value.String())
		return true
	})
	return nil
}

func TestTimezoneActivationLogStripsLineBreaksFromAppName(t *testing.T) {
	var values []string
	at := time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)
	m := New(Options{Clock: fixedClock{civil: at}, Logger: slog.New(captureHandler{values: &values})})
	m.activate("app\r\nlevel=ERROR forged", &zone{pending: "UTC"}, at)
	if len(values) == 0 {
		t.Fatal("activation was not logged")
	}
	for _, v := range values {
		if strings.ContainsAny(v, "\r\n") {
			t.Fatalf("log value keeps a line break: %q", v)
		}
	}
}
