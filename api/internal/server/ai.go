package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// Spec 006/008/009: the app's AI configuration, model capability catalog cache,
// hybrid fallback chain per use (admin manual fallbacks -> built-in recommended ladder),
// and centralized single-layer resilient execution with metrics recording.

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

// validAIUses lists all AiUse keys accepted in ai_uses.fallbacks.
var validAIUses = map[string]bool{
	"estudo": true, "aula": true, "explicacao": true, "prova": true, "web": true,
	"cartoes": true, "mapa": true, "tutor": true, "curso": true, "titulo": true,
	"midia": true, "transcricao": true, "tela": true, "ata": true,
}

var useParent = map[string]string{
	"aula": "estudo", "explicacao": "estudo", "prova": "estudo", "web": "estudo",
	"cartoes": "estudo", "mapa": "estudo", "tutor": "estudo", "curso": "estudo",
	"titulo": "estudo", "ata": "estudo",
	"transcricao": "midia", "tela": "midia",
	"contexto": "ata", "tarefas": "ata", "revisar": "ata", "semdono": "ata", "escrever": "ata",
}

func normalizeAIUse(use string) string {
	switch strings.ToLower(strings.TrimSpace(use)) {
	case "escrita":
		return "aula"
	case "artefato":
		return "titulo"
	default:
		return strings.ToLower(strings.TrimSpace(use))
	}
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

func (srv *Server) activeAIProviders() map[string]bool {
	out := map[string]bool{}
	for _, id := range srv.configuredAI() {
		out[id] = true
	}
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

func (srv *Server) invalidateAIChoiceCache() {
	srv.mu.Lock()
	srv.aiChoiceCached = nil
	srv.mu.Unlock()
}

// modelCapabilities describes what input modalities a configured model accepts (spec 008, FR-013; spec 009 FR-005).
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
	if strings.Contains(m, "whisper") || strings.Contains(m, "stt") || strings.Contains(m, "speech-to-text") || strings.Contains(m, "transcribe") {
		return modelCapabilities{Text: false, Image: false, Audio: true, Video: false, PDF: false}
	}
	if p == "gemini" || strings.Contains(m, "gemini") {
		return modelCapabilities{Text: true, Image: true, Audio: true, Video: true, PDF: true}
	}
	if p == "anthropic" || strings.Contains(m, "claude") {
		return modelCapabilities{Text: true, Image: true, Audio: false, Video: false, PDF: true}
	}
	if strings.Contains(m, "gpt-4o") || strings.Contains(m, "gpt-4.1") || strings.Contains(m, "gpt-5") || strings.Contains(m, "gpt-6") || strings.Contains(m, "o3") || strings.Contains(m, "o4") {
		audio := strings.Contains(m, "audio") || strings.Contains(m, "4o")
		return modelCapabilities{Text: true, Image: true, Audio: audio, Video: false, PDF: true}
	}
	if strings.Contains(m, "vl") || strings.Contains(m, "vision") || strings.Contains(m, "pixtral") || strings.Contains(m, "grok-2") || strings.Contains(m, "grok-3") || strings.Contains(m, "grok-4") || strings.Contains(m, "mimo") || strings.Contains(m, "omni") {
		video := strings.Contains(m, "qwen2.5-vl") || strings.Contains(m, "qwen3-vl") || strings.Contains(m, "mimo") || strings.Contains(m, "omni")
		audio := strings.Contains(m, "mimo") || strings.Contains(m, "omni")
		return modelCapabilities{Text: true, Image: true, Audio: audio, Video: video, PDF: false}
	}
	if strings.Contains(m, "voxtral") {
		return modelCapabilities{Text: true, Image: false, Audio: true, Video: false, PDF: false}
	}
	return modelCapabilities{Text: true}
}

// aiCapabilities returns capabilities keyed by model uid for all models chosen by the admin.
// Spec 009: fixes the `mid` JSON tag bug (previously read `id`, returning `{}` for real AiModels)
// and enriches with ModelCatalogCache when available.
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
			MID string `json:"mid"`
			ID  string `json:"id"` // legacy fallback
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
		modelID := m.MID
		if modelID == "" {
			modelID = m.ID
		}
		if m.UID == "" || modelID == "" {
			continue
		}
		pt := provType[m.PID]
		if pt == "" {
			pt = m.PID
		}
		caps := inferModelCapabilities(pt, modelID)
		if srv.catalog != nil && len(srv.cfg.AI.Origins) == 0 {
			// Non-blocking check only if already fetched or quick lookup
			if cached := srv.catalog.Lookup(context.Background(), pt, modelID); !cached.FetchedAt.IsZero() {
				if cached.SupportsImage != nil {
					caps.Image = *cached.SupportsImage
				}
				if cached.SupportsAudio != nil {
					caps.Audio = *cached.SupportsAudio
				}
				if cached.SupportsVideo != nil {
					caps.Video = *cached.SupportsVideo
				}
				if cached.SupportsPDF != nil {
					caps.PDF = *cached.SupportsPDF
				}
			}
		}
		out[m.UID] = caps
	}
	return out
}

