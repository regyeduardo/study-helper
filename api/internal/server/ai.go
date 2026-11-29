package server

import (
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Spec 006: the app's AI for the people with the structure on (spec 003, FR-027, FR-032). The browser calls
// /v1/ai/{provider}/{path...} with the provider's own path, no key; the server sends it on to the provider with the key of the env
// (AI_KEY_<PROVIDER>) and streams the answer back. The key never reaches the browser. The administration account chooses, per use,
// the model everyone with the structure uses (app_settings "ai_uses").

// AIConfig is the app's AI: the providers' keys (from the env only) and, in the tests, other addresses for them.
type AIConfig struct {
	Keys    map[string]string
	Origins map[string]string
}

// aiOrigins are the providers of src/lib/ai/providers.ts ("Personalizado" never: it has no fixed address).
var aiOrigins = map[string]string{
	"deepinfra":  "https://api.deepinfra.com",
	"openrouter": "https://openrouter.ai",
	"vercel":     "https://ai-gateway.vercel.sh",
	"deepseek":   "https://api.deepseek.com",
	"xai":        "https://api.x.ai",
	"anthropic":  "https://api.anthropic.com",
	"mistral":    "https://api.mistral.ai",
	"openai":     "https://api.openai.com",
	"gemini":     "https://generativelanguage.googleapis.com",
	"groq":       "https://api.groq.com",
	"together":   "https://api.together.xyz",
}

// AIProviders are the provider ids the server knows, for the env.
func AIProviders() []string {
	out := make([]string, 0, len(aiOrigins))
	for id := range aiOrigins {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

const maxAIUsesBytes = 64 << 10

// what the browser sends that never goes to the provider: its keys, its cookies and the request's own path
var aiDropped = map[string]bool{"Authorization": true, "X-Api-Key": true, "X-Goog-Api-Key": true, "Cookie": true, "Origin": true, "Referer": true, "X-Estudo": true, "Host": true, "Connection": true, "Content-Length": true, "Accept-Encoding": true}

func (srv *Server) aiOrigin(provider string) (string, bool) {
	if origin, ok := srv.cfg.AI.Origins[provider]; ok {
		return origin, true
	}
	origin, ok := aiOrigins[provider]
	return origin, ok
}

// configuredAI is the providers with a key in the env, in order.
func (srv *Server) configuredAI() []string {
	out := []string{}
	for id, key := range srv.cfg.AI.Keys {
		if _, known := srv.aiOrigin(id); known && key != "" {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// aiProxy is permanently closed in spec 008 (FR-014): all AI calls run inside dedicated Go server operations.
func (srv *Server) aiProxy(w http.ResponseWriter, r *http.Request, s *Session) {
	fail(w, http.StatusGone, "ai_proxy_closed", map[string]any{"message": "As chamadas de IA são executadas diretamente pelas operações do servidor."})
}

// aiUses is what the administration chose for each use, as kept ({} when nothing yet).
func (srv *Server) aiUses() json.RawMessage {
	var value string
	if err := srv.db.QueryRow(`SELECT value FROM app_settings WHERE key = 'ai_uses'`).Scan(&value); err != nil || value == "" {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(value)
}

// modelCapabilities describes what input modalities a configured model accepts (spec 008, FR-013).
type modelCapabilities struct {
	Text  bool `json:"text"`
	Image bool `json:"image"`
	Audio bool `json:"audio"`
	Video bool `json:"video"`
	PDF   bool `json:"pdf"`
}

func inferModelCapabilities(provider, modelID string) modelCapabilities {
	p := strings.ToLower(strings.TrimSpace(provider))
	m := strings.ToLower(strings.TrimSpace(modelID))
	// Pure speech-to-text models (Whisper, Voxtral-transcribe, Deepgram, etc.)
	if strings.Contains(m, "whisper") || strings.Contains(m, "stt") || strings.Contains(m, "speech-to-text") || strings.Contains(m, "transcribe") {
		return modelCapabilities{Text: false, Image: false, Audio: true, Video: false, PDF: false}
	}
	// Gemini family: full multimodal (text, image, audio, video, pdf)
	if p == "gemini" || strings.Contains(m, "gemini") {
		return modelCapabilities{Text: true, Image: true, Audio: true, Video: true, PDF: true}
	}
	// Claude 3/3.5/3.7/4 family: text, image, pdf
	if p == "anthropic" || strings.Contains(m, "claude") {
		return modelCapabilities{Text: true, Image: true, Audio: false, Video: false, PDF: true}
	}
	// OpenAI GPT-4o / GPT-4.1 / GPT-5 / o3 / o4 multimodal
	if strings.Contains(m, "gpt-4o") || strings.Contains(m, "gpt-4.1") || strings.Contains(m, "gpt-5") || strings.Contains(m, "o3") || strings.Contains(m, "o4") {
		audio := strings.Contains(m, "audio") || strings.Contains(m, "4o")
		return modelCapabilities{Text: true, Image: true, Audio: audio, Video: false, PDF: true}
	}
	// Qwen-VL / Pixtral / Llama-Vision / Grok-vision / Mistral-small-3.1+
	if strings.Contains(m, "vl") || strings.Contains(m, "vision") || strings.Contains(m, "pixtral") || strings.Contains(m, "grok-2") || strings.Contains(m, "grok-3") || strings.Contains(m, "grok-4") {
		video := strings.Contains(m, "qwen2.5-vl") || strings.Contains(m, "qwen3-vl")
		return modelCapabilities{Text: true, Image: true, Audio: false, Video: video, PDF: false}
	}
	// Voxtral chat/audio models
	if strings.Contains(m, "voxtral") {
		return modelCapabilities{Text: true, Image: false, Audio: true, Video: false, PDF: false}
	}
	return modelCapabilities{Text: true}
}

// aiCapabilities returns capabilities keyed by model uid (and provider:id) for all models chosen by the admin.
func (srv *Server) aiCapabilities(usesRaw json.RawMessage) map[string]modelCapabilities {
	out := map[string]modelCapabilities{}
	var uses struct {
		Providers []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"providers"`
		Models []struct {
			UID string `json:"uid"`
			PID string `json:"pid"`
			ID  string `json:"id"`
		} `json:"models"`
	}
	if json.Unmarshal(usesRaw, &uses) != nil {
		return out
	}
	provType := map[string]string{}
	for _, p := range uses.Providers {
		if p.Type != "" {
			provType[p.ID] = p.Type
		} else {
			provType[p.ID] = p.ID
		}
	}
	for _, m := range uses.Models {
		if m.UID == "" || m.ID == "" {
			continue
		}
		pt := provType[m.PID]
		if pt == "" {
			pt = m.PID
		}
		out[m.UID] = inferModelCapabilities(pt, m.ID)
	}
	return out
}

// aiConfig: the providers the app's AI has, the model of each use, and each model's capabilities (spec 008, FR-013). Never a key.
func (srv *Server) aiConfig(w http.ResponseWriter, r *http.Request, s *Session) {
	uses := srv.aiUses()
	writeJSON(w, http.StatusOK, map[string]any{"providers": srv.configuredAI(), "uses": uses, "capabilities": srv.aiCapabilities(uses)})
}

func (srv *Server) adminAI(w http.ResponseWriter, r *http.Request, s *Session) {
	uses := srv.aiUses()
	writeJSON(w, http.StatusOK, map[string]any{"providers": srv.configuredAI(), "known": AIProviders(), "uses": uses, "capabilities": srv.aiCapabilities(uses)})
}

func (srv *Server) adminSetAI(w http.ResponseWriter, r *http.Request, s *Session) {
	raw, ok := readBody(r, maxAIUsesBytes)
	var body struct {
		Uses map[string]json.RawMessage `json:"uses"`
	}
	if !ok || json.Unmarshal(raw, &body) != nil || body.Uses == nil {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	uses, err := json.Marshal(body.Uses)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	if _, err := srv.db.Exec(`INSERT INTO app_settings (key, value) VALUES ('ai_uses', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, string(uses)); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"uses": json.RawMessage(uses)})
}

// aiTokens reads the provider's own count of tokens in its answer as it passes: the names of OpenAI and the like, of Anthropic and of
// Gemini. The streams send the count again as it grows and the total at the end, so the last number of each kind wins.
type aiTokens struct {
	tail          []byte
	input, output int64
}

var (
	aiInputTokens  = regexp.MustCompile(`"(?:prompt_tokens|input_tokens|promptTokenCount)"\s*:\s*(\d+)`)
	aiOutputTokens = regexp.MustCompile(`"(?:completion_tokens|output_tokens|candidatesTokenCount)"\s*:\s*(\d+)`)
)

func (t *aiTokens) read(chunk []byte) {
	// the end of the last piece goes along, for a name cut between two pieces
	window := append(t.tail, chunk...)
	for _, match := range aiInputTokens.FindAllSubmatch(window, -1) {
		t.input, _ = strconv.ParseInt(string(match[1]), 10, 64)
	}
	for _, match := range aiOutputTokens.FindAllSubmatch(window, -1) {
		t.output, _ = strconv.ParseInt(string(match[1]), 10, 64)
	}
	t.tail = append([]byte(nil), window[max(0, len(window)-64):]...)
}

func (srv *Server) countAIUse(userID string, tokens *aiTokens) {
	day := srv.now().UTC().Format("2006-01-02")
	_, _ = srv.db.Exec(`INSERT INTO ai_usage (user_id, day, calls, input_tokens, output_tokens) VALUES (?, ?, 1, ?, ?)
		ON CONFLICT (user_id, day) DO UPDATE SET calls = calls + 1, input_tokens = input_tokens + excluded.input_tokens, output_tokens = output_tokens + excluded.output_tokens`,
		userID, day, tokens.input, tokens.output)
}
