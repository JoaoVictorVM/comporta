// Package security holds the harness that serves the real admin panel, over
// synthetic data on an ephemeral loopback port, for the OWASP ZAP scan.
package security

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JoaoVictorVM/comporta/internal/admin"
	"github.com/JoaoVictorVM/comporta/internal/panel/paneltest"
)

// ProtectedPages are the screens that must answer with the session and refuse
// without it. The ZAP plan requests each of them and fails on another status.
var ProtectedPages = []string{"/", "/apps", "/users", "/providers", "/configuration", "/requests", "/events"}

// Harness is a running panel and the session the scanner uses.
type Harness struct {
	URL     string
	Token   string
	Session string
	env     *paneltest.Env
}

// Start serves the panel handler of a seeded environment with an admin token
// generated for this run, and opens a session through the real login form.
func Start(tb testing.TB) (*Harness, error) {
	tb.Helper()
	token, err := randomHex(32)
	if err != nil {
		return nil, err
	}
	paneltest.Token = token
	env := paneltest.New(tb)
	paneltest.Seed(tb, env)
	h := &Harness{URL: env.Server.URL, Token: token, env: env}
	if err := h.checkLoopback(); err != nil {
		return nil, err
	}
	session, err := h.login()
	if err != nil {
		return nil, err
	}
	h.Session = session
	if err := h.confirmSession(); err != nil {
		return nil, err
	}
	return h, nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (h *Harness) checkLoopback() error {
	u, err := url.Parse(h.URL)
	if err != nil {
		return err
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("panel bound to %s, not a loopback address", u.Hostname())
	}
	return nil
}

func noRedirects() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// login posts the token through the login form, as a browser does.
func (h *Harness) login() (string, error) {
	req, err := http.NewRequest(http.MethodPost, h.URL+"/login", strings.NewReader(url.Values{"token": {h.Token}}.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", h.URL)
	res, err := noRedirects().Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	for _, c := range res.Cookies() {
		if c.Name == admin.SessionCookie && c.Value != "" {
			return c.Value, nil
		}
	}
	return "", fmt.Errorf("login answered %d without a session", res.StatusCode)
}

// confirmSession requires every protected page to answer 200 with the session
// and to redirect to the login without it.
func (h *Harness) confirmSession() error {
	client := noRedirects()
	for _, page := range ProtectedPages {
		for _, withSession := range []bool{true, false} {
			req, err := http.NewRequest(http.MethodGet, h.URL+page, nil)
			if err != nil {
				return err
			}
			if withSession {
				req.AddCookie(&http.Cookie{Name: admin.SessionCookie, Value: h.Session}) // #nosec G124 -- client-side cookie sent by the harness, attributes do not apply
			}
			res, err := client.Do(req)
			if err != nil {
				return err
			}
			res.Body.Close()
			if withSession && res.StatusCode != http.StatusOK {
				return fmt.Errorf("%s answered %d with a session", page, res.StatusCode)
			}
			if !withSession && res.StatusCode == http.StatusOK {
				return fmt.Errorf("%s answered without a session", page)
			}
		}
	}
	return nil
}

// SessionValid reports whether the scanner's session still opens the overview,
// which shows that the scan ran authenticated until its end.
func (h *Harness) SessionValid() bool {
	req, err := http.NewRequest(http.MethodGet, h.URL+"/", nil)
	if err != nil {
		return false
	}
	req.AddCookie(&http.Cookie{Name: admin.SessionCookie, Value: h.Session}) // #nosec G124 -- client-side cookie sent by the harness, attributes do not apply
	res, err := noRedirects().Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusOK
}

// WriteFiles hands the scanner its target and session through private files
// in dir, never through the command line or the environment of other steps.
func (h *Harness) WriteFiles(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	files := map[string]string{
		"url":    h.URL,
		"cookie": admin.SessionCookie + "=" + h.Session,
	}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// Secrets are the values that must never appear in a published report.
func (h *Harness) Secrets() []string { return []string{h.Token, h.Session} }

// ErrCredentialInReport means a report holds the admin token or the session.
var ErrCredentialInReport = errors.New("report contains a credential")

// CheckReport refuses a report that contains any of the secrets, raw or URL
// encoded, so that a scan artifact can be published safely.
func CheckReport(data []byte, secrets ...string) error {
	for _, s := range secrets {
		if s == "" {
			continue
		}
		for _, form := range []string{s, url.QueryEscape(s)} {
			if bytes.Contains(data, []byte(form)) {
				return ErrCredentialInReport
			}
		}
	}
	return nil
}
