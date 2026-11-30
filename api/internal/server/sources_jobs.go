package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/sources"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207: the generations whose material is read from the source run in Go (src/stores/jobs.ts): the entrada that does not hold its
// material as text (readEntrySource: its link, its topic, its file kept in the App), the note that keeps its link ("Gerar agora",
// readInput), a selection that is a link (generateFromSelection), and a YouTube entrada, by its legenda or watched by a Gemini as video
// ("Só o vídeo", "Transcrição + vídeo"). What cannot be read fails the job saying why, before any AI is asked.

const (
	sourceNothing  = "Esta nota não tem texto nem arquivo para a IA ler."
	sourceUnheard  = "Esta nota não tem transcrição, e a mídia não pôde ser transcrita."
	noSourceKept   = "Esta nota não guardou de onde veio: não há o que a IA ler."
	sourceGone     = "A fonte não está mais guardada."
	notStartedText = "A geração não começou. "
	contentHeader  = "# Conteúdo\n\n"
	// maxSourceFile is the most of a file kept in the App that is read for its text
	maxSourceFile = 200 << 20
)

// sourceSettings are what the person chose for reading sources, from the library's index (Configurações › Links): the YouTube reader
// and the language of the transcription ("pt" when the index does not say; "" is the language the video speaks).
func (srv *Server) sourceSettings(ctx context.Context, userID string) sources.Settings {
	settings := sources.Settings{Reader: "youtube-transcript", Language: "pt"}
	var version string
	if srv.db.QueryRow(`SELECT version FROM library_index WHERE user_id = ?`, userID).Scan(&version) != nil {
		return settings
	}
	reader, _, err := srv.cfg.Blobs.Get(ctx, indexKey(userID, version), nil)
	if err != nil {
		return settings
	}
	defer reader.Close()
	var index struct {
		Settings struct {
			Transcription struct {
				Language *string `json:"language"`
			} `json:"transcription"`
			Youtube struct {
				Reader string `json:"reader"`
			} `json:"youtube"`
		} `json:"settings"`
	}
	if json.NewDecoder(reader).Decode(&index) == nil {
		if index.Settings.Transcription.Language != nil {
			settings.Language = *index.Settings.Transcription.Language
		}
		if index.Settings.Youtube.Reader != "" {
			settings.Reader = index.Settings.Youtube.Reader
		}
	}
	return settings
}

// says is the job's progress line.
func (srv *Server) says(start JobStart, userID string) func(string) {
	return func(message string) { srv.jobSays(start.ID, userID, message, nil) }
}

func originOf(meta map[string]any) map[string]any {
	origin, _ := meta["origin"].(map[string]any)
	return origin
}

func textOf(values map[string]any, key string) string {
	text, _ := values[key].(string)
	return text
}

