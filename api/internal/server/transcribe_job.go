package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T206 (dono, 28/11: "a prioridade máxima é o backend go"; FR-080, FR-081, FR-084): a transcription asked in the account runs in the
// backend in Go, without the Chromium. Measured on the real 90 min meeting of 27/11 (research R27 to R33): 52 s, US$ 0.085, 25 MB in
// Go and 56 MB in the ffmpeg that cuts the audio (the Chromium took 33 min and ~1.2 GB). The note gets the transcription in the same
// format the browser writes (src/stores/jobs.ts, transcribeNote).

// serverDevice marks a job the server runs itself (no page enters it: the check of a page that never opened does not apply).
const serverDevice = "servidor"

// aiChoice is the administration's choice of models (app_settings `ai_uses`, as the app keeps it: providers, models, defaults, steps, fallbacks).
type aiChoice struct {
	Providers []struct {
		ID   string `json:"id"`
		Type string `json:"type"`
	} `json:"providers"`
	Models []struct {
		UID string `json:"uid"`
		PID string `json:"pid"`
		MID string `json:"mid"`
	} `json:"models"`
	Defaults map[string]string `json:"defaults"`
	// Steps are the own models of the steps of the Ata (Padrões por uso › Avançado)
	Steps map[string]string `json:"steps"`
	// Fallbacks are optional ordered fallback model uids per use configured in Admin › IA do app (Spec 009 Q1).
	Fallbacks map[string][]string `json:"fallbacks"`
}

func (srv *Server) aiChoice() aiChoice {
	raw := string(srv.aiUses())
	srv.mu.Lock()
	if srv.aiChoiceCached != nil && srv.aiChoiceRaw == raw {
		cached := *srv.aiChoiceCached
		srv.mu.Unlock()
		return cached
	}
	srv.mu.Unlock()

	var choice aiChoice
	_ = json.Unmarshal([]byte(raw), &choice)

	srv.mu.Lock()
	srv.aiChoiceRaw = raw
	srv.aiChoiceCached = &choice
	srv.mu.Unlock()
	return choice
}

// resolveUID resolves a use (or Ata step) transitively up its inheritance chain (step -> ata -> estudo, etc.).
func (c aiChoice) resolveUID(use string) string {
	use = normalizeAIUse(use)
	if uid := c.Steps[use]; uid != "" {
		if provider, _ := c.target(uid); provider != "" {
			return uid
		}
	}
	cur := use
	visited := map[string]bool{}
	for cur != "" && !visited[cur] {
		visited[cur] = true
		if uid := c.Defaults[cur]; uid != "" {
			if provider, _ := c.target(uid); provider != "" {
				return uid
			}
		}
		cur = useParent[cur]
	}
	return ""
}

// target is the provider type and the model of a uid; "" when it is not in the choice.
func (c aiChoice) target(uid string) (string, string) {
	for _, model := range c.Models {
		if model.UID != uid {
			continue
		}
		for _, provider := range c.Providers {
			if provider.ID == model.PID {
				return provider.Type, model.MID
			}
		}
	}
	return "", ""
}

// uidFor is the model of a use, or of the use it inherits from (src/lib/ai/config.ts, uidFor).
func (c aiChoice) uidFor(use, from string) string {
	use = normalizeAIUse(use)
	from = normalizeAIUse(from)
	if uid := c.Defaults[use]; uid != "" {
		if provider, _ := c.target(uid); provider != "" {
			return uid
		}
	}
	if uid := c.Defaults[from]; uid != "" {
		if provider, _ := c.target(uid); provider != "" {
			return uid
		}
	}
	return c.resolveUID(use)
}

// goTranscription is a transcribeNote the backend in Go runs.
type goTranscription struct {
	userID, fileID string
	picked         string // the model chosen at the time ("" the account's default)
	times          string // the DeepInfra model of the times of each word
	instruction    string
	row            *libraryRow
	// T205: the screen the recording marked is read (strict: the person chose it), by this vision model ("" the account's)
	screen, strict bool
	vision         string
	// T207: how the model hears (the app's engineOf); DeepInfra's own way is Run, the others RunEngine (fallbacks.go, hearWith)
	engine transcribe.Engine
}

