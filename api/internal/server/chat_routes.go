package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/regyeduardo/study-helper/api/internal/generate"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// Spec 008 (FR-011, FR-027) & Spec 010 (FR-030): deep analytical Tutor and Map mental chats on the Go server.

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

func formatRecordingForChat(rec *transcribe.Recording) string {
	if rec == nil {
		return ""
	}
	var b strings.Builder
	spkNames := map[string]string{}
	for _, s := range rec.Speakers {
		spkNames[s.ID] = s.Name
	}
	if len(rec.Blocks) > 0 {
		b.WriteString("### Transcrição com falantes e minutos\n")
		for _, blk := range rec.Blocks {
			sec := int(blk.Start)
			if sec < 0 {
				sec = 0
			}
			who := spkNames[blk.Speaker]
			if who == "" {
				who = blk.Speaker
			}
			if who != "" {
				fmt.Fprintf(&b, "[%02d:%02d] %s: %s\n", sec/60, sec%60, who, strings.TrimSpace(blk.Text))
			} else {
				fmt.Fprintf(&b, "[%02d:%02d] %s\n", sec/60, sec%60, strings.TrimSpace(blk.Text))
			}
		}
		b.WriteString("\n")
	}
	if len(rec.Frames) > 0 {
		b.WriteString("### Leituras de tela da gravação\n")
		for _, f := range rec.Frames {
			if strings.TrimSpace(f.Text) == "" {
				continue
			}
			sec := max(0, int(f.At))
			fmt.Fprintf(&b, "- [%02d:%02d] %s\n", sec/60, sec%60, strings.TrimSpace(f.Text))
		}
		b.WriteString("\n")
	}
	if len(rec.Marks) > 0 {
		var marks []struct {
			At   float64 `json:"at"`
			Text string  `json:"text"`
		}
		if json.Unmarshal(rec.Marks, &marks) == nil && len(marks) > 0 {
			b.WriteString("### Marcações feitas durante a gravação\n")
			for _, m := range marks {
				sec := max(0, int(m.At))
				txt := strings.TrimSpace(m.Text)
				if txt == "" {
					txt = "(momento marcado)"
				}
				fmt.Fprintf(&b, "- [%02d:%02d] %s\n", sec/60, sec%60, txt)
			}
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String())
}

func formatHighlightsForChat(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var list []struct {
		Quote string `json:"quote"`
		Note  string `json:"note"`
	}
	if json.Unmarshal([]byte(raw), &list) != nil || len(list) == 0 {
		return ""
	}
	var b strings.Builder
	for _, h := range list {
		q := strings.TrimSpace(h.Quote)
		n := strings.TrimSpace(h.Note)
		if q == "" && n == "" {
			continue
		}
		if n != "" {
			fmt.Fprintf(&b, "- \"%s\" (anotação: %s)\n", q, n)
		} else {
			fmt.Fprintf(&b, "- \"%s\"\n", q)
		}
	}
	return strings.TrimSpace(b.String())
}

// BuildChatContext assembles the full note family context for deep analytical Chat (Spec 010 FR-030):
// current note + its recording/screens/marks + parent note (with full transcript, screens, marks) + child notes + highlights.
func (srv *Server) BuildChatContext(ctx context.Context, userID string, row *libraryRow) string {
	var sections []string

	// 1. Current note content
	currentText := strings.TrimSpace(srv.noteText(ctx, userID, row))
	if currentText != "" {
		sections = append(sections, "## Nota atual: "+row.Name+"\n"+currentText)
	}
	if row.Parts["transcript"] != "" {
		if rec, _ := srv.readRecording(ctx, userID, row); rec != nil {
			if formatted := formatRecordingForChat(rec); formatted != "" {
				sections = append(sections, "## Gravação / Transcrição desta nota\n"+formatted)
			}
		}
	}

	// 2. Highlights/annotations on current note
	if hl := formatHighlightsForChat(srv.readPart(ctx, userID, row, "highlights")); hl != "" {
		sections = append(sections, "## Destaques e anotações do usuário\n"+hl)
	}

	// 3. Parent note (e.g. original recording/transcript when chatting inside an Ata, Aula or Explicação)
	parentID := ""
	if row.ParentFileID != nil && *row.ParentFileID != "" {
		parentID = *row.ParentFileID
	} else {
		var meta map[string]any
		if json.Unmarshal(row.Meta, &meta) == nil {
			if p, _ := meta["parentFileId"].(string); p != "" {
				parentID = p
			}
		}
	}
	if parentID != "" && parentID != row.ID {
		if parent, err := findRow(srv.db, userID, parentID); err == nil && parent != nil && parent.RemovedAt == nil {
			var parentParts []string
			if parent.Parts["transcript"] != "" {
				if rec, _ := srv.readRecording(ctx, userID, parent); rec != nil {
					if formatted := formatRecordingForChat(rec); formatted != "" {
						parentParts = append(parentParts, formatted)
					}
				}
			}
			if len(parentParts) == 0 {
				if pt := strings.TrimSpace(srv.noteText(ctx, userID, parent)); pt != "" {
					parentParts = append(parentParts, pt)
				}
			}
			if phl := formatHighlightsForChat(srv.readPart(ctx, userID, parent, "highlights")); phl != "" {
				parentParts = append(parentParts, "### Destaques na nota mãe\n"+phl)
			}
			if len(parentParts) > 0 {
				sections = append(sections, "## Nota mãe (origem): "+parent.Name+"\n"+strings.Join(parentParts, "\n\n"))
			}
		}
	}

	// 4. Child notes already generated from this note (up to 10 concise summaries)
	rows, err := srv.read.Query(`SELECT `+rowColumns+` FROM library_items WHERE user_id = ? AND parent_file_id = ? AND item_kind = 'file' AND removed_at IS NULL AND trashed_at IS NULL ORDER BY updated_at DESC LIMIT 10`, userID, row.ID)
	if err == nil {
		defer rows.Close()
		var childSummaries []string
		for rows.Next() {
			child, scanErr := scanRow(rows)
			if scanErr != nil || child == nil {
				continue
			}
			excerpt := strings.TrimSpace(srv.noteText(ctx, userID, child))
			if r := []rune(excerpt); len(r) > 600 {
				excerpt = strings.TrimSpace(string(r[:600])) + "…"
			}
			if excerpt != "" {
				childSummaries = append(childSummaries, fmt.Sprintf("- **%s**: %s", child.Name, excerpt))
			} else {
				childSummaries = append(childSummaries, fmt.Sprintf("- **%s**", child.Name))
			}
		}
		if len(childSummaries) > 0 {
			sections = append(sections, "## Notas filhas relacionadas\n"+strings.Join(childSummaries, "\n"))
		}
	}

	return strings.Join(sections, "\n\n")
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
		noteBody = srv.BuildChatContext(r.Context(), s.User.ID, row)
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
		fmt.Fprintf(w, "event: stage\ndata: %s\n\n", `{"stage":"Analisando nota, origem e telas"}`)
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
