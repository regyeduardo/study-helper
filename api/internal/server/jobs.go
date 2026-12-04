package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Generating in the account (spec 007, história 2, research R10b; contracts/api-jobs.md, live-events.md). The service keeps a queue of
// jobs; for each one it opens the app itself in a headless Chromium, entering with a ticket of one use that gives the page a session of
// that job only. The page (/trabalho/<id>) runs the same call of the generations store the device would, with the account's App and the
// app's AI, reports its progress every second and, at the end, the value the call gave back (the new note's id, the map made), which goes
// back to whoever asked. The device leaves the heavy work and can close the tab.

const (
	// how long a step normally goes without moving; past twice this, the job is stalled (FR-063)
	jobNormalStep = 3 * time.Minute
	jobTicketTTL  = 5 * time.Minute
	jobMaxRun     = 3 * time.Hour
	// up to this many text/media jobs of one account run at the same time (Spec 009 FR-003)
	jobsPerAccount      = 4
	jobsPerAccountMedia = 1
	// Spec 009 (FR-003): pure-Go server concurrency limits (8 text slots; 1 media slot to stay <= 256 MB / 2 vCPU)
	defaultGenerators      = 8
	defaultMediaGenerators = 1
	jobsKeptDays           = 30
	jobDiedMessage         = "O trabalho parou de repente; tente de novo."
	// a page that entered and said nothing at all for this long died before its first step (the worker reports within a second of starting)
	jobSilentStart            = 10 * time.Minute
	jobHardStall              = 15 * time.Minute
	jobNeverOpened            = "A página do trabalho não abriu no servidor; tente de novo."
	jobNeverSaidStart         = "O trabalho abriu e não deu notícia em 10 minutos; tente de novo."
	jobStalledTimeoutMessage  = "O trabalho ficou parado por muito tempo sem avançar e foi interrompido para liberar a fila. Tente de novo."
	prerequisiteFailedMessage = "A transcrição desta nota falhou antes da geração. Corrija ou tente a transcrição de novo e depois gere novamente."
)

// jobCalls are the calls a job may make; nothing else runs.
var jobCalls = map[string]bool{
	"generateFromNote": true, "generateAta": true, "generatePending": true, "generateSecondTab": true, "redoTranscript": true,
	"transcribeNote": true, "createQuestions": true, "generateArtifact": true, "generateRemaining": true, "explainSelection": true,
	"generateFromSelection": true, "regenerate": true, "suggestTags": true,
	// Spec 008 (FR-008, FR-012, FR-021): all remaining work runs natively in Go
	"startNewContent": true, "provisionalTitle": true, "examDiagnosis": true, "explainGaps": true,
	"readingExam": true, "acceptCourse": true, "rejectCourse": true, "moveItems": true,
}

// JobStart is what the runner of a job needs: where the page enters.
type JobStart struct {
	ID       string
	UserID   string
	EnterURL string
}

type jobRow struct {
	ID, UserID, Call, Kind, Title, State, Scope  string
	FileID, Stage, EtaAt, EtaBasis               *string
	LastProgressAt, LastProgress                 *string
	StalledSince, Error, ErrorCode               *string
	DeviceID, StartedAt, FinishedAt              *string
	TempUploadID, ResultExpiresAt, ResultAckedAt *string
	Fraction                                     *float64
	Request, Result                              json.RawMessage
	Attempt                                      int
	CreatedAt                                    string
}

const jobColumns = `id, user_id, call, kind, file_id, title, COALESCE(scope, 'account'), temp_upload_id, result_expires_at, result_acked_at, request, state, stage, fraction, eta_at, eta_basis, last_progress_at, last_progress, stalled_since, result, error, error_code, attempt, device_id, created_at, started_at, finished_at`

func scanJob(row scanner) (*jobRow, error) {
	var job jobRow
	var fileID, tempUpID, resExp, resAck, stage, etaAt, etaBasis, lastAt, last, stalled, result, errText, errCode, device, started, finished sql.NullString
	var fraction sql.NullFloat64
	var request string
	if err := row.Scan(&job.ID, &job.UserID, &job.Call, &job.Kind, &fileID, &job.Title, &job.Scope, &tempUpID, &resExp, &resAck, &request, &job.State, &stage, &fraction, &etaAt, &etaBasis, &lastAt, &last, &stalled,
		&result, &errText, &errCode, &job.Attempt, &device, &job.CreatedAt, &started, &finished); err != nil {
		return nil, err
	}
	str := func(value sql.NullString) *string {
		if !value.Valid {
			return nil
		}
		return &value.String
	}
	job.FileID, job.TempUploadID, job.ResultExpiresAt, job.ResultAckedAt = str(fileID), str(tempUpID), str(resExp), str(resAck)
	job.Stage, job.EtaAt, job.EtaBasis, job.LastProgressAt, job.LastProgress = str(stage), str(etaAt), str(etaBasis), str(lastAt), str(last)
	job.StalledSince, job.Error, job.ErrorCode, job.DeviceID, job.StartedAt, job.FinishedAt = str(stalled), str(errText), str(errCode), str(device), str(started), str(finished)
	if fraction.Valid {
		job.Fraction = &fraction.Float64
	}
	job.Request = json.RawMessage(request)
	if result.Valid {
		job.Result = json.RawMessage(result.String)
	}
	return &job, nil
}

