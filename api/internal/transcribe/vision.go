package transcribe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// chatPaths: where each provider of OpenAI format answers chat, after its origin (src/lib/ai/providers.ts, baseUrl + /chat/completions).
var chatPaths = map[string]string{
	"deepinfra": "/v1/openai/chat/completions", "openrouter": "/api/v1/chat/completions", "vercel": "/v1/chat/completions",
	"deepseek": "/chat/completions", "xai": "/v1/chat/completions", "mistral": "/v1/chat/completions", "openai": "/v1/chat/completions",
	"gemini": "/v1beta/openai/chat/completions", "groq": "/openai/v1/chat/completions", "together": "/v1/chat/completions",
}

// Asks says whether the server asks this provider (OpenAI format or Anthropic direct, with the server's key).
func (c Config) Asks(provider string) error {
	if provider != "anthropic" {
		if _, ok := chatPaths[provider]; !ok {
			return fmt.Errorf("o provedor %s ainda não roda no servidor", provider)
		}
	}
	if c.Keys[provider] == "" {
		return fmt.Errorf("falta a chave de %s no servidor", provider)
	}
	return nil
}

// SeeWith is the vision model of a provider, as the browser asks it (visionController): the photos as image_url, then the prompt.
// For fast/cheap transcription screen looks, it asks OpenRouter with minimal thinking.
func (c Config) SeeWith(provider, model string, maxTokens int, limit time.Duration, spend func(float64)) (See, error) {
	ask, err := c.seeWith(provider, model, maxTokens, limit, false, spend)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, images []string, prompt string) (string, error) {
		text, _, err := ask(ctx, images, prompt)
		return text, err
	}, nil
}

// SeeFull is SeeWith for Ata/unified screen vision calls: disables thinking (or requests minimal effort)
// to prevent reasoning-token blowups on vision frames, resizes images to <= 1280px JPEG, and returns finish_reason.
func (c Config) SeeFull(provider, model string, maxTokens int, limit time.Duration, spend func(float64)) (func(ctx context.Context, images []string, prompt string) (string, string, error), error) {
	return c.seeWith(provider, model, maxTokens, limit, false, spend)
}

func (c Config) seeWith(provider, model string, maxTokens int, limit time.Duration, keepThinking bool, spend func(float64)) (func(ctx context.Context, images []string, prompt string) (string, string, error), error) {
	if provider != "anthropic" {
		if _, ok := chatPaths[provider]; !ok {
			return nil, fmt.Errorf("o modelo de visão de %s não roda no servidor", provider)
		}
	}
	if err := c.Asks(provider); err != nil {
		return nil, err
	}
	c = c.withDefaults()
	if provider == "anthropic" {
		return func(ctx context.Context, images []string, prompt string) (string, string, error) {
			resized := make([]string, len(images))
			for i, img := range images {
				resized[i] = ResizeJPEGDataURL(img, visionMaxWidth, visionJPEGQuality)
			}
			return c.seeAnthropic(ctx, model, maxTokens, limit, resized, prompt, spend)
		}, nil
	}
	return func(ctx context.Context, images []string, prompt string) (string, string, error) {
		content := make([]map[string]any, 0, len(images)+1)
		for _, image := range images {
			content = append(content, map[string]any{"type": "image_url", "image_url": map[string]string{"url": ResizeJPEGDataURL(image, visionMaxWidth, visionJPEGQuality)}})
		}
		content = append(content, map[string]any{"type": "text", "text": prompt})
		body := map[string]any{"model": model, "max_tokens": maxTokens, "messages": []map[string]any{{"role": "user", "content": content}}}
		// T208: no thinking, or the least a model accepts for transcription's SCREEN_TEXT_PROMPT;
		// for Ata vision calls (keepThinking), leave the model's reasoning intact so quality matches visionController.
		ways := thinkingWays
		if keepThinking || provider != "openrouter" {
			ways = []map[string]any{nil}
		}
		key := provider + "::" + model
		if !keepThinking {
			if known, ok := thinkingOf.Load(key); ok {
				ways = []map[string]any{known.(map[string]any)}
			}
		}
		for k, way := range ways {
			if way == nil {
				delete(body, "reasoning")
			} else {
				body["reasoning"] = way
			}
			request, _ := json.Marshal(body)
			started := time.Now()
			raw, attempts, err := c.postWithHeaders(ctx, c.origin(provider)+chatPaths[provider], map[string]string{
				"Authorization": "Bearer " + c.Keys[provider],
				"Content-Type":  "application/json",
			}, limit, func() (io.Reader, string) { return bytes.NewReader(request), "application/json" }, "o modelo de visão")
			var refused *Refused
			if way != nil && k < len(ways)-1 && errors.As(err, &refused) && (refused.Status == http.StatusBadRequest || refused.Status == http.StatusUnprocessableEntity) {
				continue
			}
			if err != nil {
				return "", "", err
			}
			if !keepThinking {
				thinkingOf.Store(key, way)
			}
			text, usage, err := visionUsageOf(raw, spend)
			if err == nil {
				usage.Provider = provider
				usage.Model = model
				usage.Attempts = attempts
				usage.DurationMs = time.Since(started).Milliseconds()
				c.estimateCostIfMissing(&usage)
				c.notifyUsage(usage)
			}
			return text, usage.Finish, err
		}
		return "", "", errors.New("o modelo de visão recusou o pedido")
	}, nil
}

// thinkingWays are the fields tried, in order, to ask a vision model with the least thinking; thinkingOf keeps the one each model took.
var (
	thinkingWays = []map[string]any{{"enabled": false}, {"effort": "minimal"}, nil}
	thinkingOf   sync.Map
)

// providerCost is what a provider says a call cost: OpenRouter as usage.cost, DeepInfra as usage.estimated_cost.
type providerCost struct {
	Cost          *float64 `json:"cost"`
	EstimatedCost *float64 `json:"estimated_cost"`
}

func (p providerCost) said() (float64, bool) {
	if p.Cost != nil {
		return *p.Cost, true
	}
	if p.EstimatedCost != nil {
		return *p.EstimatedCost, true
	}
	return 0, false
}

func visionUsageOf(raw []byte, spend func(float64)) (string, Usage, error) {
	var answer struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			providerCost
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || len(answer.Choices) == 0 {
		return "", Usage{}, errors.New("a IA respondeu vazio")
	}
	u := Usage{
		Input:  answer.Usage.Prompt,
		Output: answer.Usage.Completion,
		Finish: answer.Choices[0].FinishReason,
	}
	if cost, ok := answer.Usage.said(); ok {
		u.Cost = cost
		if spend != nil {
			spend(cost)
		}
	}
	return answer.Choices[0].Message.Content, u, nil
}

func visionAnswerOf(raw []byte, spend func(float64)) (string, string, error) {
	text, u, err := visionUsageOf(raw, spend)
	return text, u.Finish, err
}

func answerOf(raw []byte, spend func(float64)) (string, error) {
	text, _, err := visionAnswerOf(raw, spend)
	return text, err
}
