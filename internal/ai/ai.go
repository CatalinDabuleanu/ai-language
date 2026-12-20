// Package ai talks to the AI service the user chose.
package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Request is one self-contained question. Providers keep no history.
type Request struct {
	System string // the same for every feature of a project, so it can be cached
	Prompt string
	Schema json.RawMessage // JSON schema of the answer
}

// Response is the answer: a JSON text that should follow the schema.
type Response struct {
	Text  string
	Model string // the model that really answered
	Usage Usage
}

// Usage counts tokens.
type Usage struct {
	Input  int64 // cached tokens included
	Cached int64
	Output int64
}

// Provider is an AI service.
type Provider interface {
	// Name identifies the service and model in messages to the user.
	Name() string
	Generate(ctx context.Context, req Request) (Response, error)
}

// Config chooses a provider. Getenv reads the keys; they are never stored.
type Config struct {
	Provider string // "anthropic", "claude-code", "openai" or "" to pick by the key that is set
	Model    string // "" for the provider's default
	Getenv   func(string) string
}

// New returns the chosen provider.
func New(cfg Config) (Provider, error) {
	name := strings.ToLower(cfg.Provider)
	if name == "" {
		name = "anthropic"
		if cfg.Getenv("ANTHROPIC_API_KEY") == "" && cfg.Getenv("OPENAI_API_KEY") != "" {
			name = "openai"
		}
	}
	switch name {
	case "anthropic":
		return newAnthropic(cfg.Model), nil
	case "claude-code":
		return newClaudeCode(cfg.Model)
	case "openai":
		return newOpenAI(cfg)
	default:
		return nil, fmt.Errorf("unknown provider %q; use `anthropic` (Claude API), `claude-code` (Claude subscription, through Claude Code) "+
			"or `openai` (which also covers services with an OpenAI-compatible API)", cfg.Provider)
	}
}
