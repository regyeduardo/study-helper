package transcribe

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/ai"
)

func TestMeasuredExtendedOptionsDowngradeAndUsage(t *testing.T) {
	var calls atomic.Int32
	var seenBodies []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		seenBodies = append(seenBodies, body)

		// First call rejects json_schema with 400 -> should downgrade to json_object & memorize
		if n == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"response_format json_schema not supported"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"choices": [{"message": {"content": "{\"ok\":true}"}, "finish_reason": "stop"}],
			"usage": {
				"prompt_tokens": 1200,
				"completion_tokens": 180,
				"prompt_tokens_details": {"cached_tokens": 900},
				"completion_tokens_details": {"reasoning_tokens": 40},
				"cost": 0.0012
			}
		}`))
	}))
	defer srv.Close()

	catalog := ai.NewModelCatalogCache(srv.Client(), nil, nil)
	cfg := Config{
		Keys:    map[string]string{"openrouter": "sk-test"},
		Origins: map[string]string{"openrouter": srv.URL},
		HTTP:    srv.Client(),
		Catalog: catalog,
	}

	temp := 0.15
	ask := cfg.Measured("openrouter", "test/model")
	text, usage, err := ask(context.Background(), "gere", "system prompt", AskOptions{
		MaxTokens:       512,
		Temperature:     &temp,
		ReasoningEffort: "none",
		JSONSchema: &JSONSchemaSpec{
			Name:   "result",
			Schema: map[string]any{"type": "object", "properties": map[string]any{"ok": map[string]any{"type": "boolean"}}},
		},
		SharedPrefix: "CONTEXTO COMPARTILHADO",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if text != `{"ok":true}` {
		t.Fatalf("unexpected text: %q", text)
	}
	if usage.Input != 1200 || usage.Output != 180 || usage.CachedInput != 900 || usage.ReasoningTokens != 40 {
		t.Fatalf("unexpected usage tokens: %+v", usage)
	}
	if usage.Finish != "stop" || usage.Cost != 0.0012 || usage.Provider != "openrouter" || usage.Model != "test/model" {
		t.Fatalf("unexpected usage metadata: %+v", usage)
	}
	if !catalog.NoJSONSchema("openrouter", "test/model") {
		t.Fatal("expected catalog to memorize NoJSONSchema after 400 downgrade")
	}

	// Verify reasoning: {"enabled": false} was sent on openrouter
	if len(seenBodies) < 2 {
		t.Fatalf("expected 2 requests, got %d", len(seenBodies))
	}
	if rsn, ok := seenBodies[0]["reasoning"].(map[string]any); !ok || rsn["enabled"] != false {
		t.Fatalf("expected reasoning.enabled=false on openrouter, got %#v", seenBodies[0]["reasoning"])
	}
}

func TestSingleLayerRetryRespectsMaxThreeAndRetryAfter(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
	}))
	defer srv.Close()

	cfg := Config{
		Keys:    map[string]string{"openai": "sk-test"},
		Origins: map[string]string{"openai": srv.URL},
		HTTP:    srv.Client(),
	}
	text, usage, err := cfg.Measured("openai", "gpt-4.1-mini")(context.Background(), "hi", "sys", AskOptions{})
	if err != nil {
		t.Fatalf("expected success on 3rd attempt: %v", err)
	}
	if text != "ok" || usage.Attempts != 3 {
		t.Fatalf("expected text='ok' attempts=3, got %q attempts=%d", text, usage.Attempts)
	}

	// Always 503 -> stops at exactly 3 attempts (not 4 or 16)
	attempts.Store(0)
	srvFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srvFail.Close()

	cfg.Origins = map[string]string{"openai": srvFail.URL}
	_, _, err = cfg.Measured("openai", "gpt-4.1-mini")(context.Background(), "hi", "sys", AskOptions{})
	if err == nil {
		t.Fatal("expected error on persistent 503")
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected exactly 3 single-layer attempts, got %d", attempts.Load())
	}
}

func TestStreamMeasuredOpenAISSE(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`data: {"choices":[{"delta":{"content":"# Aula\n\n"}}]}`,
			`data: {"choices":[{"delta":{"content":"Conteúdo fluido "}}]}`,
			`data: {"choices":[{"delta":{"content":"com código."},"finish_reason":"stop"}]}`,
			`data: {"choices":[],"usage":{"prompt_tokens":500,"completion_tokens":120,"prompt_tokens_details":{"cached_tokens":100}}}`,
			`data: [DONE]`,
		}
		for _, c := range chunks {
			_, _ = w.Write([]byte(c + "\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	cfg := Config{
		Keys:    map[string]string{"openrouter": "sk-test"},
		Origins: map[string]string{"openrouter": srv.URL},
		HTTP:    srv.Client(),
	}

	var streamed []string
	text, usage, err := cfg.StreamMeasured("openrouter", "deepseek/deepseek-v4")(
		context.Background(), "gere aula", "sys", AskOptions{},
		func(delta string) { streamed = append(streamed, delta) },
	)
	if err != nil {
		t.Fatalf("stream error: %v", err)
	}
	want := "# Aula\n\nConteúdo fluido com código."
	if text != want {
		t.Fatalf("got %q, want %q", text, want)
	}
	if strings.Join(streamed, "") != want || len(streamed) != 3 {
		t.Fatalf("unexpected streamed deltas: %#v", streamed)
	}
	if usage.TTFTMs == nil || *usage.TTFTMs < 0 {
		t.Fatalf("expected TTFTMs populated, got %+v", usage.TTFTMs)
	}
	if usage.Input != 500 || usage.Output != 120 || usage.CachedInput != 100 || usage.Finish != "stop" {
		t.Fatalf("unexpected stream usage: %+v", usage)
	}
}
