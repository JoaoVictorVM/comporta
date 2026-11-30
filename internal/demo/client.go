package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/JoaoVictorVM/comporta/internal/fakeprovider"
)

// maxResponseBytes bounds what the simulator reads of any answer.
const maxResponseBytes = 1 << 20

// Synthetic contents. They carry nothing about anyone.
const (
	requestText = "demo request"
	agentTask   = "check status until complete"
)

// Response is what the simulator checks of an answer.
type Response struct {
	Status       int
	Code         string
	Scope        string
	Downgraded   string
	Fallback     string
	Body         []byte
	ModelAnswer  string
	DeclaredType string
}

// Client sends requests to the proxy listener with each app's key.
type Client struct {
	base string
	http *http.Client
	keys map[string]string
	// slots bounds the requests in flight.
	slots chan struct{}
}

// NewClient keeps the app keys in memory only; they are never written out.
func NewClient(proxyBase string, httpClient *http.Client, keys map[string]string) *Client {
	return &Client{base: strings.TrimSuffix(proxyBase, "/"), http: httpClient, keys: keys, slots: make(chan struct{}, MaxInFlight)}
}

// openAIBody is the ordinary request of the support and budget apps.
func openAIBody(model, user string) []byte {
	body := map[string]any{
		"model":      model,
		"messages":   []any{map[string]any{"role": "user", "content": requestText}},
		"user":       user,
		"max_tokens": MaxTokens,
		"stream":     false,
	}
	data, _ := json.Marshal(body)
	return data
}

// anthropicBody is the ordinary request of the agent app.
func anthropicBody(model, user string) []byte {
	body := map[string]any{
		"model":      model,
		"messages":   []any{map[string]any{"role": "user", "content": requestText}},
		"metadata":   map[string]any{"user_id": user},
		"max_tokens": MaxTokens,
		"stream":     false,
	}
	data, _ := json.Marshal(body)
	return data
}

// Ordinary sends the request a user normally sends.
func (c *Client) Ordinary(ctx context.Context, user User) (Response, error) {
	return c.Model(ctx, user, modelOf(user))
}

// Model sends an ordinary request for a chosen model.
func (c *Client) Model(ctx context.Context, user User, model string) (Response, error) {
	if user.App == AppAgent {
		return c.send(ctx, user.App, true, anthropicBody(model, user.ID))
	}
	return c.send(ctx, user.App, false, openAIBody(model, user.ID))
}

// Agent sends the next turn of an agent loop.
func (c *Client) Agent(ctx context.Context, loop *fakeprovider.AgentLoop) (Response, error) {
	return c.send(ctx, AppAgent, true, loop.Body(false))
}

// NewAgent starts the agent conversation of the loop episode.
func NewAgent() *fakeprovider.AgentLoop {
	return fakeprovider.NewAgentLoop(true, ModelAgent, LoopUser, agentTask)
}

var errUnknownApp = errors.New("no key for the app")

func (c *Client) send(ctx context.Context, app string, anthropic bool, body []byte) (Response, error) {
	key, ok := c.keys[app]
	if !ok {
		return Response{}, errUnknownApp
	}
	select {
	case c.slots <- struct{}{}:
	case <-ctx.Done():
		return Response{}, ctx.Err()
	}
	defer func() { <-c.slots }()
	path := "/v1/chat/completions"
	if anthropic {
		path = "/v1/messages"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(body))
	if err != nil {
		return Response{}, errors.New("request could not be built")
	}
	request.Header.Set("Content-Type", "application/json")
	if anthropic {
		request.Header.Set("X-Api-Key", key)
		request.Header.Set("Anthropic-Version", "2023-06-01")
	} else {
		request.Header.Set("Authorization", "Bearer "+key)
	}
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		// The raw error could carry the address; only its category leaves.
		return Response{}, errors.New("the proxy could not be reached")
	}
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return Response{}, errors.New("the proxy answer could not be read")
	}
	out := Response{
		Status:     response.StatusCode,
		Downgraded: response.Header.Get("X-Comporta-Downgraded-From"),
		Fallback:   response.Header.Get("X-Comporta-Fallback"),
		Body:       data,
	}
	var parsed struct {
		Model string `json:"model"`
		Error struct {
			Code  string `json:"comporta_code"`
			Scope string `json:"scope"`
			Type  string `json:"type"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &parsed) == nil {
		out.Code, out.Scope, out.ModelAnswer, out.DeclaredType = parsed.Error.Code, parsed.Error.Scope, parsed.Model, parsed.Error.Type
	}
	return out, nil
}

// unexpected describes a response for an abort message, from its status and
// gateway code only.
func unexpected(step string, r Response) error {
	if r.Code != "" {
		return fmt.Errorf("demo stopped: %s answered %d %s", step, r.Status, r.Code)
	}
	return fmt.Errorf("demo stopped: %s answered %d", step, r.Status)
}
