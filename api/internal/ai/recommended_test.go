package ai

import "testing"

func TestRecommendedFallbacksFilteredByActiveKeys(t *testing.T) {
	active := map[string]bool{"deepinfra": true, "openrouter": true}
	rungs := RecommendedForUse("estudo", active)
	if len(rungs) < 2 {
		t.Fatalf("expected >= 2 recommended rungs for estudo, got %d", len(rungs))
	}
	for _, r := range rungs {
		if !active[r.Provider] {
			t.Fatalf("unexpected inactive provider %q in recommended rungs", r.Provider)
		}
	}

	// Only openrouter active -> excludes deepinfra
	onlyOR := RecommendedForUse("estudo", map[string]bool{"openrouter": true})
	if len(onlyOR) == 0 {
		t.Fatal("expected openrouter rungs for estudo")
	}
	for _, r := range onlyOR {
		if r.Provider != "openrouter" {
			t.Fatalf("expected only openrouter, got %q", r.Provider)
		}
	}

	// Cost estimation helper works for known recommended models
	cost, ok := EstimateCostUSD("deepinfra", "deepseek-ai/DeepSeek-V4-Flash-0731", 1_000_000, 1_000_000, 0)
	if !ok || cost <= 0 {
		t.Fatalf("expected positive estimated cost for deepseek-v4-flash, got cost=%v ok=%v", cost, ok)
	}
}
