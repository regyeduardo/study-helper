package transcribe

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// T207 ("a mídia direto à IA"): the light audio of a recording sent to the writer in ONE request (src/lib/generation/from-media.ts,
// mediaParts), and whether the writer hears it, by the provider's own list of models (src/stores/jobs.ts, hearsAudio). The media is read
// from disk by ffmpeg and the audio streamed into the request as base64: never whole in memory.

// HeardAudio is the light audio of a media, on disk, and how `input_audio` names it ("ogg", "mp3").
type HeardAudio struct {
	Path, Format string
	Bytes        int64
}

// mp3Rate is the MP3 the providers other than OpenRouter get (MP3_KBPS, mono, 16 kHz).
const mp3Rate = "24k"

// LightAudio is the audio of `media` a writer hears: for OpenRouter the Opus track of a WebM remuxed to Ogg without re-encoding (as the
// app's opusOgg: nothing else is remuxed); for the others a mono 16 kHz MP3 at 24 kb/s, decoded from any sound (OpenAI-style providers
// take only mp3 or wav as input_audio and refuse Ogg with a 422). Nil when there is no such sound or it is over `limit` bytes (the app's
// null: "longa demais ou sem áudio"); an error only when the work was cancelled.
func LightAudio(ctx context.Context, ffmpeg, media, dir, provider string, limit int64) (*HeardAudio, error) {
	codec, container := soundOf(ctx, ffmpeg, media)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if codec == "" {
		return nil, nil
	}
	audio := &HeardAudio{Format: "mp3", Path: filepath.Join(dir, "leve.mp3")}
	// only the sound: no picture, no names of the file
	args := []string{"-nostdin", "-loglevel", "error", "-threads", "1", "-y", "-i", media, "-map", "0:a:0", "-vn", "-sn", "-dn", "-map_metadata", "-1"}
	if provider == "openrouter" {
		if codec != "opus" || !strings.Contains(container, "webm") {
			return nil, nil
		}
		audio.Format, audio.Path = "ogg", filepath.Join(dir, "leve.ogg")
		args = append(args, "-c:a", "copy", "-f", "ogg")
	} else {
		// frames from the first byte, as lamejs writes them: no ID3 tag, no Xing frame
		args = append(args, "-ac", "1", "-ar", "16000", "-c:a", "libmp3lame", "-b:a", mp3Rate, "-id3v2_version", "0", "-write_xing", "0", "-f", "mp3")
	}
	// ffmpeg stops once the audio is over the limit: a long media is not read to the end for nothing
	args = append(args, "-fs", strconv.FormatInt(limit+1, 10), audio.Path)
	if err := exec.CommandContext(ctx, ffmpeg, args...).Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, nil
	}
	info, err := os.Stat(audio.Path)
	if err != nil || info.Size() == 0 || info.Size() > limit {
		return nil, nil
	}
	audio.Bytes = info.Size()
	return audio, nil
}

// soundOf is the codec of the first audio track of a media and its container (by ffprobe, next to ffmpeg); "" when it has no sound.
func soundOf(ctx context.Context, ffmpeg, media string) (codec, container string) {
	ffprobe := "ffprobe"
	if dir := filepath.Dir(ffmpeg); dir != "." {
		ffprobe = filepath.Join(dir, "ffprobe")
	}
	out, err := exec.CommandContext(ctx, ffprobe, "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=codec_name:format=format_name", "-of", "default=noprint_wrappers=1", media).Output()
	if err != nil {
		return "", ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "codec_name":
			codec = value
		case "format_name":
			container = value
		}
	}
	return codec, container
}

// catalogPaths: where each provider lists its models, after its origin, for the providers whose list says the media of a model
// (src/controllers/models.controller.ts). The others (OpenAI, Gemini, Groq, Together, Personalizado) say nothing: never heard.
var catalogPaths = map[string]string{
	"openrouter": "/api/v1/models", "vercel": "/v1/models", "deepinfra": "/models/list", "deepseek": "/models", "xai": "/v1/language-models", "mistral": "/v1/models",
}

// catalogTimeout is how long a list is waited for (TIMEOUT_MS).
const catalogTimeout = 25 * time.Second

