package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// The live channel (spec 003/007/009/010): each device of an account keeps a WebSocket open at /v1/live
// and receives strictly ordered events: map, space, access, job, note_stream, note_stream_end,
// transcript_stream, transcript_stream_end, yt_fetch_request.
// On reconnect (hello), the server hydrates seq, active jobs, active note_stream and transcript_stream snapshots.

// StreamSnapshot keeps the latest progressive markdown snapshot of an in-flight Aula/Explicação/Ata.
type StreamSnapshot struct {
	FileID     string    `json:"fileId"`
	JobID      string    `json:"jobId"`
	UserID     string    `json:"-"`
	Kind       string    `json:"kind,omitempty"`
	Seq        int64     `json:"seq"`
	Phase      string    `json:"phase"`
	DoneParts  int       `json:"doneParts,omitempty"`
	TotalParts int       `json:"totalParts,omitempty"`
	Markdown   string    `json:"markdown"`
	UpdatedAt  time.Time `json:"-"`
}

// TranscriptStreamSnapshot keeps the latest progressive transcript blocks of an in-flight transcription (Spec 010 US1).
type TranscriptStreamSnapshot struct {
	FileID     string                        `json:"fileId"`
	JobID      string                        `json:"jobId"`
	UserID     string                        `json:"-"`
	Seq        int64                         `json:"seq"`
	Phase      string                        `json:"phase"`
	DoneParts  int                           `json:"doneParts,omitempty"`
	TotalParts int                           `json:"totalParts,omitempty"`
	Speakers   map[string]transcribe.Speaker `json:"speakers"`
	Blocks     []transcribe.Block            `json:"blocks"`
	UpdatedAt  time.Time                     `json:"-"`
}

// LiveCapabilities announces what a connected browser supports (Spec 010 US3 YouTube extension delegation).
type LiveCapabilities struct {
	YoutubeExtension bool   `json:"youtubeExtension"`
	ClientKind       string `json:"clientKind,omitempty"`
}

type outboundMsg struct {
	raw       []byte
	droppable bool // intermediate stream frames can coalesce under slow-client backpressure
}

const livePingInterval = 30 * time.Second

type liveClient struct {
	conn   *websocket.Conn
	send   chan outboundMsg
	closed chan struct{}
	once   sync.Once
	capMu  sync.RWMutex
	caps   LiveCapabilities
}

func newLiveClient(conn *websocket.Conn) *liveClient {
	c := &liveClient{
		conn:   conn,
		send:   make(chan outboundMsg, 64),
		closed: make(chan struct{}),
	}
	go c.writeLoop()
	return c
}

func (c *liveClient) setCapabilities(caps LiveCapabilities) {
	c.capMu.Lock()
	c.caps = caps
	c.capMu.Unlock()
}

func (c *liveClient) capabilities() LiveCapabilities {
	c.capMu.RLock()
	defer c.capMu.RUnlock()
	return c.caps
}

func (c *liveClient) writeLoop() {
	ticker := time.NewTicker(livePingInterval)
	defer ticker.Stop()
	for {
		select {
		case msg := <-c.send:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = c.conn.Write(ctx, websocket.MessageText, msg.raw)
			cancel()
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = c.conn.Ping(ctx)
			cancel()
		case <-c.closed:
			return
		}
	}
}

func (c *liveClient) enqueue(msg outboundMsg) {
	select {
	case <-c.closed:
		return
	default:
	}
	select {
	case c.send <- msg:
		return
	default:
	}
	if msg.droppable {
		// Drop stale intermediate stream frame if buffer is full, keeping ordering intact
		return
	}
	// For critical messages (map/job/stream_end/yt_fetch_request), wait briefly before giving up
	select {
	case c.send <- msg:
	case <-c.closed:
	case <-time.After(2 * time.Second):
	}
}

func (c *liveClient) close() {
	c.once.Do(func() { close(c.closed) })
}

type hub struct {
	mu                sync.Mutex
	conns             map[string]map[*liveClient]bool
	watchers          map[string][]func(any)
	streams           map[string]*StreamSnapshot           // fileID -> active note snapshot
	transcriptStreams map[string]*TranscriptStreamSnapshot // fileID -> active transcript snapshot
}

func newHub() *hub {
	return &hub{
		conns:             map[string]map[*liveClient]bool{},
		watchers:          map[string][]func(any){},
		streams:           map[string]*StreamSnapshot{},
		transcriptStreams: map[string]*TranscriptStreamSnapshot{},
	}
}

