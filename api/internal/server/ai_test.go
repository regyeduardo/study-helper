package server

import (
	"net/http"
	"strings"
	"testing"
)

// Spec 006/008: /v1/ai/config returns providers, admin choices, and model capabilities (never keys).
// Spec 008 (FR-014): the generic browser proxy /v1/ai/{provider}/{path...} is permanently closed (410 ai_proxy_closed).

func withAI(h *harness, keys map[string]string, origins map[string]string) {
	h.srv.cfg.AI = AIConfig{Keys: keys, Origins: origins}
}

func TestAIProxyIsClosed(t *testing.T) {
	h := newHarness(t)
	withAI(h, map[string]string{"deepinfra": "k", "openai": "k"}, nil)
	off, _ := h.account("enabled", false, "bia@exemplo.com")
	on, _ := h.account("enabled", true, "ana@exemplo.com")
	cases := map[string]struct {
		client *http.Client
		path   string
		status int
		code   string
	}{
		"no session":        {h.browser(), "/v1/ai/deepinfra/v1/openai/chat/completions", 401, ""},
		"structure off":     {off, "/v1/ai/deepinfra/v1/openai/chat/completions", 403, "app_disabled"},
		"closed for appOn":  {on, "/v1/ai/deepinfra/v1/openai/chat/completions", 410, "ai_proxy_closed"},
		"closed for openai": {on, "/v1/ai/openai/v1/chat/completions", 410, "ai_proxy_closed"},
	}
	for name, c := range cases {
		res, out := h.raw(c.client, http.MethodPost, c.path, []byte(`{}`), map[string]string{"Content-Type": "application/json"})
		if res.StatusCode != c.status || (c.code != "" && !strings.Contains(string(out), c.code)) {
			t.Fatalf("%s: %d %s", name, res.StatusCode, out)
		}
	}
}

func TestAIConfigAndAdmin(t *testing.T) {
	h := newHarness(t)
	withAI(h, map[string]string{"deepinfra": "k-deep", "anthropic": "k-anth"}, nil)
	ana, _ := h.account("enabled", true, "ana@exemplo.com")
	owner, ownerID := h.account("enabled", true, "dono@exemplo.com")
	if _, err := h.db.Exec(`UPDATE user SET email_verified = 1 WHERE id = ?`, ownerID); err != nil {
		t.Fatal(err)
	}

	uses := `{"uses":{"transcricao":{"provider":"deepinfra","model":"openai/whisper-large-v3-turbo"},"aula":{"provider":"anthropic","model":"claude"}}}`
	if res, out := h.raw(ana, http.MethodPut, "/v1/admin/ai", []byte(uses), map[string]string{"Content-Type": "application/json"}); res.StatusCode != 404 {
		t.Fatalf("only the administration account sets the app's AI (others see nothing there): %d %s", res.StatusCode, out)
	}
	if res, out := h.raw(owner, http.MethodPut, "/v1/admin/ai", []byte(uses), map[string]string{"Content-Type": "application/json"}); res.StatusCode != 200 {
		t.Fatalf("admin put: %d %s", res.StatusCode, out)
	}
	res, out := h.raw(owner, http.MethodGet, "/v1/admin/ai", nil, nil)
	if res.StatusCode != 200 || !strings.Contains(string(out), `"deepinfra"`) || !strings.Contains(string(out), "whisper-large-v3-turbo") {
		t.Fatalf("admin get: %d %s", res.StatusCode, out)
	}
	res, out = h.raw(ana, http.MethodGet, "/v1/ai/config", nil, nil)
	if res.StatusCode != 200 || !strings.Contains(string(out), `"anthropic"`) || !strings.Contains(string(out), `"transcricao"`) || !strings.Contains(string(out), `"capabilities"`) {
		t.Fatalf("config: %d %s", res.StatusCode, out)
	}
	if strings.Contains(string(out), "k-deep") || strings.Contains(string(out), "k-anth") {
		t.Fatalf("a key reached the browser: %s", out)
	}
	off, _ := h.account("enabled", false, "bia@exemplo.com")
	if res, _ := h.raw(off, http.MethodGet, "/v1/ai/config", nil, nil); res.StatusCode != 403 {
		t.Fatalf("config without the structure: %d", res.StatusCode)
	}
}
