package server

import (
	"bytes"
	"context"
	"net/http"
	"testing"
	"time"
)

// Spec 008 (T046, FR-027):
// Local-note server jobs (`scope: "local"`):
// - Temp media uploaded with `purpose: "local_job"` is exempted from 10 GB quota and deleted immediately on finish/fail/cancel.
// - Generated result is retained for 7 days until browser confirms delivery via `POST /v1/jobs/{id}/ack` (which purges it immediately).
// - Undelivered results older than 7 days are purged by `Clean()`.
func TestUS5LocalJobsTempMediaQuotaRetentionAndAck(t *testing.T) {
	h := newHarness(t)
	setupUS2FakeAI(t, h, "Título Gerado Local")

	client, userID := h.account("enabled", true, "ana@test.local")

	uploadTemp := func(mediaID, name string, payload []byte) (string, string) {
		uRes, uBody := h.do(client, call{method: http.MethodPost, path: "/v1/uploads", body: map[string]any{
			"purpose": "local_job",
			"media":   mediaID,
			"name":    name,
			"mime":    "audio/webm",
			"bytes":   len(payload),
		}})
		if uRes.StatusCode != http.StatusCreated && uRes.StatusCode != http.StatusOK {
			t.Fatalf("POST /v1/uploads local_job = %d %v", uRes.StatusCode, uBody)
		}
		upID := uBody["upload"].(string)
		req, _ := http.NewRequest(http.MethodPut, h.api.URL+"/v1/uploads/"+upID+"/parts/1", bytes.NewReader(payload))
		req.Header.Set("X-Estudo", "1")
		req.Header.Set("Origin", appOrigin)
		pRes, err := client.Do(req)
		if err != nil || pRes.StatusCode != http.StatusOK {
			t.Fatalf("PUT part 1 failed: %v %v", err, pRes)
		}
		pRes.Body.Close()
		cRes, cBody := h.do(client, call{method: http.MethodPost, path: "/v1/uploads/" + upID + "/complete", body: map[string]any{}})
		if cRes.StatusCode != http.StatusOK {
			t.Fatalf("complete local_job upload = %d %v", cRes.StatusCode, cBody)
		}
		var objKey string
		_ = h.db.QueryRow(`SELECT object_key FROM uploads WHERE id = ?`, upID).Scan(&objKey)
		return upID, objKey
	}

	// 1. Upload temp local_job media -> 0 bytes in 10 GB quota
	upID1, key1 := uploadTemp("locm1", "gravacao1.webm", []byte("AUD1"))
	_, sp := h.do(client, call{method: http.MethodGet, path: "/v1/space"})
	if int64(sp["used"].(float64)) != 0 {
		t.Fatalf("local_job temp upload counted in quota! space=%v", sp)
	}
	if _, _, err := h.blobs.Get(context.Background(), key1, nil); err != nil {
		t.Fatalf("expected temp upload blob %s to exist before job", key1)
	}

	// 2. Create Local-scoped job with tempUploadId -> runs in Go, deletes temp blob on finish, retains result 7d
	jRes, jBody := h.do(client, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{
		"call":         "provisionalTitle",
		"title":        "Título nota local",
		"scope":        "local",
		"tempUploadId": upID1,
		"args":         []any{map[string]any{"sourceText": "Texto da nota local sobre física quântica."}},
	}})
	if jRes.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/jobs local = %d %v", jRes.StatusCode, jBody)
	}
	if jBody["scope"] != "local" {
		t.Fatalf("expected scope='local', got %v", jBody["scope"])
	}
	jobID := jBody["id"].(string)

	// Wait for job to finish
	var doneBody map[string]any
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		_, b := h.do(client, call{method: http.MethodGet, path: "/v1/jobs/" + jobID})
		if b["state"] == "done" || b["state"] == "failed" {
			doneBody = b
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if doneBody == nil || doneBody["state"] != "done" {
		t.Fatalf("local job did not complete: %v", doneBody)
	}
	if doneBody["result"] == nil || doneBody["resultExpiresAt"] == nil {
		t.Fatalf("expected result and resultExpiresAt on completed local job: %v", doneBody)
	}
	// Temp input media must be deleted immediately on finish!
	if _, _, err := h.blobs.Get(context.Background(), key1, nil); err == nil {
		t.Fatalf("expected temp input blob %s to be deleted immediately after local job finished", key1)
	}

	// 3. POST /v1/jobs/{id}/ack purges result immediately
	aRes, aBody := h.do(client, call{method: http.MethodPost, path: "/v1/jobs/" + jobID + "/ack", body: map[string]any{}})
	if aRes.StatusCode != http.StatusOK || aBody["acked"] != true {
		t.Fatalf("POST /v1/jobs/%s/ack = %d %v", jobID, aRes.StatusCode, aBody)
	}
	_, afterAck := h.do(client, call{method: http.MethodGet, path: "/v1/jobs/" + jobID})
	if afterAck["result"] != nil || afterAck["resultAckedAt"] == nil {
		t.Fatalf("expected result=nil and resultAckedAt!=nil after ack, got %v", afterAck)
	}

	// 4. Cancel local job -> deletes temp upload immediately
	upID2, key2 := uploadTemp("locm2", "gravacao2.webm", []byte("AUD2"))
	// Insert a queued local job directly so cancel hits before runner completes
	_, _ = h.db.Exec(`INSERT INTO jobs (id, user_id, call, kind, title, scope, temp_upload_id, request, state, attempt, created_at, updated_at)
		VALUES ('j-cancel-loc', ?, 'provisionalTitle', 'provisionalTitle', 'Cancel Local', 'local', ?, '{}', 'queued', 1, ?, ?)`,
		userID, upID2, ts(h.now), ts(h.now))
	cRes, _ := h.do(client, call{method: http.MethodPost, path: "/v1/jobs/j-cancel-loc/cancel", body: map[string]any{}})
	if cRes.StatusCode != http.StatusOK {
		t.Fatalf("cancel local job = %d", cRes.StatusCode)
	}
	if _, _, err := h.blobs.Get(context.Background(), key2, nil); err == nil {
		t.Fatalf("expected temp upload %s to be deleted immediately on cancel", key2)
	}

	// 5. Undelivered Local job result older than 7 days is purged by Clean()
	_, _ = h.db.Exec(`INSERT INTO jobs (id, user_id, call, kind, title, scope, request, state, result, result_expires_at, attempt, created_at, finished_at, updated_at)
		VALUES ('j-exp-loc', ?, 'provisionalTitle', 'provisionalTitle', 'Old Local', 'local', '{}', 'done', '{"title":"Antigo"}', ?, 1, ?, ?, ?)`,
		userID, ts(h.now.Add(7*24*time.Hour)), ts(h.now), ts(h.now), ts(h.now))
	h.now = h.now.Add(8 * 24 * time.Hour)
	if err := h.srv.Clean(context.Background()); err != nil {
		t.Fatalf("Clean: %v", err)
	}
	_, expAfter := h.do(client, call{method: http.MethodGet, path: "/v1/jobs/j-exp-loc"})
	if expAfter["result"] != nil {
		t.Fatalf("expected expired local job result to be purged after 7d, got %v", expAfter["result"])
	}
}
