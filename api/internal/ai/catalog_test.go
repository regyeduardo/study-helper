package ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestModelCatalogCacheTTLAndFallback(t *testing.T) {
	var hits atomic.Int32
	var fail atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": [
				{
					"id": "google/gemini-3.8-flash",
					"context_length": 1000000,
					"architecture": {"input_modalities": ["text", "image", "audio", "video", "file"]},
					"supported_parameters": ["structured_outputs", "reasoning"],
					"pricing": {"prompt": "0.00000075", "completion": "0.00000375"}
				}
			]
		}`))
	}))
	defer srv.Close()

	now := time.Date(2026, 11, 29, 5, 0, 0, 0, time.UTC)
	cache := NewModelCatalogCache(srv.Client(), map[string]string{"openrouter": srv.URL}, map[string]string{"openrouter": "sk-test"})
	cache.now = func() time.Time { return now }

	// First lookup fetches live catalog
	cap1 := cache.Lookup(context.Background(), "openrouter", "google/gemini-3.8-flash")
	if cap1.ContextLength != 1000000 {
		t.Fatalf("expected context 1000000, got %d", cap1.ContextLength)
	}
	if cap1.SupportsAudio == nil || !*cap1.SupportsAudio {
		t.Fatalf("expected audio=true, got %+v", cap1.SupportsAudio)
	}
	if cap1.SupportsVideo == nil || !*cap1.SupportsVideo {
		t.Fatalf("expected video=true, got %+v", cap1.SupportsVideo)
	}
	if cap1.InputPricePer1M == nil || *cap1.InputPricePer1M < 0.7 || *cap1.InputPricePer1M > 0.8 {
		t.Fatalf("expected input price ~0.75, got %v", cap1.InputPricePer1M)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 fetch, got %d", hits.Load())
	}

	// Second lookup within TTL hits memory cache
	now = now.Add(10 * time.Minute)
	_ = cache.Lookup(context.Background(), "openrouter", "google/gemini-3.8-flash")
	if hits.Load() != 1 {
		t.Fatalf("expected cached hit without refetch, got %d", hits.Load())
	}

	// After TTL expires, provider outage keeps last valid cached entry
	now = now.Add(25 * time.Minute)
	fail.Store(true)
	capAfterErr := cache.Lookup(context.Background(), "openrouter", "google/gemini-3.8-flash")
	if hits.Load() != 2 {
		t.Fatalf("expected 2nd fetch after TTL, got %d", hits.Load())
	}
	if capAfterErr.SupportsAudio == nil || !*capAfterErr.SupportsAudio {
		t.Fatalf("expected stale valid cache preserved on provider error, got %+v", capAfterErr)
	}

	// Runtime negative capability memorization
	cache.MarkRejectsTemperature("openai", "o3-mini")
	if !cache.RejectsTemperature("openai", "o3-mini") {
		t.Fatal("expected RejectsTemperature=true after mark")
	}
	cache.MarkNoJSONSchema("deepinfra", "some-model")
	if !cache.NoJSONSchema("deepinfra", "some-model") {
		t.Fatal("expected NoJSONSchema=true after mark")
	}
}
