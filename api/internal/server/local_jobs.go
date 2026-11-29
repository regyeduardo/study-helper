package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// Spec 008 (FR-027, T048): Local-note server jobs (`scope = 'local'`) delete temporary input media immediately on finish/fail/cancel
// and retain the generated result for up to 7 days until the browser confirms receipt via POST /v1/jobs/{id}/ack.

const localResultRetention = 7 * 24 * time.Hour

func (srv *Server) isLocalJob(jobID string) bool {
	var scope string
	if srv.db.QueryRow(`SELECT scope FROM jobs WHERE id = ?`, jobID).Scan(&scope) != nil {
		return false
	}
	return scope == "local"
}

func (srv *Server) cleanupJobTempUpload(jobID, userID string) {
	var upID *string
	if srv.db.QueryRow(`SELECT temp_upload_id FROM jobs WHERE id = ?`, jobID).Scan(&upID) != nil || upID == nil || *upID == "" {
		return
	}
	srv.cleanupTempUpload(context.Background(), userID, *upID)
}

func (srv *Server) finishLocalOrAccountJob(start JobStart, userID string, result json.RawMessage) error {
	srv.cleanupJobTempUpload(start.ID, userID)
	if !srv.isLocalJob(start.ID) {
		srv.completeJob(start.ID, userID, result)
		return nil
	}
	now := srv.now()
	expiresAt := ts(now.Add(localResultRetention))
	var resVal any
	if len(result) > 0 {
		resVal = string(result)
	}
	if _, err := srv.db.Exec(`UPDATE jobs SET state = 'done', result = ?, result_expires_at = ?, fraction = 1, stalled_since = NULL, finished_at = ?, updated_at = ? WHERE id = ? AND state = 'running'`,
		resVal, expiresAt, ts(now), ts(now), start.ID); err != nil {
		return err
	}
	srv.jobs.mu.Lock()
	delete(srv.jobs.paces, start.ID)
	srv.jobs.mu.Unlock()
	srv.notifyJob(userID, start.ID)
	srv.cancelRun(start.ID)
	srv.wakeJobs()
	return nil
}

// ackJob confirms that the browser received and saved a Local-note job result, purging the result from the server immediately (FR-027).
func (srv *Server) ackJob(w http.ResponseWriter, r *http.Request, s *Session) {
	id := r.PathValue("id")
	job, err := srv.findJob(id, s.User.ID)
	if err != nil || job == nil {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	now := ts(srv.now())
	if _, err := srv.db.Exec(`UPDATE jobs SET result = NULL, result_acked_at = ?, updated_at = ? WHERE id = ? AND user_id = ?`, now, now, id, s.User.ID); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	srv.cleanupJobTempUpload(id, s.User.ID)
	srv.notifyJob(s.User.ID, id)
	writeJSON(w, http.StatusOK, map[string]any{"acked": true})
}

// purgeExpiredLocalResults drops undelivered Local-note job results older than 7 days (FR-027).
func (srv *Server) purgeExpiredLocalResults(ctx context.Context) {
	now := ts(srv.now())
	_, _ = srv.db.ExecContext(ctx, `UPDATE jobs SET result = NULL, result_acked_at = COALESCE(result_acked_at, ?), updated_at = ? WHERE scope = 'local' AND result IS NOT NULL AND result_expires_at IS NOT NULL AND result_expires_at < ?`, now, now, now)
}
