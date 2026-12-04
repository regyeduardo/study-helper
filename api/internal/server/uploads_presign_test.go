package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/blobs"
)

type presigningMemory struct {
	*blobs.Memory
	baseURL string
}

func (p *presigningMemory) PresignUploadPart(key, uploadID string, n int, _ time.Duration) (string, error) {
	return fmt.Sprintf("%s/direct/%s/%d?key=%s", p.baseURL, uploadID, n, key), nil
}

func TestPresignedDirectUploadFlow(t *testing.T) {
	h := newHarness(t)
	h.srv.cfg.PartSize = 4

	var directMu sync.Mutex
	directParts := map[int]int{}
	mem := blobs.NewMemory()
	r2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// /direct/<uploadID>/<n>?key=<key>
		var upID string
		var n int
		_, _ = fmt.Sscanf(r.URL.Path, "/direct/%s", &upID)
		// Parse uploadID and n from last two segments
		parts := bytes.Split([]byte(r.URL.Path), []byte("/"))
		if len(parts) < 4 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		upID = string(parts[2])
		n, _ = strconv.Atoi(string(parts[3]))
		key := r.URL.Query().Get("key")
		body, _ := io.ReadAll(r.Body)
		etag, err := mem.UploadPart(r.Context(), key, upID, n, body)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		directMu.Lock()
		directParts[n] = len(body)
		directMu.Unlock()
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(r2.Close)

	store := &presigningMemory{Memory: mem, baseURL: r2.URL}
	h.srv.cfg.Blobs = store
	client, _ := h.account("enabled", true, "r2@test.local")

	// Create target media note
	putRow(t, h, client, "n1", row("Reunião.mp4", map[string]any{"noteType": "video"}))

	// 1. Start upload -> signals direct: true
	res, body := h.do(client, call{method: http.MethodPost, path: "/v1/uploads", body: map[string]any{
		"item": "n1", "media": "m1", "name": "reuniao.mp4", "mime": "video/mp4", "bytes": 10,
	}})
	if res.StatusCode != http.StatusCreated || body["direct"] != true {
		t.Fatalf("startUpload = %d %v (expected direct: true)", res.StatusCode, body)
	}
	upID := body["upload"].(string)

	// 2. Presign parts 1, 2, 3 in batch
	pRes, pBody := h.do(client, call{method: http.MethodPost, path: "/v1/uploads/" + upID + "/presign", body: map[string]any{
		"parts": []int{1, 2, 3},
	}})
	if pRes.StatusCode != http.StatusOK {
		t.Fatalf("presign = %d %v", pRes.StatusCode, pBody)
	}
	urls := pBody["urls"].(map[string]any)
	chunks := [][]byte{[]byte("abcd"), []byte("efgh"), []byte("ij")}

	// 3. Upload directly to fake R2 and confirm each part with API
	for i, chunk := range chunks {
		n := i + 1
		req, _ := http.NewRequest(http.MethodPut, urls[strconv.Itoa(n)].(string), bytes.NewReader(chunk))
		r2Res, err := http.DefaultClient.Do(req)
		if err != nil || r2Res.StatusCode != http.StatusOK {
			t.Fatalf("direct PUT part %d failed: %v", n, err)
		}
		etag := r2Res.Header.Get("ETag")
		r2Res.Body.Close()
		cRes, cBody := h.do(client, call{method: http.MethodPost, path: fmt.Sprintf("/v1/uploads/%s/parts/%d/confirm", upID, n), body: map[string]any{
			"etag": etag, "bytes": len(chunk),
		}})
		if cRes.StatusCode != http.StatusOK {
			t.Fatalf("confirm part %d = %d %v", n, cRes.StatusCode, cBody)
		}
	}

	// 4. Complete upload -> verifies real bytes and marks stored
	doneRes, doneBody := h.do(client, call{method: http.MethodPost, path: "/v1/uploads/" + upID + "/complete", body: map[string]any{}})
	if doneRes.StatusCode != http.StatusOK || int(doneBody["bytes"].(float64)) != 10 {
		t.Fatalf("complete = %d %v", doneRes.StatusCode, doneBody)
	}
	rd, info, err := mem.Get(context.Background(), doneBody["key"].(string), nil)
	if err != nil {
		t.Fatalf("blob missing: %v", err)
	}
	got, _ := io.ReadAll(rd)
	rd.Close()
	if string(got) != "abcdefghij" || info.Size != 10 {
		t.Fatalf("blob = %q size %d", got, info.Size)
	}
}

