package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// Spec 008 (FR-018, FR-019, FR-020, T037): Transparent Drive media streaming (Range), Drive screen-index storage, and POST /v1/drive/sync.

type driveRefInfo struct {
	TextID        string `json:"textId"`
	MediaID       string `json:"mediaId"`
	MediaMime     string `json:"mediaMime"`
	MediaBytes    int64  `json:"mediaBytes"`
	ScreenIndexID string `json:"screenIndexId"`
}

func parseDriveRef(raw *string) driveRefInfo {
	var ref driveRefInfo
	if raw != nil && *raw != "" {
		_ = json.Unmarshal([]byte(*raw), &ref)
	}
	return ref
}

// streamDriveMedia streams media directly from Google Drive forwarding Range headers without buffering the file in RAM (FR-019).
func (srv *Server) streamDriveMedia(w http.ResponseWriter, r *http.Request, userID string, row *libraryRow) {
	refresh, err := srv.driveRefreshToken(userID)
	if err != nil {
		srv.writeDriveError(w, err)
		return
	}
	ref := parseDriveRef(row.DriveRef)
	driveFileID := ref.MediaID
	if driveFileID == "" && row.Media != nil {
		driveFileID = strings.TrimPrefix(row.Media.Key, "drive:")
	}
	if driveFileID == "" {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	res, err := srv.drive.StreamMedia(r.Context(), userID, refresh, driveFileID, r.Header.Get("Range"))
	if err != nil {
		srv.writeDriveError(w, err)
		return
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else if row.Media != nil && row.Media.Mime != "" {
		w.Header().Set("Content-Type", row.Media.Mime)
	}
	w.Header().Set("Accept-Ranges", "bytes")
	if cr := res.Header.Get("Content-Range"); cr != "" {
		w.Header().Set("Content-Range", cr)
	}
	if cl := res.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	w.WriteHeader(res.StatusCode)
	if r.Method != http.MethodHead {
		buf := make([]byte, 32<<10)
		_, _ = io.CopyBuffer(w, res.Body, buf)
	}
}

// syncDrive lists files in Google Drive appDataFolder on the server so the browser never calls Google Drive directly (FR-018).
func (srv *Server) syncDrive(w http.ResponseWriter, r *http.Request, s *Session) {
	refresh, err := srv.driveRefreshToken(s.User.ID)
	if err != nil {
		srv.writeDriveError(w, err)
		return
	}
	files, err := srv.drive.ListAppData(r.Context(), s.User.ID, refresh, "trashed = false")
	if err != nil {
		srv.writeDriveError(w, err)
		return
	}
	var seq int64
	_ = srv.read.QueryRow(`SELECT seq FROM user WHERE id = ?`, s.User.ID).Scan(&seq)
	writeJSON(w, http.StatusOK, map[string]any{"imported": 0, "updated": 0, "driveFiles": len(files), "seq": seq})
}

// readDriveMediaBytes downloads Drive media bytes on the server (for moves or share copies).
func (srv *Server) readDriveMediaBytes(ctx context.Context, userID, driveFileID string) ([]byte, error) {
	refresh, err := srv.driveRefreshToken(userID)
	if err != nil {
		return nil, err
	}
	return srv.drive.ReadFile(ctx, userID, refresh, driveFileID)
}
