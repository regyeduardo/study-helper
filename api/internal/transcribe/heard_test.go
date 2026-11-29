package transcribe

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// T207 ("a mídia direto à IA"; src/lib/generation/from-media.ts and src/stores/jobs.ts, hearsAudio): the light audio of a video goes to
// the writer in ONE request, only when the provider's list of models says the writer hears audio. OpenRouter gets the recording's Opus
// track remuxed to Ogg without re-encoding; the others a mono 16 kHz MP3 at 24 kb/s (DeepInfra refuses Ogg with 422).

// videoWith makes 4 s of video with that sound (args of ffmpeg's audio encoder; none: no sound), in that container.
func videoWith(t *testing.T, name string, audio ...string) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("sem ffmpeg nesta máquina")
	}
	path := filepath.Join(t.TempDir(), name)
	args := []string{"-loglevel", "error", "-f", "lavfi", "-i", "color=c=red:s=160x90:r=5:d=4"}
	if len(audio) > 0 {
		args = append(args, "-f", "lavfi", "-i", "sine=frequency=440:duration=4", "-ac", "2")
		args = append(args, audio...)
	}
	video := []string{"-c:v", "libvpx", "-b:v", "50k"}
	if strings.HasSuffix(name, ".mp4") {
		video = []string{"-c:v", "libx264", "-pix_fmt", "yuv420p"}
	}
	args = append(args, video...)
	args = append(args, "-shortest", "-y", path)
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	return path
}

// streams is what ffprobe says of each stream of a file: codec, sample rate, channels, bit rate.
func streams(t *testing.T, path string) []map[string]any {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type,codec_name,sample_rate,channels,bit_rate:format=format_name", "-of", "json", path).Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	var probe struct {
		Streams []map[string]any `json:"streams"`
	}
	_ = json.Unmarshal(out, &probe)
	return probe.Streams
}

func TestOpenRouterHearsTheOpusTrackOfTheVideoRemuxedToOggWithoutReEncoding(t *testing.T) {
	media := videoWith(t, "reuniao.webm", "-c:a", "libopus", "-b:a", "32k")
	audio, err := LightAudio(context.Background(), "ffmpeg", media, t.TempDir(), "openrouter", 14_000_000)
	if err != nil || audio == nil {
		t.Fatalf("audio %v %v", audio, err)
	}
	head := make([]byte, 4)
	file, _ := os.Open(audio.Path)
	_, _ = io.ReadFull(file, head)
	file.Close()
	if audio.Format != "ogg" || string(head) != "OggS" {
		t.Fatalf("format %q head %q", audio.Format, head)
	}
	// only the sound, as it was recorded: Opus in two channels (an encoder would have made it mono or changed the rate)
	found := streams(t, audio.Path)
	if len(found) != 1 || found[0]["codec_name"] != "opus" || found[0]["channels"] != float64(2) {
		t.Fatalf("streams %v", found)
	}
}

func TestTheOtherProvidersHearAMono16kHzMP3At24k(t *testing.T) {
	media := videoWith(t, "reuniao.webm", "-c:a", "libopus", "-b:a", "32k")
	audio, err := LightAudio(context.Background(), "ffmpeg", media, t.TempDir(), "deepinfra", 14_000_000)
	if err != nil || audio == nil || audio.Format != "mp3" {
		t.Fatalf("audio %v %v", audio, err)
	}
	found := streams(t, audio.Path)
	if len(found) != 1 || found[0]["codec_name"] != "mp3" || found[0]["sample_rate"] != "16000" || found[0]["channels"] != float64(1) || found[0]["bit_rate"] != "24000" {
		t.Fatalf("streams %v", found)
	}
	// an MP4 with AAC sound too: the MP3 is decoded from any sound
	if audio, err := LightAudio(context.Background(), "ffmpeg", videoWith(t, "aula.mp4", "-c:a", "aac"), t.TempDir(), "vercel", 14_000_000); err != nil || audio == nil || audio.Format != "mp3" {
		t.Fatalf("mp4 %v %v", audio, err)
	}
}

