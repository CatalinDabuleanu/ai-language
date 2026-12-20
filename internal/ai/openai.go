package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// openAIProvider uses the chat completions API, which many services copy.
type openAIProvider struct {
	base, key, model string
	client           *http.Client
	retryDelay       time.Duration
}

func newOpenAI(cfg Config) (*openAIProvider, error) {
	base := strings.TrimRight(cfg.Getenv("OPENAI_BASE_URL"), "/")
	key := cfg.Getenv("OPENAI_API_KEY")
	if key == "" && base == "" {
		return nil, errors.New("set OPENAI_API_KEY to your API key")
	}
	if cfg.Model == "" {
		return nil, errors.New("the openai provider has no default model; choose one with --model or AILANG_MODEL")
	}
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	return &openAIProvider{
		base: base, key: key, model: cfg.Model,
		client:     &http.Client{Timeout: 20 * time.Minute},
		retryDelay: 2 * time.Second,
	}, nil
}

func (p *openAIProvider) Name() string { return p.model }

func (p *openAIProvider) Generate(ctx context.Context, req Request) (Response, error) {
	type message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	body, err := json.Marshal(map[string]any{
		"model":    p.model,
		"messages": []message{{"system", req.System}, {"user", req.Prompt}},
		"response_format": map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": "answer", "strict": true, "schema": req.Schema},
		},
	})
	if err != nil {
		return Response{}, err
	}
	data, err := p.post(ctx, body)
	if err != nil {
		return Response{}, err
	}
	var answer struct {
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
				Refusal string `json:"refusal"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens        int64 `json:"prompt_tokens"`
			CompletionTokens    int64 `json:"completion_tokens"`
			PromptTokensDetails struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return Response{}, fmt.Errorf("%s sent an answer that is not JSON: %w", p.base, err)
	}
	if len(answer.Choices) == 0 {
		return Response{}, fmt.Errorf("%s sent an empty answer", p.base)
	}
	choice := answer.Choices[0]
	res := Response{
		Text:  choice.Message.Content,
		Model: answer.Model,
		Usage: Usage{
			Input:  answer.Usage.PromptTokens,
			Cached: answer.Usage.PromptTokensDetails.CachedTokens,
			Output: answer.Usage.CompletionTokens,
		},
	}
	if res.Model == "" {
		res.Model = p.model
	}
	switch {
	case choice.Message.Refusal != "":
		return res, fmt.Errorf("%s declined this request: %s", p.model, choice.Message.Refusal)
	case choice.FinishReason == "length":
		return res, errors.New("the answer was too long and got cut off; split this feature into smaller ones")
	case choice.FinishReason != "stop" && choice.FinishReason != "":
		return res, fmt.Errorf("the answer ended early (%s)", choice.FinishReason)
	}
	return res, nil
}

// post sends the request, trying again when the service is busy.
func (p *openAIProvider) post(ctx context.Context, body []byte) ([]byte, error) {
	const attempts = 3
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if p.key != "" {
			req.Header.Set("Authorization", "Bearer "+p.key)
		}
		res, err := p.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("call %s: %w", p.base, err)
		}
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read the answer: %w", err)
		}
		if res.StatusCode == http.StatusOK {
			return data, nil
		}
		busy := res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500
		if !busy || attempt == attempts {
			return nil, fmt.Errorf("%s answered %s: %s", p.base, res.Status, errorMessage(data))
		}
		wait := p.retryDelay << (attempt - 1)
		if seconds, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && seconds >= 0 && seconds <= 60 {
			wait = time.Duration(seconds) * time.Second
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func errorMessage(data []byte) string {
	var answer struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &answer) == nil && answer.Error.Message != "" {
		return answer.Error.Message
	}
	return strings.TrimSpace(string(data[:min(len(data), 500)]))
}
