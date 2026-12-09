package transcribe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
)

// Config is how a transcription is made in the server. The zero values are the decisions of research R28 and R29.
type Config struct {
	FFmpeg string
	// Keys are the server's keys ("deepinfra", "openrouter"); Origins replace the providers' addresses (tests).
	Keys    map[string]string
	Origins map[string]string
	HTTP    *http.Client
	// Language of the recording ("pt"), the person's terms (they go to the listener as context, never to Whisper), who recorded.
	Language string
	Terms    string
	Recorder string
	// TimesModel gives the time of each word (DeepInfra, /audio/transcriptions); Listener writes the text of each part (OpenRouter,
	// chat/completions with input_audio); "-" for none.
	TimesModel string
	Listener   string
	// PartSeconds is the length of each part (180: 3 min, R28).
	PartSeconds int
	// LateMin is the floor of the late-part rule: a part still unanswered after max(2 x the median of the answered ones, LateMin) is
	// asked again, and the first answer wins (T200; 20 s).
	LateMin time.Duration
	// The listener has, after Whisper answered its part, max(TextGraceMin, PartSeconds x TextGracePerSecond) (T198: 30 s, 0.45).
	TextGraceMin       time.Duration
	TextGracePerSecond float64
	// Retries is how many times a request that failed (5xx, 429, network) is tried (single-layer default: 3).
	Retries int
	// Catalog caches model capabilities and pricing in memory (30m TTL).
	Catalog *ai.ModelCatalogCache
	// OnUsage, when set, receives every completed call's real Usage for metrics/ai_usage recording.
	OnUsage func(Usage)
	// Progress says the stage and, when counted, how many of how many parts.
	Progress func(stage string, done, total int)
	// Heard, when set, gets the transcription as soon as the text of every part is known, before the voices are split (nobody known
	// yet): the screen is read meanwhile (T208, R33).
	Heard func(rec Recording)
	// OnPartial, when set, receives chronologically sorted partial transcript blocks as audio parts complete (Spec 010 US1).
	OnPartial func(phase string, blocks []Block, speakers map[string]Speaker, doneParts, totalParts int)
}

// Stage is how long a step of the transcription took (the "Etapas" of the note).
type Stage struct {
	Name string `json:"name"`
	MS   int64  `json:"ms"`
}

// Result is the transcription as the note keeps it, and what it cost (US$).
type Result struct {
	Blocks   []Block
	Speakers []Speaker
	Text     string
	Warning  string
	Cost     float64
	Duration float64
	Stages   []Stage
}

const (
	defaultTimesModel = "openai/whisper-large-v3-turbo"
	defaultListener   = "qwen/qwen3.8-omni-flash"
	noSpeakers        = "Este modelo de transcrição não separa quem fala."
	lateFactor        = 2
)

var defaultOrigins = map[string]string{
	"deepinfra": "https://api.deepinfra.com", "openrouter": "https://openrouter.ai", "vercel": "https://ai-gateway.vercel.sh", "deepseek": "https://api.deepseek.com",
	"xai": "https://api.x.ai", "mistral": "https://api.mistral.ai", "openai": "https://api.openai.com", "gemini": "https://generativelanguage.googleapis.com",
	"groq": "https://api.groq.com", "together": "https://api.together.xyz", "anthropic": "https://api.anthropic.com",
}

// hourly is the price per hour of audio of the speech models (src/lib/ai/recommendations.ts), for a service that does not say it.
var hourly = map[string]float64{"openai/whisper-large-v3-turbo": 0.012, "openai/whisper-large-v3": 0.027, "mistralai/Voxtral-Small-24B-2507": 0.18}

func (c Config) withDefaults() Config {
	if c.FFmpeg == "" {
		c.FFmpeg = "ffmpeg"
	}
	if c.TimesModel == "" {
		c.TimesModel = defaultTimesModel
	}
	if c.Listener == "" {
		c.Listener = defaultListener
	}
	if c.PartSeconds <= 0 {
		c.PartSeconds = 180
	}
	if c.LateMin <= 0 {
		c.LateMin = 20 * time.Second
	}
	if c.TextGraceMin <= 0 {
		c.TextGraceMin = 30 * time.Second
	}
	if c.TextGracePerSecond <= 0 {
		c.TextGracePerSecond = 0.45
	}
	if c.Retries <= 0 {
		c.Retries = 3
	}
	if c.HTTP == nil {
		c.HTTP = &http.Client{}
	}
	if c.Progress == nil {
		c.Progress = func(string, int, int) {}
	}
	return c
}

func (c Config) origin(provider string) string {
	if origin, ok := c.Origins[provider]; ok {
		return strings.TrimRight(origin, "/")
	}
	return defaultOrigins[provider]
}

// spending adds up what the transcription cost, from parts heard at once.
type spending struct {
	mu  sync.Mutex
	usd float64
}

func (s *spending) add(usd float64) {
	s.mu.Lock()
	s.usd += usd
	s.mu.Unlock()
}