// goTranscriptionOf says whether a job runs in Go: a transcribeNote of a note kept in the App, by a model the server hears with (the
// engines of the app, with the server's keys). The screen is read in Go too (T205): by the marks of the recording, or by frames the ffmpeg takes of a video from outside.
func (srv *Server) goTranscriptionOf(id, userID string) *goTranscription {
	var call, request string
	if err := srv.db.QueryRow(`SELECT call, request FROM jobs WHERE id = ?`, id).Scan(&call, &request); err != nil || call != "transcribeNote" {
		return nil
	}
	var asked struct {
		Args []json.RawMessage `json:"args"`
	}
	if json.Unmarshal([]byte(request), &asked) != nil || len(asked.Args) == 0 {
		return nil
	}
	arg := func(index int, into any) {
		if index < len(asked.Args) {
			raw := asked.Args[index]
			var marker struct {
				Undef bool `json:"$indefinido"`
			}
			if json.Unmarshal(raw, &marker) == nil && marker.Undef {
				return
			}
			_ = json.Unmarshal(raw, into)
		}
	}
	var fileID, picked, instruction string
	arg(0, &fileID)
	arg(2, &picked)
	arg(3, &instruction)
	var screen struct {
		Read  *bool  `json:"read"`
		Model string `json:"model"`
	}
	arg(4, &screen)
	return srv.goTranscriptionFor(userID, fileID, picked, instruction, screen.Read, screen.Model)
}

// goTranscriptionFor is the transcription of a note in Go, with the screen as the person chose it (`read` nil: read when there is one),
// or nil when the backend in Go cannot make it (T207: also the transcription an Ata or an Aula makes first).
func (srv *Server) goTranscriptionFor(userID, fileID, picked, instruction string, read *bool, vision string) *goTranscription {
	plan := &goTranscription{userID: userID, fileID: fileID, picked: picked, instruction: instruction}
	row, err := findRow(srv.db, userID, plan.fileID)
	if err != nil || row == nil || row.RemovedAt != nil || row.Media == nil || row.Media.Status != "stored" {
		return nil
	}
	if (strings.HasPrefix(row.Media.Mime, "video/") || row.Parts["telas/000"] != "") && (read == nil || *read) {
		plan.screen, plan.strict, plan.vision = true, read != nil, vision
	}
	provider, model := srv.transcriptionTarget(plan.picked)
	engine := transcribe.EngineOf(provider, model)
	if srv.goAI().Hears(engine) != nil {
		return nil
	}
	plan.times, plan.row, plan.engine = model, row, engine
	return plan
}

// readPart is the content of a part of a note, or "" when there is none.
func (srv *Server) readPart(ctx context.Context, userID string, row *libraryRow, part string) string {
	version := row.Parts[part]
	if version == "" {
		return ""
	}
	reader, _, err := srv.cfg.Blobs.Get(ctx, partKey(userID, row.ID, part, version), nil)
	if err != nil {
		return ""
	}
	defer reader.Close()
	out, _ := io.ReadAll(io.LimitReader(reader, maxPartBytes))
	return string(out)
}

// readPartBytes is the content of a part, read into a buffer of its size (a 1h30 transcription with the screen is 13.7 MB: never
// copied again as text); nil when there is none.
func (srv *Server) readPartBytes(ctx context.Context, userID string, row *libraryRow, part string) []byte {
	version := row.Parts[part]
	if version == "" {
		return nil
	}
	reader, info, err := srv.cfg.Blobs.Get(ctx, partKey(userID, row.ID, part, version), nil)
	if err != nil {
		return nil
	}
	defer reader.Close()
	if info.Size > 0 && info.Size <= maxPartBytes {
		out := make([]byte, info.Size)
		if _, err := io.ReadFull(reader, out); err != nil {
			return nil
		}
		return out
	}
	out, _ := io.ReadAll(io.LimitReader(reader, maxPartBytes))
	return out
}

// readRecording is the recording of a note without the photos of the frames read (T208, FR-081: what the tasks use is what was said
// and what was read on the screen), and the text of its transcription.
func (srv *Server) readRecording(ctx context.Context, userID string, row *libraryRow) (*transcribe.Recording, *string) {
	return transcribe.LeanRecording(srv.readPartBytes(ctx, userID, row, "transcript"))
}

