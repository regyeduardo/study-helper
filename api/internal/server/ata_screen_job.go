package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/generate"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207 ("Transcrição + quadros do vídeo"): the Ata, the Aula and the Explicação with the screen read step by step, in Go (src/stores/jobs.ts:
// openChosenScreen, lookAtVideo, markedSourceFor, stepsOf; screen-check.ts). The screen comes from what is already kept (T211: the
// generation never decodes the video): the photos the recording marked, or the index of the video's screens made when it was kept. What
// keeps the screen the person chose from being read stops the work before anything is written, saying why (T188).

const (
	noVideoToRead   = "o vídeo desta nota não está mais guardado."
	videoElsewhere  = "o vídeo desta nota não está no App, e o servidor só lê a tela do que está no App."
	videoGoingUp    = "o vídeo desta nota ainda está subindo: peça de novo quando o envio terminar."
	darkScreen      = "O vídeo está todo escuro no começo, no meio e no fim: a gravação não pegou a imagem da tela, então não há o que ler."
	noMoments       = "esta nota não tem os momentos da fala para achar a tela: refaça a transcrição."
	visionTryFailed = "O modelo de visão falhou no teste com um quadro do vídeo: "
	framesRefused   = "O vídeo não deixa ler os quadros: "
	screenReadHead  = "Leitura da tela (o que aparecia na tela do vídeo, lido pelos quadros):\n"
	// the looks of the Ata (ata-ai.ts: MIN_VISION_TOKENS, VISION_TIMEOUT_MS; screen-check.ts: DARK, FLAT)
	visionMinTokens = 2000
	visionLimit     = 90 * time.Second
	darkMean        = 24
	flatSpread      = 4
)

// unreadScreen is the screen the person chose that could not be read (unread): why, that nothing was written, and what to do.
func unreadScreen(why string) error {
	if !strings.HasPrefix(why, "A tela não foi lida: ") {
		why = "A tela não foi lida: " + why
	}
	return errors.New(why + " Nada foi escrito. " + withoutScreen)
}

// ataFailure is why an Ata was not written: the screen chosen that was not read, as the app says it, or the error itself.
func ataFailure(err error) string {
	var unread *transcribe.ScreenUnread
	if errors.As(err, &unread) {
		return unreadScreen(err.Error()).Error()
	}
	return upper(err)
}

// seeingAtaAI is the AI of the Ata with a vision model (appAi): the looks, at least 2000 tokens and 90 s each, counted in its models
// and its cost.
type seeingAtaAI struct {
	*serverAtaAI
	provider, model string
}

func (a *seeingAtaAI) HasVision() bool { return true }

func (a *seeingAtaAI) See(ctx context.Context, images []string, prompt string, tokens int) (string, error) {
	maxTokens := max(tokens, visionMinTokens)
	cfg := a.srv.goAI()
	cfg.OnUsage = func(u transcribe.Usage) {
		a.srv.metrics.RecordUsage(withStage(ctx, "ata_vision"), u, fallbackInfo{}, nil, nil)
	}
	a.mu.Lock()
	a.used["vision"] = a.model
	a.mu.Unlock()
	// Single-layer HTTP retries live inside cfg.SeeFull; here we only do at most 1 controlled recovery
	// for truncation (finish == "length") or empty vision output (Spec 009 FR-025).
	for attempt := 1; attempt <= 2; attempt++ {
		see, err := cfg.SeeFull(a.provider, a.model, maxTokens, visionLimit, a.spend)
		if err != nil {
			return "", err
		}
		text, finish, err := see(ctx, images, prompt)
		if err != nil {
			return "", err
		}
		trimmed := strings.TrimSpace(text)
		if finish == "length" && attempt == 1 && maxTokens < maxAtaVisionTokens {
			maxTokens = min(maxAtaVisionTokens, maxTokens*2)
			continue
		}
		if trimmed != "" {
			return text, nil
		}
		if attempt == 2 {
			return "", errors.New("o modelo de visão respondeu vazio")
		}
	}
	return "", errors.New("o modelo de visão respondeu vazio")
}

func (a *serverAtaAI) spend(usd float64) {
	a.mu.Lock()
	a.cost += usd
	a.mu.Unlock()
}

// cannotWrite is why the server has no text model for these passes of the Ata, known before the screen is looked at; "" when it has.
func (a *serverAtaAI) cannotWrite(passes ...string) string {
	choice, cfg := a.srv.aiChoice(), a.srv.goAI()
	for _, pass := range passes {
		provider, _ := choice.target(a.uidFor(pass))
		if provider == "" {
			return "Nenhum modelo de IA do servidor lê a tela e escreve: escolha um em Configurações › Inteligência artificial."
		}
		if err := cfg.Asks(provider); err != nil {
			return "Nada foi escrito: " + err.Error() + "."
		}
	}
	return ""
}

