package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

// claudeCodeProvider runs Claude Code, the `claude` program, in print mode. The
// request then counts against whatever Claude Code is signed in with: usually a
// Claude subscription.
type claudeCodeProvider struct {
	program string
	model   string // "" lets Claude Code choose
	env     []string
}

func newClaudeCode(model string) (*claudeCodeProvider, error) {
	program, err := exec.LookPath("claude")
	if err != nil {
		return nil, errors.New("the claude-code provider needs Claude Code, and no `claude` program is on your PATH; " +
			"install it (https://code.claude.com), then run `claude` once to sign in")
	}
	// Claude Code prefers these to the sign-in, so they would turn the request
	// into one paid through the API.
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		return hasAnyPrefix(v, "ANTHROPIC_API_KEY=", "ANTHROPIC_AUTH_TOKEN=")
	})
	return &claudeCodeProvider{program: program, model: model, env: env}, nil
}

func (p *claudeCodeProvider) Name() string {
	if p.model == "" {
		return "Claude Code"
	}
	return "Claude Code (" + p.model + ")"
}

// claudeResult is the last message of `claude --print --output-format json`.
type claudeResult struct {
	Type             string          `json:"type"`
	Subtype          string          `json:"subtype"`
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	Errors           []string        `json:"errors"`
	Usage            struct {
		InputTokens              int64 `json:"input_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
	} `json:"usage"`
	ModelUsage map[string]struct {
		OutputTokens int64 `json:"outputTokens"`
	} `json:"modelUsage"`
}

func (p *claudeCodeProvider) Generate(ctx context.Context, req Request) (Response, error) {
	// An empty folder, so that no CLAUDE.md or project settings are picked up.
	dir, err := os.MkdirTemp("", "ailang-claude-")
	if err != nil {
		return Response{}, err
	}
	defer os.RemoveAll(dir)

	args := []string{
		"--print", "--output-format", "json",
		"--system-prompt", req.System,
		"--json-schema", string(req.Schema),
		"--tools", "", // it only has to answer
		"--strict-mcp-config",
		"--safe-mode", // no CLAUDE.md, hooks, plugins or skills
		"--no-session-persistence",
		"--effort", "high",
	}
	if p.model != "" {
		args = append(args, "--model", p.model)
	}
	cmd := exec.CommandContext(ctx, p.program, args...)
	cmd.Dir = dir
	cmd.Env = p.env
	cmd.Stdin = strings.NewReader(req.Prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// Let Claude Code stop cleanly; it is killed if it takes too long.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	runErr := cmd.Run()
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}

	out, ok := parseClaudeResult(stdout.Bytes())
	if !ok {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" && runErr != nil {
			msg = runErr.Error()
		}
		return Response{}, fmt.Errorf("Claude Code failed: %s", shorten(msg))
	}

	res := Response{
		Model: mainModel(out, p.model),
		Usage: Usage{
			Input:  out.Usage.InputTokens + out.Usage.CacheCreationInputTokens + out.Usage.CacheReadInputTokens,
			Cached: out.Usage.CacheReadInputTokens,
			Output: out.Usage.OutputTokens,
		},
	}
	switch {
	case out.Subtype == "error_max_structured_output_retries":
		return res, errors.New("Claude Code could not give an answer in the expected format")
	case out.IsError || strings.HasPrefix(out.Subtype, "error"):
		msg := strings.TrimSpace(out.Result)
		if msg == "" {
			msg = strings.Join(out.Errors, "; ")
		}
		if msg == "" {
			msg = out.Subtype
		}
		return res, fmt.Errorf("Claude Code failed: %s", shorten(msg))
	case len(out.StructuredOutput) > 0 && string(out.StructuredOutput) != "null":
		res.Text = string(out.StructuredOutput)
	default:
		res.Text = out.Result
	}
	return res, nil
}

// parseClaudeResult finds the result message. It is the whole output, or the
// last element of a list of messages when Claude Code is set to be verbose.
func parseClaudeResult(data []byte) (claudeResult, bool) {
	data = bytes.TrimSpace(data)
	var out claudeResult
	if bytes.HasPrefix(data, []byte("[")) {
		var messages []json.RawMessage
		if json.Unmarshal(data, &messages) != nil {
			return out, false
		}
		for _, m := range slices.Backward(messages) {
			if json.Unmarshal(m, &out) == nil && out.Type == "result" {
				return out, true
			}
		}
		return out, false
	}
	return out, json.Unmarshal(data, &out) == nil && out.Type == "result"
}

// mainModel is the model that wrote most of the answer.
func mainModel(out claudeResult, fallback string) string {
	best, most := fallback, int64(-1)
	for model, usage := range out.ModelUsage {
		if usage.OutputTokens > most || usage.OutputTokens == most && model < best {
			best, most = model, usage.OutputTokens
		}
	}
	if best == "" {
		return "Claude Code"
	}
	return best
}

func shorten(s string) string {
	if len(s) > 1000 {
		return s[:1000] + "..."
	}
	return s
}
