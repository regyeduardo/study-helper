package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// The live channel (spec 003/007/009): each device of an account keeps a WebSocket open at /v1/live
// and receives strictly ordered events: map, space, access, job, note_stream, note_stream_end.
// On reconnect (hello), the server hydrates seq, active jobs, and active note_stream snapshots.

// StreamSnapshot keeps the latest progressive markdown snapshot of an in-flight Aula/Explicação.
type StreamSnapshot struct {
	FileID    string    `json:"fileId"`
	JobID     string    `json:"jobId"`
	UserID    string    `json:"-"`
	Seq       int64     `json:"seq"`
	Phase     string    `json:"phase"`
	Markdown  string    `json:"markdown"`
	UpdatedAt time.Time `json:"-"`
}

type outboundMsg struct {
	raw       []byte
	droppable bool // intermediate note_stream frames can coalesce under slow-client backpressure
}

type liveClient struct {
	conn   *websocket.Conn
	send   chan outboundMsg
	closed chan struct{}
	once   sync.Once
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

func (c *liveClient) writeLoop() {
	for {
		select {
		case msg := <-c.send:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = c.conn.Write(ctx, websocket.MessageText, msg.raw)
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
	// For critical messages (map/job/note_stream_end), wait briefly before giving up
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
	mu       sync.Mutex
	conns    map[string]map[*liveClient]bool
	watchers map[string][]func(any)
	streams  map[string]*StreamSnapshot // fileID -> active snapshot
}

func newHub() *hub {
	return &hub{
		conns:    map[string]map[*liveClient]bool{},
		watchers: map[string][]func(any){},
		streams:  map[string]*StreamSnapshot{},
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
	h.mu.Lock()
	snap := h.streams[fileID]
	var seq int64 = 1
	if snap != nil && snap.JobID == jobID {
		seq = snap.Seq + 1
	}
	snap = &StreamSnapshot{
		FileID:    fileID,
		JobID:     jobID,
		UserID:    userID,
		Seq:       seq,
		Phase:     phase,
		Markdown:  markdown,
		UpdatedAt: time.Now(),
	}
	h.streams[fileID] = snap
	h.mu.Unlock()

	h.sendOpts(userID, map[string]any{
		"type":     "note_stream",
		"fileId":   fileID,
		"jobId":    jobID,
		"seq":      seq,
		"phase":    phase,
		"markdown": markdown,
	}, true)
	return seq
}

func (h *hub) endStream(userID, fileID, jobID, status string) {
	h.mu.Lock()
	if snap := h.streams[fileID]; snap != nil && (jobID == "" || snap.JobID == jobID) {
		delete(h.streams, fileID)
	}
	h.mu.Unlock()
	h.send(userID, map[string]any{
		"type":   "note_stream_end",
		"fileId": fileID,
		"jobId":  jobID,
		"status": status,
	})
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

// GET /v1/notes/{id}/stream — returns the latest progressive markdown snapshot if the note is currently streaming.
func (srv *Server) getNoteStream(w http.ResponseWriter, r *http.Request, s *Session) {
	fileID := r.PathValue("id")
	snap := srv.live.getStream(s.User.ID, fileID)
	if snap == nil {
		writeJSON(w, http.StatusOK, map[string]any{"active": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active":   true,
		"fileId":   snap.FileID,
		"jobId":    snap.JobID,
		"seq":      snap.Seq,
		"phase":    snap.Phase,
		"markdown": snap.Markdown,
	})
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
	conn.SetReadLimit(4096)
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
			Type string `json:"type"`
			Seq  int64  `json:"seq"`
		}
		if json.Unmarshal(raw, &message) != nil || message.Type != "hello" {
			continue
		}
		var seq int64
		if srv.db.QueryRow(`SELECT seq FROM user WHERE id = ?`, s.User.ID).Scan(&seq) == nil && seq > message.Seq {
			reply, _ := json.Marshal(map[string]any{"type": "map", "seq": seq})
			client.enqueue(outboundMsg{raw: reply})
		}
		// Hydrate active jobs and active streaming snapshots on reconnect (Spec 009 FR-012)
		if rows, err := srv.read.Query(`SELECT `+jobColumns+` FROM jobs WHERE user_id = ? AND state IN ('queued', 'running') ORDER BY created_at`, s.User.ID); err == nil {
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
			if payload, err := json.Marshal(map[string]any{
				"type":     "note_stream",
				"fileId":   snap.FileID,
				"jobId":    snap.JobID,
				"seq":      snap.Seq,
				"phase":    snap.Phase,
				"markdown": snap.Markdown,
			}); err == nil {
				client.enqueue(outboundMsg{raw: payload})
			}
		}
	}
}
