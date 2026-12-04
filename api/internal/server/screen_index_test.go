package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T211 (dono, 28/11: "mídia é mídia"; "já deve ter essas porras destes quadros prontos INSTANTANEAMENTE para o agente ler no momento
// correto que ele julgar necessário"): every video kept in the App has its screens indexed in the background as soon as it is kept, and
// the transcription reads the screen from that index, never opening the frames of the video itself.

// twoScreens is 12 s of video, a red screen then a white one, with the sound of a meeting.
func twoScreens(t *testing.T) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("sem ffmpeg nesta máquina")
	}
	video, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=red:s=320x180:r=5:d=6", "-f", "lavfi", "-i", "color=c=white:s=320x180:r=5:d=6",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=12", "-filter_complex", "[0][1]concat=n=2:v=1:a=0[v]", "-map", "[v]", "-map", "2:a",
		"-ac", "2", "-c:v", "libvpx-vp9", "-b:v", "100k", "-c:a", "libopus", "-b:a", "32k", "-shortest", "-f", "webm", "pipe:1").Output()
	if err != nil {
		t.Fatalf("ffmpeg: %v", err)
	}
	return video
}

// countIndexes counts the passes over a video (and lets a test hold them until it says).
func countIndexes(t *testing.T, hold chan struct{}) *atomic.Int32 {
	t.Helper()
	calls := &atomic.Int32{}
	saved := indexVideo
	indexVideo = func(ctx context.Context, ffmpeg, media, dir string, progress func(float64)) (transcribe.IndexedVideo, error) {
		calls.Add(1)
		if hold != nil {
			<-hold
		}
		return saved(ctx, ffmpeg, media, dir, progress)
	}
	t.Cleanup(func() { indexVideo = saved })
	return calls
}

// keepVideo keeps `video` as the media of a new note `item` through the uploads of the App, as the app sends a file.
func keepVideo(t *testing.T, h *harness, client *http.Client, userID, item string, video []byte) {
	t.Helper()
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, created_at, updated_at, rev, seq) VALUES (?, ?, 'file', 'video', 'Aula importada', 'app', 0, ?, '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 1)`,
		userID, item, `{"id":"`+item+`","name":"Aula importada","origin":{"input":"file","name":"Aula importada.webm"}}`); err != nil {
		t.Fatal(err)
	}
	h.srv.cfg.PartSize = int64(len(video))
	_, body := h.do(client, call{method: http.MethodPost, path: "/v1/uploads", body: map[string]any{"item": item, "media": "m1", "name": "aula.webm", "mime": "video/webm", "bytes": len(video)}})
	upload, _ := body["upload"].(string)
	if res, _ := h.raw(client, http.MethodPut, "/v1/uploads/"+upload+"/parts/1", video, nil); res.StatusCode >= 300 {
		t.Fatalf("part: %d", res.StatusCode)
	}
	if res, out := h.do(client, call{method: http.MethodPost, path: "/v1/uploads/" + upload + "/complete"}); res.StatusCode != http.StatusOK {
		t.Fatalf("complete: %d %v", res.StatusCode, out)
	}
}

// keptIndex waits for the index of the note's video to be kept (the part telas/indice).
func keptIndex(t *testing.T, h *harness, userID, item string) (*libraryRow, map[string]any) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		row, _ := findRow(h.db, userID, item)
		if row != nil && row.Parts[screenIndexPart] != "" {
			var index map[string]any
			if err := json.Unmarshal([]byte(h.srv.readPart(context.Background(), userID, row, screenIndexPart)), &index); err != nil {
				t.Fatal(err)
			}
			return row, index
		}
	}
	t.Fatal("the index of the screens was not kept")
	return nil, nil
}

func TestAVideoKeptInTheAppHasItsScreensIndexedRightAway(t *testing.T) {
	h := newHarness(t)
	calls := countIndexes(t, nil)
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	keepVideo(t, h, ana, anaID, "v1", twoScreens(t))
	row, index := keptIndex(t, h, anaID, "v1")
	screens, _ := index["screens"].([]any)
	if index["madeBy"] != "servidor" || index["media"] != "m1" || len(screens) != 2 || calls.Load() != 1 {
		t.Fatalf("index %v, %d passes", index, calls.Load())
	}
	for n := range screens {
		var photo struct {
			At    float64 `json:"at"`
			Image string  `json:"image"`
		}
		if err := json.Unmarshal([]byte(h.srv.readPart(context.Background(), anaID, row, screenPhotoPart(n))), &photo); err != nil || !strings.HasPrefix(photo.Image, "data:image/jpeg;base64,") {
			t.Fatalf("photo %d: %v %.40s", n, err, photo.Image)
		}
	}
}