// watch hears every message sent to an account.
func (h *hub) watch(userID string, fn func(any)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.watchers[userID] = append(h.watchers[userID], fn)
}

func (h *hub) add(userID string, client *liveClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns[userID] == nil {
		h.conns[userID] = map[*liveClient]bool{}
	}
	h.conns[userID][client] = true
}

func (h *hub) remove(userID string, client *liveClient) {
	client.close()
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.conns[userID], client)
	if len(h.conns[userID]) == 0 {
		delete(h.conns, userID)
	}
}

// pickClient selects a connected client for userID; when preferExtension is true, prioritizes youtubeExtension clients.
func (h *hub) pickClient(userID string, preferExtension bool) (*liveClient, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var fallback *liveClient
	for client := range h.conns[userID] {
		if client.capabilities().YoutubeExtension {
			if preferExtension {
				return client, true
			}
		}
		if fallback == nil {
			fallback = client
		}
	}
	if preferExtension {
		return nil, false
	}
	return fallback, fallback != nil
}

// sendToClient delivers a message directly to one chosen client (and notifies test watchers).
func (h *hub) sendToClient(userID string, client *liveClient, message any) bool {
	raw, err := json.Marshal(message)
	if err != nil {
		return false
	}
	h.mu.Lock()
	watchers := append([]func(any){}, h.watchers[userID]...)
	h.mu.Unlock()
	for _, fn := range watchers {
		fn(message)
	}
	if client == nil {
		return false
	}
	client.enqueue(outboundMsg{raw: raw, droppable: false})
	return true
}

func (h *hub) send(userID string, message any) {
	h.sendOpts(userID, message, false)
}

func (h *hub) sendOpts(userID string, message any, droppable bool) {
	raw, err := json.Marshal(message)
	if err != nil {
		return
	}
	h.mu.Lock()
	targets := make([]*liveClient, 0, len(h.conns[userID]))
	for client := range h.conns[userID] {
		targets = append(targets, client)
	}
	watchers := append([]func(any){}, h.watchers[userID]...)
	h.mu.Unlock()
	for _, fn := range watchers {
		fn(message)
	}
	msg := outboundMsg{raw: raw, droppable: droppable}
	for _, client := range targets {
		client.enqueue(msg)
	}
}

func (h *hub) publishStream(userID, fileID, jobID, phase, markdown string) int64 {
	return h.publishStreamDetailed(userID, fileID, jobID, "", phase, markdown, 0, 0)
}

func (h *hub) publishStreamDetailed(userID, fileID, jobID, kind, phase, markdown string, doneParts, totalParts int) int64 {
	h.mu.Lock()
	snap := h.streams[fileID]
	var seq int64 = 1
	if snap != nil && snap.JobID == jobID {
		seq = snap.Seq + 1
		if kind == "" {
			kind = snap.Kind
		}
	}
	snap = &StreamSnapshot{
		FileID:     fileID,
		JobID:      jobID,
		UserID:     userID,
		Kind:       kind,
		Seq:        seq,
		Phase:      phase,
		DoneParts:  doneParts,
		TotalParts: totalParts,
		Markdown:   markdown,
		UpdatedAt:  time.Now(),
	}
	h.streams[fileID] = snap
	h.mu.Unlock()

	msg := map[string]any{
		"type":     "note_stream",
		"fileId":   fileID,
		"jobId":    jobID,
		"seq":      seq,
		"phase":    phase,
		"markdown": markdown,
	}
	if kind != "" {
		msg["kind"] = kind
	}
	if totalParts > 0 {
		msg["doneParts"] = doneParts
		msg["totalParts"] = totalParts
	}
	h.sendOpts(userID, msg, true)
	return seq
}

func (h *hub) endStream(userID, fileID, jobID, status string) {
	h.endStreamWithReason(userID, fileID, jobID, status, "")
}

func (h *hub) endStreamWithReason(userID, fileID, jobID, status, reason string) {
	h.mu.Lock()
	if snap := h.streams[fileID]; snap != nil && (jobID == "" || snap.JobID == jobID) {
		delete(h.streams, fileID)
	}
	h.mu.Unlock()
	msg := map[string]any{
		"type":   "note_stream_end",
		"fileId": fileID,
		"jobId":  jobID,
		"status": status,
	}
	if reason != "" {
		msg["reason"] = reason
	}
	h.send(userID, msg)
}