// ListenerInstruction is what the listener is asked for each part (src/lib/transcription/types.ts, listenerInstruction).
func ListenerInstruction(language, terms string) string {
	spoken := "no idioma em que é falado"
	if language == "" || strings.HasPrefix(language, "pt") {
		spoken = "em português do Brasil"
	}
	list := []string{}
	for _, term := range strings.FieldsFunc(terms, func(r rune) bool { return r == '\n' || r == ',' || r == ';' }) {
		if term = strings.TrimSpace(term); term != "" {
			list = append(list, term)
		}
	}
	known := ""
	if len(list) > 0 {
		known = " Se forem ditos, escreva estes termos assim: " + strings.Join(list, ", ") + "."
	}
	// T208 (FR-083): asked only "palavra por palavra", the listener cleaned the speech (short words, repetitions) and spelled the numbers
	// out without the decimal comma ("2,5 milhões" as "dois cinco milhões"); listener_test.go
	return "Transcreva literalmente o que é dito neste áudio, " + spoken + ", palavra por palavra, do começo ao fim, exatamente como foi falado: mantenha as repetições, as palavras de apoio, as hesitações, as frases interrompidas e os recomeços. Não corrija, não resuma, não traduza, sem nomes de quem fala e sem comentários. Escreva os números com algarismos. Se houver apenas silêncio, respiração ou ruído ambiente sem fala humana inteligível, devolva vazio sem inventar palavras. Responda só com o texto falado." + known
}

// Run transcribes the recording at `media` (a file on disk), with the volume of each channel the recording kept (nil: none), working in
// `workdir` (removed by the caller).
func Run(ctx context.Context, cfg Config, media string, volumes *Volumes, workdir string) (Result, error) {
	cfg = cfg.withDefaults()
	stages := []Stage{}
	since := func(name string, started time.Time) {
		stages = append(stages, Stage{Name: name, MS: time.Since(started).Milliseconds()})
	}
	cfg.Progress("Cortando o áudio", 0, 0)
	started := time.Now()
	cut, err := Cut(ctx, cfg.FFmpeg, media, workdir, cfg.PartSeconds)
	if err != nil {
		return Result{}, err
	}
	since("Cortar o áudio", started)

	spent := &spending{}
	// the voices are split beside the parts, over the whole audio as it is (R29)
	type splitting struct {
		turns []Turn
		err   error
	}
	split := make(chan splitting, 1)
	splitCtx, stopSplit := context.WithCancel(ctx)
	defer stopSplit()
	go func() {
		turns, err := cfg.splitVoices(splitCtx, cut, spent)
		split <- splitting{turns, err}
	}()

	started = time.Now()
	heard, err := cfg.hearParts(ctx, cut, spent)
	if err != nil {
		return Result{}, err
	}
	since("Enviar e transcrever", started)
	if cfg.Heard != nil || cfg.OnPartial != nil {
		early := []Word{}
		for k, part := range cut.Parts {
			early = append(early, AlignWords(heard[k].times, heard[k].text, part.Start, part.Start+float64(cfg.PartSeconds))...)
		}
		blocks := BlocksFromWords(early, nil, volumes)
		earlySpeakers := SpeakersOf(blocks, cfg.Recorder)
		if cfg.OnPartial != nil {
			cfg.emitPartial("aligning", blocks, speakerMap(earlySpeakers), len(cut.Parts), len(cut.Parts))
		}
		if cfg.Heard != nil {
			cfg.Heard(Recording{Blocks: blocks, Speakers: earlySpeakers})
		}
	}
	cfg.Progress("Separando quem fala", 0, 0)
	started = time.Now()
	voices := <-split
	since("Separar quem fala", started)

	words := []Word{}
	for k, part := range cut.Parts {
		times := heard[k].times
		spoken := WordsInSpeech(times, voices.turns)
		base := times
		if len(spoken)*2 >= len(times) {
			base = spoken
		}
		words = append(words, AlignWords(base, heard[k].text, part.Start, part.Start+float64(cfg.PartSeconds))...)
	}
	blocks := BlocksFromWords(words, voices.turns, volumes)
	speakers := SpeakersOf(blocks, cfg.Recorder)
	warning := ""
	if len(voices.turns) == 0 {
		warning = noSpeakers
		if voices.err != nil {
			warning = "Os falantes não foram separados: " + voices.err.Error()
		}
	}
	// T208: the model that hears refusing (a 402 of an OpenRouter balance under US$ 0.50, on 28/11) is said, never a worse text in silence
	refused, why := 0, ""
	for _, part := range heard {
		if part.refused != "" {
			refused++
			if why == "" {
				why = part.refused
			}
		}
	}
	if refused > 0 {
		warning = strings.TrimSpace(warning + " " + fmt.Sprintf("O modelo que ouve recusou %d de %d partes (%s); nelas, o texto é só o do Whisper.", refused, len(heard), why))
	}
	return Result{Blocks: blocks, Speakers: speakers, Text: strings.TrimSpace(TranscriptText(blocks, speakers)), Warning: warning, Cost: spent.usd, Duration: cut.Duration, Stages: stages}, nil
}

type heardPart struct {
	times []Word
	text  string
	// refused is why the model that hears refused the part (its words are Whisper's)
	refused string
}

