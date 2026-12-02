package security

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestZAPLoginSession(t *testing.T) {
	h, err := Start(t)
	if err != nil {
		t.Fatal(err)
	}
	if h.Session == "" || h.Session == h.Token {
		t.Fatalf("session %q is not a separate credential", h.Session)
	}
	if !h.SessionValid() {
		t.Fatal("the scanner session does not open the overview")
	}
	h.Session = "forged"
	if h.SessionValid() {
		t.Fatal("a forged session opened the overview")
	}
}

func TestHarnessBindsLoopback(t *testing.T) {
	h, err := Start(t)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(h.URL)
	if err != nil {
		t.Fatal(err)
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() || u.Port() == "" {
		t.Fatalf("panel served at %s", h.URL)
	}
	dir := t.TempDir()
	if err := h.WriteFiles(filepath.Join(dir, "zap")); err != nil {
		t.Fatal(err)
	}
	cookie, err := os.ReadFile(filepath.Join(dir, "zap", "cookie"))
	if err != nil || !strings.HasSuffix(string(cookie), "="+h.Session) {
		t.Fatalf("cookie file = %q, %v", cookie, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "zap", "token")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the admin token was handed to the scanner")
	}
}

func TestReportDoesNotContainCredential(t *testing.T) {
	secret := "abc+def/ghi"
	if err := CheckReport([]byte(`{"site":[{"@name":"http://127.0.0.1:1"}]}`), secret); err != nil {
		t.Fatalf("clean report refused: %v", err)
	}
	for _, report := range []string{`cookie: abc+def/ghi`, `"param":"abc%2Bdef%2Fghi"`} {
		if err := CheckReport([]byte(report), secret, ""); !errors.Is(err, ErrCredentialInReport) {
			t.Fatalf("report %q accepted: %v", report, err)
		}
	}
}

// TestServeForZAP keeps the panel running for the scan in CI. It runs only
// when COMPORTA_ZAP_DIR is set: it writes the target and session there, waits
// for a "done" file, then requires the session to still be valid and the
// report to be free of credentials.
func TestServeForZAP(t *testing.T) {
	dir := os.Getenv("COMPORTA_ZAP_DIR")
	if dir == "" {
		t.Skip("COMPORTA_ZAP_DIR is not set")
	}
	h, err := Start(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.WriteFiles(dir); err != nil {
		t.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	done := filepath.Join(dir, "done")
	for {
		if _, err := os.Stat(done); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("the scan did not finish in time")
		case <-time.After(time.Second):
		}
	}
	if !h.SessionValid() {
		t.Fatal("the session expired or was revoked during the scan, so the scan was not authenticated to the end")
	}
	report, err := os.ReadFile(filepath.Join(dir, "report", "zap-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckReport(report, h.Secrets()...); err != nil {
		t.Fatal(err)
	}
}
