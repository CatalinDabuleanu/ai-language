package ai

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The services are replaced by a local server, so these tests check what is sent
// and how answers are read, not how the real services behave.

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

var request = Request{System: "sys", Prompt: "hi", Schema: json.RawMessage(`{"type":"object"}`)}

func TestNew(t *testing.T) {
	for _, test := range []struct {
		cfg  Config
		want string // model, or part of the error
	}{
		{Config{Getenv: env(nil)}, "claude-opus-5-5"},
		{Config{Model: "claude-haiku-5-5", Getenv: env(nil)}, "claude-haiku-5-5"},
		{Config{Model: "m", Getenv: env(map[string]string{"OPENAI_API_KEY": "k"})}, "m"},
		{Config{Getenv: env(map[string]string{"OPENAI_API_KEY": "k"})}, "no default model"},
		{Config{Getenv: env(map[string]string{"OPENAI_API_KEY": "k", "ANTHROPIC_API_KEY": "k"})}, "claude-opus-5-5"},
		{Config{Provider: "openai", Model: "m", Getenv: env(nil)}, "set OPENAI_API_KEY"},
		{Config{Provider: "other", Getenv: env(nil)}, "unknown provider"},
	} {
		p, err := New(test.cfg)
		got := ""
		if err != nil {
			got = err.Error()
		} else {
			got = p.Name()
		}
		if !strings.Contains(got, test.want) {
			t.Errorf("%+v: got %q, want %q", test.cfg, got, test.want)
		}
	}
}

// claude starts a server that streams these events, and returns a provider for
// it and the place where the request body will be.
func claude(t *testing.T, model string, events ...string) (Provider, *map[string]any) {
	t.Helper()
	body := &map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		json.Unmarshal(data, body)
		(*body)["beta header"] = strings.Join(r.Header.Values("anthropic-beta"), ",")
		(*body)["authorization"] = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			var kind struct{ Type string }
			json.Unmarshal([]byte(event), &kind)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind.Type, event)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("ANTHROPIC_BASE_URL", server.URL)
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	p, err := New(Config{Provider: "anthropic", Model: model, Getenv: env(nil)})
	if err != nil {
		t.Fatal(err)
	}
	return p, body
}

const (
	start = `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":10,"cache_read_input_tokens":5,"cache_creation_input_tokens":2,"output_tokens":1}}}`
	stop  = `{"type":"message_stop"}`
)

func block(index int, text string) []string {
	quoted, _ := json.Marshal(text)
	return []string{
		fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"text","text":""}}`, index),
		fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"text_delta","text":%s}}`, index, quoted),
		fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, index),
	}
}

func end(reason string) string {
	return fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q,"stop_details":{"type":"refusal","category":"cyber"}},"usage":{"output_tokens":7}}`, reason)
}

func TestAnthropic(t *testing.T) {
	events := append([]string{start}, block(0, `{"a":1}`)...)
	p, body := claude(t, "", append(events, end("end_turn"), stop)...)
	res, err := p.Generate(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != `{"a":1}` || res.Model != "claude-opus-5-5" || res.Usage != (Usage{Input: 17, Cached: 5, Output: 7}) {
		t.Errorf("response: %+v", res)
	}
	sent, _ := json.Marshal(*body)
	for _, want := range []string{
		`"model":"claude-opus-5-5"`, `"stream":true`, `"effort":"high"`, `"schema":{"type":"object"}`,
		`"fallbacks":"default"`, `"beta header":"server-side-fallback-2026-07-01"`, `"cache_control":{"type":"ephemeral"}`, `"authorization":"Bearer test-key"`,
	} {
		if !strings.Contains(string(sent), want) {
			t.Errorf("the request lacks %s: %s", want, sent)
		}
	}
}

func TestAnthropicOlderModel(t *testing.T) {
	events := append([]string{start}, block(0, "{}")...)
	p, body := claude(t, "claude-haiku-4-5", append(events, end("end_turn"), stop)...)
	if _, err := p.Generate(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	sent, _ := json.Marshal(*body)
	if strings.Contains(string(sent), "effort") || strings.Contains(string(sent), "fallbacks") {
		t.Errorf("sent a setting this model rejects: %s", sent)
	}
}

func TestAnthropicFallback(t *testing.T) {
	events := append([]string{start}, block(0, `{"half`)...)
	events = append(events,
		`{"type":"content_block_start","index":1,"content_block":{"type":"fallback","from":{"model":"claude-opus-5-5"},"to":{"model":"claude-opus-4-8"}}}`,
		`{"type":"content_block_stop","index":1}`)
	events = append(events, block(2, `{"a":2}`)...)
	p, _ := claude(t, "", append(events, end("end_turn"), stop)...)
	res, err := p.Generate(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != `{"a":2}` || res.Model != "claude-opus-4-8" {
		t.Errorf("response: %+v", res)
	}
}

func TestAnthropicEarlyEnd(t *testing.T) {
	for reason, want := range map[string]string{"refusal": "declined this request (category: cyber)", "max_tokens": "cut off"} {
		p, _ := claude(t, "", start, end(reason), stop)
		if _, err := p.Generate(t.Context(), request); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", reason, err)
		}
	}
}

func TestAnthropicBadKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
	}))
	defer server.Close()
	t.Setenv("ANTHROPIC_BASE_URL", server.URL)
	t.Setenv("ANTHROPIC_API_KEY", "wrong")
	p, _ := New(Config{Provider: "anthropic", Getenv: env(nil)})
	if _, err := p.Generate(t.Context(), request); err == nil || !strings.Contains(err.Error(), "check ANTHROPIC_API_KEY") {
		t.Errorf("got %v", err)
	}
}

func TestAnthropicWithoutKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"x-api-key header is required"}}`)
	}))
	defer server.Close()
	// No key, and a home folder without a saved sign-in.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_PROFILE"} {
		t.Setenv(name, "")
	}
	t.Setenv("ANTHROPIC_BASE_URL", server.URL)
	p, _ := New(Config{Getenv: env(nil)})
	_, err := p.Generate(t.Context(), request)
	if err == nil || !strings.Contains(err.Error(), "check ANTHROPIC_API_KEY") {
		t.Errorf("got %v", err)
	}
}

func openAI(t *testing.T, handler http.HandlerFunc) Provider {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	p, err := newOpenAI(Config{Model: "m", Getenv: env(map[string]string{"OPENAI_API_KEY": "k", "OPENAI_BASE_URL": server.URL + "/v1/"})})
	if err != nil {
		t.Fatal(err)
	}
	p.retryDelay = time.Millisecond
	return p
}

func TestOpenAI(t *testing.T) {
	calls := 0
	p := openAI(t, func(w http.ResponseWriter, r *http.Request) {
		if calls++; calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		data, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer k" || !strings.Contains(string(data), `"strict":true`) {
			t.Errorf("request: %s %v %s", r.URL, r.Header, data)
		}
		io.WriteString(w, `{"model":"m-1","choices":[{"finish_reason":"stop","message":{"content":"{}"}}],"usage":{"prompt_tokens":3,"completion_tokens":4}}`)
	})
	res, err := p.Generate(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || res.Text != "{}" || res.Model != "m-1" || res.Usage != (Usage{Input: 3, Output: 4}) {
		t.Errorf("after %d calls: %+v", calls, res)
	}
}

func TestOpenAIErrors(t *testing.T) {
	for _, test := range []struct {
		status     int
		body, want string
	}{
		{401, `{"error":{"message":"bad key"}}`, "401 Unauthorized: bad key"},
		{500, `oops`, "oops"},
		{200, `{"choices":[]}`, "empty answer"},
		{200, `<html>`, "not JSON"},
		{200, `{"choices":[{"finish_reason":"length","message":{"content":"{"}}]}`, "cut off"},
		{200, `{"choices":[{"finish_reason":"stop","message":{"refusal":"no"}}]}`, "declined this request: no"},
	} {
		p := openAI(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(test.status)
			io.WriteString(w, test.body)
		})
		if _, err := p.Generate(t.Context(), request); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%d %s: got %v", test.status, test.body, err)
		}
	}
}