// writePart writes a new version of a part of a note, over whatever version it is at (the job owns the note while it runs).
func (srv *Server) writePart(ctx context.Context, userID, id, part string, body []byte) (int64, error) {
	for round := 0; round < 4; round++ {
		row, err := findRow(srv.db, userID, id)
		if err != nil || row == nil || row.RemovedAt != nil {
			return 0, errors.New("a nota não está mais lá")
		}
		base := row.Parts[part]
		version := srv.newVersion()
		key := partKey(userID, id, part, version)
		if err := srv.cfg.Blobs.Put(ctx, key, body, contentTypeOf(part), map[string]string{"user": userID, "item": id, "part": part}); err != nil {
			return 0, err
		}
		oldBytes := int64(0)
		if base != "" {
			oldBytes = srv.sizeOf(ctx, partKey(userID, id, part, base))
		}
		seq, err := srv.swapPart(userID, id, part, base, version, int64(len(body))-oldBytes)
		if errors.Is(err, errStale) {
			_ = srv.cfg.Blobs.Delete(ctx, key)
			continue
		}
		if err != nil {
			return 0, err
		}
		srv.notifyMap(userID, seq)
		srv.notifySpace(userID)
		return seq, nil
	}
	return 0, errors.New("a nota mudou ao mesmo tempo; tente de novo")
}

// jobSays records the stage of a job the server runs, updating last_progress_at and clearing
// stalled_since ONLY when real progress occurred (Constitution IV / Spec 009 FR-029).
func (srv *Server) jobSays(id, userID, message string, fraction *float64) {
	job, err := srv.findJob(id, userID)
	if err != nil || job == nil || job.State != "running" {
		return
	}
	now := srv.now()
	var value any
	var clamped *float64
	if fraction != nil {
		v := min(1, max(0, *fraction))
		clamped = &v
		value = v
	}
	moved := job.LastProgressAt == nil || job.LastProgress == nil || *job.LastProgress != message
	if !moved && clamped != nil {
		if job.Fraction == nil || (*clamped-*job.Fraction) >= 0.005 || (*job.Fraction-*clamped) >= 0.005 {
			moved = true
		}
	}
	if !moved {
		return
	}
	etaAt, basis := srv.estimate(job, clamped, now)
	var eta, etaBasis any
	if etaAt != nil {
		eta, etaBasis = ts(*etaAt), basis
	}
	_, _ = srv.db.Exec(`UPDATE jobs SET stage = ?, fraction = ?, eta_at = ?, eta_basis = ?, last_progress = ?, last_progress_at = ?, stalled_since = NULL, updated_at = ? WHERE id = ?`,
		message, value, eta, etaBasis, message, ts(now), ts(now), id)
	srv.notifyJob(userID, id)
}

// jobHeartbeat records genuine ongoing activity (e.g., streaming tokens arriving) without fabricating a percentage.
func (srv *Server) jobHeartbeat(id, userID, message string) {
	now := srv.now()
	_, _ = srv.db.Exec(`UPDATE jobs SET stage = ?, last_progress = ?, last_progress_at = ?, stalled_since = NULL, updated_at = ? WHERE id = ? AND state = 'running'`,
		message, message, ts(now), ts(now), id)
	srv.notifyJob(userID, id)
}

// jobEnds records the end of a job the server ran itself.
func (srv *Server) jobEnds(id, userID, set string, args ...any) {
	now := ts(srv.now())
	values := append(args, now, now, id)
	_, _ = srv.db.Exec(`UPDATE jobs SET `+set+`, finished_at = ?, updated_at = ? WHERE id = ? AND state = 'running'`, values...)
	srv.jobs.mu.Lock()
	delete(srv.jobs.paces, id)
	srv.jobs.mu.Unlock()
	srv.notifyJob(userID, id)
	srv.cascadeIfTranscriptEnded(id, userID)
	srv.wakeJobs()
}

// accountSettings are the language and the terms of the transcription the person keeps (the library's index).
func (srv *Server) accountSettings(ctx context.Context, userID string) (language, terms string) {
	language = "pt"
	var version string
	if srv.db.QueryRow(`SELECT version FROM library_index WHERE user_id = ?`, userID).Scan(&version) != nil {
		return
	}
	reader, _, err := srv.cfg.Blobs.Get(ctx, indexKey(userID, version), nil)
	if err != nil {
		return
	}
	defer reader.Close()
	var index struct {
		Settings struct {
			Transcription struct {
				Language string `json:"language"`
				Terms    string `json:"terms"`
			} `json:"transcription"`
		} `json:"settings"`
	}
	if json.NewDecoder(reader).Decode(&index) == nil {
		if index.Settings.Transcription.Language != "" {
			language = index.Settings.Transcription.Language
		}
		terms = index.Settings.Transcription.Terms
	}
	return
}

