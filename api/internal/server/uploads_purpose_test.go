package server

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Spec 008 (T006, contracts/api-auth-drive.md): /v1/me exposes hasGoogleDrive, driveReconnectRequired, driveIndexMigratedAt and space.shares.
func TestMeDriveAndSharesFields(t *testing.T) {
	h := newHarness(t)
	client, userID := h.account("enabled", true, "ana@test.local")

	// Existing Google account without auth_google row (logged in via legacy flow)
	if _, err := h.db.Exec(`UPDATE user SET google_sub = 'sub-ana', shares_bytes = 2048 WHERE id = ?`, userID); err != nil {
		t.Fatal(err)
	}

	res, body := h.do(client, call{method: http.MethodGet, path: "/v1/me"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	user := body["user"].(map[string]any)
	space := body["space"].(map[string]any)
	if user["hasGoogleDrive"] != false {
		t.Fatalf("hasGoogleDrive = %v, want false", user["hasGoogleDrive"])
	}
	if user["driveReconnectRequired"] != true {
		t.Fatalf("driveReconnectRequired = %v, want true", user["driveReconnectRequired"])
	}
	if user["driveIndexMigratedAt"] != nil {
		t.Fatalf("driveIndexMigratedAt = %v, want nil", user["driveIndexMigratedAt"])
	}
	if int64(space["shares"].(float64)) != 2048 {
		t.Fatalf("space.shares = %v, want 2048", space["shares"])
	}

	// Add valid auth_google row with drive.appdata scope -> hasGoogleDrive=true, driveReconnectRequired=false
	now := ts(h.now)
	if _, err := h.db.Exec(`INSERT INTO auth_google (user_id, refresh_token_encrypted, scopes, needs_reconnect, updated_at) VALUES (?, 'enc', 'openid email https://www.googleapis.com/auth/drive.appdata', 0, ?)`, userID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`UPDATE user SET drive_index_migrated_at = ? WHERE id = ?`, now, userID); err != nil {
		t.Fatal(err)
	}
	_, body2 := h.do(client, call{method: http.MethodGet, path: "/v1/me"})
	user2 := body2["user"].(map[string]any)
	if user2["hasGoogleDrive"] != true || user2["driveReconnectRequired"] != false {
		t.Fatalf("expected valid drive auth, got %+v", user2)
	}
	if user2["driveIndexMigratedAt"] != now {
		t.Fatalf("driveIndexMigratedAt = %v, want %s", user2["driveIndexMigratedAt"], now)
	}

	// Mark needs_reconnect = 1 -> driveReconnectRequired=true
	_, _ = h.db.Exec(`UPDATE auth_google SET needs_reconnect = 1 WHERE user_id = ?`, userID)
	_, body3 := h.do(client, call{method: http.MethodGet, path: "/v1/me"})
	user3 := body3["user"].(map[string]any)
	if user3["hasGoogleDrive"] != false || user3["driveReconnectRequired"] != true {
		t.Fatalf("expected reconnect required when needs_reconnect=1, got %+v", user3)
	}
}

// Spec 008 (T007, FR-009, FR-023, FR-027): /v1/uploads supports .docx, temp/local_job quota exemption under tmp/jobs/,
// share_copy quota reservation, and 24h stale cleanup.
func TestUploadPurposesAndDocx(t *testing.T) {
	h := newHarness(t)
	client, userID := h.account("enabled", true, "bia@test.local")

	// Fill account to the 10 GB limit to prove temp/local_job uploads are exempted from quota!
	if _, err := h.db.Exec(`UPDATE user SET media_bytes = ? WHERE id = ?`, spaceLimit, userID); err != nil {
		t.Fatal(err)
	}

	docxMime := "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	payload := []byte("PK01") // PartSize in harness is 4 bytes

	// 1. purpose=temp with .docx succeeds even at 10 GB limit and does not reserve quota
	res, body := h.do(client, call{method: http.MethodPost, path: "/v1/uploads", body: map[string]any{
		"purpose": "temp",
		"media":   "tmp1",
		"name":    "apostila.docx",
		"mime":    docxMime,
		"bytes":   len(payload),
	}})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("temp docx upload status = %d, body = %v, want 201", res.StatusCode, body)
	}
	uploadID := body["upload"].(string)

	var reserved int64
	_ = h.db.QueryRow(`SELECT reserved_bytes FROM user WHERE id = ?`, userID).Scan(&reserved)
	if reserved != 0 {
		t.Fatalf("reserved_bytes = %d, want 0 for temp upload", reserved)
	}

	// Send part 1 and complete
	req, _ := http.NewRequest(http.MethodPut, h.api.URL+"/v1/uploads/"+uploadID+"/parts/1", bytes.NewReader(payload))
	req.Header.Set("X-Estudo", "1")
	req.Header.Set("Origin", appOrigin)
	pRes, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	pRes.Body.Close()
	if pRes.StatusCode != http.StatusOK {
		t.Fatalf("put part status = %d, want 200", pRes.StatusCode)
	}
	cRes, cBody := h.do(client, call{method: http.MethodPost, path: "/v1/uploads/" + uploadID + "/complete", body: map[string]any{}})
	if cRes.StatusCode != http.StatusOK {
		t.Fatalf("complete temp upload status = %d, body = %v, want 200", cRes.StatusCode, cBody)
	}
	key := cBody["key"].(string)
	if !strings.HasPrefix(key, "tmp/jobs/"+userID+"/") {
		t.Fatalf("temp upload key = %q, want prefix tmp/jobs/%s/", key, userID)
	}

	// 2. purpose=share_copy respects the 10 GB limit -> 413 no_space when full
	sRes, _ := h.do(client, call{method: http.MethodPost, path: "/v1/uploads", body: map[string]any{
		"purpose": "share_copy",
		"media":   "sh1",
		"name":    "video.mp4",
		"mime":    "video/mp4",
		"bytes":   100,
	}})
	if sRes.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("share_copy at 10 GB status = %d, want 413", sRes.StatusCode)
	}

	// 3. Stale temp/local_job uploads older than 24h are purged by Clean()
	h.now = h.now.Add(25 * time.Hour)
	if err := h.srv.Clean(context.Background()); err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if _, _, err := h.blobs.Get(context.Background(), key, nil); err == nil {
		t.Fatalf("expected stale temp upload %q to be deleted after 24h", key)
	}
}