// hearParts sends every part at once; the late one is asked again (T200).
func (c Config) hearParts(ctx context.Context, cut Cutting, spent *spending) ([]heardPart, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	total := len(cut.Parts)
	results := make([]heardPart, total)
	var mu sync.Mutex
	took := []time.Duration{}
	done := 0
	lateAfter := func() (time.Duration, bool) {
		mu.Lock()
		defer mu.Unlock()
		if len(took) == 0 {
			return 0, false
		}
		sorted := append([]time.Duration(nil), took...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		return max(lateFactor*sorted[len(sorted)/2], c.LateMin), true
	}
	c.Progress("Transcrevendo", 0, total)
	failures := make(chan error, total)
	var wg sync.WaitGroup
	for k := range cut.Parts {
		wg.Add(1)
		go func(k int) {
			defer wg.Done()
			started := time.Now()
			heard, err := c.racePart(ctx, cut, k, lateAfter, spent)
			if err != nil {
				failures <- err
				stop()
				return
			}
			mu.Lock()
			results[k] = heard
			took = append(took, time.Since(started))
			done++
			c.Progress("Transcrevendo", done, total)
			if c.OnPartial != nil {
				blocks, speakers := buildPartialFromHeard(results, cut.Parts)
				c.emitPartial("transcribing", blocks, speakers, done, total)
			}
			mu.Unlock()
		}(k)
	}
	wg.Wait()
	close(failures)
	if err := <-failures; err != nil {
		return nil, err
	}
	return results, nil
}

func (c Config) emitPartial(phase string, blocks []Block, speakers map[string]Speaker, doneParts, totalParts int) {
	if c.OnPartial == nil || len(blocks) == 0 {
		return
	}
	c.OnPartial(phase, blocks, speakers, doneParts, totalParts)
}

func speakerMap(list []Speaker) map[string]Speaker {
	out := make(map[string]Speaker, len(list))
	for _, s := range list {
		out[s.ID] = s
	}
	return out
}

func buildPartialFromHeard(results []heardPart, parts []Part) ([]Block, map[string]Speaker) {
	blocks := []Block{}
	for k, res := range results {
		if k >= len(parts) {
			break
		}
		text := strings.TrimSpace(res.text)
		if text == "" && len(res.times) > 0 {
			words := make([]string, 0, len(res.times))
			for _, w := range res.times {
				if t := strings.TrimSpace(w.Text); t != "" {
					words = append(words, t)
				}
			}
			text = strings.TrimSpace(strings.Join(words, " "))
		}
		if text == "" {
			continue
		}
		start, end := parts[k].Start, parts[k].End
		if len(res.times) > 0 {
			start = res.times[0].Start
			end = res.times[len(res.times)-1].End
		}
		blocks = append(blocks, Block{Speaker: "s0", Start: start, End: end, Text: text})
	}
	sort.SliceStable(blocks, func(i, j int) bool { return blocks[i].Start < blocks[j].Start })
	speakers := map[string]Speaker{"s0": {ID: "s0", Name: "Transcrição em andamento"}}
	return blocks, speakers
}

// racePart hears one part; when it is late (lateAfter), it is asked once more and the first answer wins.
func (c Config) racePart(ctx context.Context, cut Cutting, k int, lateAfter func() (time.Duration, bool), spent *spending) (heardPart, error) {
	type answer struct {
		heard heardPart
		err   error
		which int
	}
	answers := make(chan answer, 2)
	cancels := []context.CancelFunc{}
	launch := func() {
		attemptCtx, cancel := context.WithCancel(ctx)
		which := len(cancels)
		cancels = append(cancels, cancel)
		go func() {
			heard, err := c.hearPart(attemptCtx, cut, k, spent)
			answers <- answer{heard, err, which}
		}()
	}
	defer func() {
		for _, cancel := range cancels {
			cancel()
		}
	}()
	started := time.Now()
	launch()
	check := time.NewTicker(min(time.Second, max(c.LateMin/4, 10*time.Millisecond)))
	defer check.Stop()
	failed := 0
	var firstErr error
	for {
		select {
		case got := <-answers:
			if got.err == nil {
				return got.heard, nil
			}
			if firstErr == nil {
				firstErr = got.err
			}
			if failed++; failed == len(cancels) {
				return heardPart{}, firstErr
			}
		case <-check.C:
			if len(cancels) > 1 {
				continue
			}
			if limit, ok := lateAfter(); ok && time.Since(started) >= limit {
				launch()
			}
		case <-ctx.Done():
			return heardPart{}, ctx.Err()
		}
	}
}

// hearPart: the times of each word by Whisper and, beside it, the text by the listener, which has a grace after Whisper answered (T198).
func (c Config) hearPart(ctx context.Context, cut Cutting, k int, spent *spending) (heardPart, error) {
	part := cut.Parts[k]
	type listened struct{ text, refused string }
	texts := make(chan listened, 1)
	listenCtx, stopListening := context.WithCancel(ctx)
	defer stopListening()
	if c.Listener != "-" && c.Keys["openrouter"] != "" {
		go func() {
			text, err := c.listen(listenCtx, part, cut.Format, spent)
			if err != nil {
				refused := ""
				if listenCtx.Err() == nil {
					refused = err.Error()
				}
				texts <- listened{"", refused}
				return
			}
			texts <- listened{text, ""}
		}()
	} else {
		texts <- listened{}
	}
	times, err := c.whisper(ctx, part, k, len(cut.Parts), spent)
	if err != nil {
		return heardPart{}, err
	}
	grace := max(c.TextGraceMin, time.Duration(float64(c.PartSeconds)*c.TextGracePerSecond*float64(time.Second)))
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case got := <-texts:
		return heardPart{times, got.text, got.refused}, nil
	case <-timer.C:
		return heardPart{times: times}, nil
	case <-ctx.Done():
		return heardPart{}, ctx.Err()
	}
}

// errRetry is a failure worth trying again (the provider's 5xx or 429, the network).
type errRetry struct{ error }