var extension = regexp.MustCompile(`(?i)\.[a-z0-9]{2,5}$`)

const (
	withoutScreen = `Para seguir sem a tela, faça de novo com "Só a transcrição".`
	noReader      = "Ninguém lê a tela: escolha um modelo de visão no passo Vídeo (ou em Configurações › Inteligência artificial › Leitura de tela)."
	tryPrompt     = "Responda só: ok"
)

const (
	darkVideo = "O vídeo está todo escuro do começo ao fim: a gravação não pegou a imagem da tela, então não há o que ler."
)

// screenReady (T188, before anything is spent): where the screen comes from and who reads it. The screens the recording marked, with
// their photos, read by the vision model or by the text the OCR read while recording; any other video by the index of its screens made
// when it was kept (T211: the pass still running is waited for, saying how much is done), read by the vision model only (no OCR in the
// server). No video is opened here. The vision model is tried with one photo (a few tokens). "" for the reason: it can be read.
func (srv *Server) screenReady(ctx context.Context, plan *goTranscription, before *transcribe.Recording, cfg transcribe.Config, spend func(float64), say func(string, *float64)) (transcribe.Screens, transcribe.See, string) {
	var index struct {
		MadeBy  string                    `json:"madeBy"`
		Screens []transcribe.MarkedScreen `json:"screens"`
	}
	if before != nil {
		_ = json.Unmarshal(before.ScreenIndex, &index)
	}
	marked := index.MadeBy == "gravacao" && len(index.Screens) > 0 && plan.row.Parts["telas/000"] != ""
	listed, row, photoPart := index.Screens, plan.row, "telas/%03d"
	if !marked {
		if !strings.HasPrefix(plan.row.Media.Mime, "video/") {
			return nil, nil, "A gravação não marcou nenhuma tela."
		}
		kept, fresh, err := srv.screenIndexFor(ctx, plan.userID, plan.fileID, func(fraction float64) {
			say(fmt.Sprintf("Preparando as telas do vídeo · %d%%", int(fraction*100)), &fraction)
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, nil, ""
			}
			return nil, nil, "As telas do vídeo não ficaram prontas: " + err.Error() + "."
		}
		if kept.Dark {
			return nil, nil, darkVideo
		}
		listed, row, photoPart = kept.Screens, fresh, "telas/video/%03d"
	}
	screens := transcribe.MarkedScreens{Screens: listed, Photo: func(ctx context.Context, n int) (string, error) {
		var photo struct {
			Image string `json:"image"`
		}
		if json.Unmarshal([]byte(srv.readPart(ctx, plan.userID, row, fmt.Sprintf(photoPart, n))), &photo) != nil || photo.Image == "" {
			return "", errors.New("a foto da tela não está na nota")
		}
		return photo.Image, nil
	}}
	choice := srv.aiChoice()
	uid := plan.vision
	if provider, _ := choice.target(uid); provider == "" {
		uid = choice.uidFor("tela", "midia")
	}
	if uid == "" {
		for _, screen := range index.Screens {
			if marked && len(screen.Texts) > 0 {
				return screens, nil, ""
			}
		}
		return nil, nil, noReader
	}
	// the photo of the try: the middle screen
	sample := ""
	shots, err := screens.Shots(ctx, []float64{listed[len(listed)/2].At})
	for _, shot := range shots {
		sample = shot.Image
	}
	if sample == "" {
		return nil, nil, "A foto da tela não abriu: " + fmt.Sprint(err) + "."
	}
	provider, model := choice.target(uid)
	see, err := cfg.SeeWith(provider, model, 1024, 3*time.Minute, spend)
	if err != nil {
		return nil, nil, "O modelo de visão falhou no teste com um quadro do vídeo: " + err.Error() + "."
	}
	trying := cfg
	trying.Retries = 2
	try, _ := trying.SeeWith(provider, model, 16, 30*time.Second, spend)
	if _, err := try(ctx, []string{sample}, tryPrompt); err != nil {
		return nil, nil, "O modelo de visão falhou no teste com um quadro do vídeo: " + err.Error() + "."
	}
	return screens, see, ""
}

