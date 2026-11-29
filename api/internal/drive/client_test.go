package drive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Spec 008 (T031, FR-018, FR-019, FR-020): pure-HTTP Google Drive v3 client with token caching, invalid_grant -> ErrReconnectRequired,
// Range streaming, resumable upload, and screen-index storage inside appDataFolder.
func TestDriveClientAuthStreamAndScreenIndex(t *testing.T) {
	stored := map[string][]byte{
		"vid1": []byte("0123456789ABCDEF"),
	}
	tokenCalls := 0
	failGrant := false

	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			tokenCalls++
			if failGrant {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-123", "expires_in": 3600})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/drive/v3/files/") && r.URL.Query().Get("alt") == "media":
			if r.Header.Get("Authorization") != "Bearer tok-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			id := strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")
			data, ok := stored[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			rng := r.Header.Get("Range")
			if rng == "bytes=4-7" {
				w.Header().Set("Content-Range", "bytes 4-7/16")
				w.Header().Set("Content-Type", "video/webm")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[4:8])
				return
			}
			w.Header().Set("Content-Type", "video/webm")
			_, _ = w.Write(data)
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files":
			q := r.URL.Query().Get("q")
			files := []map[string]any{}
			for id := range stored {
				if strings.Contains(q, id) || q == "" {
					files = append(files, map[string]any{"id": id, "name": id, "mimeType": "application/octet-stream", "size": "16"})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
		case r.Method == http.MethodPost && r.URL.Path == "/upload/drive/v3/files":
			raw, _ := io.ReadAll(r.Body)
			id := "up-" + strings.TrimSpace(r.URL.Query().Get("name"))
			if id == "up-" {
				id = "uploaded-1"
			}
			stored[id] = raw
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "name": id, "size": len(raw)})
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/upload/drive/v3/files/"):
			id := strings.TrimPrefix(r.URL.Path, "/upload/drive/v3/files/")
			raw, _ := io.ReadAll(r.Body)
			stored[id] = raw
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "name": id, "size": len(raw)})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/drive/v3/files/"):
			id := strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")
			delete(stored, id)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fake.Close()

	reconnectFired := false
	client := NewClient(Config{
		ClientID:     "cid",
		ClientSecret: "csec",
		TokenURL:     fake.URL + "/token",
		APIBase:      fake.URL,
		HTTP:         fake.Client(),
		OnReconnect:  func(userID, reason string) { reconnectFired = true },
	})

	ctx := context.Background()
	// 1. Range streaming
	resp, err := client.StreamMedia(ctx, "u1", "ref-1", "vid1", "bytes=4-7")
	if err != nil {
		t.Fatalf("StreamMedia: %v", err)
	}
	chunk, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(chunk) != "4567" {
		t.Fatalf("Range stream got %d %q, want 206 4567", resp.StatusCode, string(chunk))
	}

	// 2. Token is cached across calls (no second /token hit)
	if _, err := client.ReadFile(ctx, "u1", "ref-1", "vid1"); err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if tokenCalls != 1 {
		t.Fatalf("expected 1 cached token call, got %d", tokenCalls)
	}

	// 3. Save & read screen-index in Drive (FR-020)
	manifest := []byte(`{"frames":[{"sec":0,"key":"f0.jpg"}]}`)
	idxID, err := client.SaveScreenIndex(ctx, "u1", "ref-1", "item-1", manifest)
	if err != nil || idxID == "" {
		t.Fatalf("SaveScreenIndex: id=%q err=%v", idxID, err)
	}
	got, err := client.ReadFile(ctx, "u1", "ref-1", idxID)
	if err != nil || !bytes.Equal(got, manifest) {
		t.Fatalf("ReadFile screen index = %q err=%v", got, err)
	}

	// 4. invalid_grant triggers ErrReconnectRequired and OnReconnect callback
	failGrant = true
	_, err = client.ReadFile(ctx, "u2", "bad-ref", "vid1")
	if !errors.Is(err, ErrReconnectRequired) || !reconnectFired {
		t.Fatalf("expected ErrReconnectRequired & callback, got err=%v callback=%v", err, reconnectFired)
	}
}