// HearsAudio says whether the provider's list of models says the model hears audio (the app's mediaOfModel(...).audio === true: unknown
// is not enough). A list that cannot be read says no.
func (c Config) HearsAudio(ctx context.Context, provider, model string) bool {
	if c.Catalog != nil {
		capInfo := c.Catalog.Lookup(ctx, provider, model)
		if capInfo.SupportsAudio != nil {
			return *capInfo.SupportsAudio
		}
	}
	path, ok := catalogPaths[provider]
	if !ok {
		return false
	}
	c = c.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin(provider)+path, nil)
	if err != nil {
		return false
	}
	if key := c.Keys[provider]; key != "" {
		request.Header.Set("Authorization", "Bearer "+key)
	}
	response, err := c.HTTP.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return false
	}
	hears, _ := catalogHears(provider, model, io.LimitReader(response.Body, 64<<20))
	return hears
}

// modalities is a list of what a model takes ("text", "audio"...); nil when the list does not say.
type modalities []string

// UnmarshalJSON takes a list of texts; anything else is a list that does not say (one odd row never spoils the whole list).
func (m *modalities) UnmarshalJSON(raw []byte) error {
	var list []any
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	out := modalities{}
	for _, item := range list {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	*m = out
	return nil
}

func (m modalities) has(value string) bool {
	for _, item := range m {
		if item == value {
			return true
		}
	}
	return false
}

// catalogHears reads a provider's list as the app's readers do and says what it says of the model's audio.
func catalogHears(provider, model string, body io.Reader) (bool, error) {
	decoder := json.NewDecoder(body)
	switch provider {
	case "openrouter":
		var list struct {
			Data []struct {
				ID           string `json:"id"`
				Architecture struct {
					Input *modalities `json:"input_modalities"`
				} `json:"architecture"`
			} `json:"data"`
		}
		if err := decoder.Decode(&list); err != nil {
			return false, err
		}
		for _, row := range list.Data {
			if row.ID == model {
				return row.Architecture.Input != nil && row.Architecture.Input.has("audio"), nil
			}
		}
	case "vercel":
		var list struct {
			Data []struct {
				ID         string `json:"id"`
				Modalities struct {
					Input *modalities `json:"input"`
				} `json:"modalities"`
			} `json:"data"`
		}
		if err := decoder.Decode(&list); err != nil {
			return false, err
		}
		for _, row := range list.Data {
			if row.ID == model {
				return row.Modalities.Input != nil && row.Modalities.Input.has("audio"), nil
			}
		}
	case "deepinfra":
		var list []struct {
			Name string     `json:"model_name"`
			Type string     `json:"type"`
			Tags modalities `json:"tags"`
		}
		if err := decoder.Decode(&list); err != nil {
			return false, err
		}
		for _, row := range list {
			if row.Name == model {
				return strings.Contains(row.Type, "speech-recognition") || row.Tags.has("input-audio"), nil
			}
		}
	case "deepseek", "xai":
		var list struct {
			Data   []json.RawMessage `json:"data"`
			Models []json.RawMessage `json:"models"`
		}
		if err := decoder.Decode(&list); err != nil {
			return false, err
		}
		rows := list.Data
		if provider == "xai" && list.Models != nil {
			rows = list.Models
		}
		for _, raw := range rows {
			var row struct {
				ID    string      `json:"id"`
				Input *modalities `json:"input_modalities"`
			}
			if json.Unmarshal(raw, &row) == nil && row.ID == model {
				return row.Input != nil && row.Input.has("audio"), nil
			}
		}
	case "mistral":
		var list struct {
			Data []struct {
				ID           string `json:"id"`
				Capabilities *struct {
					Audio              bool `json:"audio"`
					AudioTranscription bool `json:"audio_transcription"`
				} `json:"capabilities"`
			} `json:"data"`
		}
		if err := decoder.Decode(&list); err != nil {
			return false, err
		}
		for _, row := range list.Data {
			if row.ID == model {
				return row.Capabilities != nil && (row.Capabilities.Audio || row.Capabilities.AudioTranscription), nil
			}
		}
	}
	return false, nil
}

// ContentPart is one part of what the writer gets: a text, the light audio (sent as input_audio), or any other part of the request,
// sent as it is (a YouTube link as video_url).
type ContentPart struct {
	Text  string
	Audio *HeardAudio
	Raw   map[string]any
}

// heardLimit is how long one request with the audio is waited for (the writer hears up to an hour of it before answering).
const heardLimit = 10 * time.Minute

// MeasuredParts is Measured with the parts in the user's turn (the app's openAiChat with a list as content): the same temperature, JSON
// mode and asking again without it, then without the limit of tokens, when the provider refuses (400, 422). The audio is read from disk
// as the request goes. The tokens a provider does not say are estimated by the instruction alone, as the app does with parts.
func (c Config) MeasuredParts(provider, model string) func(ctx context.Context, parts []ContentPart, system string, o AskOptions) (string, Usage, error) {
	c = c.withDefaults()
	return func(ctx context.Context, parts []ContentPart, system string, o AskOptions) (string, Usage, error) {
		if err := c.Asks(provider); err != nil {
			return "", Usage{}, err
		}
		temperature := defaultTemperature
		if o.Temperature != nil {
			temperature = *o.Temperature
		}
		maxTokens := o.MaxTokens
		if maxTokens <= 0 {
			maxTokens = defaultMaxTokens
		}
		if provider == "gemini" && watches(parts) {
			return c.watchGemini(ctx, model, parts, system, temperature, maxTokens)
		}
		options := map[string]any{"max_tokens": maxTokens}
		if strings.Contains(strings.ToLower(system), "json") && provider != "deepseek" {
			options["response_format"] = map[string]string{"type": "json_object"}
		}
		for {
			rest := map[string]any{"temperature": temperature}
			for key, value := range options {
				rest[key] = value
			}
			for key, value := range o.Extra {
				if value == nil {
					delete(rest, key)
				} else {
					rest[key] = value
				}
			}
			body, err := partsBody(model, system, parts, rest)
			if err != nil {
				return "", Usage{}, err
			}
			raw, err := c.post(ctx, c.origin(provider)+chatPaths[provider], c.Keys[provider], "application/json", heardLimit, body, "a IA")
			var refused *Refused
			if errors.As(err, &refused) && (refused.Status == http.StatusBadRequest || refused.Status == http.StatusUnprocessableEntity) {
				if _, ok := options["response_format"]; ok {
					delete(options, "response_format")
					continue
				}
				if _, ok := options["max_tokens"]; ok {
					delete(options, "max_tokens")
					continue
				}
			}
			if err != nil {
				return "", Usage{}, err
			}
			text, usage, err := answerWithUsage(raw)
			if err != nil {
				return "", Usage{}, err
			}
			if usage.Input == 0 && usage.Output == 0 {
				usage.Input = int(math.Round(float64(len([]rune(system))) / 4))
				usage.Output = int(math.Round(float64(len([]rune(text))) / 4))
				usage.Estimated = true
			}
			return text, usage, nil
		}
	}
}

// partsBody streams the request: the JSON around the parts, each audio as base64 while it is read from disk.
func partsBody(model, system string, parts []ContentPart, rest map[string]any) (func() (io.Reader, string), error) {
	head, err := json.Marshal(map[string]any{"model": model})
	if err != nil {
		return nil, err
	}
	instruction, _ := json.Marshal(system)
	tail, err := json.Marshal(rest)
	if err != nil {
		return nil, err
	}
	texts := make([][]byte, len(parts))
	for k, part := range parts {
		switch {
		case part.Audio != nil:
			continue
		case part.Raw != nil:
			texts[k], err = json.Marshal(part.Raw)
		default:
			texts[k], err = json.Marshal(map[string]string{"type": "text", "text": part.Text})
		}
		if err != nil {
			return nil, err
		}
	}
	return func() (io.Reader, string) {
		reader, writer := io.Pipe()
		go func() {
			err := func() error {
				// {"model":…,"messages":[{"role":"system","content":…},{"role":"user","content":[…]}],"temperature":…}
				if _, err := fmt.Fprintf(writer, `%s,"messages":[{"role":"system","content":%s},{"role":"user","content":[`, head[:len(head)-1], instruction); err != nil {
					return err
				}
				for k, part := range parts {
					if k > 0 {
						if _, err := io.WriteString(writer, ","); err != nil {
							return err
						}
					}
					if part.Audio == nil {
						if _, err := writer.Write(texts[k]); err != nil {
							return err
						}
						continue
					}
					if err := audioPart(writer, part.Audio); err != nil {
						return err
					}
				}
				end := "]}]"
				if len(tail) > 2 {
					end += "," + string(tail[1:])
				} else {
					end += "}"
				}
				_, err := io.WriteString(writer, end)
				return err
			}()
			writer.CloseWithError(err)
		}()
		return reader, "application/json"
	}, nil
}

func audioPart(writer io.Writer, audio *HeardAudio) error {
	format, _ := json.Marshal(audio.Format)
	if _, err := io.WriteString(writer, `{"type":"input_audio","input_audio":{"data":"`); err != nil {
		return err
	}
	file, err := os.Open(audio.Path)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := base64.NewEncoder(base64.StdEncoding, writer)
	if _, err := io.Copy(encoder, file); err != nil {
		return err
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	_, err = fmt.Fprintf(writer, `","format":%s}}`, format)
	return err
}
