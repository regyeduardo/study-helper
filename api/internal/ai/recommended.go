package ai

import "strings"

// RecommendedModel represents one rung in the app's built-in fallback ladder for a use.
type RecommendedModel struct {
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	Name             string  `json:"name"`
	InputPricePer1M  float64 `json:"-"`
	OutputPricePer1M float64 `json:"-"`
}

var (
	recDeepSeekDI = RecommendedModel{Provider: "deepinfra", Model: "deepseek-ai/DeepSeek-V4-Flash-0731", Name: "DeepSeek V4 Flash 0731", InputPricePer1M: 0.06, OutputPricePer1M: 0.18}
	recDeepSeekOR = RecommendedModel{Provider: "openrouter", Model: "deepseek/deepseek-v4-flash-0731", Name: "DeepSeek V4 Flash 0731", InputPricePer1M: 0.046, OutputPricePer1M: 0.30}
	recDeepSeek41 = RecommendedModel{Provider: "openrouter", Model: "deepseek/deepseek-v4.1-flash-1017", Name: "DeepSeek V4.1 Flash 1017", InputPricePer1M: 0.15, OutputPricePer1M: 0.60}
	recMiMoDI     = RecommendedModel{Provider: "deepinfra", Model: "XiaomiMiMo/MiMo-V2.6-Flash", Name: "MiMo-V2.6-Flash", InputPricePer1M: 0.14, OutputPricePer1M: 0.28}
	recGLMOR      = RecommendedModel{Provider: "openrouter", Model: "z-ai/glm-5.3-flash", Name: "GLM-5.3-Flash", InputPricePer1M: 0.15, OutputPricePer1M: 0.50}
	recGemmaOR    = RecommendedModel{Provider: "openrouter", Model: "google/gemma-4-26b-a4b-it", Name: "Gemma 4 26B A4B", InputPricePer1M: 0.068, OutputPricePer1M: 0.225}
	recHaikuOR    = RecommendedModel{Provider: "openrouter", Model: "anthropic/claude-haiku-5.5", Name: "Claude Haiku 5.5", InputPricePer1M: 0.10, OutputPricePer1M: 0.50}
	recLunaOR     = RecommendedModel{Provider: "openrouter", Model: "openai/gpt-6-luna", Name: "GPT-6 Luna", InputPricePer1M: 0.10, OutputPricePer1M: 0.50}
	recOmniOR     = RecommendedModel{Provider: "openrouter", Model: "qwen/qwen3.8-omni-flash", Name: "Qwen3.8 Omni Flash", InputPricePer1M: 0.15, OutputPricePer1M: 0.47}
	recGeminiLite = RecommendedModel{Provider: "openrouter", Model: "google/gemini-3.5-flash-lite", Name: "Gemini 3.5 Flash-Lite", InputPricePer1M: 0.30, OutputPricePer1M: 2.50}
	recGemini38   = RecommendedModel{Provider: "openrouter", Model: "google/gemini-3.8-flash", Name: "Gemini 3.8 Flash", InputPricePer1M: 0.75, OutputPricePer1M: 3.75}
	recHaikuDir   = RecommendedModel{Provider: "anthropic", Model: "claude-haiku-4-5", Name: "Claude Haiku 4.5", InputPricePer1M: 0.80, OutputPricePer1M: 4.00}
	recSonnetDir  = RecommendedModel{Provider: "anthropic", Model: "claude-sonnet-4-5", Name: "Claude Sonnet 4.5", InputPricePer1M: 3.00, OutputPricePer1M: 15.00}
	recGPTMiniDir = RecommendedModel{Provider: "openai", Model: "gpt-4.1-mini", Name: "GPT-4.1 Mini", InputPricePer1M: 0.40, OutputPricePer1M: 1.60}
	recGeminiDir  = RecommendedModel{Provider: "gemini", Model: "gemini-2.5-flash", Name: "Gemini 2.5 Flash", InputPricePer1M: 0.15, OutputPricePer1M: 0.60}
)

