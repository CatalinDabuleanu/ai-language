package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeClaude puts a `claude` program first on PATH. It saves what it was given
// in the returned folder, then prints reply and exits with code. The real Claude
// Code is never run.
func fakeClaude(t *testing.T, reply, stderr string, code string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a shell script")
	}
	dir := t.TempDir()
	script := `#!/bin/sh
dir='` + dir + `'
for a in "$@"; do printf '%s\0' "$a"; done > "$dir/args"
cat > "$dir/stdin"
env > "$dir/env"
pwd -P > "$dir/pwd"
cat "$dir/reply"
cat "$dir/stderr" >&2
` + code + "\n"
	for name, content := range map[string]string{"claude": script, "reply": reply, "stderr": stderr} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func newFakeClaudeCode(t *testing.T, model string) Provider {
	t.Helper()
	p, err := New(Config{Provider: "claude-code", Model: model, Getenv: env(nil)})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The shape of a real answer, shortened.
const claudeAnswer = `{"type":"result","subtype":"success","is_error":false,"duration_ms":5108,"num_turns":2,
"result":"","stop_reason":"end_turn","session_id":"s","total_cost_usd":0.08,
"usage":{"input_tokens":10,"cache_creation_input_tokens":2,"cache_read_input_tokens":5,"output_tokens":40},
"modelUsage":{"claude-haiku-5-5":{"inputTokens":3,"outputTokens":1},"claude-opus-5-5":{"inputTokens":17,"outputTokens":40}},
"permission_denials":[],"structured_output":{"status":"done","files":[]}}`

func TestClaudeCode(t *testing.T) {
	dir := fakeClaude(t, claudeAnswer, "", "exit 0")
	t.Setenv("ANTHROPIC_API_KEY", "secret-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "secret-token")
	p := newFakeClaudeCode(t, "")
	if p.Name() != "Claude Code" {
		t.Errorf("name %q", p.Name())
	}
	res, err := p.Generate(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != `{"status":"done","files":[]}` || res.Model != "claude-opus-5-5" {
		t.Errorf("got %+v", res)
	}
	if res.Usage != (Usage{Input: 17, Cached: 5, Output: 40}) {
		t.Errorf("usage %+v", res.Usage)
	}

	args := strings.Split(strings.TrimSuffix(read(t, dir+"/args"), "\x00"), "\x00")
	after := func(flag string) string {
		i := slices.Index(args, flag)
		if i < 0 || i+1 >= len(args) {
			t.Errorf("no %s in %q", flag, args)
			return ""
		}
		return args[i+1]
	}
	if !slices.Contains(args, "--print") || after("--output-format") != "json" ||
		after("--system-prompt") != "sys" || after("--json-schema") != `{"type":"object"}` || after("--tools") != "" {
		t.Errorf("args %q", args)
	}
	if slices.Contains(args, "--model") {
		t.Errorf("chose a model: %q", args)
	}
	if got := read(t, dir+"/stdin"); got != "hi" {
		t.Errorf("prompt %q", got)
	}
	if got := read(t, dir+"/env"); strings.Contains(got, "secret") {
		t.Errorf("Claude Code got the API key, so it would not use the subscription")
	}
	wd, _ := os.Getwd()
	ran := strings.TrimSpace(read(t, dir+"/pwd"))
	if ran == wd || strings.HasPrefix(wd, ran) {
		t.Errorf("ran in %s, which may hold a CLAUDE.md", ran)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("left %s behind", ran)
	}
}

func TestClaudeCodeModel(t *testing.T) {
	dir := fakeClaude(t, `{"type":"result","subtype":"success","result":"{\"status\":\"done\"}"}`, "", "exit 0")
	p := newFakeClaudeCode(t, "sonnet")
	if p.Name() != "Claude Code (sonnet)" {
		t.Errorf("name %q", p.Name())
	}
	res, err := p.Generate(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	// Without structured output or model usage, the text and the chosen model are used.
	if res.Text != `{"status":"done"}` || res.Model != "sonnet" {
		t.Errorf("got %+v", res)
	}
	if !bytes.Contains([]byte(read(t, dir+"/args")), []byte("--model\x00sonnet\x00")) {
		t.Errorf("model not passed")
	}
}

func TestClaudeCodeVerbose(t *testing.T) {
	fakeClaude(t, `[{"type":"system","subtype":"init"},{"type":"assistant"},`+claudeAnswer+`]`, "", "exit 0")
	res, err := newFakeClaudeCode(t, "").Generate(context.Background(), request)
	if err != nil || res.Text != `{"status":"done","files":[]}` {
		t.Errorf("got %+v, %v", res, err)
	}
}

func TestClaudeCodeErrors(t *testing.T) {
	for _, test := range []struct {
		reply, stderr, code string
		want                string
	}{
		{`{"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login"}`, "", "exit 1",
			"Claude Code failed: Not logged in · Please run /login"},
		{`{"type":"result","subtype":"error_max_structured_output_retries","is_error":true,"errors":[]}`, "", "exit 1",
			"expected format"},
		{`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["boom","bang"]}`, "", "exit 1",
			"Claude Code failed: boom; bang"},
		{``, "error: unknown option '--safe-mode'", "exit 1", "Claude Code failed: error: unknown option '--safe-mode'"},
		{`not json`, "", "exit 0", "Claude Code failed: not json"},
		{``, "", "exit 3", "Claude Code failed: exit status 3"},
	} {
		fakeClaude(t, test.reply, test.stderr, test.code)
		_, err := newFakeClaudeCode(t, "").Generate(context.Background(), request)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %v, want %q", test.reply+test.stderr, err, test.want)
		}
	}
}

func TestClaudeCodeStop(t *testing.T) {
	fakeClaude(t, "", "", "exec sleep 30")
	p := newFakeClaudeCode(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	_, err := p.Generate(ctx, request)
	if err != context.DeadlineExceeded || time.Since(began) > 5*time.Second {
		t.Errorf("got %v after %s", err, time.Since(began))
	}
}

func TestClaudeCodeMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := New(Config{Provider: "claude-code", Getenv: env(nil)})
	if err == nil || !strings.Contains(err.Error(), "no `claude` program") {
		t.Errorf("got %v", err)
	}
}

// TestClaudeCodeLive asks the real Claude Code a small question. It counts
// against your Claude plan, so it runs only with AILANG_LIVE_CLAUDE=1.
func TestClaudeCodeLive(t *testing.T) {
	if os.Getenv("AILANG_LIVE_CLAUDE") != "1" {
		t.Skip("set AILANG_LIVE_CLAUDE=1 to call the real Claude Code")
	}
	p, err := New(Config{Provider: "claude-code", Model: os.Getenv("AILANG_MODEL"), Getenv: env(nil)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Generate(context.Background(), Request{
		System: "You answer in JSON.",
		Prompt: "Set status to done, and note to the word ping.",
		Schema: json.RawMessage(`{"type":"object","properties":{"status":{"type":"string","enum":["done","unclear"]},` +
			`"note":{"type":"string"}},"required":["status","note"],"additionalProperties":false}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("model %s, usage %+v, answer %s", res.Model, res.Usage, res.Text)
	var answer struct{ Status, Note string }
	if err := json.Unmarshal([]byte(res.Text), &answer); err != nil || answer.Status != "done" {
		t.Errorf("answer %q: %v", res.Text, err)
	}
}