// post sends a request built by `body` (a fresh body for each try), with a limit for each try, trying again what is worth it.
func (c Config) post(ctx context.Context, url, key, contentType string, limit time.Duration, body func() (io.Reader, string), who string) ([]byte, error) {
	headers := map[string]string{
		"Authorization": "Bearer " + key,
		"Content-Type":  contentType,
	}
	out, _, err := c.postWithHeaders(ctx, url, headers, limit, body, who)
	return out, err
}

func (c Config) postWithHeaders(ctx context.Context, url string, headers map[string]string, limit time.Duration, body func() (io.Reader, string), who string) ([]byte, int, error) {
	var last error
	var lastRetryAfter string
	retries := c.Retries
	if retries <= 0 {
		retries = 3
	}
	for attempt := 0; attempt < retries; attempt++ {
		if attempt > 0 {
			delay := retryDelay(attempt, lastRetryAfter)
			if delay > 0 {
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					return nil, attempt, ctx.Err()
				}
			}
		}
		tryCtx, cancel := context.WithTimeout(ctx, limit)
		reader, kind := body()
		request, err := http.NewRequestWithContext(tryCtx, http.MethodPost, url, reader)
		if err != nil {
			cancel()
			return nil, attempt + 1, err
		}
		for k, v := range headers {
			request.Header.Set(k, v)
		}
		if kind != "" {
			request.Header.Set("Content-Type", kind)
		}
		response, err := c.HTTP.Do(request)
		if err != nil {
			cancel()
			if ctx.Err() != nil {
				return nil, attempt + 1, ctx.Err()
			}
			last = errRetry{fmt.Errorf("%s não respondeu", who)}
			lastRetryAfter = ""
			continue
		}
		out, readErr := io.ReadAll(io.LimitReader(response.Body, 32<<20))
		retryAfter := response.Header.Get("Retry-After")
		response.Body.Close()
		cancel()
		switch {
		case readErr != nil:
			last = errRetry{fmt.Errorf("%s não respondeu", who)}
			lastRetryAfter = ""
			continue
		case isRetryableStatus(response.StatusCode):
			last = errRetry{fmt.Errorf("%s está com erro no servidor (%d)", who, response.StatusCode)}
			lastRetryAfter = retryAfter
			continue
		case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
			return nil, attempt + 1, fmt.Errorf("a chave %s foi recusada", who)
		case response.StatusCode >= 300:
			return nil, attempt + 1, &Refused{Who: who, Status: response.StatusCode, Detail: formatDetail(out)}
		}
		return out, attempt + 1, nil
	}
	return nil, retries, last
}

// formOf streams a multipart form: the fields, then the file read from disk (never whole in memory).
func formOf(fields [][2]string, field, path string) func() (io.Reader, string) {
	return func() (io.Reader, string) {
		reader, writer := io.Pipe()
		form := multipart.NewWriter(writer)
		go func() {
			err := func() error {
				for _, f := range fields {
					if err := form.WriteField(f[0], f[1]); err != nil {
						return err
					}
				}
				file, err := os.Open(path)
				if err != nil {
					return err
				}
				defer file.Close()
				out, err := form.CreateFormFile(field, filepath.Base(path))
				if err != nil {
					return err
				}
				if _, err := io.Copy(out, file); err != nil {
					return err
				}
				return form.Close()
			}()
			writer.CloseWithError(err)
		}()
		return reader, form.FormDataContentType()
	}
}

func audioLimit(seconds float64, perMinute float64) time.Duration {
	return time.Duration((60 + perMinute*seconds/60) * float64(time.Second))
}

// whisper: the times of each word of one part (no prompt: the terms made Whisper skip what was said, R28).
func (c Config) whisper(ctx context.Context, part Part, k, total int, spent *spending) ([]Word, error) {
	key := c.Keys["deepinfra"]
	if key == "" {
		return nil, errors.New("falta a chave da DeepInfra no servidor")
	}
	fields := [][2]string{{"model", c.TimesModel}, {"temperature", "0"}, {"response_format", "verbose_json"}, {"timestamp_granularities[]", "segment"}, {"timestamp_granularities[]", "word"}, {"language", c.Language}}
	if c.Language == "" {
		fields[len(fields)-1][1] = "pt"
	}
	who := fmt.Sprintf("a DeepInfra (parte %d de %d)", k+1, total)
	raw, err := c.post(ctx, c.origin("deepinfra")+"/v1/openai/audio/transcriptions", key, "", audioLimit(part.End-part.Start, 30), formOf(fields, "file", part.Path), who)
	if err != nil {
		return nil, err
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, fmt.Errorf("%s respondeu algo que não é JSON", who)
	}
	if price, ok := hourly[c.TimesModel]; ok {
		seconds, _ := body["duration"].(float64)
		if seconds <= 0 {
			seconds = part.End - part.Start
		}
		spent.add(price * seconds / 3600)
	}
	return timedWords(body, part.Start), nil
}