// aiConfig: the providers the app's AI has, the model of each use, and each model's capabilities (spec 008/009). Never a key.
func (srv *Server) aiConfig(w http.ResponseWriter, r *http.Request, s *Session) {
	uses := srv.aiUses()
	writeJSON(w, http.StatusOK, map[string]any{"providers": srv.configuredAI(), "uses": uses, "capabilities": srv.aiCapabilities(uses)})
}

func (srv *Server) adminAI(w http.ResponseWriter, r *http.Request, s *Session) {
	uses := srv.aiUses()
	writeJSON(w, http.StatusOK, map[string]any{
		"providers":            srv.configuredAI(),
		"known":                AIProviders(),
		"uses":                 uses,
		"capabilities":         srv.aiCapabilities(uses),
		"recommendedFallbacks": ai.AllRecommendedByUse(srv.activeAIProviders()),
		"catalogStatus":        srv.catalog.Status(),
	})
}

func (srv *Server) adminRefreshCatalog(w http.ResponseWriter, r *http.Request, _ *Session) {
	if srv.catalog != nil {
		srv.catalog.RefreshAll(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{"catalogStatus": srv.catalog.Status()})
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
	// Validate optional fallbacks map if provided (max 5 unique uids per valid AiUse)
	if rawFB, has := body.Uses["fallbacks"]; has && len(rawFB) > 0 && string(rawFB) != "null" {
		var fb map[string][]string
		if json.Unmarshal(rawFB, &fb) != nil {
			fail(w, http.StatusBadRequest, "invalid_fallbacks", nil)
			return
		}
		cleaned := map[string][]string{}
		for use, list := range fb {
			if !validAIUses[use] {
				fail(w, http.StatusBadRequest, "invalid_fallback_use", map[string]any{"use": use})
				return
			}
			seen := map[string]bool{}
			var uniq []string
			for _, uid := range list {
				uid = strings.TrimSpace(uid)
				if uid == "" || seen[uid] {
					continue
				}
				seen[uid] = true
				uniq = append(uniq, uid)
				if len(uniq) == 5 {
					break
				}
			}
			if len(uniq) > 0 {
				cleaned[use] = uniq
			}
		}
		cleanedRaw, _ := json.Marshal(cleaned)
		body.Uses["fallbacks"] = cleanedRaw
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
	srv.invalidateAIChoiceCache()
	if srv.catalog != nil {
		srv.catalog.Invalidate("")
	}
	writeJSON(w, http.StatusOK, map[string]any{"uses": json.RawMessage(uses)})
}

// ---------- Hybrid Fallback Chain & Resilient Execution (Spec 009 FR-025, FR-026, Q1) ----------

type aiTarget struct {
	UID      string
	Provider string
	Model    string
}

type fallbackInfo struct {
	used      bool
	fromModel string
	reason    string
}

const maxFallbackChainLen = 3

// ResolveFallbackChain builds the ordered candidate list (up to 3 models: 1 primary + up to 2 reserves)
// using hybrid mode: admin manual fallbacks[use] (or parent use) first, else built-in recommended ladder
// filtered by providers with active keys on the server.
func (srv *Server) ResolveFallbackChain(use, explicitPick string) []aiTarget {
	use = normalizeAIUse(use)
	choice := srv.aiChoice()
	active := srv.activeAIProviders()
	cfg := srv.goAI()

	var chain []aiTarget
	seen := map[string]bool{}
	add := func(uid, provider, model string) {
		if len(chain) >= maxFallbackChainLen {
			return
		}
		provider = strings.ToLower(strings.TrimSpace(provider))
		model = strings.TrimSpace(model)
		if provider == "" || model == "" {
			return
		}
		if !active[provider] || cfg.Asks(provider) != nil {
			return
		}
		key := provider + "\x00" + strings.ToLower(model)
		if seen[key] {
			return
		}
		seen[key] = true
		chain = append(chain, aiTarget{UID: uid, Provider: provider, Model: model})
	}

	// 1. Primary model (explicitPick -> own use -> parent chain -> estudo)
	if explicitPick != "" {
		if p, m := choice.target(explicitPick); p != "" {
			add(explicitPick, p, m)
		}
	}
	if len(chain) == 0 {
		uid := choice.resolveUID(use)
		if p, m := choice.target(uid); p != "" {
			add(uid, p, m)
		}
	}

	// 2. Manual reserves configured in Admin › IA do app (own use, else parent use)
	manualList := choice.Fallbacks[use]
	if len(manualList) == 0 {
		if parent := useParent[use]; parent != "" {
			manualList = choice.Fallbacks[parent]
			if len(manualList) == 0 {
				if grand := useParent[parent]; grand != "" {
					manualList = choice.Fallbacks[grand]
				}
			}
		}
	}
	addedManual := 0
	for _, uid := range manualList {
		if p, m := choice.target(uid); p != "" {
			before := len(chain)
			add(uid, p, m)
			if len(chain) > before {
				addedManual++
			}
		}
	}

	// 3. Built-in recommended ladder (ONLY when no manual reserves were configured/eligible for this use)
	if addedManual == 0 {
		for _, rec := range ai.RecommendedForUse(use, active) {
			add("", rec.Provider, rec.Model)
		}
	}

	return chain
}

func classifyFailureReason(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "429") || strings.Contains(msg, "rate"):
		return "rate_limit"
	case strings.Contains(msg, "500") || strings.Contains(msg, "502") || strings.Contains(msg, "503") || strings.Contains(msg, "504") || strings.Contains(msg, "529") || strings.Contains(msg, "erro no servidor"):
		return "provider_5xx"
	case strings.Contains(msg, "cortada") || strings.Contains(msg, "length") || strings.Contains(msg, "trunc"):
		return "truncated"
	case strings.Contains(msg, "json") || strings.Contains(msg, "vazio") || strings.Contains(msg, "inválid") || strings.Contains(msg, "formato"):
		return "invalid_output"
	default:
		return "network"
	}
}