// what cannot go gives nothing (the app's mediaParts gives null: "longa demais ou sem áudio")
func TestALightAudioOverTheLimitOrWithoutSoundDoesNotGo(t *testing.T) {
	webm := videoWith(t, "reuniao.webm", "-c:a", "libopus", "-b:a", "32k")
	for name, provider := range map[string]string{"ogg": "openrouter", "mp3": "deepinfra"} {
		if audio, err := LightAudio(context.Background(), "ffmpeg", webm, t.TempDir(), provider, 1000); err != nil || audio != nil {
			t.Fatalf("%s over the limit: %v %v", name, audio, err)
		}
	}
	if audio, err := LightAudio(context.Background(), "ffmpeg", videoWith(t, "mudo.webm"), t.TempDir(), "deepinfra", 14_000_000); err != nil || audio != nil {
		t.Fatalf("no sound: %v %v", audio, err)
	}
	// the app remuxes only the Opus track of a WebM for OpenRouter (opusOgg): an MP4 with AAC does not go to it
	if audio, err := LightAudio(context.Background(), "ffmpeg", videoWith(t, "aula.mp4", "-c:a", "aac"), t.TempDir(), "openrouter", 14_000_000); err != nil || audio != nil {
		t.Fatalf("aac to openrouter: %v %v", audio, err)
	}
}