// jobsState is what the service keeps in memory about the jobs running here.
type jobsState struct {
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
	paces   map[string]*jobPace
	wake    chan struct{}
	// every runs all the jobs whatever they call: the tests of the queue itself (jobs_test.go); nil in the service
	every func(ctx context.Context, start JobStart) error
}

// jobPace is the moving average of the time per unit of fraction (recent steps count more).
type jobPace struct {
	at       time.Time
	fraction float64
	perUnit  time.Duration
}

func newJobsState() *jobsState {
	return &jobsState{cancels: map[string]context.CancelFunc{}, paces: map[string]*jobPace{}, wake: make(chan struct{}, 1)}
}

func (srv *Server) wakeJobs() {
	select {
	case srv.jobs.wake <- struct{}{}:
	default:
	}
}

// jobLoop starts what fits whenever something changes, and looks for stalled jobs every 30 s.
func (srv *Server) jobLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	ticks := 0
	for {
		select {
		case <-srv.jobs.wake:
			srv.dispatchJobs()
		case <-ticker.C:
			srv.checkStalls()
			srv.dispatchJobs()
			ticks++
			if ticks%120 == 1 {
				srv.metrics.CleanupOldMetrics()
			}
		}
	}
}

// ResumeJobs puts back in the queue what was running when the service stopped: its Chromium died with it, so it runs again.
func (srv *Server) ResumeJobs() {
	if _, err := srv.db.Exec(`UPDATE jobs SET state = 'queued', started_at = NULL, device_id = NULL, ticket_hash = NULL, ticket_expires_at = NULL, stage = NULL,
		fraction = NULL, eta_at = NULL, eta_basis = NULL, last_progress_at = NULL, last_progress = NULL, stalled_since = NULL, updated_at = ? WHERE state = 'running'`, ts(srv.now())); err != nil {
		log.Printf("jobs: resume: %v", err)
	}
	srv.wakeJobs()
}

func (srv *Server) generators() int {
	if srv.cfg.Generators > 0 {
		return srv.cfg.Generators
	}
	return defaultGenerators
}

// mediaGenerators is how many jobs of the media lane run at once, never more than all the places.
func (srv *Server) mediaGenerators() int {
	media := defaultMediaGenerators
	if srv.cfg.MediaGenerators > 0 {
		media = srv.cfg.MediaGenerators
	}
	return min(media, srv.generators())
}

// isMutatingNoteCall returns true for jobs that mutate the target file_id itself (must serialize on that note).
// Read-only derivations (cards, mindmap, exam, explain, generateFromNote, text Ata) run in parallel safely.
func isMutatingNoteCall(call string) bool {
	switch call {
	case "transcribeNote", "redoTranscript", "generatePending", "regenerate", "generateSecondTab":
		return true
	default:
		return false
	}
}

// classifyJobLane determines whether a job belongs to the restricted 'media' lane (decodes/processes audio or video)
// or the high-concurrency 'text' lane (Spec 009 FR-003). Text jobs on already-transcribed media notes and
// Ata "Só da transcrição" ALWAYS run in the 'text' lane.
func (srv *Server) classifyJobLane(userID, call, fileID string, rawArgs json.RawMessage) string {
	switch call {
	case "transcribeNote":
		return "media"
	case "generateAta", "generateFromNote":
		if fileID == "" {
			return "text"
		}
		row, err := findRow(srv.db, userID, fileID)
		if err != nil || row == nil || row.Media == nil {
			return "text"
		}
		var args []json.RawMessage
		_ = json.Unmarshal(rawArgs, &args)
		argStr := func(idx int) string {
			var s string
			if idx < len(args) {
				_ = json.Unmarshal(args[idx], &s)
			}
			return strings.TrimSpace(s)
		}
		if call == "generateAta" {
			// Spec 012 (FR-003): an Ata on a media note without a saved transcript will run transcribeInGo,
			// so it MUST use the media lane regardless of analyze mode.
			if row.Parts["transcript"] == "" {
				return "media"
			}
			// args[7] is analyze mode ("transcricao" = Só da transcrição -> pure text!)
			analyze := argStr(7)
			if analyze == "transcricao" {
				return "text"
			}
			return "media"
		}
		// generateFromNote: args[5] is analyze mode ("transcricao" / "quadros" / "audio" / "video" / "")
		if row.Parts["transcript"] == "" {
			return "media"
		}
		analyze := argStr(5)
		if analyze == "transcricao" {
			return "text"
		}
		if analyze == "" && row.Parts["transcript"] != "" {
			// Already transcribed media note with no explicit raw media analysis -> text lane
			return "text"
		}
		if analyze == "quadros" && row.Parts[screenIndexPart] != "" {
			// Screen index already built -> no ffmpeg decoding needed
			return "text"
		}
		return "media"
	default:
		return "text"
	}
}