func (h *hub) publishTranscriptStream(userID, fileID, jobID, phase string, blocks []transcribe.Block, speakers map[string]transcribe.Speaker, doneParts, totalParts int) int64 {
	blocksCopy := append([]transcribe.Block(nil), blocks...)
	speakersCopy := map[string]transcribe.Speaker{}
	for k, v := range speakers {
		speakersCopy[k] = v
	}
	h.mu.Lock()
	snap := h.transcriptStreams[fileID]
	var seq int64 = 1
	if snap != nil && snap.JobID == jobID {
		seq = snap.Seq + 1
	}
	snap = &TranscriptStreamSnapshot{
		FileID:     fileID,
		JobID:      jobID,
		UserID:     userID,
		Seq:        seq,
		Phase:      phase,
		DoneParts:  doneParts,
		TotalParts: totalParts,
		Speakers:   speakersCopy,
		Blocks:     blocksCopy,
		UpdatedAt:  time.Now(),
	}
	h.transcriptStreams[fileID] = snap
	h.mu.Unlock()

	msg := map[string]any{
		"type":       "transcript_stream",
		"fileId":     fileID,
		"jobId":      jobID,
		"seq":        seq,
		"phase":      phase,
		"doneParts":  doneParts,
		"totalParts": totalParts,
		"speakers":   speakersCopy,
		"blocks":     blocksCopy,
	}
	h.sendOpts(userID, msg, true)
	return seq
}

func (h *hub) endTranscriptStream(userID, fileID, jobID, status, reason string) {
	h.mu.Lock()
	if snap := h.transcriptStreams[fileID]; snap != nil && (jobID == "" || snap.JobID == jobID) {
		delete(h.transcriptStreams, fileID)
	}
	h.mu.Unlock()
	msg := map[string]any{
		"type":   "transcript_stream_end",
		"fileId": fileID,
		"jobId":  jobID,
		"status": status,
	}
	if reason != "" {
		msg["reason"] = reason
	}
	h.send(userID, msg)
}

func (h *hub) getStream(userID, fileID string) *StreamSnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	snap := h.streams[fileID]
	if snap == nil || snap.UserID != userID {
		return nil
	}
	cp := *snap
	return &cp
}

func (h *hub) getTranscriptStream(userID, fileID string) *TranscriptStreamSnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	snap := h.transcriptStreams[fileID]
	if snap == nil || snap.UserID != userID {
		return nil
	}
	cp := *snap
	cp.Blocks = append([]transcribe.Block(nil), snap.Blocks...)
	cp.Speakers = map[string]transcribe.Speaker{}
	for k, v := range snap.Speakers {
		cp.Speakers[k] = v
	}
	return &cp
}

func (h *hub) activeStreamsOf(userID string) []StreamSnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []StreamSnapshot
	for _, snap := range h.streams {
		if snap.UserID == userID {
			out = append(out, *snap)
		}
	}
	return out
}

func (h *hub) activeTranscriptStreamsOf(userID string) []TranscriptStreamSnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []TranscriptStreamSnapshot
	for _, snap := range h.transcriptStreams {
		if snap.UserID == userID {
			cp := *snap
			cp.Blocks = append([]transcribe.Block(nil), snap.Blocks...)
			out = append(out, cp)
		}
	}
	return out
}

func (srv *Server) notifyMap(userID string, seq int64) {
	srv.live.send(userID, map[string]any{"type": "map", "seq": seq})
}

func (srv *Server) notifySpace(userID string) {
	// spec 007 (história 5): the same breakdown as GET /v1/space, the Lixeira included
	out, err := srv.spaceOut(srv.db, userID)
	if err != nil {
		return
	}
	out["type"] = "space"
	srv.live.send(userID, out)
}

// notifyAccess tells every device of the account that its access was taken away.
func (srv *Server) notifyAccess(userID, deleteAt string) {
	srv.live.send(userID, map[string]any{"type": "access", "status": "revoked", "deleteAt": deleteAt})
}

