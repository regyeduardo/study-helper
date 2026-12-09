package transcribe

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// T207 (FR-084): the transcription by the other engines the app has (src/lib/transcription/index.ts and providers/*: OpenAI, Gemini, a
// model that hears through chat, a service in the OpenAI format), in Go, asked as the app asks them: parts of 300 s (16 kHz mono WAV;
// the packets of the recording as they are for the service in the OpenAI format), the words and the voices each one gives, and the
// blocks made as for DeepInfra. DeepInfra keeps its own way (Run).

//go:embed hearing_prompts.json
var hearingJSON []byte

// hearing are the words the app sends to a model that hears (scripts/hearing-prompts-go.ts): the instruction, what it adds with the
// speeches before, the hint of the terms.
var hearing = func() (out struct{ Speeches, Known, Terms string }) {
	if err := json.Unmarshal(hearingJSON, &out); err != nil || out.Speeches == "" || out.Known == "" || out.Terms == "" {
		panic(fmt.Sprintf("hearing_prompts.json: %v", err))
	}
	return
}()

const (
	enginePartSeconds = 300
	enginePartBytes   = enginePartSeconds * pcmRate * 2
	pcmRate           = 16000
	openAIModel       = "gpt-4o-transcribe-diarize"
	geminiModel       = "gemini-flash-latest"
	contextSpeeches   = 6
	knownSpeakers     = 4
	sampleMinSeconds  = 2.0
	sampleMaxSeconds  = 10.0
	audioAttempts     = 6
	timeoutAttempts   = 3
	// partsAtOnce: the service in the OpenAI format gets the parts at once (sendParts), a few at a time here
	partsAtOnce = 8
)

var speechModelName = regexp.MustCompile(`(?i)whisper|transcri|voxtral|parakeet|canary|speech|asr|\bstt\b`)

// Engine is how a transcription model hears (src/lib/ai/config.ts, engineOf): "gemini", "chat" (a model that is not of speech, through
// chat/completions), "openai", "deepinfra" or "custom" (any other service in the OpenAI format).
type Engine struct {
	Kind, Provider, Model string
}

// EngineOf is the engine of a provider's model.
func EngineOf(provider, model string) Engine {
	kind := "custom"
	switch {
	case provider == "gemini":
		kind = "gemini"
	case !speechModelName.MatchString(model):
		kind = "chat"
	case provider == "openai":
		kind = "openai"
	case provider == "deepinfra":
		kind = "deepinfra"
	}
	return Engine{Kind: kind, Provider: provider, Model: model}
}

// Hears says whether the server hears with the engine: a provider of known address, with the server's key.
func (c Config) Hears(e Engine) error {
	if e.Provider == "" {
		return errors.New("nenhum modelo de transcrição escolhido")
	}
	if e.Provider == "anthropic" {
		return errors.New("anthropic não transcreve áudio")
	}
	if e.Kind == "gemini" {
		if c.Keys["gemini"] == "" {
			return errors.New("falta a chave de gemini no servidor")
		}
		return nil
	}
	return c.Asks(e.Provider)
}

// hearInstruction is gemini.ts, instruction: the speeches before keep the labels of the voices from one part to the next.
func hearInstruction(language string, before []speech) string {
	text := strings.ReplaceAll(hearing.Speeches, " ({idioma})", "")
	if language != "" {
		text = strings.ReplaceAll(hearing.Speeches, "{idioma}", language)
	}
	if len(before) == 0 {
		return text
	}
	lines := make([]string, len(before))
	for i, said := range before {
		lines[i] = said.speaker + ": " + said.text
	}
	return text + strings.Replace(hearing.Known, "{falante}: {texto}", strings.Join(lines, "\n"), 1)
}

