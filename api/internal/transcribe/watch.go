package transcribe

import (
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

// T207: a YouTube link as video in the writer's call (src/controllers/ai.controller.ts, watchesLink and geminiVideoChat): OpenRouter
// takes the video_url part as it is (ContentPart.Raw); Google Gemini, whose OpenAI door takes no video, is asked by its own API with the
// link as file_data (public videos only).

// videoLink is the link of a part that is a video (video_url), or "".
func (p ContentPart) videoLink() string {
	switch video := p.Raw["video_url"].(type) {
	case map[string]string:
		return video["url"]
	case map[string]any:
		link, _ := video["url"].(string)
		return link
	}
	return ""
}

// watches says a part is a video to watch by its link.
func watches(parts []ContentPart) bool {
	for _, part := range parts {
		if part.videoLink() != "" {
			return true
		}
	}
	return false
}

// watchGemini asks Gemini's own API (geminiVideoChat), trying again what is worth it.
func (c Config) watchGemini(ctx context.Context, model string, parts []ContentPart, system string, temperature float64, maxTokens int) (string, Usage, error) {
	turn := make([]map[string]any, 0, len(parts))
	for _, part := range parts {
		if link := part.videoLink(); link != "" {
			turn = append(turn, map[string]any{"file_data": map[string]string{"file_uri": link}})
			continue
		}
		turn = append(turn, map[string]any{"text": part.Text})
	}
	generation := map[string]any{"maxOutputTokens": maxTokens, "temperature": temperature}
	if strings.Contains(strings.ToLower(system), "json") {
		generation["responseMimeType"] = "application/json"
	}
	body, err := json.Marshal(map[string]any{"system_instruction": map[string]any{"parts": []map[string]string{{"text": system}}}, "contents": []map[string]any{{"role": "user", "parts": turn}}, "generationConfig": generation})
	if err != nil {
		return "", Usage{}, err
	}
	address := c.origin("gemini") + "/v1beta/models/" + strings.TrimPrefix(model, "models/") + ":generateContent"
	raw, err := c.postGoogle(ctx, address, body)
	if err != nil {
		return "", Usage{}, err
	}
	var answer struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		Usage struct {
			Input  int `json:"promptTokenCount"`
			Output int `json:"candidatesTokenCount"`
		} `json:"usageMetadata"`
	}
	if json.Unmarshal(raw, &answer) != nil || len(answer.Candidates) == 0 {
		return "", Usage{}, errors.New("a IA respondeu vazio")
	}
	var text strings.Builder
	for _, candidate := range answer.Candidates {
		for _, part := range candidate.Content.Parts {
			if !part.Thought {
				text.WriteString(part.Text)
			}
		}
	}
	usage := Usage{Input: answer.Usage.Input, Output: answer.Usage.Output}
	if usage.Input == 0 && usage.Output == 0 {
		usage = Usage{Input: int(math.Round(float64(len([]rune(system))) / 4)), Output: int(math.Round(float64(len([]rune(text.String()))) / 4)), Estimated: true}
	}
	return text.String(), usage, nil
}

func (c Config) postGoogle(ctx context.Context, address string, body []byte) ([]byte, error) {
	var last error
	for attempt := 0; attempt < c.Retries; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(time.Duration(1<<attempt) * time.Second):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		status, raw, err := c.askGoogle(ctx, address, body)
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case err != nil:
			last = errors.New("a IA (Google Gemini) não respondeu")
		case status < 200 || status > 299:
			last = fmt.Errorf("a IA (Google Gemini) recusou o vídeo do YouTube (%d); só vídeo público funciona. %s", status, googleReason(raw))
			if status != http.StatusTooManyRequests && status < 500 {
				return nil, last
			}
		default:
			return raw, nil
		}
	}
	return nil, last
}

func (c Config) askGoogle(ctx context.Context, address string, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, heardLimit)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-goog-api-key", c.Keys["gemini"])
	response, err := c.HTTP.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	return response.StatusCode, raw, err
}

// googleReason is what Google says of the refusal (errorText).
func googleReason(raw []byte) string {
	var said struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &said) == nil && said.Error.Message != "" {
		return said.Error.Message
	}
	detail := []rune(strings.TrimSpace(string(raw)))
	return string(detail[:min(len(detail), 300)])
}

// TakesNoVideo says the provider's list of models says the model takes no video (the app's mediaOfModel(...).video === false: a list that
// says nothing, or cannot be read, refuses nothing). Only OpenRouter's says it, of the providers a YouTube link goes to.
func (c Config) TakesNoVideo(ctx context.Context, provider, model string) bool {
	if provider != "openrouter" {
		return false
	}
	if c.Catalog != nil {
		capInfo := c.Catalog.Lookup(ctx, provider, model)
		if capInfo.SupportsVideo != nil {
			return !*capInfo.SupportsVideo
		}
	}
	c = c.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin(provider)+catalogPaths[provider], nil)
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
	var list struct {
		Data []struct {
			ID           string `json:"id"`
			Architecture struct {
				Input *modalities `json:"input_modalities"`
			} `json:"architecture"`
		} `json:"data"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 64<<20)).Decode(&list) != nil {
		return false
	}
	for _, row := range list.Data {
		if row.ID == model {
			return row.Architecture.Input != nil && !row.Architecture.Input.has("video")
		}
	}
	return false
}
