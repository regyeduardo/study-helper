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

// Asks says whether the server asks this provider (OpenAI format, with the server's key).
func (c Config) Asks(provider string) error {
	if _, ok := chatPaths[provider]; !ok {
		return fmt.Errorf("o provedor %s ainda não roda no servidor", provider)
	}
	if c.Keys[provider] == "" {
		return fmt.Errorf("falta a chave de %s no servidor", provider)
	}
	return nil
}

// SeeWith is the vision model of a provider, as the browser asks it (visionController): the photos as image_url, then the prompt.
func (c Config) SeeWith(provider, model string, maxTokens int, limit time.Duration, spend func(float64)) (See, error) {
	if _, ok := chatPaths[provider]; !ok {
		return nil, fmt.Errorf("o modelo de visão de %s não roda no servidor", provider)
	}
	if err := c.Asks(provider); err != nil {
		return nil, err
	}
	c = c.withDefaults()
	return func(ctx context.Context, images []string, prompt string) (string, error) {
		content := make([]map[string]any, 0, len(images)+1)
		for _, image := range images {
			content = append(content, map[string]any{"type": "image_url", "image_url": map[string]string{"url": image}})
		}
		content = append(content, map[string]any{"type": "text", "text": prompt})
		body := map[string]any{"model": model, "max_tokens": maxTokens, "messages": []map[string]any{{"role": "user", "content": content}}}
		// T208: no thinking, or the least a model accepts (a look of the Gemini 3.8 Flash thought 435 of its 525 tokens: US$ 0.0029 and
		// 5.6 s; with the least, US$ 0.0013 and 2.8 s, the same text); "effort" alone made the Gemma 4 26B think its 1024 tokens away
		ways := thinkingWays
		if provider != "openrouter" {
			ways = []map[string]any{nil}
		}
		key := provider + "::" + model
		if known, ok := thinkingOf.Load(key); ok {
			ways = []map[string]any{known.(map[string]any)}
		}
		for k, way := range ways {
			if way == nil {
				delete(body, "reasoning")
			} else {
				body["reasoning"] = way
			}
			request, _ := json.Marshal(body)
			raw, err := c.post(ctx, c.origin(provider)+chatPaths[provider], c.Keys[provider], "application/json", limit, func() (io.Reader, string) { return bytes.NewReader(request), "" }, "o modelo de visão")
			var refused *Refused
			if way != nil && k < len(ways)-1 && errors.As(err, &refused) && (refused.Status == http.StatusBadRequest || refused.Status == http.StatusUnprocessableEntity) {
				continue
			}
			if err != nil {
				return "", err
			}
			thinkingOf.Store(key, way)
			return answerOf(raw, spend)
		}
		return "", errors.New("o modelo de visão recusou o pedido")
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

func answerOf(raw []byte, spend func(float64)) (string, error) {
	var answer struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage providerCost `json:"usage"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || len(answer.Choices) == 0 {
		return "", errors.New("a IA respondeu vazio")
	}
	if cost, ok := answer.Usage.said(); ok && spend != nil {
		spend(cost)
	}
	return answer.Choices[0].Message.Content, nil
}
