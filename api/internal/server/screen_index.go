package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T211 (dono, 28/11: "mídia é mídia"; research R34): every video kept in the App has its screens indexed in the background as soon as it
// is kept (transcribe.IndexVideo, one pass of ffmpeg), into parts of the note beside the ones the recording marks: the index in
// `telas/indice` and the photo of each screen in `telas/video/<n>` (`telas/` stays apart from the note in the app: never brought when it
// opens, never dropped when it is saved). Reading the screen then opens no video: the transcription looks the moments up in the index, as
// with the screens the recording marked. A recording that marked its screens is not indexed again; a video kept before the index (or whose
// pass was lost with a restart) is indexed by the first task that needs it, which waits for the pass already running when there is one.

const (
	screenIndexPart = "telas/indice"
	// 174 s on 1 core of the measuring machine for the 1h30 of 27/11 (the Xeon of the server is ~3.5 times slower, with 2 threads)
	screenIndexMaxRun = 30 * time.Minute
)

func screenPhotoPart(n int) string { return fmt.Sprintf("telas/video/%03d", n) }

// indexVideo is the pass over the video (a var for the tests, which count the passes).
var indexVideo = transcribe.IndexVideo

// keptScreenIndex is the part telas/indice: the index and the media it was made from (a media replaced is indexed again).
type keptScreenIndex struct {
	transcribe.VideoIndex
	Media string `json:"media"`
}

type screenIndexRun struct {
	done       chan struct{}
	mu         sync.Mutex
	ctx        context.Context
	cancel     context.CancelFunc
	waiters    int
	background bool
	fraction   float64
	index      *keptScreenIndex
	err        error
}

// screenIndexState: the passes running, by note and media, and one pass at a time (the server has 2 vCPU, and the pass uses both).
type screenIndexState struct {
	mu   sync.Mutex
	runs map[string]*screenIndexRun
	gate chan struct{}
}

func newScreenIndexState() *screenIndexState {
	return &screenIndexState{runs: map[string]*screenIndexRun{}, gate: make(chan struct{}, 1)}
}

// keptIndexOf is the index kept for the note's media now; nil when there is none.
func (srv *Server) keptIndexOf(ctx context.Context, userID string, row *libraryRow) *keptScreenIndex {
	if row == nil || row.Media == nil || row.Parts[screenIndexPart] == "" {
		return nil
	}
	var kept keptScreenIndex
	if json.Unmarshal([]byte(srv.readPart(ctx, userID, row, screenIndexPart)), &kept) != nil || kept.Media != row.Media.ID || len(kept.Screens) == 0 {
		return nil
	}
	return &kept
}

// indexScreensSoon starts, in the background, the index of the video just kept in the note `itemID`, unless the recording marked its
// screens or the index of this media is already kept.
func (srv *Server) indexScreensSoon(userID, itemID string) {
	row, err := findRow(srv.db, userID, itemID)
	if err != nil || row == nil || row.RemovedAt != nil || row.Media == nil || row.Media.Status != "stored" || !strings.HasPrefix(row.Media.Mime, "video/") {
		return
	}
	if row.Parts["telas/000"] != "" || srv.keptIndexOf(context.Background(), userID, row) != nil {
		return
	}
	srv.startScreenIndexRun(userID, row, true)
}

// startScreenIndexRun returns the pass over the note's media (joining an active one, or starting a new one).
// When background is false, registers an active waiter so cooperative cancellation stops orphan work (Spec 012 FR-007).
func (srv *Server) startScreenIndexRun(userID string, row *libraryRow, background bool) *screenIndexRun {
	state := srv.screenIndexes
	key := userID + "/" + row.ID + "/" + row.Media.ID
	state.mu.Lock()
	defer state.mu.Unlock()
	if run, ok := state.runs[key]; ok {
		if !background {
			run.mu.Lock()
			run.waiters++
			run.mu.Unlock()
		}
		return run
	}
	ctx, cancel := context.WithTimeout(context.Background(), screenIndexMaxRun)
	run := &screenIndexRun{
		done:       make(chan struct{}),
		ctx:        ctx,
		cancel:     cancel,
		background: background,
	}
	if !background {
		run.waiters = 1
	}
	state.runs[key] = run
	media := *row.Media
	go func() {
		defer cancel()
		index, err := srv.makeScreenIndex(userID, row.ID, media, run)
		run.mu.Lock()
		run.index, run.err = index, err
		run.mu.Unlock()
		state.mu.Lock()
		if state.runs[key] == run {
			delete(state.runs, key)
		}
		state.mu.Unlock()
		close(run.done)
	}()
	return run
}

