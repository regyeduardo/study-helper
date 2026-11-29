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

// T208 (FR-080; measured on the 1h30 meeting of 27/11): the screen read as soon as the speech is known. The vision model looks at a
// moment while the next frames are still being taken, and the screen is read while the voices are split.

// slowScreens gives each look's frames only after the vision model started on the look before (or 2 s later: then it was serial).
type slowScreens struct {
	MarkedScreens
	mu      sync.Mutex
	calls   int
	started chan struct{}
	serial  bool
}

func (s *slowScreens) Shots(ctx context.Context, times []float64) (map[float64]Shot, error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.mu.Unlock()
	if call == 2 {
		select {
		case <-s.started:
		case <-time.After(2 * time.Second):
			s.mu.Lock()
			s.serial = true
			s.mu.Unlock()
		}
	}
	return s.MarkedScreens.Shots(ctx, times)
}

func TestTheVisionLooksAtAMomentWhileTheNextFramesAreTaken(t *testing.T) {
	screens := &slowScreens{MarkedScreens: screenMarks(allPhotos), started: make(chan struct{})}
	var once sync.Once
	see := func(_ context.Context, images []string, prompt string) (string, error) {
		once.Do(func() { close(screens.started) })
		if prompt == prompts.Text("SCREEN_TEXT_PROMPT") {
			return `{"texto": "o que está na tela"}`, nil
		}
		return `{"nome": ""}`, nil
	}
	seen, err := LookAtScreen(context.Background(), screenRecording(), screens, asksAt(`"00:12", "00:61"`), see, true)
	if err != nil {
		t.Fatal(err)
	}
	if screens.calls < 2 || screens.serial {
		t.Fatalf("%d calls for the frames, serial %v", screens.calls, screens.serial)
	}
	if len(seen.Frames) != 2 {
		t.Fatalf("frames %+v", seen.Frames)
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
