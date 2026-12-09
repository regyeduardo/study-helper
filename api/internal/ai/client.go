package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// The server's AI client (spec 004, T009): text, voice and transcription with the keys of the server's env only. A key never goes
// in an error or a log; a provider that fails answers ErrProviderDown, and the caller tries the next model of the use.

var (
	// ErrProviderDown is any refusal or failure of the provider (the API answers 502 provider_down).
	ErrProviderDown = errors.New("provider_down")
	// ErrNoKey: the server has no key for that provider.
	ErrNoKey = errors.New("ai_not_configured")
)

// defaultBases are the OpenAI-like addresses of the providers the languages mode uses.
var defaultBases = map[string]string{
	"deepinfra":  "https://api.deepinfra.com/v1/openai",
	"openrouter": "https://openrouter.ai/api/v1",
}

// ChatUsage captures token counts, cache hits, cost, finish reason and timing for one Chat call.
type ChatUsage struct {
	Provider        string
	Model           string
	InputTokens     int
	OutputTokens    int
	CachedTokens    int
	ReasoningTokens int
	Cost            float64
	CostEstimated   bool
	FinishReason    string
	DurationMs      int64
}

// defaultHTTPClient is a shared, connection-pooled HTTP client used when Client.HTTP is nil.
var defaultHTTPClient = &http.Client{
	Timeout: 2 * time.Minute,
	Transport: &http.Transport{
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 32,
		MaxConnsPerHost:     32,
		IdleConnTimeout:     90 * time.Second,
	},
}

// Client calls the providers. Keys come from the env (DEEPINFRA_API_KEY, OPENROUTER_API_KEY); Bases replace the addresses in tests.
type Client struct {
	Keys  map[string]string
	Bases map[string]string
	HTTP  *http.Client
	// MaxTokens bounds the answer of Chat (the provider's default when zero; some cut long answers short)
	MaxTokens int
	// OnUsage, when set, is called after each successful chat completion with parsed usage metrics.
	OnUsage func(ChatUsage)
	// OnCall, when set, is called after every chat completion (success or error) with context and usage metrics.
	OnCall func(context.Context, ChatUsage, error)
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return defaultHTTPClient
}

// paths are what goes after a provider's origin to reach its OpenAI-like API.
var paths = map[string]string{"deepinfra": "/v1/openai", "openrouter": "/api/v1"}

// BasesFrom are the addresses of the providers for other origins (the tests' fake providers).
func BasesFrom(origins map[string]string) map[string]string {
	out := map[string]string{}
	for provider, origin := range origins {
		if path, ok := paths[provider]; ok {
			out[provider] = strings.TrimRight(origin, "/") + path
		}
	}
	return out
}

func (c *Client) base(provider string) string {
	if base, ok := c.Bases[provider]; ok {
		return base
	}
	return defaultBases[provider]
}