// The screens the recording marked while recording are its index: nothing to decode.
func TestARecordingThatMarkedItsScreensIsNotIndexedAgain(t *testing.T) {
	h := newHarness(t)
	calls := countIndexes(t, nil)
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	video := twoScreens(t)
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, created_at, updated_at, rev, seq) VALUES (?, 'g1', 'file', 'video', 'Reunião', 'app', 0, '{"id":"g1","name":"Reunião"}', '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 1)`, anaID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.writePart(context.Background(), anaID, "g1", "telas/000", []byte(`{"at":0,"image":"data:image/jpeg;base64,TELA0"}`)); err != nil {
		t.Fatal(err)
	}
	h.srv.cfg.PartSize = int64(len(video))
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/uploads", body: map[string]any{"item": "g1", "media": "m1", "name": "reuniao.webm", "mime": "video/webm", "bytes": len(video)}})
	upload, _ := body["upload"].(string)
	h.raw(ana, http.MethodPut, "/v1/uploads/"+upload+"/parts/1", video, nil)
	if res, _ := h.do(ana, call{method: http.MethodPost, path: "/v1/uploads/" + upload + "/complete"}); res.StatusCode != http.StatusOK {
		t.Fatalf("complete: %d", res.StatusCode)
	}
	h.srv.screenIndexes.mu.Lock()
	running := len(h.srv.screenIndexes.runs)
	h.srv.screenIndexes.mu.Unlock()
	if running != 0 || calls.Load() != 0 {
		t.Fatalf("%d running, %d passes", running, calls.Load())
	}
}

func transcribeWithScreen(t *testing.T, h *harness, client *http.Client, item string) map[string]any {
	t.Helper()
	_, body := h.do(client, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "transcribeNote", "args": []any{item, nil, nil, "", map[string]any{"read": true}}, "fileId": item, "title": "Transcrição · Aula"}})
	id, _ := body["id"].(string)
	if id == "" {
		t.Fatalf("job %v", body)
	}
	return waitJob(t, h, client, id)
}

func useFakeAI(t *testing.T, h *harness) *sync.Map {
	t.Helper()
	providers, seen := fakeProviders(t)
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"deepinfra": "di", "openrouter": "or"}, Origins: map[string]string{"deepinfra": providers.URL, "openrouter": providers.URL}}
	h.srv.cfg.JobRunner = func(ctx context.Context, start JobStart) error {
		t.Error("went to the Chromium")
		<-ctx.Done()
		return nil
	}
	uses := `{"providers":[{"id":"di","type":"deepinfra"},{"id":"or","type":"openrouter"}],"models":[{"uid":"di::openai/whisper-large-v3-turbo","pid":"di","mid":"openai/whisper-large-v3-turbo"},{"uid":"or::texto","pid":"or","mid":"texto"},{"uid":"or::visao","pid":"or","mid":"visao"}],"defaults":{"transcricao":"di::openai/whisper-large-v3-turbo","estudo":"or::texto","tela":"or::visao"}}`
	if _, err := h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, uses); err != nil {
		t.Fatal(err)
	}
	return seen
}

// With the index kept, the transcription reads the screen from it: no pass over the video.
func TestTheTranscriptionReadsTheScreenFromTheIndexWithoutDecodingTheVideo(t *testing.T) {
	h := newHarness(t)
	seen := useFakeAI(t, h)
	calls := countIndexes(t, nil)
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	keepVideo(t, h, ana, anaID, "v1", twoScreens(t))
	keptIndex(t, h, anaID, "v1")
	job := transcribeWithScreen(t, h, ana, "v1")
	if job["state"] != "done" || calls.Load() != 1 {
		t.Fatalf("job %v, %d passes (one, when the video was kept)", job, calls.Load())
	}
	if _, ok := seen.Load("vision"); !ok {
		t.Fatal("the vision model did not look")
	}
	row, _ := findRow(h.db, anaID, "v1")
	var transcript struct {
		Recording struct {
			Heard map[string]any `json:"heard"`
		} `json:"recording"`
	}
	_ = json.Unmarshal([]byte(h.srv.readPart(context.Background(), anaID, row, "transcript")), &transcript)
	if transcript.Recording.Heard["screen"] != true {
		t.Fatalf("heard %v", transcript.Recording.Heard)
	}
}

