package ai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

const defaultAnthropicModel = "claude-opus-5-5"

type anthropicProvider struct {
	client anthropic.Client
	model  string
}

func newAnthropic(model string) *anthropicProvider {
	if model == "" {
		model = defaultAnthropicModel
	}
	// The client finds the credentials itself: ANTHROPIC_API_KEY, or the sign-in
	// saved by `ant auth login`.
	return &anthropicProvider{client: anthropic.NewClient(), model: model}
}

func (p *anthropicProvider) Name() string { return p.model }

func hasAnyPrefix(s string, prefixes ...string) bool {
	return slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(s, prefix) })
}

func (p *anthropicProvider) Generate(ctx context.Context, req Request) (Response, error) {
	params := anthropic.BetaMessageNewParams{
		Model:     p.model,
		MaxTokens: 64000,
		System: []anthropic.BetaTextBlockParam{{
			Text:         req.System,
			CacheControl: anthropic.NewBetaCacheControlEphemeralParam(),
		}},
		Messages: []anthropic.BetaMessageParam{
			anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(req.Prompt)),
		},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Format: anthropic.BetaJSONOutputFormatParam{Schema: req.Schema},
		},
	}
	// Older models reject the effort setting.
	if hasAnyPrefix(p.model, "claude-fable-", "claude-mythos-", "claude-opus-5", "claude-sonnet-5",
		"claude-haiku-5", "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8", "claude-sonnet-4-6") {
		params.OutputConfig.Effort = anthropic.BetaOutputConfigEffortHigh
	}
	// These models can decline a harmless request by mistake. With fallbacks on,
	// the API then answers with another model in the same call.
	if hasAnyPrefix(p.model, "claude-fable-5", "claude-mythos-5", "claude-opus-5", "claude-sonnet-5-5") {
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
	}

	stream := p.client.Beta.Messages.NewStreaming(ctx, params)
	defer stream.Close()
	message := anthropic.BetaMessage{}
	for stream.Next() {
		if err := message.Accumulate(stream.Current()); err != nil {
			return Response{}, fmt.Errorf("read the answer: %w", err)
		}
	}
	if err := stream.Err(); err != nil {
		return Response{}, p.explain(err)
	}

	usage := message.Usage
	res := Response{
		Model: message.Model,
		Usage: Usage{
			Input:  usage.InputTokens + usage.CacheReadInputTokens + usage.CacheCreationInputTokens,
			Cached: usage.CacheReadInputTokens,
			Output: usage.OutputTokens,
		},
	}
	var text strings.Builder
	for _, block := range message.Content {
		switch block := block.AsAny().(type) {
		case anthropic.BetaFallbackBlock:
			// What came before is the unfinished answer of the model that declined.
			text.Reset()
			res.Model = block.To.Model
		case anthropic.BetaTextBlock:
			text.WriteString(block.Text)
		}
	}
	res.Text = text.String()

	switch message.StopReason {
	case anthropic.BetaStopReasonEndTurn:
		return res, nil
	case anthropic.BetaStopReasonRefusal:
		return res, fmt.Errorf("%s declined this request (category: %s)", p.model, message.StopDetails.Category)
	case anthropic.BetaStopReasonMaxTokens:
		return res, errors.New("the answer was too long and got cut off; split this feature into smaller ones")
	default:
		return res, fmt.Errorf("the answer ended early (%s)", message.StopReason)
	}
}

func (p *anthropicProvider) explain(err error) error {
	var apiErr *anthropic.Error
	if !errors.As(err, &apiErr) {
		return fmt.Errorf("call the Claude API: %w", err)
	}
	switch apiErr.StatusCode {
	case http.StatusUnauthorized:
		return fmt.Errorf("the Claude API rejected the credentials; check ANTHROPIC_API_KEY, sign in with `ant auth login`, "+
			"or use your Claude subscription with --provider claude-code: %w", err)
	case http.StatusNotFound:
		return fmt.Errorf("the Claude API does not know the model %q: %w", p.model, err)
	case http.StatusTooManyRequests:
		return fmt.Errorf("the Claude API rate limit is reached; finished features are kept, so build again later: %w", err)
	default:
		return fmt.Errorf("call the Claude API: %w", err)
	}
}
