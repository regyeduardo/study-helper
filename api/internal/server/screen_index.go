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
	done     chan struct{}
	mu       sync.Mutex
	fraction float64
	index    *keptScreenIndex
	err      error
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
	srv.screenIndexRun(userID, row)
}

// screenIndexRun is the pass over the note's media: the one running, or a new one.
func (srv *Server) screenIndexRun(userID string, row *libraryRow) *screenIndexRun {
	state := srv.screenIndexes
	key := userID + "/" + row.ID + "/" + row.Media.ID
	state.mu.Lock()
	defer state.mu.Unlock()
	if run, ok := state.runs[key]; ok {
		return run
	}
	run := &screenIndexRun{done: make(chan struct{})}
	state.runs[key] = run
	media := *row.Media
	go func() {
		index, err := srv.makeScreenIndex(userID, row.ID, media, run)
		run.mu.Lock()
		run.index, run.err = index, err
		run.mu.Unlock()
		state.mu.Lock()
		delete(state.runs, key)
		state.mu.Unlock()
		close(run.done)
	}()
	return run
}

// makeScreenIndex runs the pass and keeps the photos, then the index (the index there means the photos are).
func (srv *Server) makeScreenIndex(userID, itemID string, media mediaRef, run *screenIndexRun) (*keptScreenIndex, error) {
	ctx, cancel := context.WithTimeout(context.Background(), screenIndexMaxRun)
	defer cancel()
	srv.screenIndexes.gate <- struct{}{}
	defer func() { <-srv.screenIndexes.gate }()
	started := time.Now()
	failed := func(reason string, err error) (*keptScreenIndex, error) {
		srv.logf("telas: %s: %s: %v", itemID, reason, err)
		return nil, errors.New(reason)
	}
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
		run.fraction = fraction
		run.mu.Unlock()
	})
	if err != nil {
		return failed(err.Error(), err)
	}
	row, err := findRow(srv.db, userID, itemID)
	if err != nil || row == nil || row.RemovedAt != nil || row.Media == nil || row.Media.ID != media.ID {
		return failed("a nota mudou enquanto as telas do vídeo eram preparadas", err)
	}
	for n, path := range made.Photos {
		photo, err := os.ReadFile(path)
		if err != nil {
			return failed("a foto de uma tela sumiu do disco", err)
		}
		body, _ := json.Marshal(map[string]any{"at": made.Index.Screens[n].At, "image": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(photo)})
		if _, err := srv.writePart(ctx, userID, itemID, screenPhotoPart(n), body); err != nil {
			return failed("a foto de uma tela não foi guardada na nota", err)
		}
	}
	kept := &keptScreenIndex{VideoIndex: made.Index, Media: media.ID}
	raw, _ := json.Marshal(kept)
	if _, err := srv.writePart(ctx, userID, itemID, screenIndexPart, raw); err != nil {
		return failed("o índice das telas não foi guardado na nota", err)
	}
	srv.logf("telas: %s: %d telas do vídeo em %.1f s", itemID, len(kept.Screens), time.Since(started).Seconds())
	return kept, nil
}

// screenIndexFor is the index of the screens of the note's video and the note with its photos: kept, being made (waited for), or made
// now. `progress` says how much of the video the pass read, every second while it waits.
func (srv *Server) screenIndexFor(ctx context.Context, userID, itemID string, progress func(fraction float64)) (*keptScreenIndex, *libraryRow, error) {
	row, err := findRow(srv.db, userID, itemID)
	if err != nil || row == nil || row.Media == nil {
		return nil, nil, errors.New("a nota não está mais lá")
	}
	if kept := srv.keptIndexOf(ctx, userID, row); kept != nil {
		return kept, row, nil
	}
	run := srv.screenIndexRun(userID, row)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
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
				progress(fraction)
			}
		}
	}
}
