package transcribe

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/prompts"
)

// T208 (FR-080; measured on the 1h30 meeting of 27/11): the screen read as soon as the speech is known,
// batched up to 4 frames per call, and the screen is read while the voices are split.

func TestTheVisionBatchesMultipleMomentsIntoOneCall(t *testing.T) {
	screens := screenMarks(allPhotos)
	calls := 0
	maxImages := 0
	see := func(_ context.Context, images []string, prompt string) (string, error) {
		if strings.Contains(prompt, `"quadros":[`) {
			calls++
			if len(images) > maxImages {
				maxImages = len(images)
			}
			return `{"quadros":[{"indice":1,"texto":"primeira tela"},{"indice":2,"texto":"segunda tela"}]}`, nil
		}
		return `{"falantes":[]}`, nil
	}
	seen, err := LookAtScreen(context.Background(), screenRecording(), screens, asksAt(`"00:12", "00:61"`), see, true)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || maxImages != 2 {
		t.Fatalf("expected 1 batched vision call with 2 images, got calls=%d maxImages=%d", calls, maxImages)
	}
	if len(seen.Frames) != 2 || seen.Frames[0].Text != "primeira tela" || seen.Frames[1].Text != "segunda tela" {
		t.Fatalf("frames %+v", seen.Frames)
	}
	if !seen.ScreenVision || len(seen.ScreenSummary) != 2 {
		t.Fatalf("expected ScreenVision=true and 2 summaries, got vision=%v summaries=%+v", seen.ScreenVision, seen.ScreenSummary)
	}
}

// the screen in two steps: where the speech points, as soon as the text is known; the voices by their tiles, once they are split
func TestTheScreenIsReadBeforeTheVoicesAndTheTilesAfter(t *testing.T) {
	var mu sync.Mutex
	prompted := []string{}
	see := func(_ context.Context, images []string, prompt string) (string, error) {
		mu.Lock()
		prompted = append(prompted, prompt)
		mu.Unlock()
		if prompt == prompts.Text("SCREEN_TEXT_PROMPT") {
			return `{"texto": "VGV do trimestre: R$ 12,4 mi"}`, nil
		}
		if strings.Contains(prompt, "falantes") && strings.Contains(prompt, "Falante 2") {
			return `{"falantes":[{"indice":2,"nome":"Natália"}]}`, nil
		}
		if strings.Contains(prompt, "Falante 2") {
			return `{"nome": "Natália"}`, nil
		}
		return `{"nome": ""}`, nil
	}
	// the text before the voices: one block, nobody known yet
	early := Recording{Blocks: []Block{{Start: 12, End: 80, Text: "Bom dia. Olha esse slide aqui, o VGV do trimestre. E o Pró Soluto entra quando?"}}, Speakers: []Speaker{}}
	read, err := ReadScreen(context.Background(), early, screenMarks(allPhotos), asksAt(`"00:31"`), see, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, prompt := range prompted {
		if prompt != prompts.Text("SCREEN_TEXT_PROMPT") {
			t.Fatalf("a voice was looked at before the voices were split: %q", prompt)
		}
	}
	seen, err := read.Finish(context.Background(), screenRecording(), screenMarks(allPhotos), see, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(seen.Frames) != 1 || seen.Frames[0].Text != "VGV do trimestre: R$ 12,4 mi" || !contains(seen.ScreenTerms, "VGV") {
		t.Fatalf("frames %+v terms %v", seen.Frames, seen.ScreenTerms)
	}
	if seen.Speakers[1].Name != "Natália" || len(seen.Blocks) != 3 {
		t.Fatalf("speakers %+v blocks %d", seen.Speakers, len(seen.Blocks))
	}
}

// the text of the parts goes out (Heard) before the voices are split, so the screen is read meanwhile
func TestTheTextIsHandedOverBeforeTheVoicesAreSplit(t *testing.T) {
	media := recording(t)
	heard := make(chan Recording, 1)
	late := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/v1/openai/audio/transcriptions"):
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"text": " parte.", "duration": 3, "words": []map[string]any{{"word": " parte", "start": 0.5, "end": 1}, {"word": " um.", "start": 1, "end": 1.5}}})
		case strings.HasSuffix(r.URL.Path, "/api/v1/chat/completions"):
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": "Parte certa."}}}})
		case strings.HasSuffix(r.URL.Path, "/v1/inference/nvidia/Nemotron-3-Diarization"):
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case got := <-heard:
				heard <- got
			case <-time.After(3 * time.Second):
				late = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"speaker_segments": []map[string]any{{"start": 0, "end": 7.5, "speaker": "speaker_0"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cfg := config(server.URL)
	cfg.Heard = func(rec Recording) { heard <- rec }
	result, err := Run(context.Background(), cfg, media, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if late {
		t.Fatal("the text came only after the voices were split")
	}
	early := <-heard
	if len(early.Blocks) == 0 || !strings.Contains(TranscriptText(early.Blocks, early.Speakers), "Parte certa.") || len(result.Blocks) == 0 {
		t.Fatalf("early %+v result %+v", early, result.Blocks)
	}
}
