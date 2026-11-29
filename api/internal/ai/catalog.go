package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultCatalogTTL         = 30 * time.Minute
	catalogErrorRetryCooldown = 5 * time.Minute
	catalogFetchTimeout       = 15 * time.Second
	maxCatalogBytes           = 64 << 20
)

// ModelCapabilities describes cached provider-reported and runtime-observed capabilities of a model.
type ModelCapabilities struct {
	Provider            string
	ModelID             string
	ContextLength       int
	MaxOutputTokens     int
	SupportsAudio       *bool
	SupportsVideo       *bool
	SupportsImage       *bool
	SupportsPDF         *bool
	SupportsStructured  *bool
	SupportsReasoning   *bool
	SupportsPromptCache bool
	InputPricePer1M     *float64
	OutputPricePer1M    *float64
	CacheReadPricePer1M *float64
	FetchedAt           time.Time
}

type providerCatalog struct {
	models      map[string]ModelCapabilities
	fetchedAt   time.Time
	lastAttempt time.Time
	lastErr     string
}

type inflightFetch struct {
	done chan struct{}
}

// ModelCatalogCache caches provider model catalogs in memory (30m TTL) with singleflight
// deduplication, stale-on-error resilience, and runtime capability downgrade memorization.
type ModelCatalogCache struct {
	http    *http.Client
	origins map[string]string
	keys    map[string]string
	ttl     time.Duration
	now     func() time.Time

	mu       sync.RWMutex
	catalogs map[string]*providerCatalog
	inflight map[string]*inflightFetch

	// Runtime-discovered negative flags (provider + "\x00" + model)
	rejectsTemp map[string]bool
	noSchema    map[string]bool
	noReasoning map[string]bool
}

var defaultCatalogOrigins = map[string]string{
	"openrouter": "https://openrouter.ai",
	"deepinfra":  "https://api.deepinfra.com",
	"openai":     "https://api.openai.com",
	"deepseek":   "https://api.deepseek.com",
	"xai":        "https://api.x.ai",
	"mistral":    "https://api.mistral.ai",
	"groq":       "https://api.groq.com",
	"together":   "https://api.together.xyz",
	"vercel":     "https://ai-gateway.vercel.sh",
	"gemini":     "https://generativelanguage.googleapis.com",
	"anthropic":  "https://api.anthropic.com",
}

var catalogEndpoints = map[string]string{
	"openrouter": "/api/v1/models",
	"deepinfra":  "/models/list",
	"openai":     "/v1/models",
	"deepseek":   "/models",
	"xai":        "/v1/language-models",
	"mistral":    "/v1/models",
	"groq":       "/openai/v1/models",
	"together":   "/v1/models",
	"vercel":     "/v1/models",
}

// NewModelCatalogCache creates an in-memory model catalog cache.
func NewModelCatalogCache(client *http.Client, origins, keys map[string]string) *ModelCatalogCache {
	if client == nil {
		client = &http.Client{Timeout: catalogFetchTimeout}
	}
	orig := make(map[string]string, len(defaultCatalogOrigins))
	for k, v := range defaultCatalogOrigins {
		orig[k] = v
	}
	for k, v := range origins {
		if strings.TrimSpace(v) != "" {
			orig[strings.ToLower(strings.TrimSpace(k))] = strings.TrimRight(strings.TrimSpace(v), "/")
		}
	}
	kcopy := make(map[string]string, len(keys))
	for k, v := range keys {
		kcopy[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	return &ModelCatalogCache{
		http:        client,
		origins:     orig,
		keys:        kcopy,
		ttl:         defaultCatalogTTL,
		now:         time.Now,
		catalogs:    make(map[string]*providerCatalog),
		inflight:    make(map[string]*inflightFetch),
		rejectsTemp: make(map[string]bool),
		noSchema:    make(map[string]bool),
		noReasoning: make(map[string]bool),
	}
}

// Lookup returns cached capabilities for (provider, modelID), refreshing once per TTL via singleflight.
// If refresh fails, it safely returns the last valid cached entry (or empty struct) without failing the caller.
func (c *ModelCatalogCache) Lookup(ctx context.Context, provider, modelID string) ModelCapabilities {
	if c == nil {
		return ModelCapabilities{Provider: provider, ModelID: modelID}
	}
	p := strings.ToLower(strings.TrimSpace(provider))
	m := strings.TrimSpace(modelID)
	if p == "" || m == "" {
		return ModelCapabilities{Provider: p, ModelID: m}
	}

	c.ensureFresh(ctx, p, false)

	c.mu.RLock()
	defer c.mu.RUnlock()
	if cat := c.catalogs[p]; cat != nil {
		if found, ok := cat.models[m]; ok {
			return found
		}
		// Case-insensitive fallback lookup
		low := strings.ToLower(m)
		for k, v := range cat.models {
			if strings.ToLower(k) == low {
				return v
			}
		}
	}
	return ModelCapabilities{Provider: p, ModelID: m}
}

// Invalidate marks a provider (or all providers if empty) for refresh on next access.
func (c *ModelCatalogCache) Invalidate(provider string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		for _, cat := range c.catalogs {
			cat.fetchedAt = time.Time{}
			cat.lastAttempt = time.Time{}
		}
		return
	}
	if cat := c.catalogs[p]; cat != nil {
		cat.fetchedAt = time.Time{}
		cat.lastAttempt = time.Time{}
	}
}

// RefreshAll forces refresh of all configured providers in parallel.
func (c *ModelCatalogCache) RefreshAll(ctx context.Context) {
	if c == nil {
		return
	}
	var wg sync.WaitGroup
	for p, key := range c.keys {
		if key == "" {
			continue
		}
		if _, ok := catalogEndpoints[p]; !ok {
			continue
		}
		wg.Add(1)
		go func(prov string) {
			defer wg.Done()
			c.ensureFresh(ctx, prov, true)
		}(p)
	}
	wg.Wait()
}

// Status returns per-provider cache status for the Admin UI.
func (c *ModelCatalogCache) Status() map[string]map[string]any {
	out := map[string]map[string]any{}
	if c == nil {
		return out
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for p, cat := range c.catalogs {
		item := map[string]any{
			"models": len(cat.models),
		}
		if !cat.fetchedAt.IsZero() {
			item["fetchedAt"] = cat.fetchedAt.UTC().Format(time.RFC3339)
		}
		if cat.lastErr != "" {
			item["lastError"] = cat.lastErr
		}
		out[p] = item
	}
	return out
}

func capKey(provider, model string) string {
	return strings.ToLower(strings.TrimSpace(provider)) + "\x00" + strings.TrimSpace(model)
}

func (c *ModelCatalogCache) MarkRejectsTemperature(provider, model string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.rejectsTemp[capKey(provider, model)] = true
	c.mu.Unlock()
}

func (c *ModelCatalogCache) RejectsTemperature(provider, model string) bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.rejectsTemp[capKey(provider, model)]
}

func (c *ModelCatalogCache) MarkNoJSONSchema(provider, model string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.noSchema[capKey(provider, model)] = true
	c.mu.Unlock()
}

func (c *ModelCatalogCache) NoJSONSchema(provider, model string) bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.noSchema[capKey(provider, model)]
}