// cancelScreenIndex stops an in-flight screen index pass for userID/itemID when force is true (note/media deleted)
// or demotes background execution so it cancels immediately once no active waiters remain (Spec 012 FR-007).
func (srv *Server) cancelScreenIndex(userID, itemID string, force bool) {
	if srv.screenIndexes == nil || itemID == "" {
		return
	}
	prefix := userID + "/" + itemID + "/"
	srv.screenIndexes.mu.Lock()
	var targets []*screenIndexRun
	for key, run := range srv.screenIndexes.runs {
		if strings.HasPrefix(key, prefix) {
			targets = append(targets, run)
		}
	}
	srv.screenIndexes.mu.Unlock()
	for _, run := range targets {
		run.mu.Lock()
		run.background = false
		shouldCancel := force || run.waiters <= 0
		cancel := run.cancel
		run.mu.Unlock()
		if shouldCancel && cancel != nil {
			cancel()
		}
	}
}

// makeScreenIndex runs the pass and keeps the photos, then the index (the index there means the photos are).
func (srv *Server) makeScreenIndex(userID, itemID string, media mediaRef, run *screenIndexRun) (*keptScreenIndex, error) {
	ctx := run.ctx
	failed := func(reason string, err error) (*keptScreenIndex, error) {
		srv.logf("telas: %s: %s: %v", itemID, reason, err)
		return nil, errors.New(reason)
	}
	select {
	case srv.screenIndexes.gate <- struct{}{}:
		defer func() { <-srv.screenIndexes.gate }()
	case <-ctx.Done():
		return failed("o preparo das telas foi cancelado", ctx.Err())
	}
	started := time.Now()
	if free, ok := freeBytes(os.TempDir()); ok && free-media.Bytes < thumbsDiskReserve {
		return failed("o servidor está sem espaço em disco para abrir o vídeo agora", nil)
	}
	file, err := srv.mediaFile(ctx, media.Key)
	if err != nil {
		return failed("o vídeo não abriu no servidor", err)
	}
	defer os.Remove(file)
	dir, err := os.MkdirTemp("", "estudo-telas-*")
	if err != nil {
		return failed("o servidor não conseguiu um lugar de trabalho", err)
	}
	defer os.RemoveAll(dir)
	made, err := indexVideo(ctx, srv.ffmpegPath(), file, dir, func(fraction float64) {
		run.mu.Lock()
		// Reserve 0.00..0.80 for ffmpeg extraction (0..0.60) + OCR (0.60..0.80) and 0.80..0.98 for concurrent frame upload
		run.fraction = min(0.80, max(0, fraction)*0.80)
		run.mu.Unlock()
	})
	if err != nil {
		return failed(err.Error(), err)
	}
	row, err := findRow(srv.db, userID, itemID)
	if err != nil || row == nil || row.RemovedAt != nil || row.Media == nil || row.Media.ID != media.ID {
		return failed("a nota mudou enquanto as telas do vídeo eram preparadas", err)
	}
	if srv.cfg.Blobs == nil {
		return failed("o armazenamento do app não está configurado", nil)
	}

	// Upload all screen frames concurrently (concurrency = 6) without per-frame SQLite transactions or WS bursts (Spec 009 FR-006)
	type frameUpload struct {
		part    string
		version string
		delta   int64
	}
	totalPhotos := len(made.Photos)
	uploads := make([]frameUpload, totalPhotos)
	var (
		uploadMu  sync.Mutex
		uploadErr error
		uploaded  int
		wg        sync.WaitGroup
	)
	sem := make(chan struct{}, 6)
	for n, path := range made.Photos {
		wg.Add(1)
		go func(idx int, photoPath string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			uploadMu.Lock()
			hasErr := uploadErr != nil
			uploadMu.Unlock()
			if hasErr || ctx.Err() != nil {
				return
			}
			photo, rErr := os.ReadFile(photoPath)
			if rErr != nil {
				uploadMu.Lock()
				if uploadErr == nil {
					uploadErr = errors.New("a foto de uma tela sumiu do disco")
				}
				uploadMu.Unlock()
				return
			}
			body, _ := json.Marshal(map[string]any{"at": made.Index.Screens[idx].At, "image": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(photo)})
			part := screenPhotoPart(idx)
			ver := newID()
			if pErr := srv.cfg.Blobs.Put(ctx, partKey(userID, itemID, part, ver), body, "application/json", nil); pErr != nil {
				uploadMu.Lock()
				if uploadErr == nil {
					uploadErr = errors.New("a foto de uma tela não foi guardada na nota")
				}
				uploadMu.Unlock()
				return
			}
			var oldSize int64
			if prev := row.Parts[part]; prev != "" {
				oldSize = srv.sizeOf(ctx, partKey(userID, itemID, part, prev))
			}
			uploads[idx] = frameUpload{part: part, version: ver, delta: int64(len(body)) - oldSize}

			uploadMu.Lock()
			uploaded++
			done := uploaded
			uploadMu.Unlock()
			if totalPhotos > 0 {
				run.mu.Lock()
				run.fraction = 0.80 + 0.18*float64(done)/float64(totalPhotos)
				run.mu.Unlock()
			}
		}(n, path)
	}
	wg.Wait()
	if uploadErr != nil {
		return failed(uploadErr.Error(), uploadErr)
	}
	if ctx.Err() != nil {
		return failed(ctx.Err().Error(), ctx.Err())
	}

	kept := &keptScreenIndex{VideoIndex: made.Index, Media: media.ID}
	raw, _ := json.Marshal(kept)
	idxVer := newID()
	if err := srv.cfg.Blobs.Put(ctx, partKey(userID, itemID, screenIndexPart, idxVer), raw, "application/json", nil); err != nil {
		return failed("o índice das telas não foi guardado na nota", err)
	}
	var oldIdxSize int64
	if prev := row.Parts[screenIndexPart]; prev != "" {
		oldIdxSize = srv.sizeOf(ctx, partKey(userID, itemID, screenIndexPart, prev))
	}

	partUpdates := make(map[string]string, totalPhotos+1)
	totalDelta := int64(len(raw)) - oldIdxSize
	for _, up := range uploads {
		if up.part != "" {
			partUpdates[up.part] = up.version
			totalDelta += up.delta
		}
	}
	partUpdates[screenIndexPart] = idxVer

	seq, err := srv.swapParts(userID, itemID, partUpdates, totalDelta)
	if err != nil {
		return failed("o índice das telas não foi guardado na nota", err)
	}
	run.mu.Lock()
	run.fraction = 1
	run.mu.Unlock()
	srv.notifyMap(userID, seq)
	srv.notifySpace(userID)
	srv.logf("telas: %s: %d telas do vídeo em %.1f s", itemID, len(kept.Screens), time.Since(started).Seconds())
	return kept, nil
}

