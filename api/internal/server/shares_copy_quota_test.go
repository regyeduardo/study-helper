package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// Spec 008 (T040, FR-022, FR-023, SC-007):
// Copy-shares for Drive/Local items are managed 100% by Go in R2, support all 4 deadlines (1d/3d/7d/never),
// count toward the 10 GB quota under "shares" ("Compartilhamentos"), appear in /v1/space/largest with kind="share_copy",
// refuse when quota is exceeded, and release quota + R2 objects immediately on stop or expiry.
func TestUS4CopySharesInQuotaAndSpaceLargest(t *testing.T) {
	h := newHarness(t)
	st, _ := setupFakeDrive(t, h)
	client, userID := h.account("enabled", true, "ana@test.local")
	seedDriveAuth(t, h, userID)

	// Seed a Drive note with text and media
	st.names["drv-t1"] = "nota.md"
	st.files["drv-t1"] = []byte("# Nota compartilhada do Drive")
	st.names["drv-m1"] = "audio.mp3"
	st.files["drv-m1"] = []byte("AUDIO-BYTES-1234567890")
	now := ts(h.now)
	refJSON, _ := json.Marshal(map[string]any{"textId": "drv-t1", "mediaId": "drv-m1", "mediaMime": "audio/mpeg", "mediaBytes": len(st.files["drv-m1"])})
	mediaJSON, _ := json.Marshal(map[string]any{"id": "drv-m1", "key": "drive:drv-m1", "mime": "audio/mpeg", "bytes": len(st.files["drv-m1"]), "status": "stored"})
	_, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, meta, parts, media, drive_ref, created_at, updated_at, rev, seq)
		VALUES (?, 'drv-note-1', 'file', 'audio', 'Reunião Drive', 'drive', '{}', '{}', ?, ?, ?, ?, 1, 1)`, userID, string(mediaJSON), string(refJSON), now, now)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Share Drive item with expiresIn = "never" (Permanente) -> allowed and counted in shares_bytes!
	sRes, sBody := h.do(client, call{method: http.MethodPost, path: "/v1/shares", body: map[string]any{
		"item":      "drv-note-1",
		"kind":      "entrada",
		"expiresIn": "never",
	}})
	if sRes.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/shares Drive Permanente = %d %v", sRes.StatusCode, sBody)
	}
	shareID := sBody["id"].(string)
	shareBytes := int64(sBody["bytes"].(float64))
	if sBody["live"] != false || sBody["sourcePlace"] != "drive" || shareBytes <= 0 {
		t.Fatalf("unexpected Drive copy share response: %v", sBody)
	}

	// 2. GET /v1/space reflects shares category and includes it in used, and CheckUsage preserves shares_bytes
	if err := h.srv.CheckUsage(context.Background()); err != nil {
		t.Fatalf("CheckUsage: %v", err)
	}
	spRes, spBody := h.do(client, call{method: http.MethodGet, path: "/v1/space"})
	if spRes.StatusCode != http.StatusOK || int64(spBody["shares"].(float64)) != shareBytes {
		t.Fatalf("GET /v1/space = %d %v, want shares=%d", spRes.StatusCode, spBody, shareBytes)
	}

	// 3. GET /v1/space/largest includes share_copy entry
	lgRes, lgBody := h.do(client, call{method: http.MethodGet, path: "/v1/space/largest"})
	if lgRes.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/space/largest = %d", lgRes.StatusCode)
	}
	foundCopy := false
	for _, raw := range lgBody["items"].([]any) {
		it := raw.(map[string]any)
		if it["kind"] == "share_copy" && it["shareId"] == shareID && int64(it["bytes"].(float64)) == shareBytes {
			foundCopy = true
		}
	}
	if !foundCopy {
		t.Fatalf("expected share_copy %s in /v1/space/largest, got %v", shareID, lgBody["items"])
	}

	// 4. Public GET /v1/shared/{id} serves copy snapshot without login
	pubRes, pubBody := h.do(h.browser(), call{method: http.MethodGet, path: "/v1/shared/" + shareID})
	if pubRes.StatusCode != http.StatusOK || pubBody["title"] != "Reunião Drive" {
		t.Fatalf("GET /v1/shared/%s = %d %v", shareID, pubRes.StatusCode, pubBody)
	}

	// 5. DELETE /v1/shares/{id} immediately removes copy objects and frees shares_bytes
	dRes, _ := h.do(client, call{method: http.MethodDelete, path: "/v1/shares/" + shareID})
	if dRes.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /v1/shares = %d", dRes.StatusCode)
	}
	_, spAfter := h.do(client, call{method: http.MethodGet, path: "/v1/space"})
	if int64(spAfter["shares"].(float64)) != 0 {
		t.Fatalf("after stop, shares = %v, want 0", spAfter["shares"])
	}

	// 6. Local copy-share with 1d expiry: counts in quota, then cleaned on expiry
	lRes, lBody := h.do(client, call{method: http.MethodPost, path: "/v1/shares", body: map[string]any{
		"item":      "local-1",
		"kind":      "file",
		"expiresIn": "1d",
		"localSnapshot": map[string]any{
			"title":   "Nota Local",
			"content": "# Conteúdo local compartilhado",
		},
	}})
	if lRes.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/shares Local 1d = %d %v", lRes.StatusCode, lBody)
	}
	localShareID := lBody["id"].(string)
	_, spLocal := h.do(client, call{method: http.MethodGet, path: "/v1/space"})
	if int64(spLocal["shares"].(float64)) <= 0 {
		t.Fatalf("expected shares > 0 for Local 1d copy, got %v", spLocal)
	}

	// Update local copy-share at the same URL via PUT /v1/shares/{id}
	uRes, uBody := h.do(client, call{method: http.MethodPut, path: "/v1/shares/" + localShareID, body: map[string]any{
		"localSnapshot": map[string]any{
			"title":   "Nota Local Atualizada",
			"content": "# Conteúdo local atualizado com mais texto",
		},
	}})
	if uRes.StatusCode != http.StatusOK || uBody["title"] != "Nota Local Atualizada" {
		t.Fatalf("PUT /v1/shares/%s = %d %v", localShareID, uRes.StatusCode, uBody)
	}

	// Quota check: fill remaining space -> next copy-share refused with 409 quota_exceeded
	_, _ = h.db.Exec(`UPDATE user SET media_bytes = ? WHERE id = ?`, spaceLimit, userID)
	qRes, qBody := h.do(client, call{method: http.MethodPost, path: "/v1/shares", body: map[string]any{
		"item":          "local-2",
		"kind":          "file",
		"expiresIn":     "3d",
		"localSnapshot": map[string]any{"title": "Grande", "content": "Texto"},
	}})
	if qRes.StatusCode != http.StatusConflict || qBody["error"] != "quota_exceeded" {
		t.Fatalf("expected 409 quota_exceeded, got %d %v", qRes.StatusCode, qBody)
	}

	// Advance clock past 1d expiry -> Clean() removes copy and releases shares_bytes
	h.now = h.now.Add(25 * time.Hour)
	if err := h.srv.Clean(context.Background()); err != nil {
		t.Fatalf("Clean: %v", err)
	}
	_, spExpired := h.do(client, call{method: http.MethodGet, path: "/v1/space"})
	if int64(spExpired["shares"].(float64)) != 0 {
		t.Fatalf("after expiry Clean, shares = %v, want 0", spExpired["shares"])
	}
	expPub, _ := h.do(h.browser(), call{method: http.MethodGet, path: "/v1/shared/" + localShareID})
	if expPub.StatusCode != http.StatusGone {
		t.Fatalf("expired copy share status = %d, want 410", expPub.StatusCode)
	}
	// PATCH after cleanup must return 409 share_copy_cleaned
	pRes, pBody := h.do(client, call{method: http.MethodPatch, path: "/v1/shares/" + localShareID, body: map[string]any{"expiresIn": "7d"}})
	if pRes.StatusCode != http.StatusConflict || pBody["error"] != "share_copy_cleaned" {
		t.Fatalf("PATCH cleaned copy share = %d %v, want 409 share_copy_cleaned", pRes.StatusCode, pBody)
	}
}