func (c *Client) do(ctx context.Context, model Model, path, contentType string, body []byte) ([]byte, error) {
	key := c.Keys[model.Provider]
	if key == "" {
		return nil, ErrNoKey
	}
	base := c.base(model.Provider)
	if base == "" {
		return nil, ErrProviderDown
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(body))
	if err != nil {
		return nil, ErrProviderDown
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", contentType)
	response, err := c.httpClient().Do(request)
	if err != nil {
		return nil, ErrProviderDown
	}
	defer response.Body.Close()
	out, err := io.ReadAll(io.LimitReader(response.Body, 64<<20))
	if err != nil || response.StatusCode >= 300 {
		return nil, ErrProviderDown
	}
	return out, nil
}

func shouldCacheControl(model Model) bool {
	p := strings.ToLower(strings.TrimSpace(model.Provider))
	id := strings.ToLower(strings.TrimSpace(model.ID))
	return p == "anthropic" || (p == "openrouter" && strings.Contains(id, "claude"))
}

// Chat sends one user message and gives back the text of the answer; `asJSON` asks for a JSON object.
func (c *Client) Chat(ctx context.Context, model Model, prompt string, asJSON bool) (string, error) {
	text, _, err := c.ChatWithSystem(ctx, model, "", prompt, asJSON)
	return text, err
}

// ChatSystem sends separate system and user messages (enabling prompt caching on the static system prompt)
// and returns the answer text.
func (c *Client) ChatSystem(ctx context.Context, model Model, system, user string, asJSON bool) (string, error) {
	text, _, err := c.ChatWithSystem(ctx, model, system, user, asJSON)
	return text, err
}

// ChatWithSystem sends optional system + user messages (adding cache_control for Anthropic/OpenRouter Claude),
// parses real token/cache/cost/finish_reason usage, invokes OnUsage when set, and returns the text and ChatUsage.
func (c *Client) ChatWithSystem(ctx context.Context, model Model, system, user string, asJSON bool) (string, ChatUsage, error) {
	started := time.Now()
	messages := make([]map[string]any, 0, 2)
	if strings.TrimSpace(system) != "" {
		if shouldCacheControl(model) {
			messages = append(messages, map[string]any{
				"role": "system",
				"content": []map[string]any{{
					"type":          "text",
					"text":          system,
					"cache_control": map[string]string{"type": "ephemeral"},
				}},
			})
		} else {
			messages = append(messages, map[string]any{"role": "system", "content": system})
		}
	}
	messages = append(messages, map[string]any{"role": "user", "content": user})

	request := map[string]any{"model": model.ID, "messages": messages}
	if asJSON {
		request["response_format"] = map[string]string{"type": "json_object"}
	}
	if c.MaxTokens > 0 {
		request["max_tokens"] = c.MaxTokens
	}
	body, _ := json.Marshal(request)
	out, err := c.do(ctx, model, "/chat/completions", "application/json", body)
	if err != nil {
		u := ChatUsage{Provider: model.Provider, Model: model.ID, DurationMs: time.Since(started).Milliseconds()}
		if c.OnCall != nil {
			c.OnCall(ctx, u, err)
		}
		return "", u, err
	}
	var answer struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens         int `json:"prompt_tokens"`
			CompletionTokens     int `json:"completion_tokens"`
			PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
			PromptTokensDetails  struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionTokensDetails struct {
				ReasoningTokens int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
			Cost          *float64 `json:"cost"`
			EstimatedCost *float64 `json:"estimated_cost"`
		} `json:"usage"`
	}
	if json.Unmarshal(out, &answer) != nil || len(answer.Choices) == 0 {
		u := ChatUsage{Provider: model.Provider, Model: model.ID, DurationMs: time.Since(started).Milliseconds()}
		if c.OnCall != nil {
			c.OnCall(ctx, u, ErrProviderDown)
		}
		return "", u, ErrProviderDown
	}
	usage := ChatUsage{
		Provider:        model.Provider,
		Model:           model.ID,
		InputTokens:     answer.Usage.PromptTokens,
		OutputTokens:    answer.Usage.CompletionTokens,
		CachedTokens:    max(answer.Usage.PromptTokensDetails.CachedTokens, answer.Usage.PromptCacheHitTokens),
		ReasoningTokens: answer.Usage.CompletionTokensDetails.ReasoningTokens,
		FinishReason:    answer.Choices[0].FinishReason,
		DurationMs:      time.Since(started).Milliseconds(),
	}
	switch {
	case answer.Usage.Cost != nil && *answer.Usage.Cost >= 0:
		usage.Cost = *answer.Usage.Cost
	case answer.Usage.EstimatedCost != nil && *answer.Usage.EstimatedCost >= 0:
		usage.Cost = *answer.Usage.EstimatedCost
		usage.CostEstimated = true
	case usage.InputTokens > 0 || usage.OutputTokens > 0:
		if est, ok := EstimateCostUSD(model.Provider, model.ID, usage.InputTokens, usage.OutputTokens, usage.CachedTokens); ok {
			usage.Cost = est
			usage.CostEstimated = true
		}
	}
	if c.OnUsage != nil {
		c.OnUsage(usage)
	}
	if c.OnCall != nil {
		c.OnCall(ctx, usage, nil)
	}
	return answer.Choices[0].Message.Content, usage, nil
}