func (srv *Server) dispatchJobs() {
	rows, err := srv.db.Query(`SELECT j.id, j.user_id, j.call, COALESCE(j.file_id, ''), COALESCE(j.lane, 'text') FROM jobs j WHERE j.state = 'queued' ORDER BY j.rowid`)
	if err != nil {
		return
	}
	type waiting struct {
		id, user, call, file, lane string
	}
	var queue []waiting
	for rows.Next() {
		var item waiting
		if rows.Scan(&item.id, &item.user, &item.call, &item.file, &item.lane) == nil {
			queue = append(queue, item)
		}
	}
	rows.Close()
	for _, item := range queue {
		var total, media, mine, mineMedia, sameNote, waitingTranscript int
		_ = srv.db.QueryRow(`SELECT
			COUNT(*),
			COALESCE(SUM(COALESCE(j.lane, 'text') = 'media'), 0),
			COALESCE(SUM(j.user_id = ?), 0),
			COALESCE(SUM(j.user_id = ? AND COALESCE(j.lane, 'text') = 'media'), 0),
			COALESCE(SUM(j.user_id = ? AND j.file_id = ? AND ? != '' AND (j.call IN ('transcribeNote','redoTranscript','generatePending','regenerate','generateSecondTab') OR ? = 1)), 0)
			FROM jobs j WHERE j.state = 'running'`,
			item.user, item.user, item.user, item.file, item.file, boolToInt(isMutatingNoteCall(item.call))).Scan(&total, &media, &mine, &mineMedia, &sameNote)
		if item.file != "" && item.call != "transcribeNote" && item.call != "redoTranscript" {
			_ = srv.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE user_id = ? AND file_id = ? AND call IN ('transcribeNote','redoTranscript') AND state IN ('queued','running')`,
				item.user, item.file).Scan(&waitingTranscript)
		}
		if total >= srv.generators() {
			return
		}
		isMedia := item.lane == "media"
		if mine >= jobsPerAccount || sameNote > 0 || waitingTranscript > 0 || (isMedia && (media >= srv.mediaGenerators() || mineMedia >= jobsPerAccountMedia)) {
			continue
		}
		srv.startJob(item.id, item.user)
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// startJob transitions the job to 'running' and immediately returns to jobLoop;
// ALL heavy S3/DB planning and runner resolution happen asynchronously inside the worker goroutine (Spec 009 FR-004).
func (srv *Server) startJob(id, userID string) {
	now := srv.now()
	res, err := srv.db.Exec(`UPDATE jobs SET state = 'running', started_at = ?, ticket_hash = NULL, ticket_expires_at = NULL, device_id = ?, updated_at = ? WHERE id = ? AND state = 'queued'`,
		ts(now), serverDevice, ts(now), id)
	if err != nil {
		return
	}
	if changed, _ := res.RowsAffected(); changed == 0 {
		return
	}
	srv.jobs.mu.Lock()
	delete(srv.jobs.paces, id)
	ctx, cancel := context.WithTimeout(context.Background(), jobMaxRun)
	srv.jobs.cancels[id] = cancel
	srv.jobs.mu.Unlock()
	srv.notifyJob(userID, id)
	start := JobStart{ID: id, UserID: userID}

	go func() {
		defer func() {
			cancel()
			srv.jobs.mu.Lock()
			delete(srv.jobs.cancels, id)
			srv.jobs.mu.Unlock()
			srv.wakeJobs()
		}()

		runner := srv.resolveJobRunner(ctx, id, userID)
		err := runner(ctx, start)

		// the job went away without recording its end: mark failed with "Tentar de novo"
		if res, _ := srv.db.Exec(`UPDATE jobs SET state = 'failed', error = ?, error_code = 'internal', finished_at = ?, updated_at = ? WHERE id = ? AND state = 'running'`,
			jobDiedMessage, ts(srv.now()), ts(srv.now()), id); res != nil {
			if changed, _ := res.RowsAffected(); changed > 0 {
				if err != nil && !errors.Is(err, context.Canceled) {
					log.Printf("jobs: %s ended: %v", id, err)
				}
				srv.notifyJob(userID, id)
				srv.cascadeIfTranscriptEnded(id, userID)
			}
		}
	}()
}

// resolveJobRunner runs inside the worker goroutine (never blocking jobLoop) and avoids duplicate
// transcription/generation resolution (fixed if/else if bug).
func (srv *Server) resolveJobRunner(ctx context.Context, id, userID string) func(ctx context.Context, start JobStart) error {
	if srv.jobs.every != nil {
		return srv.jobs.every
	}
	if plan := srv.goTranscriptionOf(id, userID); plan != nil {
		return func(ctx context.Context, start JobStart) error { return srv.runGoTranscription(ctx, start, plan) }
	}
	if run := srv.goGenerationOfCtx(ctx, id, userID); run != nil {
		return run
	}
	if srv.cfg.JobRunner != nil {
		return srv.cfg.JobRunner
	}
	return srv.refused(userID, unreadable)
}

func (srv *Server) logf(format string, args ...any) {
	if srv.cfg.Logf != nil {
		srv.cfg.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (srv *Server) cancelRun(id string) {
	srv.jobs.mu.Lock()
	cancel := srv.jobs.cancels[id]
	srv.jobs.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (srv *Server) findJob(id, userID string) (*jobRow, error) {
	job, err := scanJob(srv.db.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE id = ? AND user_id = ?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return job, err
}

// jobOut is a job as the API shows it.
func (srv *Server) jobOut(job *jobRow) map[string]any {
	var args any = []any{}
	var request struct {
		Args json.RawMessage `json:"args"`
	}
	if json.Unmarshal(job.Request, &request) == nil && len(request.Args) > 0 {
		args = request.Args
	}
	var result any
	if len(job.Result) > 0 {
		result = job.Result
	}
	scope := job.Scope
	if scope == "" {
		scope = "account"
	}
	out := map[string]any{
		"id": job.ID, "call": job.Call, "kind": job.Kind, "fileId": job.FileID, "title": job.Title, "scope": scope, "state": job.State, "queuePosition": nil,
		"stage": job.Stage, "fraction": job.Fraction, "etaAt": job.EtaAt, "etaBasis": job.EtaBasis, "lastProgress": job.LastProgress,
		"lastProgressAt": job.LastProgressAt, "stalledSince": job.StalledSince, "args": args, "result": result, "resultExpiresAt": job.ResultExpiresAt,
		"resultAckedAt": job.ResultAckedAt, "error": job.Error,
		"errorCode": job.ErrorCode, "attempt": job.Attempt, "createdAt": job.CreatedAt, "startedAt": job.StartedAt, "finishedAt": job.FinishedAt,
	}
	if job.State == "queued" {
		var ahead int
		// the order of arrival (rowid), the same order the queue starts them, among the jobs of the same lane (T190 / Spec 009)
		_ = srv.db.QueryRow(`SELECT COUNT(*) FROM jobs j, jobs me WHERE me.id = ? AND j.user_id = me.user_id AND j.state = 'queued' AND j.rowid < me.rowid
			AND COALESCE(j.lane, 'text') = COALESCE(me.lane, 'text')`, job.ID).Scan(&ahead)
		out["queuePosition"] = ahead + 1
	}
	return out
}

func (srv *Server) notifyJob(userID, id string) {
	job, err := srv.findJob(id, userID)
	if err != nil || job == nil {
		return
	}
	srv.live.send(userID, map[string]any{"type": "job", "job": srv.jobOut(job)})
}

func (srv *Server) createJob(w http.ResponseWriter, r *http.Request, s *Session) {
	var body struct {
		Call         string          `json:"call"`
		Args         json.RawMessage `json:"args"`
		FileID       string          `json:"fileId"`
		Title        string          `json:"title"`
		Scope        string          `json:"scope"`
		TempUploadID string          `json:"tempUploadId"`
		LocalPayload json.RawMessage `json:"localPayload"`
	}
	if !readJSON(r, &body) {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	if !jobCalls[body.Call] {
		fail(w, http.StatusBadRequest, "invalid_call", nil)
		return
	}
	if body.Scope == "" {
		body.Scope = "account"
	}
	if body.Scope != "account" && body.Scope != "local" {
		fail(w, http.StatusBadRequest, "invalid_scope", nil)
		return
	}
	if len(body.Args) == 0 {
		body.Args = json.RawMessage("[]")
	}
	if strings.TrimSpace(body.Title) == "" {
		body.Title = body.Call
	}
	if body.FileID != "" {
		existing, err := scanJob(srv.db.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE user_id = ? AND call = ? AND file_id = ? AND state IN ('queued', 'running') ORDER BY created_at LIMIT 1`, s.User.ID, body.Call, body.FileID))
		if err == nil {
			fail(w, http.StatusConflict, "already_running", map[string]any{"job": srv.jobOut(existing)})
			return
		}
	}
	reqObj := map[string]any{"call": body.Call, "args": body.Args}
	if len(body.LocalPayload) > 0 {
		reqObj["localPayload"] = body.LocalPayload
	}
	if body.TempUploadID != "" {
		reqObj["tempUploadId"] = body.TempUploadID
	}
	request, _ := json.Marshal(reqObj)
	id := newID()
	now := ts(srv.now())
	var fileID, tempUpID any
	if body.FileID != "" {
		fileID = body.FileID
	}
	if body.TempUploadID != "" {
		tempUpID = body.TempUploadID
	}
	lane := srv.classifyJobLane(s.User.ID, body.Call, body.FileID, body.Args)
	if _, err := srv.db.Exec(`INSERT INTO jobs (id, user_id, call, kind, file_id, title, scope, lane, temp_upload_id, request, state, attempt, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'queued', 1, ?, ?)`,
		id, s.User.ID, body.Call, body.Call, fileID, body.Title, body.Scope, lane, tempUpID, string(request), now, now); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	srv.wakeJobs()
	job, _ := srv.findJob(id, s.User.ID)
	srv.notifyJob(s.User.ID, id)
	writeJSON(w, http.StatusAccepted, srv.jobOut(job))
}