// termsHint is the person's terms as a hint to the model (types.ts, termsHint).
func termsHint(terms string) string {
	list := []string{}
	for _, term := range strings.FieldsFunc(terms, func(r rune) bool { return r == '\n' || r == ',' || r == ';' }) {
		if term = strings.TrimSpace(term); term != "" {
			list = append(list, term)
		}
	}
	if len(list) == 0 {
		return ""
	}
	return strings.Replace(hearing.Terms, "{termos}", strings.Join(list, ", "), 1)
}

// withTerms: the terms go as "prompt", never to Whisper (types.ts, withTerms).
func withTerms(fields [][2]string, model, terms string) [][2]string {
	if hint := termsHint(terms); hint != "" && !strings.Contains(strings.ToLower(model), "whisper") {
		return append(fields, [2]string{"prompt", hint})
	}
	return fields
}

// speech is one speech a model that hears gives back.
type speech struct {
	speaker, text string
	start, end    float64
}

// speechesIn reads the speeches of an answer (gemini.ts, speechesIn).
func speechesIn(raw, who string) ([]speech, error) {
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, fmt.Errorf("%s devolveu uma transcrição que não deu para ler. Tente de novo.", who)
	}
	answer, _ := parsed.(map[string]any)
	out := []speech{}
	for _, row := range rowsOf(answer["falas"]) {
		text, _ := row["texto"].(string)
		start, ok := number(row["inicio"])
		if text = strings.TrimSpace(text); text == "" || !ok {
			continue
		}
		end, hasEnd := number(row["fim"])
		if !hasEnd || end <= start {
			end = start
		}
		speaker := ""
		if row["falante"] != nil {
			speaker = fmt.Sprint(row["falante"])
		}
		out = append(out, speech{speaker: speaker, text: text, start: start, end: end})
	}
	return out, nil
}

var fencedJSON = regexp.MustCompile("```(?:json)?\\s*([\\s\\S]*?)```")

// jsonPart is the JSON inside a chat answer (chat.ts, jsonPart).
func jsonPart(raw string) string {
	text := raw
	if found := fencedJSON.FindStringSubmatch(raw); found != nil {
		text = found[1]
	}
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start >= 0 && end > start {
		return text[start : end+1]
	}
	return text
}

// clip is a stretch of the 16 kHz mono audio (the bytes [from, to) of the raw samples), sent as a WAV (audio.ts, encodeWav and wavClip).
type clip struct {
	path     string
	from, to int64
}

func (c clip) size() int64 { return c.to - c.from }