// GET /v1/notes/{id}/stream — returns the latest progressive snapshot (note or transcript) if currently streaming.
func (srv *Server) getNoteStream(w http.ResponseWriter, r *http.Request, s *Session) {
	fileID := r.PathValue("id")
	if snap := srv.live.getStream(s.User.ID, fileID); snap != nil {
		out := map[string]any{
			"active":     true,
			"streamType": "note",
			"fileId":     snap.FileID,
			"jobId":      snap.JobID,
			"seq":        snap.Seq,
			"phase":      snap.Phase,
			"markdown":   snap.Markdown,
		}
		if snap.Kind != "" {
			out["kind"] = snap.Kind
		}
		if snap.TotalParts > 0 {
			out["doneParts"] = snap.DoneParts
			out["totalParts"] = snap.TotalParts
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	if tsnap := srv.live.getTranscriptStream(s.User.ID, fileID); tsnap != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"active":     true,
			"streamType": "transcript",
			"fileId":     tsnap.FileID,
			"jobId":      tsnap.JobID,
			"seq":        tsnap.Seq,
			"phase":      tsnap.Phase,
			"doneParts":  tsnap.DoneParts,
			"totalParts": tsnap.TotalParts,
			"speakers":   tsnap.Speakers,
			"blocks":     tsnap.Blocks,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"active": false})
}

func (srv *Server) liveChannel(w http.ResponseWriter, r *http.Request, s *Session) {
	// a page of another site cannot open the channel with the person's cookie
	if r.Header.Get("Origin") != srv.cfg.AppOrigin {
		fail(w, http.StatusForbidden, "origin_refused", nil)
		return
	}
	app, err := url.Parse(srv.cfg.AppOrigin)
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{app.Host}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(16384)
	client := newLiveClient(conn)
	srv.live.add(s.User.ID, client)
	defer srv.live.remove(s.User.ID, client)
	ctx := r.Context()
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var message struct {
			Type         string            `json:"type"`
			Seq          int64             `json:"seq"`
			Capabilities *LiveCapabilities `json:"capabilities"`
		}
		if json.Unmarshal(raw, &message) != nil {
			continue
		}
		if message.Type == "capabilities" && message.Capabilities != nil {
			client.setCapabilities(*message.Capabilities)
			continue
		}
		if message.Type != "hello" {
			continue
		}
		if message.Capabilities != nil {
			client.setCapabilities(*message.Capabilities)
		}
		var seq int64
		if srv.db.QueryRow(`SELECT seq FROM user WHERE id = ?`, s.User.ID).Scan(&seq) == nil && seq > message.Seq {
			reply, _ := json.Marshal(map[string]any{"type": "map", "seq": seq})
			client.enqueue(outboundMsg{raw: reply})
		}
		// Hydrate active jobs and recently finished terminal jobs (last 5m) on reconnect (Spec 009/010/012 FR-009)
		recentCutoff := ts(srv.now().Add(-5 * time.Minute))
		if rows, err := srv.read.Query(`SELECT `+jobColumns+` FROM jobs WHERE user_id = ? AND (state IN ('queued', 'running') OR (state IN ('done', 'failed', 'cancelled') AND finished_at >= ?)) ORDER BY created_at`, s.User.ID, recentCutoff); err == nil {
			for rows.Next() {
				if job, err := scanJob(rows); err == nil {
					if payload, err := json.Marshal(map[string]any{"type": "job", "job": srv.jobOut(job)}); err == nil {
						client.enqueue(outboundMsg{raw: payload})
					}
				}
			}
			rows.Close()
		}
		for _, snap := range srv.live.activeStreamsOf(s.User.ID) {
			msg := map[string]any{
				"type":     "note_stream",
				"fileId":   snap.FileID,
				"jobId":    snap.JobID,
				"seq":      snap.Seq,
				"phase":    snap.Phase,
				"markdown": snap.Markdown,
			}
			if snap.Kind != "" {
				msg["kind"] = snap.Kind
			}
			if snap.TotalParts > 0 {
				msg["doneParts"] = snap.DoneParts
				msg["totalParts"] = snap.TotalParts
			}
			if payload, err := json.Marshal(msg); err == nil {
				client.enqueue(outboundMsg{raw: payload})
			}
		}
		for _, tsnap := range srv.live.activeTranscriptStreamsOf(s.User.ID) {
			if payload, err := json.Marshal(map[string]any{
				"type":       "transcript_stream",
				"fileId":     tsnap.FileID,
				"jobId":      tsnap.JobID,
				"seq":        tsnap.Seq,
				"phase":      tsnap.Phase,
				"doneParts":  tsnap.DoneParts,
				"totalParts": tsnap.TotalParts,
				"speakers":   tsnap.Speakers,
				"blocks":     tsnap.Blocks,
			}); err == nil {
				client.enqueue(outboundMsg{raw: payload})
			}
		}
	}
}