func (srv *Server) listJobs(w http.ResponseWriter, r *http.Request, s *Session) {
	since := ts(srv.now().Add(-7 * 24 * time.Hour))
	// a failure, dismissed or not, stays for the days the jobs are kept: its history (dono, 29/11: "dispensando ela some e não dá pra
	// saber mais o que ocorreu")
	failures := ts(srv.now().Add(-jobsKeptDays * 24 * time.Hour))
	rows, err := srv.db.Query(`SELECT `+jobColumns+` FROM jobs WHERE user_id = ? AND (state IN ('queued', 'running') OR created_at >= ?
		OR (state IN ('failed', 'dismissed') AND COALESCE(finished_at, created_at) >= ?))
		ORDER BY CASE state WHEN 'running' THEN 0 WHEN 'queued' THEN 1 WHEN 'failed' THEN 2 ELSE 3 END, created_at DESC`, s.User.ID, since, failures)
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	var jobs []*jobRow
	for rows.Next() {
		if job, err := scanJob(rows); err == nil {
			jobs = append(jobs, job)
		}
	}
	rows.Close()
	list := make([]map[string]any, 0, len(jobs))
	for _, job := range jobs {
		list = append(list, srv.jobOut(job))
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
}

func (srv *Server) getJob(w http.ResponseWriter, r *http.Request, s *Session) {
	job, err := srv.findJob(r.PathValue("id"), s.User.ID)
	if err != nil || job == nil {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	writeJSON(w, http.StatusOK, srv.jobOut(job))
}

// changeJob moves a job from one of `from` to `to` (with the extra columns); it gives back the job after, or answers itself. `first`,
// when given, runs in the same transaction just before the move, and is undone when the job is not moved.
func (srv *Server) changeJob(w http.ResponseWriter, r *http.Request, s *Session, first func(tx *sql.Tx, job *jobRow) error, from []string, to string, refusal string, set string, args ...any) *jobRow {
	job, err := srv.findJob(r.PathValue("id"), s.User.ID)
	if err != nil || job == nil {
		fail(w, http.StatusNotFound, "not_found", nil)
		return nil
	}
	allowed := false
	for _, state := range from {
		allowed = allowed || job.State == state
	}
	if !allowed {
		fail(w, http.StatusConflict, refusal, map[string]any{"job": srv.jobOut(job)})
		return nil
	}
	query := `UPDATE jobs SET state = ?, updated_at = ?` + set + ` WHERE id = ? AND state = ?`
	values := append([]any{to, ts(srv.now())}, args...)
	values = append(values, job.ID, job.State)
	tx, err := srv.db.Begin()
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return nil
	}
	defer tx.Rollback()
	if first != nil {
		if err := first(tx, job); err != nil {
			fail(w, http.StatusInternalServerError, "internal_error", nil)
			return nil
		}
	}
	moved, err := tx.Exec(query, values...)
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return nil
	}
	// one connection to the database: the transaction ends before the job is read again
	if n, _ := moved.RowsAffected(); n != 1 {
		_ = tx.Rollback()
	} else if err := tx.Commit(); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return nil
	}
	after, _ := srv.findJob(job.ID, s.User.ID)
	srv.notifyJob(s.User.ID, job.ID)
	return after
}