// AskWithFallback executes a text AI call across the resolved hybrid fallback chain,
// handling truncation expansion (finish_reason == "length") and recording metrics for every call.
func (srv *Server) AskWithFallback(
	ctx context.Context,
	use, explicitPick, user, system string,
	o transcribe.AskOptions,
	validate func(text string, usage transcribe.Usage) error,
) (string, transcribe.Usage, fallbackInfo, error) {
	return srv.runWithFallback(ctx, use, explicitPick, user, system, o, nil, validate)
}

// StreamWithFallback executes a streaming AI call across the resolved hybrid fallback chain.
func (srv *Server) StreamWithFallback(
	ctx context.Context,
	use, explicitPick, user, system string,
	o transcribe.AskOptions,
	onDelta func(string),
	validate func(text string, usage transcribe.Usage) error,
) (string, transcribe.Usage, fallbackInfo, error) {
	return srv.runWithFallback(ctx, use, explicitPick, user, system, o, onDelta, validate)
}

func (srv *Server) runWithFallback(
	ctx context.Context,
	use, explicitPick, user, system string,
	o transcribe.AskOptions,
	onDelta func(string),
	validate func(text string, usage transcribe.Usage) error,
) (string, transcribe.Usage, fallbackInfo, error) {
	chain := srv.ResolveFallbackChain(use, explicitPick)
	if len(chain) == 0 {
		return "", transcribe.Usage{}, fallbackInfo{}, errors.New("nenhum modelo de IA configurado no servidor para este uso")
	}
	cfg := srv.goAI()
	primaryModel := chain[0].Model
	var lastErr error
	var lastReason string

	for i, target := range chain {
		if ctx.Err() != nil {
			return "", transcribe.Usage{}, fallbackInfo{}, ctx.Err()
		}
		fb := fallbackInfo{
			used:      i > 0,
			fromModel: "",
			reason:    "",
		}
		if i > 0 {
			fb.fromModel = primaryModel
			fb.reason = lastReason
		}

		callOpts := o
		var extraEvents []string
		var text string
		var usage transcribe.Usage
		var err error

		// Up to 2 automatic truncation expansions on the same model if Finish == "length" (e.g. 12k -> 24k -> 48k)
		for truncTry := 0; truncTry < 3; truncTry++ {
			if onDelta != nil {
				text, usage, err = cfg.StreamMeasured(target.Provider, target.Model)(ctx, user, system, callOpts, onDelta)
			} else {
				text, usage, err = cfg.Measured(target.Provider, target.Model)(ctx, user, system, callOpts)
			}
			if err != nil {
				break
			}
			if usage.Finish == "length" && truncTry < 2 {
				baseMax := callOpts.MaxTokens
				if baseMax <= 0 {
					baseMax = 16384
				}
				nextMax := min(65536, baseMax*2)
				if nextMax > baseMax {
					callOpts.MaxTokens = nextMax
					if callOpts.JSONMode && strings.TrimSpace(text) != "" {
						callOpts.JSONMode = false
						callOpts.JSONSchema = nil
						if callOpts.Extra == nil {
							callOpts.Extra = map[string]any{}
						}
						callOpts.Extra["response_format"] = nil
					}
					extraEvents = append(extraEvents, "truncated_recovered")
					continue
				}
			}
			break
		}

		if err == nil && strings.TrimSpace(text) == "" {
			err = errors.New("a IA respondeu vazio")
		}
		if err == nil && validate != nil {
			err = validate(text, usage)
		}

		if err == nil {
			srv.metrics.RecordUsage(ctx, usage, fb, extraEvents, nil)
			return text, usage, fb, nil
		}

		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return "", usage, fb, ctx.Err()
		}
		srv.metrics.RecordUsage(ctx, usage, fb, extraEvents, err)
		lastErr = err
		lastReason = classifyFailureReason(err)
	}
	return "", transcribe.Usage{}, fallbackInfo{}, lastErr
}

// aiTokens reads the provider's own count of tokens in its answer as it passes (legacy helper kept for tests).
type aiTokens struct {
	tail          []byte
	input, output int64
}

var (
	aiInputTokens  = regexp.MustCompile(`"(?:prompt_tokens|input_tokens|promptTokenCount)"\s*:\s*(\d+)`)
	aiOutputTokens = regexp.MustCompile(`"(?:completion_tokens|output_tokens|candidatesTokenCount)"\s*:\s*(\d+)`)
)

func (t *aiTokens) read(chunk []byte) {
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