func (c *ModelCatalogCache) MarkNoReasoning(provider, model string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.noReasoning[capKey(provider, model)] = true
	c.mu.Unlock()
}

func (c *ModelCatalogCache) NoReasoning(provider, model string) bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.noReasoning[capKey(provider, model)]
}

func (c *ModelCatalogCache) ensureFresh(ctx context.Context, provider string, force bool) {
	endpoint, ok := catalogEndpoints[provider]
	if !ok {
		return
	}
	origin := c.origins[provider]
	if origin == "" {
		return
	}
	now := c.now()

	c.mu.Lock()
	cat := c.catalogs[provider]
	if !force && cat != nil {
		if !cat.fetchedAt.IsZero() && now.Sub(cat.fetchedAt) < c.ttl {
			c.mu.Unlock()
			return
		}
		if !cat.lastAttempt.IsZero() && now.Sub(cat.lastAttempt) < catalogErrorRetryCooldown && cat.lastErr != "" {
			c.mu.Unlock()
			return
		}
	}
	if inf := c.inflight[provider]; inf != nil {
		c.mu.Unlock()
		select {
		case <-inf.done:
		case <-ctx.Done():
		}
		return
	}
	inf := &inflightFetch{done: make(chan struct{})}
	c.inflight[provider] = inf
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.inflight, provider)
		close(inf.done)
		c.mu.Unlock()
	}()

	fetchCtx, cancel := context.WithTimeout(ctx, catalogFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, origin+endpoint, nil)
	if err != nil {
		c.recordErr(provider, now, err.Error())
		return
	}
	if key := c.keys[provider]; key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.recordErr(provider, now, err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.recordErr(provider, now, resp.Status)
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogBytes))
	if err != nil {
		c.recordErr(provider, now, err.Error())
		return
	}
	parsed := parseCatalogBody(provider, body, now)
	if len(parsed) == 0 {
		c.recordErr(provider, now, "empty catalog")
		return
	}

	c.mu.Lock()
	c.catalogs[provider] = &providerCatalog{
		models:      parsed,
		fetchedAt:   now,
		lastAttempt: now,
	}
	c.mu.Unlock()
}

func (c *ModelCatalogCache) recordErr(provider string, now time.Time, msg string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cat := c.catalogs[provider]
	if cat == nil {
		cat = &providerCatalog{models: map[string]ModelCapabilities{}}
		c.catalogs[provider] = cat
	}
	cat.lastAttempt = now
	cat.lastErr = msg
}