// storedScreens are the photos of the screens kept in the note, as the stills of the screen (markedFrameSource): the photo of a moment
// is the one of the screen showing then.
type storedScreens struct {
	srv           *Server
	userID        string
	row           *libraryRow
	part          string
	missing       string
	screens       []transcribe.MarkedScreen
	width, height int
	mu            sync.Mutex
	photos        map[int]string
}

func (s *storedScreens) photo(ctx context.Context, at float64) (string, error) {
	n := 0
	for k, screen := range s.screens {
		if screen.At <= at {
			n = k
		}
	}
	s.mu.Lock()
	kept, ok := s.photos[n]
	s.mu.Unlock()
	if ok {
		return kept, nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	var photo struct {
		Image string `json:"image"`
	}
	if json.Unmarshal([]byte(s.srv.readPart(ctx, s.userID, s.row, fmt.Sprintf(s.part, n))), &photo) != nil || photo.Image == "" {
		return "", fmt.Errorf(s.missing, n+1)
	}
	s.mu.Lock()
	s.photos[n] = photo.Image
	s.mu.Unlock()
	return photo.Image, nil
}

func (s *storedScreens) Full(ctx context.Context, at float64) (string, error) {
	return s.photo(ctx, at)
}

func (s *storedScreens) Crop(ctx context.Context, at float64, box transcribe.Box) (string, error) {
	photo, err := s.photo(ctx, at)
	if err != nil {
		return "", err
	}
	return generate.CropPhoto(photo, box, s.width, s.height)
}

// keptElsewhere: the media of the note is kept out of the App (the Drive, a host), where only the app reads it.
func keptElsewhere(row *libraryRow) bool {
	var meta struct {
		Origin struct {
			File string `json:"storedFileId"`
			URL  string `json:"storedUrl"`
		} `json:"origin"`
	}
	_ = json.Unmarshal(row.Meta, &meta)
	return meta.Origin.File != "" || meta.Origin.URL != ""
}

func hasTexts(screens []transcribe.MarkedScreen) bool {
	for _, screen := range screens {
		if len(screen.Texts) > 0 {
			return true
		}
	}
	return false
}

// screenToRead is the screen of the note for the Ata or the note, checked before anything is written (openChosenScreen, checkScreen): the
// screens the recording marked, or the index of its video (waited for while it is made, saying how much); someone reads it; there is a
// picture in it; the vision model answers about one photo. The error is what the person reads.
func (srv *Server) screenToRead(ctx context.Context, userID, fileID string, rec transcribe.Recording, ai *serverAtaAI, say func(string)) (*generate.AtaScreen, generate.AtaAI, error) {
	refuse := func(why string) (*generate.AtaScreen, generate.AtaAI, error) {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, unreadScreen(why)
	}
	row, err := findRow(srv.db, userID, fileID)
	if err != nil || row == nil || row.RemovedAt != nil {
		return nil, nil, errors.New("A nota não está mais lá.")
	}
	choice := srv.aiChoice()
	uid := ai.chosen.Video
	if provider, _ := choice.target(uid); provider == "" {
		uid = choice.uidFor("tela", "midia")
	}
	var own struct {
		generate.ScreenIndex
		MadeBy string `json:"madeBy"`
	}
	_ = json.Unmarshal(rec.ScreenIndex, &own)
	if uid == "" && !hasTexts(own.Screens) {
		return refuse(noReader)
	}
	screen := &generate.AtaScreen{Index: own.ScreenIndex, Strict: true, Separated: true}
	frames := &storedScreens{srv: srv, userID: userID, row: row, photos: map[int]string{}}
	if own.MadeBy == "gravacao" && len(own.Screens) > 0 && row.Parts["telas/000"] != "" {
		frames.part, frames.missing = "telas/%03d", "A foto da tela marcada %d da gravação não veio."
		frames.screens, frames.width, frames.height = own.Screens, own.Width, own.Height
	} else {
		switch {
		case row.Media != nil && row.Media.Status == "uploading":
			return refuse(videoGoingUp)
		case row.Media == nil && keptElsewhere(row):
			return refuse(videoElsewhere)
		case row.Media == nil || row.Media.Status != "stored" || !strings.HasPrefix(row.Media.Mime, "video/"):
			return refuse(noVideoToRead)
		}
		kept, fresh, err := srv.screenIndexFor(ctx, userID, fileID, func(fraction float64) {
			say(fmt.Sprintf("Preparando as telas do vídeo · %d%%", int(fraction*100)))
		})
		if err != nil {
			return refuse("As telas do vídeo não ficaram prontas: " + err.Error() + ".")
		}
		if kept.Dark {
			return refuse(darkScreen)
		}
		frames.row, frames.part, frames.missing = fresh, "telas/video/%03d", "A foto da tela %d do vídeo não veio."
		frames.screens, frames.width, frames.height = kept.Screens, kept.Width, kept.Height
		// the index the transcription kept, with the text of its screens, when it is of this video
		if len(own.Screens) == 0 || own.Width != kept.Width || own.Height != kept.Height {
			screen.Index = generate.ScreenIndex{Width: kept.Width, Height: kept.Height, Area: kept.Area, Screens: kept.Screens}
			screen.Separated = false
		}
	}
	screen.Frames = frames
	say("Conferindo se dá para ler a tela do vídeo")
	if uid == "" && !hasTexts(screen.Index.Screens) {
		return refuse(noReader)
	}
	// the photos near the start, in the middle and near the end: a picture in one of them
	times := []float64{1}
	if duration := frames.screens[len(frames.screens)-1].End; duration > 0 {
		times = times[:0]
		for _, fraction := range []float64{0.1, 0.5, 0.9} {
			times = append(times, math.Round(duration*fraction*10)/10)
		}
	}
	sample, widest, dark := "", -1.0, true
	for _, at := range times {
		photo, err := frames.Full(ctx, at)
		if err != nil {
			return refuse(framesRefused + err.Error())
		}
		mean, spread, err := generate.PhotoGray(photo)
		if err != nil {
			return refuse(framesRefused + err.Error())
		}
		if spread > widest {
			sample, widest = photo, spread
		}
		dark = dark && mean < darkMean && spread < flatSpread
	}
	if dark {
		return refuse(darkScreen)
	}
	if uid == "" {
		return screen, ai, nil
	}
	provider, model := choice.target(uid)
	trying := srv.goAI()
	trying.Retries = 2
	try, err := trying.SeeWith(provider, model, 16, 30*time.Second, ai.spend)
	if err == nil {
		_, err = try(ctx, []string{sample}, tryPrompt)
	}
	if err != nil {
		return refuse(visionTryFailed + err.Error())
	}
	return screen, &seeingAtaAI{serverAtaAI: ai, provider: provider, model: model}, nil
}

// screenOfAta returns the screen to read for an Ata: ONLY when the user explicitly opted into "quadros"
// ("Transcrição + quadros do vídeo"). Standard ("transcricao" or unset) uses cached local OCR at $0 / 0 vision calls.
// If Layer 2 vision was already cached on the media note (rec.ScreenVision), it skips the vision probe completely.
func (srv *Server) screenOfAta(ctx context.Context, userID, fileID, kind, asked string, rec transcribe.Recording, ai *serverAtaAI, say func(string)) (*generate.AtaScreen, generate.AtaAI, error) {
	if kind != "video" || asked != "quadros" {
		return nil, ai, nil
	}
	if why := ai.cannotWrite("context", "write"); why != "" {
		return nil, nil, errors.New(why)
	}
	if rec.ScreenVision && (len(rec.ScreenSummary) > 0 || len(rec.Frames) > 0) {
		return &generate.AtaScreen{Strict: false}, ai, nil
	}
	screen, seeing, err := srv.screenToRead(ctx, userID, fileID, rec, ai, say)
	if err != nil {
		return nil, nil, err
	}
	screen.Strict = true
	return screen, seeing, nil
}

// lookAtVideo is the screen of a video read step by step for an Aula or an Explicação (lookAtVideo), added to what it is written from.
// Reuses permanently cached Leitura de tela when available (0 vision calls), and caches on-demand vision upgrades back onto the media note.
func (srv *Server) lookAtVideo(userID, fileID string, rec *transcribe.Recording, chosen ataModels, startedAt time.Time) func(ctx context.Context, say func(string)) (string, error) {
	return func(ctx context.Context, say func(string)) (string, error) {
		if rec == nil || len(rec.Blocks) == 0 {
			return "", unreadScreen(noMoments)
		}
		if rec.ScreenVision && (len(rec.ScreenSummary) > 0 || len(rec.Frames) > 0) {
			say("Reaproveitando leitura de tela já salva na nota")
			read, _, _, err := generate.ReadVideoScreenCached(ctx, *rec, generate.AtaScreen{}, &serverAtaAI{srv: srv, chosen: chosen, used: map[string]string{}}, say, startedAt)
			if err != nil || read == "" {
				return "", err
			}
			return screenReadHead + read, nil
		}
		ai := &serverAtaAI{srv: srv, chosen: chosen, used: map[string]string{}}
		if why := ai.cannotWrite("context"); why != "" {
			return "", errors.New(why)
		}
		screen, seeing, err := srv.screenToRead(ctx, userID, fileID, *rec, ai, say)
		if err != nil {
			return "", err
		}
		read, summary, exact, err := generate.ReadVideoScreenCached(ctx, *rec, *screen, seeing, say, startedAt)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", unreadScreen(err.Error())
		}
		if seeing.HasVision() {
			if cErr := srv.keepScreenReading(ctx, userID, fileID, summary, exact, true); cErr != nil {
				srv.logf("telas: %s: cache de leitura de tela não salvo: %v", fileID, cErr)
			}
		}
		if cost := ai.Cost(); cost != nil {
			srv.logf("telas: %s: a tela lida para a nota, US$ %.4f", fileID, *cost)
		}
		if read == "" {
			return "", nil
		}
		return screenReadHead + read, nil
	}
}

