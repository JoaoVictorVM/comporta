package demo

import (
	"fmt"
	"io"
	"sync"
)

// Output writes the only lines a visitor sees. Every line comes from fixed
// vocabulary: no request ID, user, key, address or path ever reaches it.
type Output struct {
	mu  sync.Mutex
	out io.Writer
}

// NewOutput writes to w, usually stdout.
func NewOutput(w io.Writer) *Output { return &Output{out: w} }

// Ready prints the start line. The token is the only credential the demo
// ever shows, and it is not kept.
func (o *Output) Ready(adminPort int, token string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = fmt.Fprintf(o.out, "Demo running. Open %s (token: %s). Simulation: 2 minutes. Ctrl+C to stop.\n", PanelURL(adminPort), token)
}

// Milestone prints one line of the script.
func (o *Output) Milestone(m Milestone) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = fmt.Fprintf(o.out, "[demo] %s\n", m)
}

// PanelURL is the address a visitor opens.
func PanelURL(adminPort int) string {
	return fmt.Sprintf("http://localhost:%d", adminPort)
}
