package transcribe

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// T208 (FR-081, FR-082; measured on the 1h30 meeting of 27/11 with 137 marked screens): the photos of the frames read were 13.5 of the
// 13.7 MB of the transcription, and the task went to 132 MB writing it (and the Ata after it, reading it, was killed at 128 MB); every
// look of the vision model spent 435 of its 525 tokens thinking (US$ 0.0029 and 5.6 s; with the least thinking, US$ 0.0013 and 2.8 s,
// the same text); and what DeepInfra says a call cost (usage.estimated_cost) was left out of the sum.

func lookedRecording(frames int) Recording {
	rec := Recording{Speakers: []Speaker{{ID: "speaker_0", Name: "Ana"}}}
	for k := 0; k < 600; k++ {
		rec.Blocks = append(rec.Blocks, Block{Speaker: "speaker_0", Start: float64(k * 9), End: float64(k*9 + 8), Text: strings.Repeat("fala da reunião ", 8)})
	}
	photo := "data:image/jpeg;base64," + strings.Repeat("A", 150_000)
	for k := 0; k < frames; k++ {
		rec.Frames = append(rec.Frames, Frame{At: float64(k * 60), Image: photo, Text: "Slide do orçamento"})
	}
	return rec
}

func allocated(run func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	run()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func TestTheTranscriptionIsWrittenWithoutCopiesOfItsPhotos(t *testing.T) {
	rec := lookedRecording(80)
	var out []byte
	spent := allocated(func() { out = TranscriptPart(rec, "texto") })
	var back struct {
		Recording  Recording `json:"recording"`
		Transcript string    `json:"transcript"`
	}
	if err := json.Unmarshal(out, &back); err != nil || len(back.Recording.Frames) != 80 || back.Recording.Frames[3].Image != rec.Frames[3].Image || back.Transcript != "texto" {
		t.Fatalf("%v %d", err, len(back.Recording.Frames))
	}
	// json.Marshal grows its buffer by doubling and copies it at the end: about three times the part
	if spent > uint64(len(out))*3/2 {
		t.Fatalf("writing %d MB took %d MB", len(out)>>20, spent>>20)
	}
	if want, _ := json.Marshal(map[string]any{"recording": rec, "transcript": "texto"}); string(want) != string(out) {
		t.Fatal("not the bytes json.Marshal gives")
	}
}

func TestTheTranscriptionIsReadWithoutThePhotos(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"recording": lookedRecording(80), "transcript": "Ana [00:00]: fala"})
	var rec *Recording
	var text *string
	spent := allocated(func() { rec, text = LeanRecording(raw) })
	if rec == nil || text == nil || *text != "Ana [00:00]: fala" || len(rec.Blocks) != 600 || len(rec.Frames) != 80 || rec.Frames[5].Text != "Slide do orçamento" || rec.Frames[5].Image != "" || rec.Frames[5].At != 300 {
		t.Fatalf("%+v", rec)
	}
	if spent > uint64(len(raw))/10 {
		t.Fatalf("reading %d MB took %d MB", len(raw)>>20, spent>>20)
	}
	if rec, text := LeanRecording([]byte(`{"recording":null,"transcript":"só o texto"}`)); rec != nil || *text != "só o texto" {
		t.Fatalf("%v %v", rec, text)
	}
}

