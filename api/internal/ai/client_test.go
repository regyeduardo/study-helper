package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// T008 (spec 004): the server's AI client, with fake DeepInfra and OpenRouter: text in JSON, voice in mp3, transcription;
// a provider error becomes ErrProviderDown; the key goes only in the header, never in an error.
func fakeProviders(t *testing.T) (*Client, *[]*http.Request) {
	t.Helper()
	seen := []*http.Request{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		seen = append(seen, r)
		switch {
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			if strings.Contains(string(body), "quebra") {
				http.Error(w, `{"error":{"message":"overloaded"}}`, 503)
				return
			}
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`)
		case strings.HasSuffix(r.URL.Path, "/audio/speech"):
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3mp3"))
		case strings.HasSuffix(r.URL.Path, "/audio/transcriptions"):
			_, _ = io.WriteString(w, `{"text":"the long road"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := &Client{Keys: map[string]string{"deepinfra": "k-deep", "openrouter": "k-or"}, Bases: map[string]string{"deepinfra": server.URL + "/v1/openai", "openrouter": server.URL + "/api/v1"}}
	return client, &seen
}

func TestClientTextVoiceAndTranscription(t *testing.T) {
	client, seen := fakeProviders(t)
	ctx := context.Background()
	text, err := client.Chat(ctx, Model{"openrouter", "google/gemini-3-flash-preview"}, "Gere os cards", true)
	if err != nil || text != `{"ok":true}` {
		t.Fatalf("chat: %q %v", text, err)
	}
	var sent struct {
		Model          string         `json:"model"`
		ResponseFormat map[string]any `json:"response_format"`
	}
	request := (*seen)[0]
	body, _ := io.ReadAll(request.Body)
	_ = json.Unmarshal(body, &sent)
	if request.Header.Get("Authorization") != "Bearer k-or" || sent.Model != "google/gemini-3-flash-preview" || sent.ResponseFormat["type"] != "json_object" {
		t.Fatalf("chat request: %s %s", request.Header.Get("Authorization"), body)
	}
	audio, err := client.Speech(ctx, Model{"deepinfra", "hexgrad/Kokoro-82M"}, "The long road", "af_heart", "en")
	if err != nil || string(audio) != "ID3mp3" || (*seen)[1].Header.Get("Authorization") != "Bearer k-deep" {
		t.Fatalf("speech: %q %v", audio, err)
	}
	// Spanish (and any non-English language) via Chatterbox must send extra_body.language_id="es" and voice="" (never "default" or top-level "language").
	esAudio, err := client.Speech(ctx, Model{"deepinfra", "ResembleAI/chatterbox-multilingual"}, "El camino largo", "default", "es-ES")
	if err != nil || string(esAudio) != "ID3mp3" {
		t.Fatalf("speech es: %q %v", esAudio, err)
	}
	esBody, _ := io.ReadAll((*seen)[2].Body)
	var esPayload map[string]any
	if err := json.Unmarshal(esBody, &esPayload); err != nil {
		t.Fatalf("unmarshal es speech body: %v (%s)", err, esBody)
	}
	extra, _ := esPayload["extra_body"].(map[string]any)
	if esPayload["voice"] != "" || extra["language_id"] != "es" || esPayload["language"] != nil {
		t.Fatalf("chatterbox Spanish payload must use extra_body.language_id=\"es\" and voice=\"\": %s", esBody)
	}
	heard, err := client.Transcribe(ctx, Model{"deepinfra", "openai/whisper-large-v3"}, []byte("RIFFwav"), "en")
	if err != nil || heard != "the long road" {
		t.Fatalf("transcribe: %q %v", heard, err)
	}
}

func TestClientProviderDownAndNoKey(t *testing.T) {
	client, _ := fakeProviders(t)
	_, err := client.Chat(context.Background(), Model{"deepinfra", "m"}, "quebra", false)
	if err != ErrProviderDown || strings.Contains(err.Error(), "k-deep") {
		t.Fatalf("provider down: %v", err)
	}
	client.Keys = map[string]string{}
	if _, err := client.Chat(context.Background(), Model{"deepinfra", "m"}, "x", false); err != ErrNoKey {
		t.Fatalf("no key: %v", err)
	}
}

func TestClientChatWithSystemUsageAndCacheControl(t *testing.T) {
	var sentBodies [][]byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sentBodies = append(sentBodies, body)
		if strings.Contains(string(body), "estimated") {
			_, _ = io.WriteString(w, `{
				"choices":[{"message":{"content":"{\"ok\":2}"},"finish_reason":"length"}],
				"usage":{
					"prompt_tokens":200,
					"completion_tokens":50,
					"prompt_cache_hit_tokens":120,
					"estimated_cost":0.0042
				}
			}`)
			return
		}
		_, _ = io.WriteString(w, `{
			"choices":[{"message":{"content":"{\"ok\":1}"},"finish_reason":"stop"}],
			"usage":{
				"prompt_tokens":500,
				"completion_tokens":100,
				"prompt_tokens_details":{"cached_tokens":400},
				"completion_tokens_details":{"reasoning_tokens":15},
				"cost":0.0015
			}
		}`)
	}))
	t.Cleanup(server.Close)

	var recorded []ChatUsage
	client := &Client{
		Keys: map[string]string{"openrouter": "k-or", "deepinfra": "k-di"},
		Bases: map[string]string{
			"openrouter": server.URL + "/api/v1",
			"deepinfra":  server.URL + "/v1/openai",
		},
		OnUsage: func(u ChatUsage) { recorded = append(recorded, u) },
	}

	// 1. OpenRouter Claude gets cache_control on system prompt and parses full usage + cost
	text, usage, err := client.ChatWithSystem(context.Background(), Model{"openrouter", "anthropic/claude-haiku-5.5"}, "STATIC RULES", "USER DATA", true)
	if err != nil || text != `{"ok":1}` {
		t.Fatalf("ChatWithSystem claude: %q %v", text, err)
	}
	if usage.InputTokens != 500 || usage.OutputTokens != 100 || usage.CachedTokens != 400 || usage.ReasoningTokens != 15 || usage.FinishReason != "stop" || usage.Cost != 0.0015 || usage.CostEstimated {
		t.Fatalf("unexpected usage: %+v", usage)
	}
	if len(recorded) != 1 || recorded[0].CachedTokens != 400 || recorded[0].Provider != "openrouter" {
		t.Fatalf("OnUsage callback: %+v", recorded)
	}
	var req1 map[string]any
	if err := json.Unmarshal(sentBodies[0], &req1); err != nil {
		t.Fatal(err)
	}
	msgs1 := req1["messages"].([]any)
	if len(msgs1) != 2 {
		t.Fatalf("expected 2 messages (system+user), got %d", len(msgs1))
	}
	sysMsg := msgs1[0].(map[string]any)
	if sysMsg["role"] != "system" {
		t.Fatalf("expected system role first, got %v", sysMsg["role"])
	}
	sysParts, ok := sysMsg["content"].([]any)
	if !ok || len(sysParts) != 1 {
		t.Fatalf("expected content blocks with cache_control for openrouter claude, got %#v", sysMsg["content"])
	}
	part0 := sysParts[0].(map[string]any)
	cc, ok := part0["cache_control"].(map[string]any)
	if !ok || cc["type"] != "ephemeral" || part0["text"] != "STATIC RULES" {
		t.Fatalf("expected ephemeral cache_control, got %#v", part0)
	}

	// 2. DeepInfra non-Claude gets plain string system prompt and parses estimated_cost + prompt_cache_hit_tokens
	text2, err := client.ChatSystem(context.Background(), Model{"deepinfra", "deepseek-ai/DeepSeek-V4-Flash-0731"}, "STATIC RULES", "estimated user", true)
	if err != nil || text2 != `{"ok":2}` {
		t.Fatalf("ChatSystem deepinfra: %q %v", text2, err)
	}
	if len(recorded) != 2 || recorded[1].CachedTokens != 120 || recorded[1].FinishReason != "length" || recorded[1].Cost != 0.0042 || !recorded[1].CostEstimated {
		t.Fatalf("second OnUsage callback: %+v", recorded)
	}
	var req2 map[string]any
	_ = json.Unmarshal(sentBodies[1], &req2)
	msgs2 := req2["messages"].([]any)
	sysMsg2 := msgs2[0].(map[string]any)
	if sysStr, ok := sysMsg2["content"].(string); !ok || sysStr != "STATIC RULES" {
		t.Fatalf("expected plain string system content for deepinfra, got %#v", sysMsg2["content"])
	}
}

func TestClientDefaultSharedHTTPClient(t *testing.T) {
	c1 := &Client{}
	c2 := &Client{}
	h1 := c1.httpClient()
	h2 := c2.httpClient()
	if h1 == nil || h1 != h2 {
		t.Fatalf("expected shared non-nil default HTTP client, got %p vs %p", h1, h2)
	}
	tr, ok := h1.Transport.(*http.Transport)
	if !ok || tr.MaxIdleConns < 32 || tr.MaxIdleConnsPerHost < 8 {
		t.Fatalf("expected tuned http.Transport on default client, got %#v", h1.Transport)
	}
	custom := &http.Client{}
	c3 := &Client{HTTP: custom}
	if c3.httpClient() != custom {
		t.Fatal("expected explicit Client.HTTP to be preserved")
	}
}
