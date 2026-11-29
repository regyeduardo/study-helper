package transcribe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

const anthropicVersion = "2023-06-01"

func anthropicStopReason(stop string) string {
	switch stop {
	case "max_tokens":
		return "length"
	case "end_turn", "tool_use", "stop_sequence":
		return "stop"
	default:
		return stop
	}
}

func (c Config) askAnthropic(ctx context.Context, model, user, system string, o AskOptions, onDelta func(string)) (string, Usage, error) {
	started := time.Now()
	maxTokens := o.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}
	limit := o.Timeout
	if limit <= 0 {
		limit = 5 * time.Minute
	}

	body := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
	}
	if o.Temperature != nil {
		body["temperature"] = *o.Temperature
	} else {
		body["temperature"] = defaultTemperature
	}

	// System prompt (with explicit ephemeral cache_control when CacheSystem or SharedPrefix is set)
	if strings.TrimSpace(system) != "" {
		sysBlock := map[string]any{"type": "text", "text": system}
		if o.CacheSystem || o.SharedPrefix != "" {
			sysBlock["cache_control"] = map[string]string{"type": "ephemeral"}
		}
		body["system"] = []map[string]any{sysBlock}
	}

	// User content blocks (shared prefix cached separately before task-specific prompt)
	userBlocks := []map[string]any{}
	if strings.TrimSpace(o.SharedPrefix) != "" {
		userBlocks = append(userBlocks, map[string]any{
			"type":          "text",
			"text":          o.SharedPrefix,
			"cache_control": map[string]string{"type": "ephemeral"},
		})
	}
	userBlocks = append(userBlocks, map[string]any{"type": "text", "text": user})
	body["messages"] = []map[string]any{{"role": "user", "content": userBlocks}}

	// Native structured output via forced tool_use when JSONSchema is provided and non-streaming
	useToolSchema := o.JSONSchema != nil && onDelta == nil
	if useToolSchema {
		name := o.JSONSchema.Name
		if name == "" {
			name = "structured_output"
		}
		body["tools"] = []map[string]any{{
			"name":         name,
			"description":  "Return the structured JSON output matching the schema.",
			"input_schema": o.JSONSchema.Schema,
		}}
		body["tool_choice"] = map[string]any{"type": "tool", "name": name}
	}

	for key, value := range o.Extra {
		if value == nil {
			delete(body, key)
		} else {
			body[key] = value
		}
	}

	url := c.origin("anthropic") + "/v1/messages"
	headers := map[string]string{
		"x-api-key":         c.Keys["anthropic"],
		"anthropic-version": anthropicVersion,
		"content-type":      "application/json",
	}

	if onDelta != nil {
		body["stream"] = true
		reqBytes, _ := json.Marshal(body)
		return c.streamAnthropic(ctx, url, headers, model, user, system, reqBytes, limit, started, onDelta)
	}

	reqBytes, _ := json.Marshal(body)
	raw, attempts, err := c.postWithHeaders(ctx, url, headers, limit, func() (io.Reader, string) {
		return bytes.NewReader(reqBytes), "application/json"
	}, "a IA")
	if err != nil {
		return "", Usage{Provider: "anthropic", Model: model, Attempts: attempts, DurationMs: time.Since(started).Milliseconds()}, err
	}

	text, usage, err := parseAnthropicResponse(raw)
	if err != nil {
		return "", Usage{Provider: "anthropic", Model: model, Attempts: attempts, DurationMs: time.Since(started).Milliseconds()}, err
	}
	usage.Provider = "anthropic"
	usage.Model = model
	usage.Attempts = attempts
	usage.DurationMs = time.Since(started).Milliseconds()
	if usage.Input == 0 && usage.Output == 0 {
		usage.Input = int(math.Round(float64(len([]rune(user))+len([]rune(system))+len([]rune(o.SharedPrefix))) / 4))
		usage.Output = int(math.Round(float64(len([]rune(text))) / 4))
		usage.Estimated = true
	}
	c.notifyUsage(usage)
	return text, usage, nil
}

func parseAnthropicResponse(raw []byte) (string, Usage, error) {
	var resp struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		Usage struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Content) == 0 {
		return "", Usage{}, errors.New("a IA respondeu vazio")
	}
	var text strings.Builder
	for _, block := range resp.Content {
		if block.Type == "tool_use" && len(block.Input) > 0 {
			text.Reset()
			text.Write(block.Input)
			break
		}
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	totalInput := resp.Usage.InputTokens + resp.Usage.CacheReadInputTokens + resp.Usage.CacheCreationInputTokens
	usage := Usage{
		Input:       totalInput,
		Output:      resp.Usage.OutputTokens,
		CachedInput: resp.Usage.CacheReadInputTokens,
		CacheWrite:  resp.Usage.CacheCreationInputTokens,
		Finish:      anthropicStopReason(resp.StopReason),
	}
	return text.String(), usage, nil
}