// Built-in recommended fallback ladders per AiUse (mirrored from src/lib/ai/recommendations.ts,
// excluding score-0 rungs like GLM on Ata and supplemented with direct provider options when active).
var recommendedByUse = map[string][]RecommendedModel{
	"estudo":     {recDeepSeekDI, recGLMOR, recGemmaOR, recMiMoDI, recGemini38, recGPTMiniDir, recGeminiDir, recHaikuDir},
	"aula":       {recDeepSeekDI, recGLMOR, recGemini38, recGPTMiniDir, recGeminiDir, recSonnetDir},
	"explicacao": {recDeepSeekDI, recGLMOR, recGemini38, recGPTMiniDir, recGeminiDir, recHaikuDir},
	"prova":      {recDeepSeekDI, recGLMOR, recMiMoDI, recGPTMiniDir, recGeminiDir, recHaikuDir},
	"web":        {recDeepSeekOR, recLunaOR, recGeminiLite},
	"cartoes":    {recDeepSeekDI, recGLMOR, recMiMoDI, recGPTMiniDir, recGeminiDir, recHaikuDir},
	"mapa":       {recDeepSeekDI, recGLMOR, recMiMoDI, recGPTMiniDir, recGeminiDir, recHaikuDir},
	"tutor":      {recDeepSeekDI, recHaikuOR, recMiMoDI, recHaikuDir, recGPTMiniDir, recGeminiDir},
	"curso":      {recDeepSeekDI, recDeepSeek41, recGLMOR, recGemini38, recGPTMiniDir},
	"titulo":     {recDeepSeekDI, recDeepSeekOR, recGemmaOR, recHaikuDir, recGPTMiniDir, recGeminiDir},
	"midia":      {recMiMoDI, recOmniOR, recGeminiLite, recGemini38, recGeminiDir},
	"tela":       {recGemini38, recMiMoDI, recGLMOR, recGeminiDir, recGPTMiniDir, recHaikuDir},
	"ata":        {recLunaOR, recGemini38, recGemmaOR, recDeepSeekDI, recDeepSeekOR, recGPTMiniDir, recGeminiDir, recSonnetDir},
	// Ata steps inherit the Ata ladder
	"contexto": {recLunaOR, recGemini38, recGemmaOR, recDeepSeekDI, recGPTMiniDir, recGeminiDir},
	"tarefas":  {recLunaOR, recGemini38, recGemmaOR, recDeepSeekDI, recGPTMiniDir, recGeminiDir},
	"revisar":  {recLunaOR, recGemini38, recGemmaOR, recDeepSeekDI, recGPTMiniDir, recGeminiDir},
	"semdono":  {recLunaOR, recGemini38, recGemmaOR, recDeepSeekDI, recGPTMiniDir, recGeminiDir},
	"escrever": {recLunaOR, recGemini38, recGemmaOR, recDeepSeekDI, recGPTMiniDir, recGeminiDir},
}

var knownPrices = []RecommendedModel{
	recDeepSeekDI, recDeepSeekOR, recDeepSeek41, recMiMoDI, recGLMOR,
	recGemmaOR, recHaikuOR, recLunaOR, recOmniOR, recGeminiLite,
	recGemini38, recHaikuDir, recSonnetDir, recGPTMiniDir, recGeminiDir,
}

// RecommendedForUse returns the built-in fallback ladder for a use filtered to providers with active keys.
func RecommendedForUse(use string, activeProviders map[string]bool) []RecommendedModel {
	u := strings.ToLower(strings.TrimSpace(use))
	rungs := recommendedByUse[u]
	if len(rungs) == 0 {
		rungs = recommendedByUse["estudo"]
	}
	var out []RecommendedModel
	for _, r := range rungs {
		if activeProviders[r.Provider] {
			out = append(out, r)
		}
	}
	return out
}

// AllRecommendedByUse returns a map of all uses' built-in ladders filtered by activeProviders (for Admin display).
func AllRecommendedByUse(activeProviders map[string]bool) map[string][]RecommendedModel {
	uses := []string{"estudo", "aula", "explicacao", "prova", "web", "cartoes", "mapa", "tutor", "curso", "titulo", "midia", "tela", "ata"}
	out := make(map[string][]RecommendedModel, len(uses))
	for _, u := range uses {
		out[u] = RecommendedForUse(u, activeProviders)
	}
	return out
}

// EstimateCostUSD estimates USD cost for (provider, model) using the built-in price table
// when the provider response and live catalog did not supply exact pricing.
func EstimateCostUSD(provider, model string, inputTokens, outputTokens, cachedInputTokens int) (float64, bool) {
	p := strings.ToLower(strings.TrimSpace(provider))
	m := strings.ToLower(strings.TrimSpace(model))
	for _, item := range knownPrices {
		if item.Provider == p && strings.ToLower(item.Model) == m {
			billableInput := inputTokens - cachedInputTokens
			if billableInput < 0 {
				billableInput = 0
			}
			// Cached input is typically billed at ~10-25% of base input price
			cost := (float64(billableInput)*item.InputPricePer1M + float64(cachedInputTokens)*item.InputPricePer1M*0.2 + float64(outputTokens)*item.OutputPricePer1M) / 1e6
			return cost, true
		}
	}
	return 0, false
}