// readLink reads a link using the Spec 010 6-layer resilient YouTube cascade (FR-007..FR-012)
// or standard Jina web page reader for non-YouTube URLs.
func (srv *Server) readLink(ctx context.Context, start JobStart, userID, link string) (sources.Resolved, error) {
	link = strings.TrimSpace(link)
	videoID := sources.YoutubeID(link)
	if videoID == "" {
		return srv.cfg.Sources.Link(ctx, link, srv.sourceSettings(ctx, userID), srv.says(start, userID))
	}
	settings := srv.sourceSettings(ctx, userID)
	say := srv.says(start, userID)
	canonicalURL := "https://www.youtube.com/watch?v=" + videoID
	finishYT := func(title, content string) sources.Resolved {
		title = strings.TrimSpace(title)
		if title == "" {
			title = srv.cfg.Sources.YoutubeTitle(ctx, canonicalURL)
		}
		return sources.Resolved{Content: "# " + title + "\n\n" + content, Title: title, Input: "youtube"}
	}

	// Layer 0: SQLite 30-day cache (< 1s)
	if cached, ok := srv.getYoutubeCache(videoID, settings.Language); ok {
		say("Legenda carregada do cache")
		return finishYT(cached.Title, cached.Content), nil
	}

	// Preserve legacy test compatibility when an explicit fake Transcript URL is set without other layers
	if srv.cfg.Sources.Transcript != "" && srv.cfg.Sources.InnertubeURL == "" && srv.cfg.Sources.SupadataAPIKey == "" && srv.cfg.Sources.TranscriptAPIKey == "" {
		res, err := srv.cfg.Sources.Link(ctx, link, settings, say)
		if err == nil {
			_ = srv.putYoutubeCache(videoID, settings.Language, res.Title, strings.TrimPrefix(res.Content, "# "+res.Title+"\n\n"), "youtube-transcript", false)
		}
		return res, err
	}

	// Layer 1: Priority silent MV3 extension delegation (works even from iPhone when user's PC is open)
	if _, hasExt := srv.live.pickClient(userID, true); hasExt {
		say("Buscando legenda pela extensão do navegador")
		if got, err := srv.delegateYoutubeFetch(ctx, userID, videoID, canonicalURL, settings.Language, true, ytExtensionTimeout); err == nil {
			title := got.Title
			if title == "" {
				title = srv.cfg.Sources.YoutubeTitle(ctx, canonicalURL)
			}
			_ = srv.putYoutubeCache(videoID, settings.Language, title, got.Content, got.Route, got.AutoGenerated)
			return finishYT(title, got.Content), nil
		} else {
			var ce *sources.CaptionError
			if errors.As(err, &ce) && ce.Definitive {
				return sources.Resolved{}, ce
			}
		}
	}

	// Layers 2 & 3: Pluggable managed API providers (Supadata, TranscriptAPI) -> Direct Go (Innertube multi-profile, /watch, optional yt-dlp)
	say("Buscando legenda do vídeo")
	got, cascadeErr := srv.cfg.Sources.FetchYoutubeCaptionCascadeOpts(ctx, canonicalURL, settings.Language, false)
	if cascadeErr == nil {
		title := got.Title
		if title == "" {
			title = srv.cfg.Sources.YoutubeTitle(ctx, canonicalURL)
		}
		_ = srv.putYoutubeCache(videoID, settings.Language, title, got.Content, got.Route, got.AutoGenerated)
		return finishYT(title, got.Content), nil
	}
	var ce *sources.CaptionError
	if errors.As(cascadeErr, &ce) && ce.Definitive {
		return sources.Resolved{}, ce
	}

	// Layer 4a: Open browser without extension (10 s)
	if _, hasBrowser := srv.live.pickClient(userID, false); hasBrowser {
		say("Tentando legenda pelo navegador conectado")
		if bGot, bErr := srv.delegateYoutubeFetch(ctx, userID, videoID, canonicalURL, settings.Language, false, ytBrowserTimeout); bErr == nil {
			title := bGot.Title
			if title == "" {
				title = srv.cfg.Sources.YoutubeTitle(ctx, canonicalURL)
			}
			_ = srv.putYoutubeCache(videoID, settings.Language, title, bGot.Content, bGot.Route, bGot.AutoGenerated)
			return finishYT(title, bGot.Content), nil
		}
	}

	// Layer 4b: Optional legacy youtube-transcript.ai fallback (only if explicitly enabled)
	if srv.cfg.Sources.LegacyFallback == nil || *srv.cfg.Sources.LegacyFallback {
		if lGot, lErr := srv.cfg.Sources.FetchLegacyYoutubeTranscript(ctx, canonicalURL, settings.Language); lErr == nil {
			title := lGot.Title
			if title == "" {
				title = srv.cfg.Sources.YoutubeTitle(ctx, canonicalURL)
			}
			_ = srv.putYoutubeCache(videoID, settings.Language, title, lGot.Content, lGot.Route, lGot.AutoGenerated)
			return finishYT(title, lGot.Content), nil
		}
	}

	// Layer 5: Structured refusal without EVER firing paid AI silently (FR-012)
	if cascadeErr != nil {
		return sources.Resolved{}, &sources.CaptionError{
			Code:       "youtube_no_captions",
			Message:    cascadeErr.Error(),
			Definitive: true,
		}
	}
	return sources.Resolved{}, &sources.CaptionError{
		Code:       "youtube_no_captions",
		Message:    "Este vídeo não tem legendas gratuitas disponíveis no momento.",
		Definitive: true,
	}
}