func (c clip) open() (io.ReadCloser, error) {
	file, err := os.Open(c.path)
	if err != nil {
		return nil, err
	}
	n := uint32(c.size())
	header := make([]byte, 44)
	copy(header[0:], "RIFF")
	binary.LittleEndian.PutUint32(header[4:], 36+n)
	copy(header[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(header[16:], 16)
	binary.LittleEndian.PutUint16(header[20:], 1)
	binary.LittleEndian.PutUint16(header[22:], 1)
	binary.LittleEndian.PutUint32(header[24:], pcmRate)
	binary.LittleEndian.PutUint32(header[28:], pcmRate*2)
	binary.LittleEndian.PutUint16(header[32:], 2)
	binary.LittleEndian.PutUint16(header[34:], 16)
	copy(header[36:], "data")
	binary.LittleEndian.PutUint32(header[40:], n)
	return struct {
		io.Reader
		io.Closer
	}{io.MultiReader(strings.NewReader(string(header)), io.NewSectionReader(file, c.from, c.size())), file}, nil
}

// within is the stretch [from, to) seconds of the clip.
func (c clip) within(from, to float64) clip {
	at := func(seconds float64) int64 { return min(c.to, max(c.from, c.from+int64(seconds*pcmRate)*2)) }
	return clip{path: c.path, from: at(from), to: at(to)}
}

// pcmParts decodes the audio to 16 kHz mono samples on disk and cuts it in parts of 300 s (the mix of the two channels, as mixedDown).
func pcmParts(ctx context.Context, ffmpeg, media, dir string) ([]clip, float64, error) {
	path := filepath.Join(dir, "audio.pcm")
	if out, err := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-loglevel", "error", "-threads", "1", "-y", "-i", media, "-map", "0:a:0", "-ac", "1", "-ar", strconv.Itoa(pcmRate), "-f", "s16le", path).CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, fmt.Errorf("o áudio não foi lido: %v %s", err, strings.TrimSpace(string(out)))
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	size := info.Size() &^ 1
	if size == 0 {
		return nil, 0, errors.New("a gravação não tem áudio")
	}
	parts := []clip{}
	for from := int64(0); from < size; from += enginePartBytes {
		parts = append(parts, clip{path: path, from: from, to: min(size, from+enginePartBytes)})
	}
	return parts, float64(size) / (pcmRate * 2), nil
}

// base64Body is a JSON request with the audio as base64 in the middle, read from disk while it goes.
func base64Body(before string, audio func() (io.ReadCloser, error), after string) func() (io.Reader, string) {
	return func() (io.Reader, string) {
		reader, writer := io.Pipe()
		go func() {
			writer.CloseWithError(func() error {
				if _, err := io.WriteString(writer, before); err != nil {
					return err
				}
				source, err := audio()
				if err != nil {
					return err
				}
				defer source.Close()
				encoder := base64.NewEncoder(base64.StdEncoding, writer)
				if _, err := io.Copy(encoder, source); err != nil {
					return err
				}
				if err := encoder.Close(); err != nil {
					return err
				}
				_, err = io.WriteString(writer, after)
				return err
			}())
		}()
		return reader, "application/json"
	}
}

// formWith is a multipart form: the fields, then the audio under `name`.
func formWith(fields [][2]string, name string, audio func() (io.ReadCloser, error)) func() (io.Reader, string) {
	return func() (io.Reader, string) {
		reader, writer := io.Pipe()
		form := multipart.NewWriter(writer)
		go func() {
			writer.CloseWithError(func() error {
				for _, field := range fields {
					if err := form.WriteField(field[0], field[1]); err != nil {
						return err
					}
				}
				part, err := form.CreateFormFile("file", name)
				if err != nil {
					return err
				}
				source, err := audio()
				if err != nil {
					return err
				}
				defer source.Close()
				if _, err := io.Copy(part, source); err != nil {
					return err
				}
				return form.Close()
			}())
		}()
		return reader, form.FormDataContentType()
	}
}

func openFile(path string) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return os.Open(path) }
}

// audioWords are how a request of audio fails, in the app's words (transcription.controller.ts).
type audioWords struct {
	noAnswer string
	// timedOut is said after 3 tries without an answer in time
	timedOut string
	server   func(status int) string
	badKey   string
	refused  func(status int) string
	// once: asked a single time (the Gemini); else up to 6, again on 429 and 5xx
	once bool
}

// audioWait is how long a try waits: 60 s plus 30 s a minute of audio (the tests make it short).
var audioWait = func(seconds float64) time.Duration { return audioLimit(seconds, 30) }

// serviceWords are postAudioController's, for a service named "A OpenAI" / "da OpenAI".
func serviceWords(the, of string) audioWords {
	return audioWords{
		noAnswer: the + " não respondeu depois de " + strconv.Itoa(audioAttempts) + " tentativas. Confira a internet e tente de novo.",
		timedOut: the + " não respondeu depois de " + strconv.Itoa(timeoutAttempts) + " tentativas. Tente de novo.",
		server: func(status int) string {
			return fmt.Sprintf("%s está com erro no servidor (%d). Tente de novo em alguns minutos.", the, status)
		},
		badKey:  "A chave " + of + " foi recusada.",
		refused: func(status int) string { return fmt.Sprintf("%s recusou o áudio (%d).", the, status) },
	}
}

