package transcribe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// T207: a YouTube link as video (src/controllers/ai.controller.ts, geminiVideoChat; src/lib/generation/youtube-video.ts, cannotWatch).

func TestGoogleGeminiWatchesAYoutubeLinkByItsOwnAPI(t *testing.T) {
	link := ContentPart{Raw: map[string]any{"type": "video_url", "video_url": map[string]string{"url": "https://youtu.be/dQw4w9WgXcQ"}}}
	status, asked := http.StatusOK, map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/gemini-2.5-flash:generateContent" || r.Header.Get("x-goog-api-key") != "gm" || r.Header.Get("Authorization") != "" {
			t.Errorf("asked %s %v", r.URL.Path, r.Header)
		}
		_ = json.NewDecoder(r.Body).Decode(&asked)
		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"The caller does not have permission"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]any{{"text": "pensando", "thought": true}, {"text": "visto"}}}}}, "usageMetadata": map[string]any{"promptTokenCount": 1200, "candidatesTokenCount": 80}})
	}))
	defer server.Close()
	cfg := Config{Keys: map[string]string{"gemini": "gm"}, Origins: map[string]string{"gemini": server.URL}}
	text, usage, err := cfg.MeasuredParts("gemini", "models/gemini-2.5-flash")(context.Background(), []ContentPart{link, {Text: "Assista."}}, "Responda em JSON.", AskOptions{})
	if err != nil || text != "visto" || usage.Input != 1200 || usage.Output != 80 || usage.Estimated {
		t.Fatalf("%q %+v %v", text, usage, err)
	}
	raw, _ := json.Marshal(asked)
	want := `{"contents":[{"parts":[{"file_data":{"file_uri":"https://youtu.be/dQw4w9WgXcQ"}},{"text":"Assista."}],"role":"user"}],"generationConfig":{"maxOutputTokens":16384,"responseMimeType":"application/json","temperature":0.7},"system_instruction":{"parts":[{"text":"Responda em JSON."}]}}`
	if string(raw) != want {
		t.Fatalf("%s\nwant %s", raw, want)
	}
	// a private video: what Google says, never "the key was refused"
	status = http.StatusForbidden
	if _, _, err := cfg.MeasuredParts("gemini", "gemini-2.5-flash")(context.Background(), []ContentPart{link}, "Escreva.", AskOptions{}); err == nil || err.Error() != "a IA (Google Gemini) recusou o vídeo do YouTube (403); só vídeo público funciona. The caller does not have permission" {
		t.Fatalf("private: %v", err)
	}
}

func TestAModelWhoseListSaysNoVideoDoesNotWatch(t *testing.T) {
	list := `{"data":[{"id":"google/gemini-com-video","architecture":{"input_modalities":["text","video"]}},{"id":"google/gemini-sem-video","architecture":{"input_modalities":["text"]}},{"id":"google/gemini-calado","architecture":{}}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/v1/models") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(list))
	}))
	defer server.Close()
	cfg := Config{Keys: map[string]string{"openrouter": "or"}, Origins: map[string]string{"openrouter": server.URL, "gemini": server.URL}}
	for model, refuses := range map[string]bool{"google/gemini-com-video": false, "google/gemini-sem-video": true, "google/gemini-calado": false, "google/gemini-fora-da-lista": false} {
		if got := cfg.TakesNoVideo(context.Background(), "openrouter", model); got != refuses {
			t.Errorf("%s: %v", model, got)
		}
	}
	// a list that cannot be read, or that says nothing (Gemini), refuses nothing
	list = "fora do ar"
	if cfg.TakesNoVideo(context.Background(), "openrouter", "google/gemini-sem-video") || cfg.TakesNoVideo(context.Background(), "gemini", "gemini-2.5-flash") {
		t.Fatal("unknown is not a no")
	}
}
