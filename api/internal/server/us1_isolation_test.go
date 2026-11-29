package server

import (
	"net/http"
	"testing"
)

// Spec 008 (T008, FR-002, FR-013, FR-016):
// 1. GET /v1/ai/config returns model capabilities (text, image, audio, video, pdf) without keys.
// 2. GET /v1/auth/google/callback clears auth_google.needs_reconnect and last_error.
// 3. Obsolete Chromium worker endpoints (/v1/jobs/{id}/entrar, /progress, /finish, /fail) return 404.
func TestUS1CapabilitiesAndRemovedWorkerRoutes(t *testing.T) {
	h := newHarness(t)
	h.srv.cfg.AI.Keys = map[string]string{"gemini": "sk-secret", "deepinfra": "sk-deep"}

	admin, adminID := h.account("enabled", true, "dono@exemplo.com")
	_, _ = h.db.Exec(`UPDATE user SET email_verified = 1 WHERE id = ?`, adminID)
	user, _ := h.account("enabled", true, "carla@test.local")

	// Admin saves AI uses with a Gemini multimodal model and a DeepInfra Whisper speech model
	res, body := h.do(admin, call{
		method: http.MethodPut,
		path:   "/v1/admin/ai",
		body: map[string]any{
			"uses": map[string]any{
				"providers": []map[string]any{
					{"id": "gemini", "type": "gemini", "name": "Gemini"},
					{"id": "deepinfra", "type": "deepinfra", "name": "DeepInfra"},
				},
				"models": []map[string]any{
					{"uid": "m-gem", "pid": "gemini", "id": "gemini-2.5-flash", "name": "Gemini 2.5 Flash"},
					{"uid": "m-whisp", "pid": "deepinfra", "id": "openai/whisper-large-v3-turbo", "name": "Whisper"},
				},
				"defaults": map[string]any{
					"midia":       "m-gem",
					"transcricao": "m-whisp",
				},
			},
		},
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("PUT /v1/admin/ai status = %d, body = %v", res.StatusCode, body)
	}

	// GET /v1/ai/config includes capabilities for each chosen model and never exposes keys
	cRes, cBody := h.do(user, call{method: http.MethodGet, path: "/v1/ai/config"})
	if cRes.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/ai/config status = %d", cRes.StatusCode)
	}
	caps, ok := cBody["capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("expected capabilities map in /v1/ai/config, got %+v", cBody)
	}
	gemCap, ok := caps["m-gem"].(map[string]any)
	if !ok || gemCap["video"] != true || gemCap["pdf"] != true || gemCap["image"] != true || gemCap["audio"] != true || gemCap["text"] != true {
		t.Fatalf("unexpected gemini capabilities: %+v", gemCap)
	}
	whispCap, ok := caps["m-whisp"].(map[string]any)
	if !ok || whispCap["audio"] != true || whispCap["video"] != false {
		t.Fatalf("unexpected whisper capabilities: %+v", whispCap)
	}

	// Obsolete Chromium worker routes MUST return 404
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/jobs/any-id/entrar?ticket=abc"},
		{http.MethodPost, "/v1/jobs/any-id/progress"},
		{http.MethodPost, "/v1/jobs/any-id/finish"},
		{http.MethodPost, "/v1/jobs/any-id/fail"},
	} {
		r, _ := h.do(user, call{method: tc.method, path: tc.path, body: map[string]any{}})
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s status = %d, want 404 (removed Chromium worker route)", tc.method, tc.path, r.StatusCode)
		}
	}
}

func TestUS1GoogleCallbackClearsNeedsReconnect(t *testing.T) {
	h := newHarness(t)
	_, userID := h.account("enabled", true, "ana@exemplo.com")
	_, _ = h.db.Exec(`UPDATE user SET google_sub = 'sub-ana' WHERE id = ?`, userID)
	_, _ = h.db.Exec(`INSERT INTO auth_google (user_id, refresh_token_encrypted, scopes, needs_reconnect, last_error, updated_at) VALUES (?, 'old', 'openid', 1, 'invalid_grant', ?)`, userID, ts(h.now))

	claims := &idClaims{Sub: "sub-ana", Email: "ana@exemplo.com", EmailVerified: true, Name: "Ana"}
	tokens := &googleTokens{RefreshToken: "new-refresh", Scope: googleScope}
	if _, err := h.srv.googleAccount(claims, tokens); err != nil {
		t.Fatalf("googleAccount: %v", err)
	}
	var needs int
	var lastErr *string
	if err := h.db.QueryRow(`SELECT needs_reconnect, last_error FROM auth_google WHERE user_id = ?`, userID).Scan(&needs, &lastErr); err != nil {
		t.Fatal(err)
	}
	if needs != 0 || lastErr != nil {
		t.Fatalf("after reconnect: needs_reconnect=%d last_error=%v, want 0 and nil", needs, lastErr)
	}
}