// listen: the text of one part by the model that hears (OpenRouter), the part sent as base64 while it is read from disk.
func (c Config) listen(ctx context.Context, part Part, format string, spent *spending) (string, error) {
	instruction, _ := json.Marshal(ListenerInstruction(c.Language, c.Terms))
	model, _ := json.Marshal(c.Listener)
	body := func() (io.Reader, string) {
		reader, writer := io.Pipe()
		go func() {
			err := func() error {
				if _, err := io.WriteString(writer, `{"model":`+string(model)+`,"temperature":0,"reasoning":{"enabled":false},"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"`); err != nil {
					return err
				}
				file, err := os.Open(part.Path)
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
				_, err = io.WriteString(writer, `","format":"`+format+`"}},{"type":"text","text":`+string(instruction)+`}]}]}`)
				return err
			}()
			writer.CloseWithError(err)
		}()
		return reader, "application/json"
	}
	raw, err := c.post(ctx, c.origin("openrouter")+"/api/v1/chat/completions", c.Keys["openrouter"], "application/json", audioLimit(part.End-part.Start, 30), body, "o modelo que ouve")
	if err != nil {
		return "", err
	}
	var answer struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			Cost *float64 `json:"cost"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || len(answer.Choices) == 0 {
		return "", errors.New("o modelo que ouve respondeu vazio")
	}
	if answer.Usage.Cost != nil {
		spent.add(*answer.Usage.Cost)
	}
	return answer.Choices[0].Message.Content, nil
}

// splitVoices: who speaks when, over the whole audio as it is (DeepInfra's Nemotron, R29); it waits 60 s plus 10 s a minute, twice.
func (c Config) splitVoices(ctx context.Context, cut Cutting, spent *spending) ([]Turn, error) {
	key := c.Keys["deepinfra"]
	if key == "" {
		return nil, errors.New("falta a chave da DeepInfra no servidor")
	}
	retries := c
	retries.Retries = min(c.Retries, 2)
	raw, err := retries.post(ctx, c.origin("deepinfra")+"/v1/inference/nvidia/Nemotron-3-Diarization", key, "", audioLimit(cut.Duration, 10), formOf(nil, "audio", cut.Whole), "a DeepInfra")
	if err != nil {
		return nil, err
	}
	var body struct {
		Segments []map[string]any `json:"speaker_segments"`
		Status   struct {
			Cost *float64 `json:"cost"`
		} `json:"inference_status"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, errors.New("a DeepInfra respondeu algo que não é JSON")
	}
	if body.Status.Cost != nil {
		spent.add(*body.Status.Cost)
	}
	return turnsOf(body.Segments, 0), nil
}

func number(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	case string:
		var out float64
		if _, err := fmt.Sscanf(v, "%g", &out); err == nil {
			return out, true
		}
	}
	return 0, false
}

func timedRow(row map[string]any, text any, offset float64) (Word, bool) {
	start, ok := number(row["start"])
	clean := ""
	if s, isText := text.(string); isText {
		clean = strings.TrimSpace(s)
	}
	if clean == "" || !ok {
		return Word{}, false
	}
	end, hasEnd := number(row["end"])
	if !hasEnd {
		end = start
	}
	return Word{Start: start + offset, End: end + offset, Text: clean}, true
}

func rowsOf(value any) []map[string]any {
	list, _ := value.([]any)
	out := []map[string]any{}
	for _, item := range list {
		if row, ok := item.(map[string]any); ok {
			out = append(out, row)
		}
	}
	return out
}

// timedWords: the words with their times, else the segments, else the whole text (providers/custom.ts).
func isBadWhisperSegment(row map[string]any) bool {
	text, _ := row["text"].(string)
	noSpeech, _ := number(row["no_speech_prob"])
	avgLogprob, hasLogprob := number(row["avg_logprob"])
	compRatio, _ := number(row["compression_ratio"])
	if !hasLogprob {
		avgLogprob = 0
	}
	return ai.IsHallucinatedWhisperSegment(text, noSpeech, avgLogprob, compRatio)
}