// screenIndexFor is the index of the screens of the note's video and the note with its photos: kept, being made (waited for), or made
// now. `progress` is invoked ONLY when fraction actually moves (avoiding 1s DB/WS spam and false stall resets).
func (srv *Server) screenIndexFor(ctx context.Context, userID, itemID string, progress func(fraction float64)) (*keptScreenIndex, *libraryRow, error) {
	row, err := findRow(srv.db, userID, itemID)
	if err != nil || row == nil || row.Media == nil {
		return nil, nil, errors.New("a nota não está mais lá")
	}
	if kept := srv.keptIndexOf(ctx, userID, row); kept != nil {
		return kept, row, nil
	}
	run := srv.startScreenIndexRun(userID, row, false)
	defer func() {
		run.mu.Lock()
		if run.waiters > 0 {
			run.waiters--
		}
		shouldCancel := !run.background && run.waiters == 0
		cancel := run.cancel
		run.mu.Unlock()
		if shouldCancel && cancel != nil {
			cancel()
		}
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	lastReported := -1.0
	for {
		select {
		case <-run.done:
			run.mu.Lock()
			index, err := run.index, run.err
			run.mu.Unlock()
			if err != nil {
				return nil, nil, err
			}
			row, err := findRow(srv.db, userID, itemID)
			if err != nil || row == nil {
				return nil, nil, errors.New("a nota não está mais lá")
			}
			return index, row, nil
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-ticker.C:
			if progress != nil {
				run.mu.Lock()
				fraction := run.fraction
				run.mu.Unlock()
				if fraction-lastReported >= 0.01 {
					lastReported = fraction
					progress(fraction)
				}
			}
		}
	}
}