func upperFirst(text string) string {
	for i, r := range text {
		return strings.ToUpper(string(r)) + text[i+len(string(r)):]
	}
	return text
}

// runGoTranscription transcribes the note in Go and writes it as the browser does; a failure fails the job with the reason.
func (srv *Server) runGoTranscription(ctx context.Context, start JobStart, plan *goTranscription) error {
	if _, err := srv.transcribeInGo(ctx, start, plan); err != nil {
		return err
	}
	srv.jobEnds(start.ID, start.UserID, `state = 'done', fraction = 1, stage = ?, last_progress = ?, stalled_since = NULL`, "Transcrição pronta.", "Transcrição pronta.")
	return nil
}

// transcribeInGo is the transcription of the note, written to it as the browser writes it, under the job that asked (a transcription,
// or an Ata or an Aula that transcribes first); a failure fails that job with the reason, and the error says it.
func (srv *Server) transcribeInGo(ctx context.Context, start JobStart, plan *goTranscription) (*transcribe.Recording, error) {
	_, _ = srv.db.Exec(`UPDATE jobs SET device_id = ? WHERE id = ?`, serverDevice, start.ID)
	var streamMu sync.Mutex
	streamActive := false
	streamEnded := false
	finishStream := func(status, reason string) {
		streamMu.Lock()
		active := streamActive && !streamEnded
		if active {
			streamEnded = true
		}
		streamMu.Unlock()
		if active {
			srv.live.endTranscriptStream(plan.userID, plan.fileID, start.ID, status, reason)
		}
	}
	failAs := func(message string) (*transcribe.Recording, error) {
		finishStream("failed", message)
		srv.jobEnds(start.ID, start.UserID, `state = 'failed', error = ?, error_code = 'internal'`, message)
		return nil, errors.New(message)
	}
	fail := func(reason string) (*transcribe.Recording, error) {
		return failAs("A transcrição não saiu: " + reason)
	}
	say := func(message string, fraction *float64) { srv.jobSays(start.ID, start.UserID, message, fraction) }
	say("Abrindo a mídia", nil)
	row := plan.row
	if free, ok := freeBytes(os.TempDir()); ok && free-row.Media.Bytes < thumbsDiskReserve {
		return fail("o servidor está sem espaço em disco para abrir a mídia agora")
	}
	media, err := srv.mediaFile(ctx, row.Media.Key)
	if err != nil {
		return fail("a mídia não abriu no servidor")
	}
	defer os.Remove(media)
	workdir, err := os.MkdirTemp("", "estudo-transcricao-*")
	if err != nil {
		return fail("o servidor não conseguiu um lugar de trabalho")
	}
	defer os.RemoveAll(workdir)

	var before struct {
		Recording *transcribe.Recording
	}
	before.Recording, _ = srv.readRecording(ctx, plan.userID, row)
	var volumes *transcribe.Volumes
	if raw := srv.readPart(ctx, plan.userID, row, "volume"); raw != "" {
		if read, err := transcribe.VolumesOfPart(raw); err == nil {
			volumes = &read
		}
	}
	language, terms := srv.accountSettings(ctx, plan.userID)
	var recorder string
	_ = srv.db.QueryRow(`SELECT name FROM user WHERE id = ?`, plan.userID).Scan(&recorder)

	var spentMu sync.Mutex
	spent := 0.0
	spend := func(usd float64) {
		spentMu.Lock()
		spent += usd
		spentMu.Unlock()
	}
	cfg := srv.goAI()
	cfg.Language = language
	cfg.Terms = terms
	cfg.Recorder = recorder
	cfg.TimesModel = plan.times
	cfg.Progress = func(stage string, done, total int) {
		if total > 1 {
			fraction := float64(done) / float64(total)
			say(fmt.Sprintf("%s · parte %d de %d", stage, min(done+1, total), total), &fraction)
			return
		}
		say(stage, nil)
	}
	var beatMu sync.Mutex
	lastBeatAt := time.Now()
	cfg.OnPartial = func(phase string, blocks []transcribe.Block, speakers map[string]transcribe.Speaker, doneParts, totalParts int) {
		streamMu.Lock()
		streamActive = true
		streamMu.Unlock()
		srv.live.publishTranscriptStream(plan.userID, plan.fileID, start.ID, phase, blocks, speakers, doneParts, totalParts)
		now := time.Now()
		beatMu.Lock()
		shouldBeat := now.Sub(lastBeatAt) >= 3*time.Second
		if shouldBeat {
			lastBeatAt = now
		}
		beatMu.Unlock()
		if shouldBeat {
			msg := "Transcrevendo"
			if totalParts > 1 {
				msg = fmt.Sprintf("Transcrevendo · parte %d de %d", min(doneParts, totalParts), totalParts)
			}
			srv.jobHeartbeat(start.ID, plan.userID, msg)
		}
	}
	transcribeMetricCtx := withMetricScope(ctx, MetricScope{
		JobID:   start.ID,
		UserID:  plan.userID,
		JobKind: "transcribe",
		UseName: "transcricao",
		Stage:   "transcribe_ai",
	})
	cfg.OnUsage = func(u transcribe.Usage) {
		srv.metrics.RecordUsage(transcribeMetricCtx, u, fallbackInfo{}, nil, nil)
	}
	if srv.cfg.AI.Keys["openrouter"] == "" {
		cfg.Listener = "-"
	}
	// T188: whether the screen can be read is known before anything is spent; the screen the person chose stops everything here
	var screens transcribe.Screens
	var see transcribe.See
	skipped := ""
	if plan.screen {
		say("Conferindo se dá para ler a tela da gravação", nil)
		screens, see, skipped = srv.screenReady(ctx, plan, before.Recording, cfg, spend, say)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if skipped != "" && plan.strict {
			return failAs(skipped + " Nada foi gasto: a transcrição nem começou. " + withoutScreen)
		}
	}
	choice := srv.aiChoice()
	var chat transcribe.Chat
	if provider, model := choice.target(choice.uidFor("titulo", "estudo")); provider != "" && cfg.Asks(provider) == nil {
		chat = cfg.ChatWith(provider, model, spend)
	}
	// T208 (FR-080, FR-081; R33): the screen is read where the speech points as soon as the text of the parts is known, while the voices
	// are split; the voices' tiles once they are
	reading := plan.screen && skipped == ""
	type screenOutcome struct {
		read *transcribe.ScreenRead
		err  error
	}
	var screenStarted time.Time
	screenDone := make(chan screenOutcome, 1)
	screenCtx, stopScreen := context.WithCancel(ctx)
	defer stopScreen()
	if reading {
		cfg.Heard = func(early transcribe.Recording) {
			screenStarted = time.Now()
			say("Olhando a tela gravada enquanto separa quem fala", nil)
			go func() {
				read, err := transcribe.ReadScreen(screenCtx, early, screens, chat, see, plan.strict)
				screenDone <- screenOutcome{read, err}
			}()
		}
	}
	// Layer 1 (free local OCR): for videos without opt-in LLM vision, sample keyframes and run local tesseract-ocr
	// in parallel with Whisper so exact screen terms and summaries feed Polish and Notas filhas at $0 and ~0s extra.
	type localOCROutcome struct {
		screens []transcribe.MarkedScreen
		terms   []string
	}
	var localOCRDone chan localOCROutcome
	ocrCtx, stopOCR := context.WithCancel(ctx)
	defer stopOCR()
	if !reading && strings.HasPrefix(row.Media.Mime, "video/") {
		localOCRDone = make(chan localOCROutcome, 1)
		go func() {
			// Reuse browser OCR or already-indexed server OCR if present; otherwise run fast I-frame local OCR.
			if before.Recording != nil && len(before.Recording.ScreenIndex) > 0 {
				var own struct {
					Screens []transcribe.MarkedScreen `json:"screens"`
				}
				if json.Unmarshal(before.Recording.ScreenIndex, &own) == nil && hasTexts(own.Screens) {
					all := make([][]transcribe.OcrText, 0, len(own.Screens))
					for _, s := range own.Screens {
						if len(s.Texts) > 0 {
							all = append(all, s.Texts)
						}
					}
					localOCRDone <- localOCROutcome{screens: own.Screens, terms: transcribe.VoteTerms(all).Exact}
					return
				}
			}
			if kept := srv.keptIndexOf(ocrCtx, plan.userID, row); kept != nil && hasTexts(kept.Screens) {
				all := make([][]transcribe.OcrText, 0, len(kept.Screens))
				for _, s := range kept.Screens {
					if len(s.Texts) > 0 {
						all = append(all, s.Texts)
					}
				}
				localOCRDone <- localOCROutcome{screens: kept.Screens, terms: transcribe.VoteTerms(all).Exact}
				return
			}
			ocrScreens, ocrTerms, _ := transcribe.FastLocalOCR(ocrCtx, srv.ffmpegPath(), media, workdir)
			localOCRDone <- localOCROutcome{screens: ocrScreens, terms: ocrTerms}
		}()
	}

	startedAt := srv.now()
	result, err := hearWith(ctx, plan, cfg, media, volumes, workdir)
	_, audioProvider := plan.engineName()
	audioDurMs := srv.now().Sub(startedAt).Milliseconds()
	if err != nil {
		srv.metrics.Record(MetricEntry{
			JobID:        start.ID,
			UserID:       plan.userID,
			JobKind:      "transcribe",
			UseName:      "transcricao",
			Stage:        "transcribe_audio",
			Provider:     audioProvider,
			Model:        plan.times,
			Status:       "failed",
			Attempts:     1,
			DurationMs:   audioDurMs,
			ErrorCode:    classifyFailureReason(err),
			ErrorMessage: err.Error(),
		})
		if reading && !screenStarted.IsZero() {
			stopScreen()
			<-screenDone
		}
		if ctx.Err() != nil {
			finishStream("cancelled", "Cancelado por você.")
			return nil, ctx.Err()
		}
		return fail(err.Error())
	}
	var audioCostPtr *float64
	if result.Cost > 0 {
		c := result.Cost
		audioCostPtr = &c
	}
	srv.metrics.Record(MetricEntry{
		JobID:      start.ID,
		UserID:     plan.userID,
		JobKind:    "transcribe",
		UseName:    "transcricao",
		Stage:      "transcribe_audio",
		Provider:   audioProvider,
		Model:      plan.times,
		Status:     "ok",
		Attempts:   1,
		DurationMs: audioDurMs,
		CostUSD:    audioCostPtr,
	})
	spend(result.Cost)
	recording := transcribe.Recording{Blocks: result.Blocks, Speakers: result.Speakers, Marks: json.RawMessage(`[]`), Warning: result.Warning}
	if before.Recording != nil {
		if len(before.Recording.Marks) > 0 {
			recording.Marks = before.Recording.Marks
		}
		recording.ScreenIndex = before.Recording.ScreenIndex
	}

	stages := result.Stages
	looked := false
	if reading {
		say("Olhando a tela gravada", nil)
		var outcome screenOutcome
		if screenStarted.IsZero() {
			screenStarted = time.Now()
			read, err := transcribe.ReadScreen(ctx, recording, screens, chat, see, plan.strict)
			outcome = screenOutcome{read, err}
		} else {
			outcome = <-screenDone
		}
		seen, err := recording, outcome.err
		if err == nil {
			seen, err = outcome.read.Finish(ctx, recording, screens, see, plan.strict)
		}
		if err != nil {
			if ctx.Err() != nil {
				finishStream("cancelled", "Cancelado por você.")
				return nil, ctx.Err()
			}
			return failAs(err.Error() + " A transcrição de antes ficou como estava. " + withoutScreen)
		}
		recording, looked = seen, true
		stages = append(stages, transcribe.Stage{Name: "Olhar a tela gravada", MS: time.Since(screenStarted).Milliseconds()})
	} else if skipped != "" {
		recording.Warning = strings.TrimSpace(recording.Warning + " A tela não foi lida: " + skipped)
	}

	// Collect free local OCR results (ran in parallel with Whisper) and persist unified screen reading.
	if localOCRDone != nil {
		var ocr localOCROutcome
		select {
		case ocr = <-localOCRDone:
		case <-time.After(15 * time.Second):
			stopOCR()
		case <-ctx.Done():
			stopOCR()
		}
		if len(ocr.terms) > 0 {
			seenTerm := map[string]bool{}
			merged := make([]string, 0, len(recording.ScreenTerms)+len(ocr.terms))
			for _, t := range append(append([]string{}, recording.ScreenTerms...), ocr.terms...) {
				if t != "" && !seenTerm[t] {
					seenTerm[t] = true
					merged = append(merged, t)
				}
			}
			recording.ScreenTerms = merged
		}
		if len(ocr.screens) > 0 && len(recording.ScreenSummary) == 0 {
			recording.ScreenSummary = transcribe.BuildOCRScreenSummaries(ocr.screens)
		}
	}

	// Feed exact screen terms (from local OCR and/or vision) into Polish so names/acronyms/URLs are fixed in the transcript itself.
	polishTerms := terms
	if len(recording.ScreenTerms) > 0 {
		extra := strings.Join(recording.ScreenTerms, ", ")
		if strings.TrimSpace(polishTerms) == "" {
			polishTerms = extra
		} else {
			polishTerms = polishTerms + ", " + extra
		}
	}

	say("Dando título, nomes e revisando a transcrição", nil)
	polishedAt := time.Now()
	title := ""
	if chat != nil {
		recording, title = transcribe.Polish(ctx, recording, chat, polishTerms, plan.instruction)
	}
	stages = append(stages, transcribe.Stage{Name: "Acabamento: título, nomes e revisão", MS: time.Since(polishedAt).Milliseconds()})
	heard := map[string]any{"screen": looked}
	if plan.picked != "" {
		heard["model"] = plan.picked
	}
	if looked && plan.vision != "" {
		heard["vision"] = plan.vision
	}
	recording.Heard, _ = json.Marshal(heard)
	text := strings.TrimSpace(transcribe.TranscriptText(recording.Blocks, recording.Speakers))
	// T208: the photos of the frames read copied once (they are most of the part)
	transcript := transcribe.TranscriptPart(recording, text)
	if _, err := srv.writePart(ctx, plan.userID, plan.fileID, "transcript", transcript); err != nil {
		return fail("a transcrição não foi guardada na nota: " + err.Error())
	}
	if _, err := srv.writePart(ctx, plan.userID, plan.fileID, "text", []byte(text)); err != nil {
		return fail("o texto não foi guardado na nota: " + err.Error())
	}
	srv.noteTranscribed(plan, title, stages, startedAt, language)
	finishStream("done", "")
	spentMu.Lock()
	srv.logf("jobs: %s transcrição no Go: %.1f s, US$ %.4f", start.ID, srv.now().Sub(startedAt).Seconds(), spent)
	spentMu.Unlock()
	return &recording, nil
}