func timedWords(body map[string]any, offset float64) []Word {
	type span struct{ start, end float64 }
	var badSpans []span
	rawSegs := rowsOf(body["segments"])
	keptSegCount := 0
	for _, seg := range rawSegs {
		if isBadWhisperSegment(seg) {
			s, okS := number(seg["start"])
			e, okE := number(seg["end"])
			if okS {
				if !okE || e < s {
					e = s + 0.1
				}
				badSpans = append(badSpans, span{start: s - 0.05, end: e + 0.05})
			}
		} else {
			keptSegCount++
		}
	}
	if len(rawSegs) > 0 && keptSegCount == 0 {
		return nil
	}
	inBadSpan := func(w Word) bool {
		relMid := ((w.Start + w.End) / 2.0) - offset
		for _, b := range badSpans {
			if relMid >= b.start && relMid <= b.end {
				return true
			}
		}
		return false
	}

	words := []Word{}
	for _, row := range rowsOf(body["words"]) {
		text := row["word"]
		if text == nil {
			text = row["text"]
		}
		if w, ok := timedRow(row, text, offset); ok && !inBadSpan(w) {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		for _, row := range rawSegs {
			if isBadWhisperSegment(row) {
				continue
			}
			if w, ok := timedRow(row, row["text"], offset); ok {
				words = append(words, w)
			}
		}
	}
	if len(words) > 0 {
		return words
	}
	if text, _ := body["text"].(string); ai.CleanWhisperHallucination(text) != "" {
		return []Word{{Start: offset, End: offset, Text: ai.CleanWhisperHallucination(text)}}
	}
	return nil
}

// turnsOf: the stretches of each voice (providers/custom.ts).
func turnsOf(segments []map[string]any, offset float64) []Turn {
	out := []Turn{}
	for _, row := range segments {
		speaker := row["speaker"]
		if speaker == nil || speaker == "" {
			continue
		}
		start, ok := number(row["start"])
		if !ok {
			continue
		}
		end, hasEnd := number(row["end"])
		if !hasEnd {
			end = start
		}
		out = append(out, Turn{Start: start + offset, End: end + offset, Speaker: fmt.Sprint(speaker)})
	}
	return out
}

// ChatWith asks a text model of DeepInfra or OpenRouter (the system instruction and what the person sees), with the server's keys; what
// the provider says it cost goes to `spend` (may be nil).
func (c Config) ChatWith(provider, model string, spend func(float64)) Chat {
	ask := c.ChatLimit(provider, model, spend)
	return func(ctx context.Context, user, system string) (string, error) { return ask(ctx, user, system, 0) }
}

// ChatLimit is ChatWith with a limit of tokens for the answer (0: the app's 16384), as the generations ask (GenerationSession.chat).
func (c Config) ChatLimit(provider, model string, spend func(float64)) func(ctx context.Context, user, system string, maxTokens int) (string, error) {
	ask := c.Asker(provider, model, spend)
	return func(ctx context.Context, user, system string, maxTokens int) (string, error) {
		return ask(ctx, user, system, AskOptions{MaxTokens: maxTokens})
	}
}

// JSONSchemaSpec defines a native structured output JSON schema when supported by the provider.
type JSONSchemaSpec struct {
	Name   string
	Schema map[string]any
}

// AskOptions are the knobs of one request to the AI.
type AskOptions struct {
	MaxTokens       int
	Temperature     *float64
	ReasoningEffort string // "" | "none" | "minimal" | "low" | "medium" | "high"
	JSONMode        bool
	JSONSchema      *JSONSchemaSpec
	CacheSystem     bool
	SharedPrefix    string
	Timeout         time.Duration
	// Extra fields of the request (the web search of OpenRouter: plugins); a nil value takes the field away (the temperature).
	Extra map[string]any
}

const (
	defaultMaxTokens   = 16384
	defaultTemperature = 0.7
)

// Asker asks the AI as the app does (src/controllers/ai.controller.ts, openAiChat): temperature 0.7, JSON mode when the instruction
// asks for JSON (never on DeepSeek, which may answer empty), and when the provider refuses the request (400, 422) it is asked again
// without the JSON mode, then without the limit of tokens.
func (c Config) Asker(provider, model string, spend func(float64)) func(ctx context.Context, user, system string, o AskOptions) (string, error) {
	ask := c.Measured(provider, model)
	return func(ctx context.Context, user, system string, o AskOptions) (string, error) {
		text, usage, err := ask(ctx, user, system, o)
		if err == nil && usage.Cost > 0 && spend != nil {
			spend(usage.Cost)
		}
		return text, err
	}
}

// Usage is what one answer took: real or estimated tokens, cache reuse, reasoning tokens, cost, timing, attempts and finish reason.
type Usage struct {
	Input, Output   int
	CachedInput     int
	CacheWrite      int
	ReasoningTokens int
	Estimated       bool
	Cost            float64
	CostEstimated   bool
	Finish          string
	DurationMs      int64
	TTFTMs          *int64
	Attempts        int
	Provider        string
	Model           string
	Degradation     []string
}

// Measured is Asker that also gives back what each answer took.
func (c Config) Measured(provider, model string) func(ctx context.Context, user, system string, o AskOptions) (string, Usage, error) {
	c = c.withDefaults()
	return func(ctx context.Context, user, system string, o AskOptions) (string, Usage, error) {
		return c.askMeasured(ctx, provider, model, user, system, o, nil)
	}
}

// StreamMeasured streams tokens incrementally via onDelta (SSE) and returns full text + Usage including TTFTMs.
func (c Config) StreamMeasured(provider, model string) func(ctx context.Context, user, system string, o AskOptions, onDelta func(string)) (string, Usage, error) {
	c = c.withDefaults()
	return func(ctx context.Context, user, system string, o AskOptions, onDelta func(string)) (string, Usage, error) {
		return c.askMeasured(ctx, provider, model, user, system, o, onDelta)
	}
}

func (c Config) askMeasured(ctx context.Context, provider, model, user, system string, o AskOptions, onDelta func(string)) (string, Usage, error) {
	if err := c.Asks(provider); err != nil {
		return "", Usage{Provider: provider, Model: model}, err
	}
	if provider == "anthropic" {
		return c.askAnthropic(ctx, model, user, system, o, onDelta)
	}

	started := time.Now()
	limit := o.Timeout
	if limit <= 0 {
		limit = 5 * time.Minute
	}
	temperature := defaultTemperature
	if o.Temperature != nil {
		temperature = *o.Temperature
	}
	maxTokens := o.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}

	sendTemp := !c.Catalog.RejectsTemperature(provider, model)
	sendReasoning := o.ReasoningEffort != "" && !c.Catalog.NoReasoning(provider, model)
	useJSONSchema := o.JSONSchema != nil && onDelta == nil && !c.Catalog.NoJSONSchema(provider, model) && provider != "deepseek"
	useJSONObject := (o.JSONMode || strings.Contains(strings.ToLower(system), "json")) && onDelta == nil && provider != "deepseek"
	sendMaxTokens := true
	var degradations []string

	openRouterExplicitCache := func() bool {
		if provider != "openrouter" {
			return false
		}
		low := strings.ToLower(model)
		return strings.Contains(low, "claude") || strings.Contains(low, "gemini")
	}

	buildMessages := func() []map[string]any {
		msgs := make([]map[string]any, 0, 2)
		if system != "" {
			if (o.CacheSystem || o.SharedPrefix != "") && openRouterExplicitCache() {
				msgs = append(msgs, map[string]any{
					"role": "system",
					"content": []map[string]any{{
						"type":          "text",
						"text":          system,
						"cache_control": map[string]string{"type": "ephemeral"},
					}},
				})
			} else {
				msgs = append(msgs, map[string]any{"role": "system", "content": system})
			}
		}
		if strings.TrimSpace(o.SharedPrefix) != "" {
			if openRouterExplicitCache() {
				msgs = append(msgs, map[string]any{
					"role": "user",
					"content": []map[string]any{
						{"type": "text", "text": o.SharedPrefix, "cache_control": map[string]string{"type": "ephemeral"}},
						{"type": "text", "text": user},
					},
				})
			} else {
				msgs = append(msgs, map[string]any{"role": "user", "content": o.SharedPrefix + "\n\n" + user})
			}
		} else {
			msgs = append(msgs, map[string]any{"role": "user", "content": user})
		}
		return msgs
	}

	applyReasoning := func(body map[string]any) {
		if !sendReasoning {
			return
		}
		switch provider {
		case "openrouter":
			if o.ReasoningEffort == "none" {
				body["reasoning"] = map[string]any{"enabled": false}
			} else {
				body["reasoning"] = map[string]any{"effort": o.ReasoningEffort}
			}
		case "openai", "xai", "groq", "vercel", "gemini":
			body["reasoning_effort"] = o.ReasoningEffort
		}
	}

	url := c.origin(provider) + chatPaths[provider]
	headers := map[string]string{
		"Authorization": "Bearer " + c.Keys[provider],
		"Content-Type":  "application/json",
	}

	for {
		body := map[string]any{"model": model, "messages": buildMessages()}
		if sendTemp {
			body["temperature"] = temperature
		}
		if sendMaxTokens {
			body["max_tokens"] = maxTokens
		}
		if useJSONSchema {
			name := o.JSONSchema.Name
			if name == "" {
				name = "response"
			}
			body["response_format"] = map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   name,
					"strict": true,
					"schema": o.JSONSchema.Schema,
				},
			}
		} else if useJSONObject {
			body["response_format"] = map[string]string{"type": "json_object"}
		}
		applyReasoning(body)
		for key, value := range o.Extra {
			if value == nil {
				delete(body, key)
			} else {
				body[key] = value
			}
		}
		if onDelta != nil {
			body["stream"] = true
			body["stream_options"] = map[string]any{"include_usage": true}
		}

		request, _ := json.Marshal(body)
		var (
			text     string
			usage    Usage
			attempts int
			err      error
		)
		if onDelta != nil {
			text, usage, err = c.streamOpenAI(ctx, url, headers, provider, model, user, system, request, limit, started, onDelta)
			attempts = usage.Attempts
		} else {
			var raw []byte
			raw, attempts, err = c.postWithHeaders(ctx, url, headers, limit, func() (io.Reader, string) {
				return bytes.NewReader(request), "application/json"
			}, "a IA")
			if err == nil {
				text, usage, err = answerWithUsage(raw)
			}
		}

		var refused *Refused
		if errors.As(err, &refused) && (refused.Status == http.StatusBadRequest || refused.Status == http.StatusUnprocessableEntity) {
			detailLow := strings.ToLower(refused.Detail)
			if useJSONSchema {
				useJSONSchema = false
				c.Catalog.MarkNoJSONSchema(provider, model)
				degradations = append(degradations, "json_schema_downgraded")
				continue
			}
			if sendReasoning && (strings.Contains(detailLow, "reason") || strings.Contains(detailLow, "think") || (!useJSONObject && !sendTemp)) {
				sendReasoning = false
				c.Catalog.MarkNoReasoning(provider, model)
				degradations = append(degradations, "reasoning_downgraded")
				continue
			}
			if sendTemp && strings.Contains(detailLow, "temperature") {
				sendTemp = false
				c.Catalog.MarkRejectsTemperature(provider, model)
				degradations = append(degradations, "temperature_downgraded")
				continue
			}
			if useJSONObject {
				useJSONObject = false
				continue
			}
			if sendReasoning {
				sendReasoning = false
				c.Catalog.MarkNoReasoning(provider, model)
				degradations = append(degradations, "reasoning_downgraded")
				continue
			}
			if sendMaxTokens {
				sendMaxTokens = false
				continue
			}
			if sendTemp {
				sendTemp = false
				c.Catalog.MarkRejectsTemperature(provider, model)
				degradations = append(degradations, "temperature_downgraded")
				continue
			}
		}
		if err != nil {
			return "", Usage{Provider: provider, Model: model, Attempts: max(attempts, 1), DurationMs: time.Since(started).Milliseconds(), Degradation: degradations}, err
		}

		usage.Provider = provider
		usage.Model = model
		if usage.Attempts <= 0 {
			usage.Attempts = max(attempts, 1)
		}
		usage.DurationMs = time.Since(started).Milliseconds()
		usage.Degradation = degradations
		if usage.Input == 0 && usage.Output == 0 {
			usage.Input = int(math.Round(float64(len([]rune(user))+len([]rune(system))+len([]rune(o.SharedPrefix))) / 4))
			usage.Output = int(math.Round(float64(len([]rune(text))) / 4))
			usage.Estimated = true
		}
		c.estimateCostIfMissing(&usage)
		c.notifyUsage(usage)
		return text, usage, nil
	}
}