// stepsOf is what a note of a video keeps of "Modelos por passo" (stepsOf): the model each step used, the picked one or its default.
func (srv *Server) stepsOf(chosen ataModels) map[string]any {
	choice := srv.aiChoice()
	first := func(uids ...string) string {
		for _, uid := range uids {
			if uid != "" {
				return uid
			}
		}
		return ""
	}
	own := choice.Steps["contexto"]
	if provider, _ := choice.target(own); provider == "" {
		own = ""
	}
	steps := map[string]any{}
	if video := first(chosen.Video, choice.uidFor("tela", "midia")); video != "" {
		steps["video"] = video
	}
	if contexto := first(chosen.Context, own, chosen.Model, choice.uidFor("ata", "estudo")); contexto != "" {
		steps["context"] = contexto
	}
	return steps
}

// stepModels are the models of the steps of a note written step by step (generateFromNote): the Escrita is the note's model.
func (srv *Server) stepModels(args []json.RawMessage, at int, use, model string) ataModels {
	var chosen ataModels
	if at < len(args) {
		_ = json.Unmarshal(args[at], &chosen)
	}
	if chosen.Model == "" {
		if chosen.Model = model; model == "" {
			chosen.Model = srv.aiChoice().uidFor(use, "estudo")
		}
	}
	return chosen
}