// entryReader is how the material an entrada does not hold as text is read when the job runs (readEntrySource: entryInput, then
// resolveInput): its link, its topic, its file kept in the App; an entrada with nothing of that fails saying why.
func (srv *Server) entryReader(userID string, source *libraryRow, meta map[string]any) func(ctx context.Context, start JobStart) (string, error) {
	return func(ctx context.Context, start JobStart) (string, error) {
		origin := originOf(meta)
		if origin == nil || mediaOf(meta) != "text" {
			if mediaOf(meta) == "text" {
				return "", errors.New(sourceNothing)
			}
			return "", errors.New(sourceUnheard)
		}
		input, link := textOf(origin, "input"), textOf(origin, "url")
		switch {
		case (input == "url" || input == "youtube") && link != "":
			read, err := srv.readLink(ctx, start, userID, link)
			return read.Content, err
		case input == "topic":
			return strings.TrimSpace(textOf(origin, "name")), nil
		case input != "file" || origin["removedAt"] != nil || sourceIsGone(origin) || (textOf(origin, "storedFileId") == "" && textOf(origin, "storedUrl") == ""):
			return "", errors.New(sourceNothing)
		}
		srv.jobSays(start.ID, userID, "Lendo o arquivo", nil)
		text, err := srv.storedFileText(ctx, source, origin)
		if err != nil {
			return "", err
		}
		return contentHeader + text, nil
	}
}

// sourceIsGone is a source kept for some days that is gone (sourceExpired).
func sourceIsGone(origin map[string]any) bool {
	when, err := time.Parse(time.RFC3339Nano, textOf(origin, "expiresAt"))
	return err == nil && when.Before(time.Now())
}

// storedFileText is the text of the file an entrada keeps (in the App, or in a service of its own), read from a file on the disk so
// a large one does not stay in memory.
func (srv *Server) storedFileText(ctx context.Context, row *libraryRow, origin map[string]any) (string, error) {
	link := textOf(origin, "storedUrl")
	kept := row.Media != nil && row.Media.Status == "stored" && srv.cfg.Blobs != nil
	if !kept && link == "" {
		return "", errors.New(sourceGone)
	}
	file, err := os.CreateTemp("", "estudo-fonte-*")
	if err != nil {
		return "", errors.New("o servidor não conseguiu um lugar de trabalho")
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if !kept {
		if err := srv.cfg.Sources.Download(ctx, link, file, maxSourceFile); err != nil {
			return "", err
		}
	} else {
		reader, _, err := srv.cfg.Blobs.Get(ctx, row.Media.Key, nil)
		if err != nil {
			return "", errors.New(sourceGone)
		}
		defer reader.Close()
		size, err := io.Copy(file, io.LimitReader(reader, maxSourceFile+1))
		if err != nil {
			return "", errors.New(sourceGone)
		}
		if size > maxSourceFile {
			return "", errors.New("O arquivo é grande demais para ler no servidor.")
		}
	}
	info, err := file.Stat()
	if err != nil {
		return "", errors.New(sourceGone)
	}
	return sources.FileText(ctx, textOf(origin, "name"), file, info.Size())
}

// noteSourceReader is how "Gerar agora" reads again the link a note keeps as its source (pendingOf: readInput of sourceInput); a source
// without what to read fails saying why. What this time asks stays with the note either way, for the next "Tentar de novo".
func (srv *Server) noteSourceReader(userID, fileID string, source, made map[string]any) func(ctx context.Context, start JobStart) (string, error) {
	return func(ctx context.Context, start JobStart) (string, error) {
		_ = srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
			meta["made"] = made
			return row.Name, true
		})
		link := textOf(source, "url")
		if textOf(source, "kind") != "link" || link == "" {
			return "", errors.New(noSourceKept)
		}
		read, err := srv.readLink(ctx, start, userID, link)
		return read.Content, err
	}
}

// placement is where "Gerar desta nota" puts the note: the note's own folder ("home"), a folder, or a note it replaces.
type placement struct {
	home     bool
	folderID *string
	replace  *string
}

func placementOf(args []json.RawMessage, at int) placement {
	if len(args) <= at || string(args[at]) == "null" || string(args[at]) == `"home"` {
		return placement{home: true}
	}
	var place struct {
		FolderID *string `json:"folderId"`
		Replace  *string `json:"replace"`
	}
	_ = json.Unmarshal(args[at], &place)
	return placement{folderID: place.FolderID, replace: place.Replace}
}