// noteTranscribed gives the note the title of the review (when it still has the recording's own name, as the browser does) and the
// stages of the generation; a name another note of the folder has stays as it was.
func (srv *Server) noteTranscribed(plan *goTranscription, title string, stages []transcribe.Stage, startedAt time.Time, language string) {
	row, err := findRow(srv.db, plan.userID, plan.fileID)
	if err != nil || row == nil {
		return
	}
	var meta map[string]any
	if json.Unmarshal(row.Meta, &meta) != nil || meta == nil {
		meta = map[string]any{}
	}
	engine, provider := plan.engineName()
	generation := map[string]any{"stages": stages, "provider": provider, "model": plan.times, "startedAt": ts(startedAt), "durationMs": srv.now().Sub(startedAt).Milliseconds(), "inputTokens": 0, "outputTokens": 0, "estimatedTokens": true, "transcriptionEngine": engine, "language": language}
	meta["generation"] = generation
	name := row.Name
	origin, _ := meta["origin"].(map[string]any)
	original, _ := origin["name"].(string)
	if title != "" && title != row.Name && original != "" && row.Name == extension.ReplaceAllString(original, "") {
		name = title
		meta["name"] = title
	}
	write := func(name string) error {
		raw, _ := json.Marshal(meta)
		fields := rowFields{ItemKind: row.ItemKind, NoteType: row.NoteType, Name: name, FolderID: row.FolderID, ParentFileID: row.ParentFileID, Place: "app", Recording: row.Recording, Position: row.Position, Meta: raw, DriveRef: row.DriveRef, CreatedAt: row.CreatedAt, UpdatedAt: ts(srv.now()), TrashedAt: row.TrashedAt, TrashedWith: row.TrashedWith}
		tx, err := srv.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		seq, err := nextSeq(tx, plan.userID)
		if err != nil {
			return err
		}
		if _, err := srv.applyRow(tx, plan.userID, plan.fileID, row.Rev, fields, seq, true); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		srv.notifyMap(plan.userID, seq)
		return nil
	}
	if err := write(name); err != nil && name != row.Name {
		meta["name"] = row.Name
		_ = write(row.Name)
	}
}

var _ = sql.ErrNoRows
