package sources

import (
	"reflect"
	"strings"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207: a YouTube link as video for the writing model (src/lib/generation/youtube-video.ts, from-media.ts withTranscript), in Go.

func TestOnlyAGeminiWatchesAYoutubeLink(t *testing.T) {
	for _, c := range []struct {
		provider, model string
		watches         bool
	}{
		{"gemini", "gemini-2.5-flash", true},
		{"gemini", "models/gemini-3-pro", true},
		{"openrouter", "google/gemini-2.5-flash", true},
		{"openrouter", "google/gemini-2.5-flash-image", false},
		{"gemini", "gemini-embedding-001", false},
		{"gemini", "gemini-2.5-flash-preview-tts", false},
		{"gemini", "gemini-live-2.5-flash", false},
		{"openrouter", "openai/gpt-5", false},
		{"deepinfra", "google/gemini-2.5-flash", false},
		{"", "gemini-2.5-flash", false},
	} {
		if got := WatchesYoutube(c.provider, c.model); got != c.watches {
			t.Errorf("%s %s: %v", c.provider, c.model, got)
		}
	}
}

func TestTheVideoGoesAsALinkWithWhatToDoWithIt(t *testing.T) {
	if !strings.HasPrefix(Assistir(), "O material é o vídeo do YouTube acima, no lugar da transcrição") || !strings.HasPrefix(AssistirELer(), "O material é o vídeo do YouTube acima e, abaixo dele, a transcrição") {
		t.Fatalf("texts %q %q", Assistir(), AssistirELer())
	}
	link := "https://youtu.be/dQw4w9WgXcQ"
	video := transcribe.ContentPart{Raw: map[string]any{"type": "video_url", "video_url": map[string]string{"url": link}}}
	parts := YoutubeParts(link)
	if want := []transcribe.ContentPart{video, {Text: Assistir()}}; !reflect.DeepEqual(parts, want) {
		t.Fatalf("%v", parts)
	}
	// "Transcrição + vídeo": the text that says to use both, and the transcription after the video
	if want := []transcribe.ContentPart{video, {Text: AssistirELer()}, {Text: "# Transcrição do vídeo\n\nHoje vamos ver limites"}}; !reflect.DeepEqual(WithTranscript(parts, "Hoje vamos ver limites"), want) {
		t.Fatalf("both %v", WithTranscript(parts, "Hoje vamos ver limites"))
	}
}
