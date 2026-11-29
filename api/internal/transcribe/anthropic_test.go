package transcribe

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAnthropicDirectChatStructuredAndCache(t *testing.T) {
	var seenHeaders http.Header
	var seenBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		seenHeaders = r.Header.Clone()
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &seenBody)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "msg_1",
			"stop_reason": "tool_use",
			"content": [
				{"type": "tool_use", "id": "tu_1", "name": "cards_batch", "input": {"cartoes": [{"frente": "A", "verso": "B"}]}}
			],
			"usage": {
				"input_tokens": 300,
				"output_tokens": 90,
				"cache_read_input_tokens": 1200,
				"cache_creation_input_tokens": 400
			}
		}`))
	}))
	defer srv.Close()

	cfg := Config{
		Keys:    map[string]string{"anthropic": "sk-ant-test"},
		Origins: map[string]string{"anthropic": srv.URL},
		HTTP:    srv.Client(),
	}

	if err := cfg.Asks("anthropic"); err != nil {
		t.Fatalf("expected anthropic supported in Asks, got %v", err)
	}

	text, usage, err := cfg.Measured("anthropic", "claude-haiku-4-5")(
		context.Background(),
		"Extraia os cartões",
		"Sistema fixo",
		AskOptions{
			MaxTokens:    2048,
			CacheSystem:  true,
			SharedPrefix: "TRANSCRIÇÃO LONGA COMPARTILHADA",
			JSONSchema: &JSONSchemaSpec{
				Name:   "cards_batch",
				Schema: map[string]any{"type": "object", "properties": map[string]any{"cartoes": map[string]any{"type": "array"}}},
			},
		},
	)
	if err != nil {
		t.Fatalf("anthropic measured error: %v", err)
	}
	if seenHeaders.Get("x-api-key") != "sk-ant-test" || seenHeaders.Get("anthropic-version") == "" {
		t.Fatalf("missing anthropic headers: %+v", seenHeaders)
	}
	if !strings.Contains(text, `"cartoes"`) {
		t.Fatalf("expected structured tool_use json text, got %q", text)
	}
	if usage.Input != 1900 || usage.Output != 90 || usage.CachedInput != 1200 || usage.CacheWrite != 400 || usage.Finish != "stop" {
		t.Fatalf("unexpected anthropic usage: %+v", usage)
	}
	if tc, ok := seenBody["tool_choice"].(map[string]any); !ok || tc["name"] != "cards_batch" {
		t.Fatalf("expected tool_choice forcing cards_batch, got %#v", seenBody["tool_choice"])
	}
}

func TestAnthropicDirectStreamAndMaxTokensFinish(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		events := []string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":100,\"cache_read_input_tokens\":50}}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"# Introdução\\n\\n\"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"Texto truncado...\"}}\n\n",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"max_tokens\"},\"usage\":{\"output_tokens\":250}}\n\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		}
		for _, e := range events {
			_, _ = w.Write([]byte(e))
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	cfg := Config{
		Keys:    map[string]string{"anthropic": "sk-ant-test"},
		Origins: map[string]string{"anthropic": srv.URL},
		HTTP:    srv.Client(),
	}

	var deltas []string
	text, usage, err := cfg.StreamMeasured("anthropic", "claude-sonnet-4-5")(
		context.Background(), "gere aula", "sys", AskOptions{MaxTokens: 256},
		func(d string) { deltas = append(deltas, d) },
	)
	if err != nil {
		t.Fatalf("anthropic stream error: %v", err)
	}
	if text != "# Introdução\n\nTexto truncado..." || len(deltas) != 2 {
		t.Fatalf("unexpected stream output %q deltas=%#v", text, deltas)
	}
	if usage.Finish != "length" {
		t.Fatalf("expected stop_reason='max_tokens' normalized to Finish='length', got %q", usage.Finish)
	}
	if usage.TTFTMs == nil || usage.Input != 150 || usage.CachedInput != 50 || usage.Output != 250 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
}

func TestAnthropicDirectVision(t *testing.T) {
	var seenBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &seenBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"stop_reason": "end_turn",
			"content": [{"type": "text", "text": "Tela mostra dashboard de vendas"}],
			"usage": {"input_tokens": 400, "output_tokens": 20}
		}`))
	}))
	defer srv.Close()

	cfg := Config{
		Keys:    map[string]string{"anthropic": "sk-ant-test"},
		Origins: map[string]string{"anthropic": srv.URL},
		HTTP:    srv.Client(),
	}
	see, err := cfg.SeeWith("anthropic", "claude-haiku-4-5", 1024, 30*time.Second, nil)
	if err != nil {
		t.Fatalf("SeeWith anthropic error: %v", err)
	}
	out, err := see(context.Background(), []string{"data:image/jpeg;base64,AAAA"}, "O que está na tela?")
	if err != nil {
		t.Fatalf("see call error: %v", err)
	}
	if out != "Tela mostra dashboard de vendas" {
		t.Fatalf("unexpected vision output: %q", out)
	}
}