func TestTheVisionModelLooksWithoutThinkingOrWithTheLeast(t *testing.T) {
	var mu sync.Mutex
	bodies := []map[string]any{}
	refused := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		reasoning, thinks := body["reasoning"].(map[string]any)
		// a model that must think (the Gemini 3.8 Flash) refuses "enabled": false; another refuses the field at all
		if thinks && ((strings.Contains(r.URL.Path, "pensa") && reasoning["enabled"] == false) || strings.Contains(r.URL.Path, "recusa")) {
			mu.Lock()
			refused++
			mu.Unlock()
			http.Error(w, `{"error":"reasoning"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": `{"texto": "VGV"}`}}}, "usage": map[string]any{"estimated_cost": 0.0002}})
	}))
	defer server.Close()
	look := func(path, model string) {
		t.Helper()
		cfg := Config{Keys: map[string]string{"openrouter": "or"}, Origins: map[string]string{"openrouter": server.URL + path}, Retries: 1}
		spent := 0.0
		see, err := cfg.SeeWith("openrouter", model, 1024, time.Minute, func(usd float64) { spent += usd })
		if err != nil {
			t.Fatal(err)
		}
		if answer, err := see(context.Background(), []string{"data:image/jpeg;base64,AAAA"}, "o que está na tela?"); err != nil || answer != `{"texto": "VGV"}` || spent != 0.0002 {
			t.Fatalf("%v %q %v", err, answer, spent)
		}
	}
	last := func() any { return bodies[len(bodies)-1]["reasoning"] }
	// Gemma thinks only when asked: no thinking (with "effort", it thought its 1024 tokens away and said nothing)
	look("/gemma", "google/gemma-4-26b-a4b-it")
	if reasoning, _ := last().(map[string]any); reasoning["enabled"] != false {
		t.Fatalf("asked with %v", last())
	}
	// the Gemini must think: the least (it thought 435 of 525 tokens; so, none, for the same text), remembered for the next look
	look("/pensa", "google/gemini-3.8-flash")
	if reasoning, _ := last().(map[string]any); reasoning["effort"] != "minimal" || refused != 1 {
		t.Fatalf("asked with %v, %d refused", last(), refused)
	}
	look("/pensa", "google/gemini-3.8-flash")
	if refused != 1 {
		t.Fatalf("asked again what it refused: %d", refused)
	}
	// a model that refuses the field is asked without it
	look("/recusa", "outro")
	if last() != nil {
		t.Fatalf("asked with %v", last())
	}
}

func TestWhatDeepInfraSaysACallCostIsAddedUp(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": "ok"}}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 2, "estimated_cost": 0.00042}})
	}))
	defer server.Close()
	cfg := Config{Keys: map[string]string{"deepinfra": "di"}, Origins: map[string]string{"deepinfra": server.URL}, Retries: 1}
	_, usage, err := cfg.Measured("deepinfra", "deepseek-ai/DeepSeek-V4-Flash-0731")(context.Background(), "oi", "responda", AskOptions{})
	if err != nil || usage.Cost != 0.00042 {
		t.Fatalf("%v %+v", err, usage)
	}
}

// measured on 28/11: with the OpenRouter balance under US$ 0.50, every part of the model that hears came back 402 and the note was made
// from Whisper's words alone, saying nothing; now it says so
func TestAListenerThatRefusesIsSaidInTheNote(t *testing.T) {
	media := recording(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/v1/openai/audio/transcriptions"):
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"text": " parte.", "duration": 3, "words": []map[string]any{{"word": " parte", "start": 0.5, "end": 1}, {"word": " um.", "start": 1, "end": 1.5}}})
		case strings.HasSuffix(r.URL.Path, "/api/v1/chat/completions"):
			_, _ = io.Copy(io.Discard, r.Body)
			http.Error(w, `{"error":{"message":"This request requires at least $0.50 in balance for audio.","code":402}}`, http.StatusPaymentRequired)
		case strings.HasSuffix(r.URL.Path, "/v1/inference/nvidia/Nemotron-3-Diarization"):
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"speaker_segments": []map[string]any{{"start": 0, "end": 7.5, "speaker": "speaker_0"}}})
		}
	}))
	defer server.Close()
	result, err := Run(context.Background(), config(server.URL), media, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "parte um.") || !strings.Contains(result.Warning, "O modelo que ouve recusou 3 de 3 partes") || !strings.Contains(result.Warning, "402") {
		t.Fatalf("%q / %q", result.Text, result.Warning)
	}
}
