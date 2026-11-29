package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/regyeduardo/study-helper/api/internal/generate"
)

// Spec 008 (FR-011, FR-027): interactive Tutor and Map mental chats executed directly on the Go server.

type chatRouteRequest struct {
	Messages  []generate.ChatMessage `json:"messages"`
	MapID     string                 `json:"mapId"`
	MapSource string                 `json:"mapSource"`
	LocalNote *struct {
		Name    string `json:"name"`
		Content string `json:"content"`
		Map     string `json:"map"`
	} `json:"localNote"`
}

func (srv *Server) tutorChat(w http.ResponseWriter, r *http.Request, s *Session) {
	srv.handleNoteChat(w, r, s, false)
}

func (srv *Server) mapChat(w http.ResponseWriter, r *http.Request, s *Session) {
	srv.handleNoteChat(w, r, s, true)
}

func (srv *Server) handleNoteChat(w http.ResponseWriter, r *http.Request, s *Session, isMap bool) {
	noteID := r.PathValue("id")
	var req chatRouteRequest
	if !readJSON(r, &req) || len(req.Messages) == 0 {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}

	var noteTitle, noteBody, mapSrc string
	if noteID == "local" && req.LocalNote != nil {
		noteTitle = req.LocalNote.Name
		noteBody = req.LocalNote.Content
		mapSrc = req.LocalNote.Map
	} else {
		row, err := findRow(srv.db, s.User.ID, noteID)
		if err != nil || row == nil || row.RemovedAt != nil {
			fail(w, http.StatusNotFound, "not_found", nil)
			return
		}
		noteTitle = row.Name
		noteBody = srv.noteText(r.Context(), s.User.ID, row)
		mapSrc = req.MapSource
		if isMap && mapSrc == "" && req.MapID != "" {
			mapSrc = srv.readPart(r.Context(), s.User.ID, row, "artifacts/"+req.MapID)
		}
	}

	spend := &jobSpending{}
	use := "tutor"
	jobKind := "tutor"
	stage := "tutor_reply"
	if isMap {
		use = "mapa"
		jobKind = "mapa"
		stage = "map_chat_reply"
	}
	ask := srv.chatFor(use, "tutor", spend.add)
	if ask == nil {
		fail(w, http.StatusServiceUnavailable, "ai_not_configured", nil)
		return
	}
	chatCtx := withMetricScope(r.Context(), MetricScope{UserID: s.User.ID, JobKind: jobKind, UseName: use, Stage: stage})

	wantSSE := strings.Contains(r.Header.Get("Accept"), "text/event-stream")
	var flusher http.Flusher
	if wantSSE {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		flusher, _ = w.(http.Flusher)
		fmt.Fprintf(w, "event: stage\ndata: %s\n\n", `{"stage":"Lendo a nota e consultando a IA"}`)
		if flusher != nil {
			flusher.Flush()
		}
	}

	var reply string
	var err error
	if isMap {
		reply, err = generate.MapChatReply(chatCtx, ask, noteTitle, noteBody, mapSrc, req.Messages)
	} else {
		reply, err = generate.TutorReply(chatCtx, ask, noteTitle, noteBody, req.Messages)
	}
	if err != nil {
		if wantSSE {
			errJSON, _ := json.Marshal(map[string]string{"error": "ai_failed", "message": err.Error()})
			fmt.Fprintf(w, "event: error\ndata: %s\n\n", errJSON)
			if flusher != nil {
				flusher.Flush()
			}
			return
		}
		fail(w, http.StatusBadGateway, "ai_failed", map[string]any{"message": err.Error()})
		return
	}

	if wantSSE {
		doneJSON, _ := json.Marshal(map[string]any{"reply": reply})
		fmt.Fprintf(w, "event: done\ndata: %s\n\n", doneJSON)
		if flusher != nil {
			flusher.Flush()
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reply": reply})
}