func TestDispatchJobsRunsTranscribeBeforeGenerateOnSameNote(t *testing.T) {
	h := newHarness(t)
	h.srv.cfg.MediaGenerators = 1
	h.srv.cfg.Generators = 4
	client, userID := h.account("enabled", true, "order@test.local")

	var mu sync.Mutex
	order := []string{}
	releaseBlocker := make(chan struct{})
	transcribeDone := make(chan struct{})

	h.srv.jobs.every = func(ctx context.Context, start JobStart) error {
		var callName string
		_ = h.db.QueryRow(`SELECT call FROM jobs WHERE id = ?`, start.ID).Scan(&callName)
		if start.ID == "blocker" {
			<-releaseBlocker
			h.srv.completeJob(start.ID, userID, nil)
			return nil
		}
		mu.Lock()
		order = append(order, callName)
		mu.Unlock()
		if callName == "transcribeNote" {
			time.Sleep(30 * time.Millisecond)
			h.srv.completeJob(start.ID, userID, nil)
			close(transcribeDone)
			return nil
		}
		h.srv.completeJob(start.ID, userID, nil)
		return nil
	}

	// Occupy the single media slot on an unrelated note so transcribeNote stays queued first
	now := ts(h.now)
	_, err := h.db.Exec(`INSERT INTO jobs (id, user_id, call, kind, file_id, title, request, state, lane, created_at, updated_at)
		VALUES ('blocker', ?, 'transcribeNote', 'transcription', 'other-note', 'Blocker', '{"args":["other-note"]}', 'queued', 'media', ?, ?)`, userID, now, now)
	if err != nil {
		t.Fatal(err)
	}
	h.srv.wakeJobs()
	waitState(t, h, client, "blocker", "running")

	// Queue transcribeNote (media lane) AND generateAta (text lane) on the SAME note 'n-video'
	_, err = h.db.Exec(`INSERT INTO jobs (id, user_id, call, kind, file_id, title, request, state, lane, created_at, updated_at)
		VALUES ('j-transcribe', ?, 'transcribeNote', 'transcription', 'n-video', 'Transcrição', '{"args":["n-video"]}', 'queued', 'media', ?, ?),
		       ('j-ata', ?, 'generateAta', 'generation', 'n-video', 'Ata', '{"args":["n-video",["resumo"]]}', 'queued', 'text', ?, ?)`,
		userID, now, now, userID, now, now)
	if err != nil {
		t.Fatal(err)
	}
	h.srv.wakeJobs()
	time.Sleep(50 * time.Millisecond)

	// j-ata MUST still be queued (NOT jump ahead in the text lane while j-transcribe is queued!)
	var ataState string
	_ = h.db.QueryRow(`SELECT state FROM jobs WHERE id = 'j-ata'`).Scan(&ataState)
	if ataState != "queued" {
		t.Fatalf("expected j-ata to wait queued behind queued j-transcribe, got state=%q", ataState)
	}

	// Release media blocker -> j-transcribe runs first, then j-ata runs after it completes
	close(releaseBlocker)
	waitState(t, h, client, "j-ata", "done")
	<-transcribeDone

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 || order[0] != "transcribeNote" || order[1] != "generateAta" {
		t.Fatalf("expected [transcribeNote generateAta], got %v", order)
	}
}

// Spec 012 (US4 — FR-014): New() wraps cfg.Blobs with timing instrumentation; it MUST preserve blobs.Presigner
// when the underlying store implements it so direct R2 uploads remain active in production.
func TestNewServerPreservesPresignerThroughTimedBlobs(t *testing.T) {
	h := newHarness(t)
	mem := blobs.NewMemory()
	store := &presigningMemory{Memory: mem, baseURL: "https://r2.test"}
	wrapped := wrapTimedBlobs(store)
	if _, ok := wrapped.(blobs.Presigner); !ok {
		t.Fatalf("wrapTimedBlobs perdeu blobs.Presigner")
	}
	if _, ok := wrapTimedBlobs(blobs.NewMemory()).(blobs.Presigner); ok {
		t.Fatalf("wrapTimedBlobs não deveria implementar blobs.Presigner para store sem Presigner")
	}
	// Verify through New() end-to-end (ensuring server.go wires wrapTimedBlobs properly)
	directSrv := New(h.db, Config{
		AppOrigin: appOrigin, PublicURL: h.api.URL, TokenKey: make([]byte, 32),
		Blobs: store, PartSize: 4, Now: func() time.Time { return h.now },
	})
	if directSrv.uploadPresigner() == nil {
		t.Fatalf("New() perdeu blobs.Presigner ao envolver cfg.Blobs")
	}
	h.srv.cfg.Blobs = directSrv.cfg.Blobs
	client, _ := h.account("enabled", true, "direct@test.local")
	putRow(t, h, client, "n-direct", row("Video.mp4", map[string]any{"noteType": "video"}))
	res, body := h.do(client, call{method: http.MethodPost, path: "/v1/uploads", body: map[string]any{
		"item": "n-direct", "media": "m1", "name": "video.mp4", "mime": "video/mp4", "bytes": 10,
	}})
	if res.StatusCode != http.StatusCreated || body["direct"] != true {
		t.Fatalf("esperava direct: true com timedBlobs envolvendo Presigner, got %d %v", res.StatusCode, body)
	}
}
