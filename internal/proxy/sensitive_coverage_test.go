package proxy

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/JoaoVictorVM/comporta/internal/auth"
	"github.com/JoaoVictorVM/comporta/internal/testkit"
)

// selected returns the texts the content selection hands to the scanner.
func selected(t *testing.T, body string, format auth.Format, responses bool) []string {
	t.Helper()
	document, err := ParseDocument([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	selection := &contentSelection{document: document, format: format, responses: responses}
	if err := selection.run(func(text string) error {
		out = append(out, text)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func TestResponsesInputSurfaces(t *testing.T) {
	body := `{"model":"fake-gpt","instructions":"i0","input":[
		"bare string item",
		{"type":"message","role":"user","content":"m0"},
		{"type":"message","role":"user","content":[{"type":"input_text","text":"m1"},{"type":"input_image","image_url":"data:x"},{"type":"output_text","text":"m2"},{"type":"input_text"}]},
		{"type":"function_call","call_id":"c1","name":"fn","arguments":"{\"to\":\"a0\",\"n\":[\"a1\",2]}"},
		{"type":"function_call","call_id":"c2","name":"fn","arguments":"plain a2"},
		{"type":"function_call_output","call_id":"c1","output":"o0"},
		{"type":"function_call_output","call_id":"c2","output":[{"type":"output_text","text":"o1"}]},
		{"type":"reasoning","summary":[]}
	],"tools":[{"type":"function","name":"fn","description":"d0","parameters":{"type":"object","properties":{"to":{"type":"string","description":"d1"}}}},"x"],
	"metadata":{"note":"never scanned"}}`
	got := selected(t, body, auth.FormatOpenAI, true)
	want := []string{"a0", "a1", "d0", "d1", "i0", "m0", "m1", "m2", "o0", "o1", "plain a2"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("selected %q, want %q", got, want)
	}
	if got := selected(t, `{"model":"m","input":"just text"}`, auth.FormatOpenAI, true); len(got) != 1 || got[0] != "just text" {
		t.Fatalf("string input selected %q", got)
	}
	// Outside the Responses wire, input is not a content field.
	if got := selected(t, `{"model":"m","input":"x","messages":[]}`, auth.FormatOpenAI, false); len(got) != 0 {
		t.Fatalf("chat body selected %q", got)
	}
}

func TestLegacyFunctionsAndSchemaShapes(t *testing.T) {
	body := `{"model":"fake-gpt","functions":[{"name":"f","description":"d0","parameters":{"description":"d1","enum":["e0"],"properties":{"p":{"examples":["x0"],"default":"f0"}},"items":[{"description":"d2"}]}},3],
		"messages":[{"role":"assistant","content":null,"function_call":{"name":"f","arguments":"  {\"k\":\"a0\"}"}},{"role":"user","content":"m0"}],
		"tools":[{"type":"function"},{"type":"function","function":{"name":"g","description":"d3"}},"bad"]}`
	got := selected(t, body, auth.FormatOpenAI, false)
	for _, w := range []string{"a0", "d0", "d1", "d3", "e0", "f0", "m0", "x0"} {
		if !hasText(got, w) {
			t.Fatalf("selected %q lacks %q", got, w)
		}
	}
	if hasText(got, "f") || hasText(got, "g") {
		t.Fatalf("a function name was selected: %q", got)
	}
	if got := selected(t, `{"functions":"x","tools":{"a":1}}`, auth.FormatOpenAI, false); len(got) != 0 {
		t.Fatalf("malformed definitions selected %q", got)
	}
}

func hasText(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestFirstNonSpace(t *testing.T) {
	for in, want := range map[string]byte{"": 0, " \t\r\n": 0, "  {": '{', "\n[": '[', "x": 'x'} {
		if got := firstNonSpace(in); got != want {
			t.Fatalf("firstNonSpace(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResponsesRequestIsRedactedBeforeTheProvider(t *testing.T) {
	recorder := &sensitiveRecorder{}
	fx, upstream := sensitiveFixture(t, sensitiveSetup{settings: detectionSettings("email: redact"), recorder: recorder})
	body := `{"model":"fake-gpt","instructions":"` + testkit.Prompt("copy r0@example.org") + `","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"to r1@example.org"}]},{"type":"function_call_output","call_id":"c","output":"r2@example.org"}]}`
	response, answer := fx.post("/v1/responses", "openai", body)
	if response.StatusCode != 200 {
		t.Fatalf("status %d: %s", response.StatusCode, answer)
	}
	sent := upstreamBody(t, upstream)
	for _, v := range []string{"r0@", "r1@", "r2@"} {
		if strings.Contains(sent, v) {
			t.Fatalf("%s reached the provider: %s", v, sent)
		}
	}
	if len(recorder.published) != 1 || recorder.published[0][0].Count != 3 {
		t.Fatalf("published = %+v", recorder.published)
	}
}

func TestRehydrateOpenAIPartsAndLegacyCalls(t *testing.T) {
	fx, _ := rehydrationFixture(t, detectionSettings("email: redact", "rehydrate: true"), func(tokens []string) string {
		tok := tokens[0]
		args, _ := json.Marshal(`{"to":"` + tok + `","cc":["` + tok + `"]}`)
		plain, _ := json.Marshal("send to " + tok)
		return `{"id":"chatcmpl-1","object":"chat.completion","choices":[` +
			`"not an object",{"index":0},{"index":1,"message":"x"},` +
			`{"index":2,"message":{"role":"assistant","content":[{"type":"text","text":"Hi ` + tok + `"},{"type":"image_url","image_url":{"url":"` + tok + `"}},"loose"],` +
			`"function_call":{"name":"` + tok + `","arguments":` + string(args) + `},"tool_calls":"not a list"},"finish_reason":"stop"},` +
			`{"index":3,"message":{"role":"assistant","content":7,"function_call":"x","tool_calls":[{"id":"call_1","type":"function","function":{"name":"n","arguments":` + string(plain) + `}}]},"finish_reason":"stop"}],` +
			`"usage":{"prompt_tokens":3,"completion_tokens":2}}`
	})
	body := `{"model":"fake-gpt","messages":[{"role":"user","content":"` + testkit.Prompt("para bia@example.org") + `"}]}`
	response, answer := fx.post("/v1/chat/completions", "openai", body)
	if response.StatusCode != 200 {
		t.Fatalf("status %d: %s", response.StatusCode, answer)
	}
	for _, want := range []string{
		`"text":"Hi bia@example.org"`,
		`"arguments":"{\"to\":\"bia@example.org\",\"cc\":[\"bia@example.org\"]}"`,
		`"arguments":"send to bia@example.org"`,
	} {
		if !strings.Contains(answer, want) {
			t.Fatalf("answer lacks %s: %s", want, answer)
		}
	}
	if !tokenPattern.MatchString(answer) {
		t.Fatalf("control fields such as image URLs and names were restored: %s", answer)
	}
	if strings.Count(answer, "bia@example.org") != 4 {
		t.Fatalf("restored %d values, want 4: %s", strings.Count(answer, "bia@example.org"), answer)
	}
}