// jsonSpan is where the value of a key of a JSON object is in it (its first object, not the ones inside); ok false when there is none.
// The part of a transcription has up to 13.7 MB (the photos of the frames): it is never decoded whole to change a name.
func jsonSpan(raw []byte, key string) (int, int, bool) {
	at := 0
	space := func() {
		for at < len(raw) && bytes.IndexByte([]byte(" \t\r\n,:"), raw[at]) >= 0 {
			at++
		}
	}
	text := func() {
		for at++; at < len(raw) && raw[at] != '"'; at++ {
			if raw[at] == '\\' {
				at++
			}
		}
		at++
	}
	value := func() {
		if at >= len(raw) {
			return
		}
		switch raw[at] {
		case '"':
			text()
		case '{', '[':
			for depth := 0; at < len(raw); {
				switch raw[at] {
				case '"':
					text()
					continue
				case '{', '[':
					depth++
				case '}', ']':
					depth--
				}
				if at++; depth == 0 {
					return
				}
			}
		default:
			for at < len(raw) && bytes.IndexByte([]byte(",}] \t\r\n"), raw[at]) < 0 {
				at++
			}
		}
	}
	space()
	if at >= len(raw) || raw[at] != '{' {
		return 0, 0, false
	}
	at++
	for {
		space()
		if at >= len(raw) || raw[at] != '"' {
			return 0, 0, false
		}
		start := at
		text()
		name := ""
		_ = json.Unmarshal(raw[start:min(at, len(raw))], &name)
		space()
		start = at
		value()
		if at > len(raw) {
			return 0, 0, false
		}
		if name == key {
			return start, at, true
		}
	}
}