func (c Config) estimateCostIfMissing(u *Usage) {
	if u.Cost > 0 {
		return
	}
	if c.Catalog != nil {
		capInfo := c.Catalog.Lookup(context.Background(), u.Provider, u.Model)
		if capInfo.InputPricePer1M != nil && capInfo.OutputPricePer1M != nil {
			billableIn := max(u.Input-u.CachedInput, 0)
			cacheRate := *capInfo.InputPricePer1M * 0.2
			if capInfo.CacheReadPricePer1M != nil {
				cacheRate = *capInfo.CacheReadPricePer1M
			}
			u.Cost = (float64(billableIn)*(*capInfo.InputPricePer1M) + float64(u.CachedInput)*cacheRate + float64(u.Output)*(*capInfo.OutputPricePer1M)) / 1e6
			u.CostEstimated = true
			return
		}
	}
	if est, ok := ai.EstimateCostUSD(u.Provider, u.Model, u.Input, u.Output, u.CachedInput); ok {
		u.Cost = est
		u.CostEstimated = true
	}
}

func (c Config) streamOpenAI(ctx context.Context, url string, headers map[string]string, provider, model, user, system string, reqBytes []byte, limit time.Duration, started time.Time, onDelta func(string)) (string, Usage, error) {
	resp, attempts, cancel, err := c.openStream(ctx, url, headers, limit, reqBytes, "a IA")
	if err != nil {
		return "", Usage{Provider: provider, Model: model, Attempts: attempts, DurationMs: time.Since(started).Milliseconds()}, err
	}
	defer resp.Body.Close()
	defer cancel()

	// Fallback cleanly when a proxy or fake returns application/json instead of text/event-stream
	if ct := strings.ToLower(resp.Header.Get("Content-Type")); !strings.Contains(ct, "text/event-stream") {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if readErr != nil {
			return "", Usage{Provider: provider, Model: model, Attempts: attempts, DurationMs: time.Since(started).Milliseconds()}, readErr
		}
		text, usage, parseErr := answerWithUsage(raw)
		if parseErr != nil {
			return "", Usage{Provider: provider, Model: model, Attempts: attempts, DurationMs: time.Since(started).Milliseconds()}, parseErr
		}
		usage.Provider = provider
		usage.Model = model
		usage.Attempts = attempts
		if text != "" {
			ms := time.Since(started).Milliseconds()
			usage.TTFTMs = &ms
			onDelta(text)
		}
		return text, usage, nil
	}

	var full strings.Builder
	var usage Usage
	usage.Provider = provider
	usage.Model = model
	usage.Attempts = attempts

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				providerCost
				Prompt              int `json:"prompt_tokens"`
				Completion          int `json:"completion_tokens"`
				PromptTokensDetails struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				CompletionTokensDetails struct {
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
				PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		for _, ch := range chunk.Choices {
			if ch.Delta.Content != "" {
				if usage.TTFTMs == nil {
					ms := time.Since(started).Milliseconds()
					usage.TTFTMs = &ms
				}
				full.WriteString(ch.Delta.Content)
				onDelta(ch.Delta.Content)
			}
			if ch.FinishReason != "" {
				usage.Finish = ch.FinishReason
			}
		}
		if chunk.Usage != nil {
			if chunk.Usage.Prompt > 0 {
				usage.Input = chunk.Usage.Prompt
			}
			if chunk.Usage.Completion > 0 {
				usage.Output = chunk.Usage.Completion
			}
			if cached := max(chunk.Usage.PromptTokensDetails.CachedTokens, chunk.Usage.PromptCacheHitTokens); cached > 0 {
				usage.CachedInput = cached
			}
			if chunk.Usage.CompletionTokensDetails.ReasoningTokens > 0 {
				usage.ReasoningTokens = chunk.Usage.CompletionTokensDetails.ReasoningTokens
			}
			if cost, ok := chunk.Usage.said(); ok {
				usage.Cost = cost
			}
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return full.String(), usage, err
	}
	return full.String(), usage, nil
}

func answerWithUsage(raw []byte) (string, Usage, error) {
	var answer struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			providerCost
			Prompt              int `json:"prompt_tokens"`
			Completion          int `json:"completion_tokens"`
			PromptTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionTokensDetails struct {
				ReasoningTokens int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
			PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || len(answer.Choices) == 0 {
		return "", Usage{}, errors.New("a IA respondeu vazio")
	}
	usage := Usage{
		Input:           answer.Usage.Prompt,
		Output:          answer.Usage.Completion,
		CachedInput:     max(answer.Usage.PromptTokensDetails.CachedTokens, answer.Usage.PromptCacheHitTokens),
		ReasoningTokens: answer.Usage.CompletionTokensDetails.ReasoningTokens,
		Finish:          answer.Choices[0].FinishReason,
	}
	usage.Cost, _ = answer.Usage.said()
	return answer.Choices[0].Message.Content, usage, nil
}

// Refused is a provider that answered the request with an error: who, the status and what it said.
type Refused struct {
	Who    string
	Status int
	Detail string
}

func (r *Refused) Error() string {
	if r.Detail == "" {
		return fmt.Sprintf("%s recusou o pedido (%d)", r.Who, r.Status)
	}
	return fmt.Sprintf("%s recusou o pedido (%d): %s", r.Who, r.Status, r.Detail)
}