// sendAudio sends a request with audio, as the app's controllers do: each try waits 60 s plus 30 s a minute of audio; 429 and 5xx are
// tried again after 2, 4, 8... s (or what Retry-After says).
func (c Config) sendAudio(ctx context.Context, url string, header map[string]string, seconds float64, body func() (io.Reader, string), words audioWords) ([]byte, error) {
	attempts := audioAttempts
	if words.once {
		attempts = 1
	}
	timeouts := 0
	for attempt := 0; ; attempt++ {
		last := attempt == attempts-1
		pause := time.Duration(2<<attempt) * time.Second
		tryCtx, cancel := context.WithTimeout(ctx, audioWait(seconds))
		reader, kind := body()
		request, err := http.NewRequestWithContext(tryCtx, http.MethodPost, url, reader)
		if err != nil {
			cancel()
			return nil, err
		}
		request.Header.Set("Content-Type", kind)
		for key, value := range header {
			request.Header.Set(key, value)
		}
		response, err := c.HTTP.Do(request)
		var out []byte
		if err == nil {
			out, err = io.ReadAll(io.LimitReader(response.Body, 32<<20))
			response.Body.Close()
		}
		late := tryCtx.Err() != nil
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		switch {
		case err != nil:
			if late {
				timeouts++
			}
			if timeouts >= timeoutAttempts {
				return nil, errors.New(words.timedOut)
			}
			if last {
				return nil, errors.New(words.noAnswer)
			}
		case (response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500) && !last:
			if wait, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && wait > 0 {
				pause = time.Duration(wait) * time.Second
			}
		case response.StatusCode >= 500:
			return nil, errors.New(words.server(response.StatusCode))
		case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
			return nil, errors.New(words.badKey)
		case response.StatusCode >= 300:
			return nil, errors.New(words.refused(response.StatusCode))
		default:
			return out, nil
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// audioURL is where a service in the OpenAI format transcribes (its base + /audio/transcriptions).
func (c Config) audioURL(provider string) string {
	return c.origin(provider) + strings.TrimSuffix(chatPaths[provider], "/chat/completions") + "/audio/transcriptions"
}

func bearer(key string) map[string]string { return map[string]string{"Authorization": "Bearer " + key} }

// hearOpenAI: OpenAI, part by part (openai.ts); the model that separates who speaks gets, from the second part on, a sample of each
// voice it already named.
func (c Config) hearOpenAI(ctx context.Context, e Engine, parts []clip) ([]Word, []Turn, error) {
	model := e.Model
	if model == "" {
		model = openAIModel
	}
	diarize := strings.Contains(model, "diarize")
	words, turns := []Word{}, []Turn{}
	type sample struct{ name, data string }
	known := []sample{}
	for k, part := range parts {
		c.Progress("Transcrevendo pela OpenAI", k, len(parts))
		fields := [][2]string{{"model", model}}
		if c.Language != "" {
			fields = append(fields, [2]string{"language", c.Language})
		}
		if diarize {
			fields = append(fields, [2]string{"response_format", "diarized_json"}, [2]string{"chunking_strategy", "auto"})
			for _, voice := range known {
				fields = append(fields, [2]string{"known_speaker_names[]", voice.name}, [2]string{"known_speaker_references[]", voice.data})
			}
		} else {
			fields = withTerms(fields, model, c.Terms)
			if strings.Contains(model, "whisper") {
				fields = append(fields, [2]string{"temperature", "0"}, [2]string{"response_format", "verbose_json"}, [2]string{"timestamp_granularities[]", "segment"}, [2]string{"timestamp_granularities[]", "word"})
			}
		}
		raw, err := c.sendAudio(ctx, c.audioURL("openai"), bearer(c.Keys["openai"]), enginePartSeconds, formWith(fields, "trecho.wav", part.open), serviceWords("A OpenAI", "da OpenAI"))
		if err != nil {
			return nil, nil, err
		}
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		offset := float64(k * enginePartSeconds)
		words = append(words, timedWords(body, offset)...)
		if !diarize {
			if c.OnPartial != nil && len(words) > 0 {
				blocks := BlocksFromWords(words, nil, nil)
				c.emitPartial("transcribing", blocks, speakerMap(SpeakersOf(blocks, c.Recorder)), k+1, len(parts))
			}
			continue
		}
		heard := turnsOf(rowsOf(body["segments"]), 0)
		for _, turn := range heard {
			turns = append(turns, Turn{Start: turn.Start + offset, End: turn.End + offset, Speaker: turn.Speaker})
		}
		if c.OnPartial != nil && len(words) > 0 {
			blocks := BlocksFromWords(words, turns, nil)
			c.emitPartial("transcribing", blocks, speakerMap(SpeakersOf(blocks, c.Recorder)), k+1, len(parts))
		}
		if k == len(parts)-1 {
			continue
		}
		// voiceSamples: each voice not known yet (up to 4), by its longest stretch when it has 2 s, cut to 10 s
		tried := map[string]bool{}
		for _, voice := range known {
			tried[voice.name] = true
		}
		for _, turn := range heard {
			name := turn.Speaker
			if tried[name] || len(known) >= knownSpeakers {
				continue
			}
			tried[name] = true
			longest := turn
			for _, other := range heard {
				if other.Speaker == name && other.End-other.Start > longest.End-longest.Start {
					longest = other
				}
			}
			if longest.End-longest.Start < sampleMinSeconds {
				continue
			}
			audio, err := part.within(longest.Start, min(longest.End, longest.Start+sampleMaxSeconds)).open()
			if err != nil {
				return nil, nil, err
			}
			wav, err := io.ReadAll(audio)
			audio.Close()
			if err != nil {
				return nil, nil, err
			}
			known = append(known, sample{name: name, data: "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav)})
		}
	}
	return words, turns, nil
}

// hearSpeeches: the Gemini and a model that hears through chat, part by part, each told the last speeches of the one before so the same
// voice keeps its label (gemini.ts, chat.ts).
func (c Config) hearSpeeches(ctx context.Context, e Engine, parts []clip) ([]Word, []Turn, error) {
	words, turns := []Word{}, []Turn{}
	before := []speech{}
	for k, part := range parts {
		if part.size() == 0 {
			continue
		}
		instruction := hearInstruction(c.Language, before)
		var raw []byte
		var err error
		var speeches []speech
		if e.Kind == "gemini" {
			c.Progress("Transcrevendo pelo Gemini", k, len(parts))
			raw, err = c.geminiHears(ctx, e.Model, part, instruction)
			if err == nil {
				speeches, err = speechesIn(string(raw), "O Gemini")
			}
		} else {
			c.Progress("Transcrevendo com "+e.Model, k, len(parts))
			raw, err = c.chatHears(ctx, e, part, instruction)
			if err == nil {
				speeches, err = speechesIn(jsonPart(string(raw)), "O modelo "+e.Model)
			}
		}
		if err != nil {
			return nil, nil, err
		}
		offset := float64(k * enginePartSeconds)
		for _, said := range speeches {
			words = append(words, Word{Start: said.start + offset, End: said.end + offset, Text: said.text})
			if said.speaker != "" {
				turns = append(turns, Turn{Start: said.start + offset, End: said.end + offset, Speaker: said.speaker})
			}
		}
		if len(speeches) > 0 {
			before = speeches[max(0, len(speeches)-contextSpeeches):]
		}
		if c.OnPartial != nil && len(words) > 0 {
			blocks := BlocksFromWords(words, turns, nil)
			c.emitPartial("transcribing", blocks, speakerMap(SpeakersOf(blocks, c.Recorder)), k+1, len(parts))
		}
	}
	return words, turns, nil
}

// geminiHears: the part to the Gemini's own address (geminiAudioController), its answer's text.
func (c Config) geminiHears(ctx context.Context, model string, part clip, instruction string) ([]byte, error) {
	if model == "" {
		model = geminiModel
	}
	text, _ := json.Marshal(instruction)
	words := audioWords{
		once:     true,
		noAnswer: "O Gemini não respondeu.",
		server:   func(status int) string { return fmt.Sprintf("O Gemini recusou o áudio (%d).", status) },
		badKey:   "A chave do Gemini foi recusada.",
		refused: func(status int) string {
			switch status {
			case http.StatusBadRequest:
				return "A chave do Gemini foi recusada."
			case http.StatusTooManyRequests:
				return "O Gemini pediu pra esperar: a cota desta chave acabou por agora."
			}
			return fmt.Sprintf("O Gemini recusou o áudio (%d).", status)
		},
	}
	raw, err := c.sendAudio(ctx, c.origin("gemini")+"/v1beta/models/"+model+":generateContent", map[string]string{"X-Goog-Api-Key": c.Keys["gemini"]}, enginePartSeconds,
		base64Body(`{"contents":[{"parts":[{"inline_data":{"mime_type":"audio/wav","data":"`, part.open, `"}},{"text":`+string(text)+`}]}],"generationConfig":{"responseMimeType":"application/json","temperature":0}}`), words)
	if err != nil {
		return nil, err
	}
	var body struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	_ = json.Unmarshal(raw, &body)
	out := ""
	if len(body.Candidates) > 0 {
		for _, piece := range body.Candidates[0].Content.Parts {
			out += piece.Text
		}
	}
	return []byte(out), nil
}

// chatHears: the part to a model that hears through chat/completions (chatAudioController); OpenRouter's does not think.
func (c Config) chatHears(ctx context.Context, e Engine, part clip, instruction string) ([]byte, error) {
	model, _ := json.Marshal(e.Model)
	text, _ := json.Marshal(instruction)
	reasoning := ""
	if e.Provider == "openrouter" {
		reasoning = `"reasoning":{"enabled":false},`
	}
	raw, err := c.sendAudio(ctx, c.origin(e.Provider)+chatPaths[e.Provider], bearer(c.Keys[e.Provider]), enginePartSeconds,
		base64Body(`{"model":`+string(model)+`,"temperature":0,`+reasoning+`"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"`, part.open, `","format":"wav"}},{"type":"text","text":`+string(text)+`}]}]}`),
		audioWords{
			noAnswer: fmt.Sprintf("O modelo %s não respondeu depois de %d tentativas. Confira a internet e tente de novo.", e.Model, audioAttempts),
			timedOut: fmt.Sprintf("O modelo %s não respondeu depois de %d tentativas. Tente de novo.", e.Model, timeoutAttempts),
			server:   func(status int) string { return fmt.Sprintf("O modelo %s recusou o áudio (%d).", e.Model, status) },
			badKey:   "A chave do provedor de " + e.Model + " foi recusada.",
			refused:  func(status int) string { return fmt.Sprintf("O modelo %s recusou o áudio (%d).", e.Model, status) },
		})
	if err != nil {
		return nil, err
	}
	var body struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	_ = json.Unmarshal(raw, &body)
	if len(body.Choices) == 0 {
		return []byte{}, nil
	}
	return []byte(body.Choices[0].Message.Content), nil
}

// hearService: a service in the OpenAI format (custom.ts), every part at once, with the packets of the recording as they are; the
// voices from whichever list the service gives.
func (c Config) hearService(ctx context.Context, e Engine, cut Cutting) ([]Word, []Turn, error) {
	type heard struct {
		words []Word
		turns []Turn
		err   error
	}
	label := "Transcrevendo pelo provedor personalizado"
	out := make([]heard, len(cut.Parts))
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	room := make(chan struct{}, partsAtOnce)
	c.Progress(label, 0, len(cut.Parts))
	for k, part := range cut.Parts {
		wg.Add(1)
		go func(k int, part Part) {
			defer wg.Done()
			room <- struct{}{}
			defer func() { <-room }()
			fields := [][2]string{{"model", e.Model}}
			if c.Language != "" {
				fields = append(fields, [2]string{"language", c.Language})
			}
			fields = withTerms(append(fields, [2]string{"response_format", "verbose_json"}), e.Model, c.Terms)
			raw, err := c.sendAudio(ctx, c.audioURL(e.Provider), bearer(c.Keys[e.Provider]), part.End-part.Start, formWith(fields, "trecho."+cut.Format, openFile(part.Path)), serviceWords("O provedor personalizado", "do provedor personalizado"))
			if err != nil {
				out[k].err = err
				return
			}
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			out[k].words = timedWords(body, part.Start)
			for _, list := range []string{"speaker_segments", "segments", "words"} {
				if found := turnsOf(rowsOf(body[list]), part.Start); len(found) > 0 {
					out[k].turns = found
					break
				}
			}
			mu.Lock()
			done++
			c.Progress(label, done, len(cut.Parts))
			if c.OnPartial != nil {
				accW, accT := []Word{}, []Turn{}
				for _, item := range out {
					if item.err == nil && len(item.words) > 0 {
						accW = append(accW, item.words...)
						accT = append(accT, item.turns...)
					}
				}
				if len(accW) > 0 {
					blocks := BlocksFromWords(accW, accT, nil)
					c.emitPartial("transcribing", blocks, speakerMap(SpeakersOf(blocks, c.Recorder)), done, len(cut.Parts))
				}
			}
			mu.Unlock()
		}(k, part)
	}
	wg.Wait()
	words, turns := []Word{}, []Turn{}
	for _, part := range out {
		if part.err != nil {
			return nil, nil, part.err
		}
		words, turns = append(words, part.words...), append(turns, part.turns...)
	}
	return words, turns, nil
}

// RunEngine transcribes the recording at `media` by an engine other than DeepInfra's, as transcribeWithProvider does: the audio
// prepared, the parts heard, the words kept where a voice speaks and the blocks made by who speaks (and by the side, with the volumes).
func RunEngine(ctx context.Context, cfg Config, e Engine, media string, volumes *Volumes, workdir string) (Result, error) {
	cfg = cfg.withDefaults()
	if err := cfg.Hears(e); err != nil {
		return Result{}, err
	}
	stages := []Stage{}
	since := func(name string, started time.Time) {
		stages = append(stages, Stage{Name: name, MS: time.Since(started).Milliseconds()})
	}
	cfg.Progress("Preparando o áudio", 0, 0)
	started := time.Now()
	var hear func() ([]Word, []Turn, error)
	duration := 0.0
	if e.Kind == "custom" {
		cut, err := Cut(ctx, cfg.FFmpeg, media, workdir, enginePartSeconds)
		if err != nil {
			return Result{}, err
		}
		duration = cut.Duration
		hear = func() ([]Word, []Turn, error) { return cfg.hearService(ctx, e, cut) }
	} else {
		parts, seconds, err := pcmParts(ctx, cfg.FFmpeg, media, workdir)
		if err != nil {
			return Result{}, err
		}
		duration = seconds
		hear = func() ([]Word, []Turn, error) {
			if e.Kind == "openai" {
				return cfg.hearOpenAI(ctx, e, parts)
			}
			return cfg.hearSpeeches(ctx, e, parts)
		}
	}
	since("Preparar o áudio", started)
	started = time.Now()
	words, turns, err := hear()
	if err != nil {
		return Result{}, err
	}
	since("Enviar e transcrever", started)
	warning := ""
	if len(turns) == 0 {
		warning = noSpeakers
	}
	blocks := BlocksFromWords(WordsInSpeech(words, turns), turns, volumes)
	speakers := SpeakersOf(blocks, cfg.Recorder)
	return Result{Blocks: blocks, Speakers: speakers, Text: strings.TrimSpace(TranscriptText(blocks, speakers)), Warning: warning, Duration: duration, Stages: stages}, nil
}