// keepTileNames keeps in the recording the names the call's tiles gave its voices (generateAta: updateSidecar and, for a note read as its
// transcription, saveContent).
func (srv *Server) keepTileNames(ctx context.Context, userID, fileID string, speakers []transcribe.Speaker) error {
	row, err := findRow(srv.db, userID, fileID)
	if err != nil || row == nil || row.RemovedAt != nil {
		return errors.New("a nota não está mais lá")
	}
	raw := srv.readPartBytes(ctx, userID, row, "transcript")
	recordingAt, recordingEnd, ok := jsonSpan(raw, "recording")
	if !ok {
		return errors.New("a gravação não abriu")
	}
	recording := raw[recordingAt:recordingEnd]
	from, to, ok := jsonSpan(recording, "speakers")
	if !ok {
		return errors.New("a gravação não abriu")
	}
	var blocks []transcribe.Block
	if at, end, ok := jsonSpan(recording, "blocks"); !ok || json.Unmarshal(recording[at:end], &blocks) != nil {
		return errors.New("a gravação não abriu")
	}
	text := transcribe.TranscriptText(blocks, speakers)
	type change struct {
		from, to int
		value    any
	}
	changes := []change{{recordingAt + from, recordingAt + to, speakers}}
	if at, end, ok := jsonSpan(raw, "transcript"); ok {
		said := change{at, end, text}
		if at < recordingAt {
			changes = []change{said, changes[0]}
		} else {
			changes = append(changes, said)
		}
	}
	body := make([]byte, 0, len(raw)+4096)
	done := 0
	for _, c := range changes {
		value, _ := json.Marshal(c.value)
		body = append(append(body, raw[done:c.from]...), value...)
		done = c.to
	}
	body = append(body, raw[done:]...)
	if !json.Valid(body) {
		return errors.New("a gravação não ficou legível")
	}
	if _, err := srv.writePart(ctx, userID, fileID, "transcript", body); err != nil {
		return err
	}
	if !readsAsTranscript(row) {
		return nil
	}
	said := strings.TrimSpace(text)
	if _, err := srv.writePart(ctx, userID, fileID, "text", []byte(said)); err != nil {
		return err
	}
	return srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
		meta["words"], meta["readingMinutes"], meta["updated"] = wordCount(said), readingMinutes(said), srv.stamp()
		return row.Name, true
	})
}

// keepScreenReading permanently caches the unified Leitura de tela (screenSummary, screenTerms, screenVision)
// inside the media note's `transcript` part so all future Notas filhas and Chat reuse it at $0 / 0s (Option A).
func (srv *Server) keepScreenReading(ctx context.Context, userID, fileID string, summary []transcribe.ScreenSummaryItem, terms []string, visionDone bool) error {
	row, err := findRow(srv.db, userID, fileID)
	if err != nil || row == nil || row.RemovedAt != nil {
		return errors.New("a nota não está mais lá")
	}
	raw := srv.readPartBytes(ctx, userID, row, "transcript")
	if len(raw) == 0 {
		return errors.New("a gravação não abriu")
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return errors.New("a gravação não abriu")
	}
	var recMap map[string]json.RawMessage
	if err := json.Unmarshal(doc["recording"], &recMap); err != nil || recMap == nil {
		return errors.New("a gravação não abriu")
	}
	if len(summary) > 0 {
		if b, err := json.Marshal(summary); err == nil {
			recMap["screenSummary"] = b
		}
	}
	if len(terms) > 0 {
		var prev []string
		_ = json.Unmarshal(recMap["screenTerms"], &prev)
		seen := map[string]bool{}
		merged := make([]string, 0, len(prev)+len(terms))
		for _, t := range append(prev, terms...) {
			if t != "" && !seen[t] {
				seen[t] = true
				merged = append(merged, t)
			}
		}
		if b, err := json.Marshal(merged); err == nil {
			recMap["screenTerms"] = b
		}
	}
	if visionDone {
		recMap["screenVision"] = json.RawMessage(`true`)
	}
	recBytes, err := json.Marshal(recMap)
	if err != nil {
		return err
	}
	doc["recording"] = recBytes
	body, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	_, err = srv.writePart(ctx, userID, fileID, "transcript", body)
	return err
}

// readsAsTranscript: a Leitura, or a note of media (file-types.ts, readsAsTranscript): its text is its transcription.
func readsAsTranscript(row *libraryRow) bool {
	kind := ""
	if row.NoteType != nil {
		kind = *row.NoteType
	}
	if kind == "reading" || kind == "audio" || kind == "video" {
		return true
	}
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	origin, _ := meta["origin"].(map[string]any)
	mime, _ := origin["mime"].(string)
	return meta["role"] == "entrada" && (origin["input"] == "recording" || strings.HasPrefix(mime, "audio/") || strings.HasPrefix(mime, "video/"))
}