// Speech is the model voice saying `text`, in mp3.
// For DeepInfra's ResembleAI/chatterbox-multilingual on /v1/openai/audio/speech,
// the target language MUST be sent via extra_body.language_id (2-letter ISO code, e.g. "es")
// and voice must be "" unless a custom DeepInfra voice_id is supplied (never "default").
func (c *Client) Speech(ctx context.Context, model Model, text, voice, lang string) ([]byte, error) {
	langCode := strings.ToLower(strings.SplitN(strings.TrimSpace(lang), "-", 2)[0])
	isChatterbox := strings.Contains(strings.ToLower(model.ID), "chatterbox")
	reqVoice := strings.TrimSpace(voice)
	if isChatterbox && reqVoice == "default" {
		reqVoice = ""
	}
	request := map[string]any{
		"model":           model.ID,
		"input":           text,
		"voice":           reqVoice,
		"response_format": "mp3",
	}
	if isChatterbox && langCode != "" {
		request["extra_body"] = map[string]string{"language_id": langCode}
	} else if langCode != "" && langCode != "en" {
		request["language"] = langCode
	}
	body, _ := json.Marshal(request)
	out, err := c.do(ctx, model, "/audio/speech", "application/json", body)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrProviderDown
	}
	return out, nil
}

// Transcribe is what a speech model heard in a recording (a WAV), without knowing the expected sentence.
func (c *Client) Transcribe(ctx context.Context, model Model, audio []byte, lang string) (string, error) {
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	_ = writer.WriteField("model", model.ID)
	_ = writer.WriteField("temperature", "0")
	if strings.Contains(strings.ToLower(model.ID), "whisper") {
		_ = writer.WriteField("response_format", "verbose_json")
	}
	if lang != "" {
		_ = writer.WriteField("language", lang)
	}
	part, _ := writer.CreateFormFile("file", "fala.wav")
	_, _ = part.Write(audio)
	_ = writer.Close()
	out, err := c.do(ctx, model, "/audio/transcriptions", writer.FormDataContentType(), form.Bytes())
	if err != nil {
		return "", err
	}
	var answer struct {
		Text     string `json:"text"`
		Segments []struct {
			Text             string  `json:"text"`
			NoSpeechProb     float64 `json:"no_speech_prob"`
			AvgLogprob       float64 `json:"avg_logprob"`
			CompressionRatio float64 `json:"compression_ratio"`
		} `json:"segments"`
	}
	if json.Unmarshal(out, &answer) != nil {
		return "", ErrProviderDown
	}
	if len(answer.Segments) > 0 {
		var kept []string
		for _, seg := range answer.Segments {
			if IsHallucinatedWhisperSegment(seg.Text, seg.NoSpeechProb, seg.AvgLogprob, seg.CompressionRatio) {
				continue
			}
			if trimmed := strings.TrimSpace(seg.Text); trimmed != "" {
				kept = append(kept, trimmed)
			}
		}
		return CleanWhisperHallucination(strings.Join(kept, " ")), nil
	}
	return CleanWhisperHallucination(answer.Text), nil
}

var whisperHallucinationPhrases = []string{
	"thank you for watching",
	"thanks for watching",
	"thank you very much for watching",
	"please subscribe",
	"like and subscribe",
	"don't forget to subscribe",
	"subtitles by",
	"captions by",
	"amara.org",
	"legendas pela comunidade",
	"inscreva-se no canal",
	"obrigado por assistir",
	"curta e compartilhe",
}

// CleanWhisperHallucination returns "" when an entire utterance is a classic Whisper silence/subtitle artifact.
func CleanWhisperHallucination(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	norm := strings.ToLower(strings.Trim(trimmed, " .,!?;:\"'()[]-—…♪"))
	for _, phrase := range whisperHallucinationPhrases {
		if norm == phrase || strings.Contains(norm, "amara.org") || strings.HasPrefix(norm, "legendas pela comunidade") || strings.HasPrefix(norm, "subtitles by") {
			return ""
		}
	}
	return trimmed
}