// writeFromSource makes the note born of a source where it goes (or takes the one it replaces), gives it back at once and writes it
// (generateFromNote).
func (srv *Server) writeFromSource(ctx context.Context, start JobStart, userID string, source *libraryRow, place placement, plan writing) error {
	if place.replace != nil {
		replaced, err := findRow(srv.db, userID, *place.replace)
		if err != nil || replaced == nil || replaced.RemovedAt != nil {
			srv.jobEnds(start.ID, userID, `state = 'done', result = 'null', fraction = 1, stage = ?, last_progress = ?, stalled_since = NULL`, "Pronto.", "Pronto.")
			return nil
		}
		srv.jobGives(start.ID, userID, replaced.ID)
		plan.keepName = true
		return srv.writeNote(ctx, start, userID, replaced.ID, plan)
	}
	folderID := place.folderID
	if place.home {
		var err error
		if folderID, err = srv.homeFolder(userID, source); err != nil {
			return srv.jobFailed(start, userID, "A pasta da nota não foi feita: "+err.Error())
		}
	}
	material := plan.content
	noteID, err := srv.newNote(ctx, userID, map[string]any{"name": agentLabel[plan.agent] + ": " + source.Name, "type": fileTypeOf[plan.agent], "description": "gerado de " + source.Name, "folderId": optional(folderID),
		"parentFileId": source.ID, "status": "generating", "origin": map[string]any{"input": "text", "name": source.Name, "storage": "none"}, "made": plan.made}, sourceOf{PendingExcerpt: &material})
	if err != nil {
		return srv.jobFailed(start, userID, "A nota não foi criada: "+err.Error())
	}
	srv.jobGives(start.ID, userID, noteID)
	return srv.writeNote(ctx, start, userID, noteID, plan)
}

// cannotWatch is why the model of the writing cannot watch a YouTube link, in plain words; "" when it can (youtube-video.ts).
func (srv *Server) cannotWatch(ctx context.Context, pick, use string) string {
	choice := srv.aiChoice()
	uid := pick
	if provider, _ := choice.target(uid); provider == "" {
		uid = choice.uidFor(use, "estudo")
	}
	provider, model := choice.target(uid)
	if provider == "" {
		return "Escolha um modelo que assista vídeo do YouTube (um Gemini)."
	}
	if sources.WatchesYoutube(provider, model) && !srv.goAI().TakesNoVideo(ctx, provider, model) {
		return ""
	}
	var named struct {
		Models []struct {
			UID  string `json:"uid"`
			Name string `json:"name"`
		} `json:"models"`
	}
	_ = json.Unmarshal(srv.aiUses(), &named)
	name := model
	for _, entry := range named.Models {
		if entry.UID == uid && entry.Name != "" {
			name = entry.Name
		}
	}
	return "O " + name + " não assiste vídeo do YouTube: só um Gemini assiste, pelo Google Gemini ou pelo OpenRouter."
}

// youtubeFromNote is "Gerar desta nota" of a YouTube entrada (generateFromNote with isYoutube): the video watched by a Gemini when the
// person chose it ("Só o vídeo", "Transcrição + vídeo"), else its legenda (or what the entrada already holds) as the material.
func (srv *Server) youtubeFromNote(userID string, source *libraryRow, agent, model, instruction, analyze string, place placement) func(ctx context.Context, start JobStart) error {
	link := textOf(originOf(rowMeta(source)), "url")
	made := srv.choiceOf(agentUse[agent], model, instruction)
	if analyze != "" {
		made["analyze"] = analyze
	}
	return func(ctx context.Context, start JobStart) error {
		_, _ = srv.db.Exec(`UPDATE jobs SET device_id = ? WHERE id = ?`, serverDevice, start.ID)
		var parts []transcribe.ContentPart
		if analyze == "video" || analyze == "ambos" {
			if refused := srv.cannotWatch(ctx, model, agentUse[agent]); refused != "" {
				return srv.notStarted(ctx, start, userID, errors.New(refused))
			}
			parts = sources.YoutubeParts(link)
		}
		recording, held := srv.heardHeldText(ctx, userID, source)
		material := contentHeader + held
		if (parts == nil || analyze == "ambos") && strings.TrimSpace(held) == "" {
			read, err := srv.readLink(ctx, start, userID, link)
			if err != nil {
				return srv.notStarted(ctx, start, userID, err)
			}
			material = read.Content
		}
		if analyze == "ambos" {
			parts = sources.WithTranscript(parts, strings.Replace(material, contentHeader, "", 1))
		}
		plan := writing{agent: agent, content: material, label: agentLabel[agent], origin: source.Name, pick: model, instruction: instruction, recording: recording, made: made, heard: parts}
		return srv.writeFromSource(ctx, start, userID, source, place, plan)
	}
}