func (c Config) streamAnthropic(ctx context.Context, url string, headers map[string]string, model, user, system string, reqBytes []byte, limit time.Duration, started time.Time, onDelta func(string)) (string, Usage, error) {
	resp, attempts, cancel, err := c.openStream(ctx, url, headers, limit, reqBytes, "a IA")
	if err != nil {
		return "", Usage{Provider: "anthropic", Model: model, Attempts: attempts, DurationMs: time.Since(started).Milliseconds()}, err
	}
	defer resp.Body.Close()
	defer cancel()

	if ct := strings.ToLower(resp.Header.Get("Content-Type")); !strings.Contains(ct, "text/event-stream") {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if readErr != nil {
			return "", Usage{Provider: "anthropic", Model: model, Attempts: attempts, DurationMs: time.Since(started).Milliseconds()}, readErr
		}
		text, usage, parseErr := parseAnthropicResponse(raw)
		if parseErr != nil {
			return "", Usage{Provider: "anthropic", Model: model, Attempts: attempts, DurationMs: time.Since(started).Milliseconds()}, parseErr
		}
		usage.Provider = "anthropic"
		usage.Model = model
		usage.Attempts = attempts
		usage.DurationMs = time.Since(started).Milliseconds()
		if text != "" {
			ms := time.Since(started).Milliseconds()
			usage.TTFTMs = &ms
			onDelta(text)
		}
		c.notifyUsage(usage)
		return text, usage, nil
	}

	var full strings.Builder
	var usage Usage
	usage.Provider = "anthropic"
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
		var ev struct {
			Type    string `json:"type"`
			Message struct {
				Usage struct {
					InputTokens              int `json:"input_tokens"`
					CacheReadInputTokens     int `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
			Delta struct {
				Type       string `json:"type"`
				Text       string `json:"text"`
				StopReason string `json:"stop_reason"`
			} `json:"delta"`
			Usage struct {
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "message_start":
			u := ev.Message.Usage
			usage.Input = u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
			usage.CachedInput = u.CacheReadInputTokens
			usage.CacheWrite = u.CacheCreationInputTokens
		case "content_block_delta":
			if ev.Delta.Type == "text_delta" && ev.Delta.Text != "" {
				if usage.TTFTMs == nil {
					ms := time.Since(started).Milliseconds()
					usage.TTFTMs = &ms
				}
				full.WriteString(ev.Delta.Text)
				onDelta(ev.Delta.Text)
			}
		case "message_delta":
			if ev.Delta.StopReason != "" {
				usage.Finish = anthropicStopReason(ev.Delta.StopReason)
			}
			if ev.Usage.OutputTokens > 0 {
				usage.Output = ev.Usage.OutputTokens
			}
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		usage.DurationMs = time.Since(started).Milliseconds()
		return full.String(), usage, err
	}
	text := full.String()
	usage.DurationMs = time.Since(started).Milliseconds()
	if usage.Input == 0 && usage.Output == 0 {
		usage.Input = int(math.Round(float64(len([]rune(user))+len([]rune(system))) / 4))
		usage.Output = int(math.Round(float64(len([]rune(text))) / 4))
		usage.Estimated = true
	}
	c.notifyUsage(usage)
	return text, usage, nil
}

func (c Config) seeAnthropic(ctx context.Context, model string, maxTokens int, limit time.Duration, images []string, prompt string, spend func(float64)) (string, string, error) {
	started := time.Now()
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	content := make([]map[string]any, 0, len(images)+1)
	for _, img := range images {
		mime, b64 := splitDataURL(img)
		if b64 != "" {
			content = append(content, map[string]any{
				"type": "image",
				"source": map[string]string{
					"type":       "base64",
					"media_type": mime,
					"data":       b64,
				},
			})
		} else {
			content = append(content, map[string]any{
				"type":   "image",
				"source": map[string]string{"type": "url", "url": img},
			})
		}
	}
	content = append(content, map[string]any{"type": "text", "text": prompt})
	reqBytes, _ := json.Marshal(map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"messages":   []map[string]any{{"role": "user", "content": content}},
	})
	headers := map[string]string{
		"x-api-key":         c.Keys["anthropic"],
		"anthropic-version": anthropicVersion,
		"content-type":      "application/json",
	}
	raw, attempts, err := c.postWithHeaders(ctx, c.origin("anthropic")+"/v1/messages", headers, limit, func() (io.Reader, string) {
		return bytes.NewReader(reqBytes), "application/json"
	}, "o modelo de visão")
	if err != nil {
		return "", "", err
	}
	text, usage, err := parseAnthropicResponse(raw)
	if err != nil {
		return "", "", err
	}
	usage.Provider = "anthropic"
	usage.Model = model
	usage.Attempts = attempts
	usage.DurationMs = time.Since(started).Milliseconds()
	if usage.Cost > 0 && spend != nil {
		spend(usage.Cost)
	}
	c.notifyUsage(usage)
	return text, usage.Finish, nil
}

func splitDataURL(raw string) (string, string) {
	if !strings.HasPrefix(raw, "data:") {
		return "", ""
	}
	rest := strings.TrimPrefix(raw, "data:")
	semi := strings.Index(rest, ";base64,")
	if semi <= 0 {
		return "", ""
	}
	mime := rest[:semi]
	data := rest[semi+len(";base64,"):]
	if mime == "" || data == "" {
		return "", ""
	}
	return mime, data
}

func retryDelay(attempt int, retryAfterHeader string) time.Duration {
	if s := strings.TrimSpace(retryAfterHeader); s != "" {
		if secs, err := time.ParseDuration(s + "s"); err == nil && secs >= 0 {
			if secs > 15*time.Second {
				return 15 * time.Second
			}
			return secs
		}
		if t, err := http.ParseTime(s); err == nil {
			d := time.Until(t)
			if d < 0 {
				return 0
			}
			if d > 15*time.Second {
				return 15 * time.Second
			}
			return d
		}
	}
	// Exponential backoff with light deterministic jitter: ~1.2s after try 1, ~2.4s after try 2
	base := time.Duration(1<<(attempt-1)) * time.Second
	jitter := time.Duration((time.Now().UnixNano()%500)+100) * time.Millisecond
	d := base + jitter
	if d > 15*time.Second {
		d = 15 * time.Second
	}
	return d
}

func isRetryableStatus(code int) bool {
	return code == http.StatusRequestTimeout ||
		code == http.StatusTooManyRequests ||
		code == 529 ||
		code >= 500
}

func formatDetail(raw []byte) string {
	detail := strings.TrimSpace(string(raw))
	if runes := []rune(detail); len(runes) > 300 {
		detail = string(runes[:300]) + "…"
	}
	return detail
}

func (c Config) notifyUsage(u Usage) {
	if c.OnUsage != nil {
		c.OnUsage(u)
	}
}

func (c Config) openStream(ctx context.Context, url string, headers map[string]string, limit time.Duration, reqBytes []byte, who string) (*http.Response, int, context.CancelFunc, error) {
	var last error
	retries := c.Retries
	if retries <= 0 {
		retries = 3
	}
	var lastRetryAfter string
	for attempt := 0; attempt < retries; attempt++ {
		if attempt > 0 {
			delay := retryDelay(attempt, lastRetryAfter)
			if delay > 0 {
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					return nil, attempt, func() {}, ctx.Err()
				}
			}
		}
		tryCtx, cancel := context.WithTimeout(ctx, limit)
		req, err := http.NewRequestWithContext(tryCtx, http.MethodPost, url, bytes.NewReader(reqBytes))
		if err != nil {
			cancel()
			return nil, attempt + 1, func() {}, err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			cancel()
			if ctx.Err() != nil {
				return nil, attempt + 1, func() {}, ctx.Err()
			}
			last = errRetry{fmt.Errorf("%s não respondeu", who)}
			lastRetryAfter = ""
			continue
		}
		if isRetryableStatus(resp.StatusCode) {
			lastRetryAfter = resp.Header.Get("Retry-After")
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			cancel()
			last = errRetry{fmt.Errorf("%s está com erro no servidor (%d)", who, resp.StatusCode)}
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			resp.Body.Close()
			cancel()
			return nil, attempt + 1, func() {}, fmt.Errorf("a chave %s foi recusada", who)
		}
		if resp.StatusCode >= 300 {
			out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			cancel()
			return nil, attempt + 1, func() {}, &Refused{Who: who, Status: resp.StatusCode, Detail: formatDetail(out)}
		}
		return resp, attempt + 1, cancel, nil
	}
	return nil, retries, func() {}, last
}