func (srv *Server) cancelJob(w http.ResponseWriter, r *http.Request, s *Session) {
	job := srv.changeJob(w, r, s, nil, []string{"queued", "running"}, "cancelled", "already_finished", `, finished_at = ?, error_code = 'cancelled'`, ts(srv.now()))
	if job == nil {
		return
	}
	srv.cleanupJobTempUpload(job.ID, s.User.ID)
	srv.cancelRun(job.ID)
	if job.FileID != nil && *job.FileID != "" {
		srv.cancelScreenIndex(s.User.ID, *job.FileID, false)
	}
	srv.cascadeIfTranscriptEnded(job.ID, s.User.ID)
	srv.wakeJobs()
	writeJSON(w, http.StatusOK, srv.jobOut(job))
}

func (srv *Server) retryJob(w http.ResponseWriter, r *http.Request, s *Session) {
	// Spec 012 (FR-002): refuse retry when an incompatible active job is already queued/running on the same note,
	// preserve lane/scope/temp_upload_id on the archived dismissed record, and recalculate lane for the retried job.
	current, err := srv.findJob(r.PathValue("id"), s.User.ID)
	if err != nil || current == nil {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	if current.State != "failed" && current.State != "cancelled" {
		fail(w, http.StatusConflict, "not_failed", map[string]any{"job": srv.jobOut(current)})
		return
	}
	fileID := ""
	if current.FileID != nil {
		fileID = *current.FileID
	}
	if fileID != "" {
		existing, err := scanJob(srv.db.QueryRow(`SELECT `+jobColumns+` FROM jobs
			WHERE user_id = ? AND id <> ? AND file_id = ? AND state IN ('queued', 'running')
			AND (call = ? OR ? = 1 OR call IN ('transcribeNote','redoTranscript','generatePending','regenerate','generateSecondTab'))
			ORDER BY created_at LIMIT 1`,
			s.User.ID, current.ID, fileID, current.Call, boolToInt(isMutatingNoteCall(current.Call))))
		if err == nil && existing != nil {
			fail(w, http.StatusConflict, "already_running", map[string]any{"job": srv.jobOut(existing)})
			return
		}
	}
	var reqArgs struct {
		Args json.RawMessage `json:"args"`
	}
	_ = json.Unmarshal(current.Request, &reqArgs)
	lane := srv.classifyJobLane(s.User.ID, current.Call, fileID, reqArgs.Args)

	// the failure stays in the list, dismissed, with its reason and when it failed; the same job runs again (dono, 29/11: "não dá pra
	// saber mais o que ocorreu")
	kept := ""
	keep := func(tx *sql.Tx, job *jobRow) error {
		if job.State != "failed" {
			return nil
		}
		kept = newID()
		_, err := tx.Exec(`INSERT INTO jobs (id, user_id, call, kind, file_id, title, scope, lane, temp_upload_id, request, state, error, error_code, attempt, created_at, started_at, finished_at, updated_at)
			SELECT ?, user_id, call, kind, file_id, title, COALESCE(scope, 'account'), COALESCE(lane, 'text'), temp_upload_id, request, 'dismissed', error, error_code, attempt, created_at, started_at, finished_at, ? FROM jobs WHERE id = ?`,
			kept, ts(srv.now()), job.ID)
		return err
	}
	job := srv.changeJob(w, r, s, keep, []string{"failed", "cancelled"}, "queued", "not_failed",
		`, lane = ?, attempt = attempt + 1, error = NULL, error_code = NULL, result = NULL, stage = NULL, fraction = NULL, eta_at = NULL, eta_basis = NULL, last_progress_at = NULL,
		last_progress = NULL, stalled_since = NULL, started_at = NULL, finished_at = NULL, device_id = NULL, ticket_hash = NULL`, lane)
	if job == nil {
		return
	}
	if kept != "" && job.State == "queued" {
		srv.notifyJob(s.User.ID, kept)
	}
	srv.wakeJobs()
	writeJSON(w, http.StatusAccepted, srv.jobOut(job))
}

func (srv *Server) dismissJob(w http.ResponseWriter, r *http.Request, s *Session) {
	job := srv.changeJob(w, r, s, nil, []string{"failed"}, "dismissed", "not_failed", "")
	if job == nil {
		return
	}
	writeJSON(w, http.StatusOK, srv.jobOut(job))
}

// reportJobProgress records progress, ETA and optional early result for a running Go job (spec 007/008).
func (srv *Server) reportJobProgress(id, userID, message string, fraction *float64, rawResult json.RawMessage) bool {
	job, err := srv.findJob(id, userID)
	if err != nil || job == nil || job.State != "running" {
		return false
	}
	now := srv.now()
	var frac any
	if fraction != nil {
		value := min(1, max(0, *fraction))
		fraction = &value
		frac = value
	}
	etaAt, basis := srv.estimate(job, fraction, now)
	var eta, etaBasis any
	if etaAt != nil {
		eta, etaBasis = ts(*etaAt), basis
	}
	moved := job.LastProgress == nil || *job.LastProgress != message || (fraction != nil && (job.Fraction == nil || *job.Fraction != *fraction))
	lastAt := job.LastProgressAt
	if moved {
		value := ts(now)
		lastAt = &value
	}
	var result any
	if len(rawResult) > 0 && string(rawResult) != "null" {
		result = string(rawResult)
	}
	if _, err := srv.db.Exec(`UPDATE jobs SET stage = ?, fraction = ?, eta_at = ?, eta_basis = ?, last_progress = ?, last_progress_at = ?, stalled_since = CASE WHEN ? THEN NULL ELSE stalled_since END, result = COALESCE(?, result), updated_at = ? WHERE id = ?`,
		message, frac, eta, etaBasis, message, lastAt, moved, result, ts(now), job.ID); err != nil {
		return false
	}
	srv.notifyJob(userID, job.ID)
	return true
}

// estimate: by the pace of the fraction (a moving average, recent steps count more), or, before it moves, by the last similar jobs.
func (srv *Server) estimate(job *jobRow, fraction *float64, now time.Time) (*time.Time, string) {
	srv.jobs.mu.Lock()
	pace := srv.jobs.paces[job.ID]
	if fraction != nil {
		switch {
		case pace == nil:
			srv.jobs.paces[job.ID] = &jobPace{at: now, fraction: *fraction}
			pace = srv.jobs.paces[job.ID]
		case *fraction > pace.fraction && now.After(pace.at):
			per := time.Duration(float64(now.Sub(pace.at)) / (*fraction - pace.fraction))
			if pace.perUnit == 0 {
				pace.perUnit = per
			} else {
				pace.perUnit = (per + pace.perUnit) / 2
			}
			pace.at, pace.fraction = now, *fraction
		}
	}
	var perUnit time.Duration
	var done float64
	if pace != nil {
		perUnit, done = pace.perUnit, pace.fraction
	}
	srv.jobs.mu.Unlock()
	if perUnit > 0 {
		eta := now.Add(time.Duration(float64(perUnit) * (1 - done)))
		return &eta, "parts"
	}
	// before it moves: the median of the last 20 of the same call of this account
	rows, err := srv.db.Query(`SELECT started_at, finished_at FROM jobs WHERE user_id = ? AND kind = ? AND state = 'done' AND started_at IS NOT NULL AND finished_at IS NOT NULL ORDER BY finished_at DESC LIMIT 20`, job.UserID, job.Kind)
	if err != nil {
		return nil, ""
	}
	var spans []time.Duration
	for rows.Next() {
		var started, finished string
		if rows.Scan(&started, &finished) == nil {
			from, err1 := time.Parse(time.RFC3339, started)
			to, err2 := time.Parse(time.RFC3339, finished)
			if err1 == nil && err2 == nil && to.After(from) {
				spans = append(spans, to.Sub(from))
			}
		}
	}
	rows.Close()
	if len(spans) == 0 || job.StartedAt == nil {
		return nil, ""
	}
	// True median of the last 20 completed durations (Spec 009 — resistant to outliers)
	sort.Slice(spans, func(i, j int) bool { return spans[i] < spans[j] })
	mid := len(spans) / 2
	median := spans[mid]
	if len(spans)%2 == 0 {
		median = (spans[mid-1] + spans[mid]) / 2
	}
	from, err := time.Parse(time.RFC3339, *job.StartedAt)
	if err != nil {
		return nil, ""
	}
	eta := from.Add(median)
	if eta.Before(now) {
		return nil, ""
	}
	return &eta, "history"
}

// completeJob marks a running Go job done with its JSON result (and 7d result_expires_at for Local jobs).
func (srv *Server) completeJob(id, userID string, rawResult json.RawMessage) {
	var result any
	if len(rawResult) > 0 {
		result = string(rawResult)
	}
	if srv.isLocalJob(id) {
		exp := ts(srv.now().Add(localResultRetention))
		srv.finishJobInternal(id, userID, `state = 'done', result = ?, result_expires_at = ?, fraction = 1, stalled_since = NULL`, result, exp)
		return
	}
	srv.finishJobInternal(id, userID, `state = 'done', result = ?, fraction = 1, stalled_since = NULL`, result)
}

// markJobFailed marks a running Go job failed with error text and code.
func (srv *Server) markJobFailed(id, userID, errText, code string) {
	if strings.TrimSpace(errText) == "" {
		errText = jobDiedMessage
	}
	if code == "" {
		code = "internal"
	}
	srv.finishJobInternal(id, userID, `state = 'failed', error = ?, error_code = ?`, errText, code)
}

func (srv *Server) finishJobInternal(id, userID, set string, args ...any) {
	srv.cleanupJobTempUpload(id, userID)
	now := ts(srv.now())
	values := append(args, now, now, id)
	if _, err := srv.db.Exec(`UPDATE jobs SET `+set+`, finished_at = ?, updated_at = ? WHERE id = ? AND state = 'running'`, values...); err != nil {
		log.Printf("jobs: end %s: %v", id, err)
	}
	srv.jobs.mu.Lock()
	delete(srv.jobs.paces, id)
	srv.jobs.mu.Unlock()
	srv.notifyJob(userID, id)
	srv.cascadeIfTranscriptEnded(id, userID)
	srv.cancelRun(id)
	srv.wakeJobs()
}

// cascadeIfTranscriptEnded terminates queued dependent jobs (generateAta, generateFromNote, generateSecondTab)
// on the same note when their prerequisite transcription fails or is cancelled (Spec 012 FR-001), preventing
// hidden duplicate transcriptions and media-lane deadlocks on retry.
func (srv *Server) cascadeIfTranscriptEnded(id, userID string) {
	job, err := srv.findJob(id, userID)
	if err != nil || job == nil || job.FileID == nil || *job.FileID == "" {
		return
	}
	if job.Call != "transcribeNote" && job.Call != "redoTranscript" {
		return
	}
	if job.State != "failed" && job.State != "cancelled" {
		return
	}
	fileID := *job.FileID
	// Do not cascade if another transcription job is still active on the same note.
	var otherActive int
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE user_id = ? AND file_id = ? AND id <> ? AND call IN ('transcribeNote', 'redoTranscript') AND state IN ('queued', 'running')`,
		userID, fileID, id).Scan(&otherActive)
	if otherActive > 0 {
		return
	}
	rows, err := srv.db.Query(`SELECT id FROM jobs WHERE user_id = ? AND file_id = ? AND state = 'queued' AND call IN ('generateAta', 'generateFromNote', 'generateSecondTab')`,
		userID, fileID)
	if err != nil {
		return
	}
	var deps []string
	for rows.Next() {
		var depID string
		if rows.Scan(&depID) == nil {
			deps = append(deps, depID)
		}
	}
	rows.Close()
	if len(deps) == 0 {
		return
	}
	now := ts(srv.now())
	for _, depID := range deps {
		var res sql.Result
		if job.State == "cancelled" {
			res, err = srv.db.Exec(`UPDATE jobs SET state = 'cancelled', error_code = 'cancelled', finished_at = ?, updated_at = ? WHERE id = ? AND state = 'queued'`,
				now, now, depID)
		} else {
			res, err = srv.db.Exec(`UPDATE jobs SET state = 'failed', error = ?, error_code = 'prerequisite_failed', finished_at = ?, updated_at = ? WHERE id = ? AND state = 'queued'`,
				prerequisiteFailedMessage, now, now, depID)
		}
		if err != nil {
			continue
		}
		if changed, _ := res.RowsAffected(); changed > 0 {
			srv.cleanupJobTempUpload(depID, userID)
			srv.notifyJob(userID, depID)
		}
	}
}

// checkStalls marks the running jobs that did not move for more than twice the normal time of a step (FR-063),
// auto-fails jobs stuck beyond jobHardStall (Spec 012 FR-005), and drops old ones.
func (srv *Server) checkStalls() {
	now := srv.now()
	srv.failStuckWithCode(`state = 'running' AND device_id IS NULL AND started_at < ?`, ts(now.Add(-jobTicketTTL)), "internal", jobNeverOpened)
	srv.failStuckWithCode(`state = 'running' AND device_id IS NOT NULL AND last_progress_at IS NULL AND started_at < ?`, ts(now.Add(-jobSilentStart)), "internal", jobNeverSaidStart)
	srv.failStuckWithCode(`state = 'running' AND last_progress_at IS NOT NULL AND last_progress_at < ?`, ts(now.Add(-jobHardStall)), "stalled_timeout", jobStalledTimeoutMessage)
	limit := ts(now.Add(-2 * jobNormalStep))
	rows, err := srv.db.Query(`SELECT id, user_id, COALESCE(last_progress_at, started_at) FROM jobs WHERE state = 'running' AND stalled_since IS NULL AND COALESCE(last_progress_at, started_at) < ?`, limit)
	if err != nil {
		return
	}
	type stalled struct{ id, user, since string }
	var found []stalled
	for rows.Next() {
		var item stalled
		if rows.Scan(&item.id, &item.user, &item.since) == nil {
			found = append(found, item)
		}
	}
	rows.Close()
	for _, item := range found {
		if _, err := srv.db.Exec(`UPDATE jobs SET stalled_since = ?, updated_at = ? WHERE id = ?`, item.since, ts(now), item.id); err == nil {
			srv.notifyJob(item.user, item.id)
		}
	}
	_, _ = srv.db.Exec(`DELETE FROM jobs WHERE state NOT IN ('queued', 'running') AND finished_at < ?`, ts(now.Add(-jobsKeptDays*24*time.Hour)))
}

// failStuckWithCode fails the running jobs that match, cancels their worker & orphan screen index, cascades
// dependent jobs if a transcription failed, and wakes the queue.
func (srv *Server) failStuckWithCode(where, before, code, message string) {
	rows, err := srv.db.Query(`SELECT id, user_id, COALESCE(file_id, '') FROM jobs WHERE `+where, before)
	if err != nil {
		return
	}
	type stuck struct{ id, user, fileID string }
	var found []stuck
	for rows.Next() {
		var item stuck
		if rows.Scan(&item.id, &item.user, &item.fileID) == nil {
			found = append(found, item)
		}
	}
	rows.Close()
	now := ts(srv.now())
	for _, item := range found {
		res, err := srv.db.Exec(`UPDATE jobs SET state = 'failed', error = ?, error_code = ?, finished_at = ?, updated_at = ? WHERE id = ? AND state = 'running'`, message, code, now, now, item.id)
		if err != nil {
			continue
		}
		if changed, _ := res.RowsAffected(); changed == 0 {
			continue
		}
		srv.logf("jobs: %s %s", item.id, message)
		srv.notifyJob(item.user, item.id)
		srv.cancelRun(item.id)
		if item.fileID != "" {
			srv.cancelScreenIndex(item.user, item.fileID, false)
		}
		srv.cascadeIfTranscriptEnded(item.id, item.user)
	}
	if len(found) > 0 {
		srv.wakeJobs()
	}
}

// failJobsOf stops every job of an account (access taken away), with the reason.
func (srv *Server) failJobsOf(userID, code, message string) {
	rows, err := srv.db.Query(`SELECT id FROM jobs WHERE user_id = ? AND state IN ('queued', 'running')`, userID)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	now := ts(srv.now())
	for _, id := range ids {
		if _, err := srv.db.Exec(`UPDATE jobs SET state = 'failed', error = ?, error_code = ?, finished_at = ?, updated_at = ? WHERE id = ?`, message, code, now, now, id); err == nil {
			srv.cancelRun(id)
			srv.notifyJob(userID, id)
		}
	}
}