// IsHallucinatedWhisperSegment detects Whisper decoder hallucinations on silence or background noise.
func IsHallucinatedWhisperSegment(text string, noSpeechProb, avgLogprob, compressionRatio float64) bool {
	if CleanWhisperHallucination(text) == "" {
		return true
	}
	if compressionRatio > 2.40 {
		return true
	}
	if avgLogprob != 0 && avgLogprob < -1.10 {
		return true
	}
	if noSpeechProb > 0.60 && avgLogprob < -0.80 {
		return true
	}
	if noSpeechProb > 0.88 && avgLogprob <= -0.45 {
		return true
	}
	return false
}

// ListenAudio sends a WAV recording + prompt to an audio-capable chat model (e.g. Gemini on OpenRouter)
// using OpenAI-compatible input_audio base64 blocks, reporting token/cost usage via OnCall/OnUsage.
func (c *Client) ListenAudio(ctx context.Context, model Model, audio []byte, prompt, format string) (string, ChatUsage, error) {
	started := time.Now()
	if format == "" {
		format = "wav"
	}
	request := map[string]any{
		"model": model.ID,
		"messages": []map[string]any{{
			"role": "user",
			"content": []map[string]any{
				{"type": "text", "text": prompt},
				{"type": "input_audio", "input_audio": map[string]string{
					"data":   base64.StdEncoding.EncodeToString(audio),
					"format": format,
				}},
			},
		}},
		"response_format": map[string]string{"type": "json_object"},
	}
	if c.MaxTokens > 0 {
		request["max_tokens"] = min(c.MaxTokens, 2048)
	}
	body, _ := json.Marshal(request)
	out, err := c.do(ctx, model, "/chat/completions", "application/json", body)
	if err != nil {
		u := ChatUsage{Provider: model.Provider, Model: model.ID, DurationMs: time.Since(started).Milliseconds()}
		if c.OnCall != nil {
			c.OnCall(ctx, u, err)
		}
		return "", u, err
	}
	var answer struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int      `json:"prompt_tokens"`
			CompletionTokens int      `json:"completion_tokens"`
			Cost             *float64 `json:"cost"`
			EstimatedCost    *float64 `json:"estimated_cost"`
		} `json:"usage"`
	}
	if json.Unmarshal(out, &answer) != nil || len(answer.Choices) == 0 {
		u := ChatUsage{Provider: model.Provider, Model: model.ID, DurationMs: time.Since(started).Milliseconds()}
		if c.OnCall != nil {
			c.OnCall(ctx, u, ErrProviderDown)
		}
		return "", u, ErrProviderDown
	}
	usage := ChatUsage{
		Provider:     model.Provider,
		Model:        model.ID,
		InputTokens:  answer.Usage.PromptTokens,
		OutputTokens: answer.Usage.CompletionTokens,
		FinishReason: answer.Choices[0].FinishReason,
		DurationMs:   time.Since(started).Milliseconds(),
	}
	switch {
	case answer.Usage.Cost != nil && *answer.Usage.Cost >= 0:
		usage.Cost = *answer.Usage.Cost
	case answer.Usage.EstimatedCost != nil && *answer.Usage.EstimatedCost >= 0:
		usage.Cost = *answer.Usage.EstimatedCost
		usage.CostEstimated = true
	case usage.InputTokens > 0 || usage.OutputTokens > 0:
		if est, ok := EstimateCostUSD(model.Provider, model.ID, usage.InputTokens, usage.OutputTokens, 0); ok {
			usage.Cost = est
			usage.CostEstimated = true
		}
	}
	if c.OnUsage != nil {
		c.OnUsage(usage)
	}
	if c.OnCall != nil {
		c.OnCall(ctx, usage, nil)
	}
	return answer.Choices[0].Message.Content, usage, nil
}