// catalogs answers the lists of models of the providers as each one gives them (src/controllers/models.controller.ts).
func catalogs(t *testing.T, asked *sync.Map) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Store(r.URL.Path, r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/api/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"google/gemini-2.5-flash-lite","architecture":{"input_modalities":["text","image","audio","video"]}},{"id":"deepseek/deepseek-v3.2","architecture":{"input_modalities":["text"]}},{"id":"sem/lista","architecture":{}}]}`)
		case "/models/list":
			_, _ = io.WriteString(w, `[{"model_name":"google/gemini-2.5-flash","type":"text-generation","tags":["multimodal","input-audio"]},{"model_name":"deepseek-ai/DeepSeek-V3.2","type":"text-generation","tags":[]},{"model_name":"openai/whisper-large-v3-turbo","type":"automatic-speech-recognition"}]`)
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"google/gemini-2.5-flash","modalities":{"input":["text","audio"]}},{"id":"openai/gpt-5","modalities":{"input":["text","image"]}}]}`)
		case "/v1/language-models":
			_, _ = io.WriteString(w, `{"models":[{"id":"grok-4","input_modalities":["text","image"]},{"id":"grok-voz","input_modalities":["text","audio"]}]}`)
		case "/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"deepseek-chat"}]}`)
		default:
			http.Error(w, "no", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestTheProvidersListSaysWhichWriterHearsAudio(t *testing.T) {
	asked := &sync.Map{}
	server := catalogs(t, asked)
	keys := map[string]string{"openrouter": "or", "deepinfra": "di", "vercel": "ve", "xai": "xa", "deepseek": "ds", "openai": "oa", "groq": "gq"}
	origins := map[string]string{}
	for provider := range keys {
		origins[provider] = server.URL
	}
	cfg := Config{Keys: keys, Origins: origins}
	for _, c := range []struct {
		provider, model string
		hears           bool
	}{
		{"openrouter", "google/gemini-2.5-flash-lite", true},
		{"openrouter", "deepseek/deepseek-v3.2", false},
		// a list that does not say: unknown is not enough
		{"openrouter", "sem/lista", false},
		{"openrouter", "nao/existe", false},
		{"deepinfra", "google/gemini-2.5-flash", true},
		{"deepinfra", "deepseek-ai/DeepSeek-V3.2", false},
		// a speech model hears, as the app's list says
		{"deepinfra", "openai/whisper-large-v3-turbo", true},
		{"vercel", "google/gemini-2.5-flash", true},
		{"vercel", "openai/gpt-5", false},
		{"xai", "grok-voz", true},
		{"xai", "grok-4", false},
		{"deepseek", "deepseek-chat", false},
		// lists that say nothing of the media: never heard, never asked
		{"openai", "gpt-4o-audio-preview", false},
		{"groq", "whisper-large-v3", false},
	} {
		if got := cfg.HearsAudio(context.Background(), c.provider, c.model); got != c.hears {
			t.Fatalf("%s %s: %v", c.provider, c.model, got)
		}
	}
	if key, _ := asked.Load("/api/v1/models"); key != "Bearer or" {
		t.Fatalf("the list was asked with %v", key)
	}
	// a list that cannot be read: not heard
	broken := Config{Keys: map[string]string{"openrouter": "or"}, Origins: map[string]string{"openrouter": server.URL + "/quebrado"}}
	if broken.HearsAudio(context.Background(), "openrouter", "google/gemini-2.5-flash-lite") {
		t.Fatal("a list that failed said it hears")
	}
}

func TestMistralsListSaysItsAudioModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"voxtral-small-latest","capabilities":{"completion_chat":true,"audio":true}},{"id":"mistral-large-latest","capabilities":{"completion_chat":true}},{"id":"sem-capacidades"}]}`)
	}))
	t.Cleanup(server.Close)
	cfg := Config{Keys: map[string]string{"mistral": "mi"}, Origins: map[string]string{"mistral": server.URL}}
	if !cfg.HearsAudio(context.Background(), "mistral", "voxtral-small-latest") || cfg.HearsAudio(context.Background(), "mistral", "mistral-large-latest") || cfg.HearsAudio(context.Background(), "mistral", "sem-capacidades") {
		t.Fatal("mistral")
	}
}

func TestTheLightAudioGoesInOneRequestWithTheTextsAfterIt(t *testing.T) {
	dir := t.TempDir()
	sound := bytes.Repeat([]byte("ogg-opus-"), 50_000)
	path := filepath.Join(dir, "leve.ogg")
	if err := os.WriteFile(path, sound, 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	bodies := []map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bodies = append(bodies, body)
		first := len(bodies) == 1
		mu.Unlock()
		// the JSON mode refused, as some providers do with audio: asked again without it
		if first {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": `{"ok": true}`}}}, "usage": map[string]any{"prompt_tokens": 900, "completion_tokens": 12, "cost": 0.003}})
	}))
	t.Cleanup(server.Close)
	cfg := Config{Keys: map[string]string{"openrouter": "or"}, Origins: map[string]string{"openrouter": server.URL}}
	ask := cfg.MeasuredParts("openrouter", "google/gemini-2.5-flash-lite")
	text, usage, err := ask(context.Background(), []ContentPart{{Audio: &HeardAudio{Path: path, Format: "ogg"}}, {Text: "Ouça."}, {Text: "## Instrução"}}, "Responda em JSON.", AskOptions{})
	if err != nil || text != `{"ok": true}` || usage.Input != 900 || usage.Cost != 0.003 {
		t.Fatalf("%q %+v %v", text, usage, err)
	}
	if len(bodies) != 2 || bodies[0]["response_format"] == nil || bodies[1]["response_format"] != nil || bodies[1]["max_tokens"] != float64(16384) || bodies[1]["temperature"] != 0.7 || bodies[1]["model"] != "google/gemini-2.5-flash-lite" {
		t.Fatalf("bodies %v", bodies)
	}
	messages := bodies[1]["messages"].([]any)
	if system := messages[0].(map[string]any); system["role"] != "system" || system["content"] != "Responda em JSON." {
		t.Fatalf("system %v", system)
	}
	content := messages[1].(map[string]any)["content"].([]any)
	audio := content[0].(map[string]any)
	data, _ := base64.StdEncoding.DecodeString(audio["input_audio"].(map[string]any)["data"].(string))
	if audio["type"] != "input_audio" || audio["input_audio"].(map[string]any)["format"] != "ogg" || !bytes.Equal(data, sound) {
		t.Fatalf("audio part %v", audio["type"])
	}
	if len(content) != 3 || content[1].(map[string]any)["text"] != "Ouça." || content[2].(map[string]any)["text"] != "## Instrução" {
		t.Fatalf("content %v", content[1:])
	}
}

// a part that is neither the audio nor a text (a YouTube link as video) goes as it is
func TestAPartThatIsNotAudioOrTextGoesAsItIs(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": "visto"}}}})
	}))
	t.Cleanup(server.Close)
	cfg := Config{Keys: map[string]string{"openrouter": "or"}, Origins: map[string]string{"openrouter": server.URL}}
	link := map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://www.youtube.com/watch?v=abc&t=1"}}
	if text, usage, err := cfg.MeasuredParts("openrouter", "google/gemini-2.5-flash")(context.Background(), []ContentPart{{Raw: link}, {Text: "Assista."}}, "Escreva.", AskOptions{}); err != nil || text != "visto" || !usage.Estimated {
		t.Fatalf("%q %+v %v", text, usage, err)
	}
	content := body["messages"].([]any)[1].(map[string]any)["content"].([]any)
	if sent, _ := content[0].(map[string]any); sent["type"] != "video_url" || sent["video_url"].(map[string]any)["url"] != "https://www.youtube.com/watch?v=abc&t=1" || content[1].(map[string]any)["text"] != "Assista." {
		t.Fatalf("content %v", content)
	}
}