func parseCatalogBody(provider string, body []byte, now time.Time) map[string]ModelCapabilities {
	out := make(map[string]ModelCapabilities)
	var items []map[string]any
	var wrapped map[string]any
	if json.Unmarshal(body, &wrapped) == nil {
		for _, field := range []string{"data", "models", "language_models"} {
			if raw, ok := wrapped[field].([]any); ok {
				for _, entry := range raw {
					if m, ok := entry.(map[string]any); ok {
						items = append(items, m)
					}
				}
				break
			}
		}
	} else {
		var list []map[string]any
		if json.Unmarshal(body, &list) == nil {
			items = list
		}
	}

	for _, item := range items {
		id := firstNonEmptyString(item, "id", "model_name", "name")
		if id == "" {
			continue
		}
		mc := ModelCapabilities{
			Provider:            provider,
			ModelID:             id,
			ContextLength:       intField(item, "context_length", "context_window", "max_context_length"),
			MaxOutputTokens:     intField(item, "max_output_tokens", "max_completion_tokens"),
			SupportsPromptCache: provider == "anthropic" || provider == "openai" || provider == "deepseek" || provider == "openrouter",
			FetchedAt:           now,
		}
		if top, ok := item["top_provider"].(map[string]any); ok && mc.MaxOutputTokens == 0 {
			mc.MaxOutputTokens = intField(top, "max_completion_tokens")
		}

		// Modalities (OpenRouter architecture.input_modalities, Vercel/xAI input_modalities, DeepInfra tags/type)
		mods := extractModalities(item)
		if len(mods) > 0 {
			mc.SupportsAudio = boolPtr(mods["audio"])
			mc.SupportsVideo = boolPtr(mods["video"])
			mc.SupportsImage = boolPtr(mods["image"])
			mc.SupportsPDF = boolPtr(mods["file"] || mods["pdf"])
		}

		// Supported parameters (OpenRouter supported_parameters)
		if params, ok := item["supported_parameters"].([]any); ok && len(params) > 0 {
			var hasStructured, hasReasoning bool
			for _, p := range params {
				s, _ := p.(string)
				switch strings.ToLower(s) {
				case "structured_outputs", "response_format":
					hasStructured = true
				case "reasoning", "include_reasoning", "reasoning_effort":
					hasReasoning = true
				}
			}
			mc.SupportsStructured = boolPtr(hasStructured)
			mc.SupportsReasoning = boolPtr(hasReasoning)
		}

		// Pricing (OpenRouter prompt/completion per token; DeepInfra pricing cents/dollars)
		if pricing, ok := item["pricing"].(map[string]any); ok {
			if pIn, ok := parseFloat(pricing["prompt"]); ok && pIn >= 0 {
				v := pIn * 1e6
				mc.InputPricePer1M = &v
			} else if pIn, ok := parseFloat(pricing["input"]); ok && pIn >= 0 {
				v := pIn * 1e6
				mc.InputPricePer1M = &v
			}
			if pOut, ok := parseFloat(pricing["completion"]); ok && pOut >= 0 {
				v := pOut * 1e6
				mc.OutputPricePer1M = &v
			} else if pOut, ok := parseFloat(pricing["output"]); ok && pOut >= 0 {
				v := pOut * 1e6
				mc.OutputPricePer1M = &v
			}
			if pCache, ok := parseFloat(pricing["input_cache_read"]); ok && pCache >= 0 {
				v := pCache * 1e6
				mc.CacheReadPricePer1M = &v
			}
		}

		out[id] = mc
	}
	return out
}

func extractModalities(item map[string]any) map[string]bool {
	mods := map[string]bool{}
	collect := func(raw any) {
		arr, ok := raw.([]any)
		if !ok {
			return
		}
		for _, v := range arr {
			if s, ok := v.(string); ok {
				mods[strings.ToLower(strings.TrimSpace(s))] = true
			}
		}
	}
	if arch, ok := item["architecture"].(map[string]any); ok {
		collect(arch["input_modalities"])
	}
	collect(item["input_modalities"])
	if caps, ok := item["capabilities"].(map[string]any); ok {
		for k, v := range caps {
			if b, ok := v.(bool); ok && b {
				lk := strings.ToLower(k)
				if strings.Contains(lk, "audio") {
					mods["audio"] = true
				}
				if strings.Contains(lk, "video") {
					mods["video"] = true
				}
				if strings.Contains(lk, "vision") || strings.Contains(lk, "image") {
					mods["image"] = true
				}
			}
		}
	}
	// DeepInfra tags
	if tags, ok := item["tags"].([]any); ok {
		for _, t := range tags {
			if s, ok := t.(string); ok {
				ls := strings.ToLower(s)
				if strings.Contains(ls, "audio") {
					mods["audio"] = true
				}
				if strings.Contains(ls, "video") {
					mods["video"] = true
				}
				if strings.Contains(ls, "vision") || strings.Contains(ls, "image") {
					mods["image"] = true
				}
			}
		}
	}
	return mods
}

func firstNonEmptyString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func intField(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if f, ok := parseFloat(m[k]); ok && f > 0 {
			return int(f)
		}
	}
	return 0
}

func parseFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func boolPtr(b bool) *bool {
	return &b
}