// The transcription asked while the index is still being made waits for that same pass (and says so): never a second one.
func TestTheTranscriptionAskedWhileTheIndexIsMadeWaitsForThatPass(t *testing.T) {
	h := newHarness(t)
	useFakeAI(t, h)
	hold := make(chan struct{})
	calls := countIndexes(t, hold)
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	keepVideo(t, h, ana, anaID, "v1", twoScreens(t))
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "transcribeNote", "args": []any{"v1", nil, nil, "", map[string]any{"read": true}}, "fileId": "v1", "title": "Transcrição · Aula"}})
	id, _ := body["id"].(string)
	waiting := false
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && !waiting; time.Sleep(50 * time.Millisecond) {
		_, job := h.do(ana, call{path: "/v1/jobs/" + id})
		stage, _ := job["stage"].(string)
		waiting = strings.HasPrefix(stage, "Preparando as telas do vídeo")
	}
	close(hold)
	job := waitJob(t, h, ana, id)
	if !waiting || job["state"] != "done" || calls.Load() != 1 {
		t.Fatalf("waiting %v, job %v, %d passes", waiting, job, calls.Load())
	}
}

// A video in the App from before the index (or whose pass was lost with a restart) is indexed by the transcription that needs it, once.
func TestAVideoWithoutItsIndexIsIndexedOnceByTheTranscription(t *testing.T) {
	h := newHarness(t)
	useFakeAI(t, h)
	calls := countIndexes(t, nil)
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	video := twoScreens(t)
	if err := h.blobs.Put(context.Background(), "u/"+anaID+"/m/v2/m2", video, "video/webm", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, media, media_bytes, created_at, updated_at, rev, seq) VALUES (?, 'v2', 'file', 'video', 'Aula antiga', 'app', 0, '{"id":"v2","name":"Aula antiga"}', ?, ?, '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 1)`,
		anaID, `{"id":"m2","key":"u/`+anaID+`/m/v2/m2","mime":"video/webm","bytes":`+strconv.Itoa(len(video))+`,"status":"stored"}`, len(video)); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 2; round++ {
		if job := transcribeWithScreen(t, h, ana, "v2"); job["state"] != "done" {
			t.Fatalf("round %d: job %v", round, job)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("%d passes", calls.Load())
	}
}

// Spec 012 (US2 — FR-007): cancelling the only caller waiting on an on-demand screenIndexFor pass MUST cancel
// the underlying ffmpeg/OCR work promptly and immediately release screenIndexes.gate.
func TestCancellingDemandScreenIndexStopsPassAndReleasesGate(t *testing.T) {
	h := newHarness(t)
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	_ = ana
	if err := h.blobs.Put(context.Background(), "u/"+anaID+"/m/v-cancel/m1", []byte("fake-video"), "video/webm", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, media, media_bytes, created_at, updated_at, rev, seq) VALUES (?, 'v-cancel', 'file', 'video', 'Cancelável', 'app', 0, '{"id":"v-cancel","name":"Cancelável"}', ?, 10, '2026-12-04T10:00:00Z', '2026-12-04T10:00:00Z', 1, 1)`,
		anaID, `{"id":"m1","key":"u/`+anaID+`/m/v-cancel/m1","mime":"video/webm","bytes":10,"status":"stored"}`); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	cancelled := make(chan struct{})
	saved := indexVideo
	indexVideo = func(ctx context.Context, ffmpeg, media, dir string, progress func(float64)) (transcribe.IndexedVideo, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return transcribe.IndexedVideo{}, ctx.Err()
	}
	t.Cleanup(func() { indexVideo = saved })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := h.srv.screenIndexFor(ctx, anaID, "v-cancel", nil)
		done <- err
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("indexVideo não iniciou")
	}
	cancel()

	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelar screenIndexFor não interrompeu indexVideo")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("esperava erro de cancelamento")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("screenIndexFor não retornou")
	}
	// Gate MUST be free immediately
	select {
	case h.srv.screenIndexes.gate <- struct{}{}:
		<-h.srv.screenIndexes.gate
	case <-time.After(2 * time.Second):
		t.Fatal("screenIndexes.gate continuou preso após cancelamento")
	}
}