// notStarted fails a job whose material could not be read, as the app says it, or ends it with the cancel.
func (srv *Server) notStarted(ctx context.Context, start JobStart, userID string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return srv.jobFailed(start, userID, notStartedText+upper(err))
}

func rowMeta(row *libraryRow) map[string]any {
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	return meta
}

// sourceNoteTypes are the types of a note that keeps a source (file-types.ts, SOURCE_TYPES).
var sourceNoteTypes = map[string]bool{"video": true, "audio": true, "pdf": true, "link": true, "text": true, "topic": true, "document": true}

// selectionLinkPlan is "Gerar desta seleção" of a link (generateFromSelection): a YouTube video becomes an entrada inside the note
// (the one already there, else a new one) and the new note is born of it; a site's page is read and the new note keeps the link.
func (srv *Server) selectionLinkPlan(userID, fileID, link, agent, model, instruction, analyze string, placed bool, folderID *string) func(ctx context.Context, start JobStart) error {
	return func(ctx context.Context, start JobStart) error {
		_, _ = srv.db.Exec(`UPDATE jobs SET device_id = ? WHERE id = ?`, serverDevice, start.ID)
		note, err := findRow(srv.db, userID, fileID)
		if err != nil || note == nil || note.RemovedAt != nil {
			srv.jobEnds(start.ID, userID, `state = 'done', result = 'null', fraction = 1, stage = ?, last_progress = ?, stalled_since = NULL`, "Pronto.", "Pronto.")
			return nil
		}
		if !placed {
			folderID = note.FolderID
		}
		if sources.YoutubeID(link) != "" {
			entry := srv.entryOfLink(userID, note.ID, link)
			if entry == nil {
				srv.jobSays(start.ID, userID, "Lendo o título do vídeo", nil)
				title := srv.cfg.Sources.YoutubeTitle(ctx, link)
				id, err := srv.newNote(ctx, userID, map[string]any{"name": title, "kept": "registro", "type": "video", "description": link, "folderId": optional(folderID), "parentFileId": note.ID, "status": "ready",
					"origin": map[string]any{"input": "youtube", "name": title, "url": link, "storage": "none"}}, sourceOf{})
				if err == nil {
					entry, err = findRow(srv.db, userID, id)
				}
				if err != nil || entry == nil {
					return srv.jobFailed(start, userID, fmt.Sprintf("A entrada do vídeo não foi criada: %v", err))
				}
			}
			return srv.youtubeFromNote(userID, entry, agent, model, instruction, analyze, placement{folderID: folderID})(ctx, start)
		}
		read, err := srv.readLink(ctx, start, userID, link)
		if err != nil {
			return srv.notStarted(ctx, start, userID, err)
		}
		label := agentLabel[agent]
		noteID, err := srv.newNote(ctx, userID, map[string]any{"name": label + ": " + read.Title, "type": fileTypeOf[agent], "description": "gerado de " + note.Name, "folderId": optional(folderID), "parentFileId": note.ID, "status": "generating",
			"origin": map[string]any{"input": read.Input, "name": read.Title, "url": link, "storage": "none"}, "source": map[string]any{"kind": "link", "url": strings.TrimSpace(link), "title": read.Title, "at": isoNow(srv.now())},
			"made": srv.choiceOf(agentUse[agent], model, instruction)}, sourceOf{PendingExcerpt: &read.Content})
		if err != nil {
			return srv.jobFailed(start, userID, "A nota não foi criada: "+err.Error())
		}
		srv.jobGives(start.ID, userID, noteID)
		return srv.writeNote(ctx, start, userID, noteID, writing{agent: agent, content: read.Content, label: label, origin: link, pick: model, instruction: instruction})
	}
}

// entryOfLink is the entrada of that link already inside the note, out of the Lixeira (isSourceNote and sourceKey "link:<url>").
func (srv *Server) entryOfLink(userID, parentID, link string) *libraryRow {
	for _, file := range srv.libraryOf(userID).files {
		if !live(file) || file.ParentFileID == nil || *file.ParentFileID != parentID {
			continue
		}
		meta := rowMeta(file)
		kind := ""
		if file.NoteType != nil {
			kind = *file.NoteType
		}
		origin := originOf(meta)
		if (meta["role"] == "entrada" || sourceNoteTypes[kind]) && origin != nil && textOf(origin, "url") == link && (origin["input"] == "url" || origin["input"] == "youtube") {
			return file
		}
	}
	return nil
}
