package sources

import (
	_ "embed"
	"encoding/json"
	"regexp"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// A YouTube link AS VIDEO for the writing model ("Só o vídeo", "Transcrição + vídeo"; src/lib/generation/youtube-video.ts): only a
// Gemini watches it, by Google's own API (file_data.file_uri) or through OpenRouter (a video_url part). The words that go with it are
// the app's, from youtube_prompts.json (made by scripts/sources-go.ts, checked by src/test/generation/sources-go.test.ts).

//go:embed youtube_prompts.json
var youtubePrompts []byte

var watchTexts = func() map[string]string {
	out := map[string]string{}
	if err := json.Unmarshal(youtubePrompts, &out); err != nil || out["ASSISTIR"] == "" || out["ASSISTIR_E_LER"] == "" {
		panic("youtube_prompts.json")
	}
	return out
}()

var (
	notWatching  = regexp.MustCompile(`(?i)embedding|tts|image|native-audio|live|aqa`)
	geminiModel  = regexp.MustCompile(`(?i)^(models/)?gemini-`)
	routerGemini = regexp.MustCompile(`(?i)^google/gemini-`)
)

// Assistir is what goes with the video alone (ASSISTIR); AssistirELer, with the video and its transcription (ASSISTIR_E_LER).
func Assistir() string     { return watchTexts["ASSISTIR"] }
func AssistirELer() string { return watchTexts["ASSISTIR_E_LER"] }

// WatchesYoutube says the model watches a YouTube link: a Gemini on Google Gemini or on OpenRouter (watchesYoutube; the list of the
// provider, which the server does not read, is not asked).
func WatchesYoutube(provider, model string) bool {
	if provider == "" || model == "" || notWatching.MatchString(model) {
		return false
	}
	switch provider {
	case "gemini":
		return geminiModel.MatchString(model)
	case "openrouter":
		return routerGemini.MatchString(model)
	}
	return false
}

// YoutubeParts is the link as video and what to do with it (youtubeParts).
func YoutubeParts(link string) []transcribe.ContentPart {
	return []transcribe.ContentPart{{Raw: map[string]any{"type": "video_url", "video_url": map[string]string{"url": link}}}, {Text: Assistir()}}
}

// WithTranscript is "Transcrição + vídeo": the words that say to use both, and the transcription after the video (withTranscript).
func WithTranscript(parts []transcribe.ContentPart, transcript string) []transcribe.ContentPart {
	out := make([]transcribe.ContentPart, 0, len(parts)+1)
	for _, part := range parts {
		if part.Text == Assistir() {
			part.Text = AssistirELer()
		}
		out = append(out, part)
	}
	return append(out, transcribe.ContentPart{Text: "# Transcrição do vídeo\n\n" + transcript})
}
