package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/langs"
	"github.com/regyeduardo/study-helper/api/internal/speech"
)

// Spec 004 (aprender idiomas): the languages mode, only with the structure on (contracts/api-idiomas.md). The domain is in
// internal/langs and internal/speech; here, only HTTP.

// languageErrors are the answers of each domain error.
var languageErrors = map[error]struct {
	status int
	code   string
}{
	langs.ErrLanguageExists:     {http.StatusConflict, "language_exists"},
	langs.ErrInvalidLanguage:    {http.StatusUnprocessableEntity, "invalid_language"},
	langs.ErrNotFound:           {http.StatusNotFound, "not_found"},
	langs.ErrTitleRequired:      {http.StatusUnprocessableEntity, "title_required"},
	langs.ErrTextRequired:       {http.StatusUnprocessableEntity, "text_required"},
	langs.ErrTextTooLarge:       {http.StatusRequestEntityTooLarge, "text_too_large"},
	langs.ErrNotFailed:          {http.StatusConflict, "not_failed"},
	langs.ErrInvalidAnswer:      {http.StatusUnprocessableEntity, "invalid_answer"},
	langs.ErrInvalidTerms:       {http.StatusBadRequest, "invalid_terms"},
	langs.ErrResponseRequired:   {http.StatusUnprocessableEntity, "response_required"},
	langs.ErrInvalidChannel:     {http.StatusUnprocessableEntity, "invalid_channel"},
	langs.ErrInvalidPreferences: {http.StatusUnprocessableEntity, "invalid_preferences"},
	speech.ErrInvalidText:       {http.StatusUnprocessableEntity, "invalid_text"},
	speech.ErrAudioTooLong:      {http.StatusRequestEntityTooLarge, "audio_too_long"},
	speech.ErrAudioInvalid:      {http.StatusUnprocessableEntity, "audio_invalid"},
	speech.ErrRecordingNotFound: {http.StatusNotFound, "not_found"},
	speech.ErrRecordingExpired:  {http.StatusGone, "recording_expired"},
	langs.ErrInvalidReason:      {http.StatusUnprocessableEntity, "invalid_reason"},
	ai.ErrProviderDown:          {http.StatusBadGateway, "provider_down"},
	ai.ErrNoKey:                 {http.StatusServiceUnavailable, "ai_not_configured"},
}

func languageFail(w http.ResponseWriter, err error) {
	for known, answer := range languageErrors {
		if errors.Is(err, known) {
			data := map[string]any(nil)
			if known == langs.ErrTextTooLarge {
				data = map[string]any{"maxLength": langs.MaxTextChars}
			}
			fail(w, answer.status, answer.code, data)
			return
		}
	}
	fail(w, http.StatusInternalServerError, "internal_error", nil)
}

// languagesAI is the AI of the languages mode: the server's keys, shared HTTP pool, and metrics; the tests give fakes.
func (srv *Server) startLanguages() {
	httpClient := srv.aiHTTP
	if srv.cfg.HTTPClient != nil && len(srv.cfg.AI.Origins) > 0 {
		httpClient = srv.cfg.HTTPClient
	}
	client := &ai.Client{
		Keys:      srv.cfg.AI.Keys,
		Bases:     ai.BasesFrom(srv.cfg.AI.Origins),
		HTTP:      httpClient,
		MaxTokens: 16384,
		OnCall: func(ctx context.Context, u ai.ChatUsage, callErr error) {
			userID, op := langs.ContextMeta(ctx)
			if userID == "" {
				return
			}
			stage := "langs_generate"
			switch op {
			case "terms":
				stage = "langs_terms"
			case "speech_assess":
				stage = "langs_speech"
			case "context_assess":
				stage = "langs_context_assess"
			case "proactive_node":
				stage = "langs_proactive_node"
			case "conversation_turn":
				stage = "langs_conversation"
			case "conversation_eval":
				stage = "langs_conversation_eval"
			case "immersion":
				stage = "langs_immersion"
			}
			status := "ok"
			errCode, errMsg := "", ""
			if callErr != nil {
				status = "failed"
				errCode = classifyFailureReason(callErr)
				errMsg = callErr.Error()
			}
			var costPtr *float64
			if u.Cost > 0 || u.CostEstimated {
				c := u.Cost
				costPtr = &c
			}
			srv.metrics.Record(MetricEntry{
				UserID:            userID,
				JobKind:           "langs",
				UseName:           "idiomas",
				Stage:             stage,
				Provider:          u.Provider,
				Model:             u.Model,
				Status:            status,
				FinishReason:      u.FinishReason,
				Attempts:          1,
				DurationMs:        u.DurationMs,
				InputTokens:       u.InputTokens,
				OutputTokens:      u.OutputTokens,
				CachedInputTokens: u.CachedTokens,
				ReasoningTokens:   u.ReasoningTokens,
				CostUSD:           costPtr,
				CostEstimated:     u.CostEstimated,
				ErrorCode:         errCode,
				ErrorMessage:      errMsg,
			})
		},
	}
	var writer langs.Chatter = client
	if srv.cfg.LanguagesAI != nil {
		writer = srv.cfg.LanguagesAI
	}
	var voice speech.Speaker = &ai.Client{Keys: srv.cfg.AI.Keys, Bases: ai.BasesFrom(srv.cfg.AI.Origins), HTTP: httpClient}
	if srv.cfg.Voice != nil {
		voice = srv.cfg.Voice
	}
	first, _ := ai.ModelFor("idiomas-gerar", "")
	srv.generator = &langs.Generator{
		DB:      srv.db,
		AI:      writer,
		Models:  append([]ai.Model{first}, ai.Ladder("idiomas-gerar")...),
		Now:     srv.cfg.Now,
		Cache:   &langs.ItemCache{Blobs: srv.cfg.Blobs},
		Catalog: langs.NewCatalog(srv.db, srv.cfg.Blobs),
	}
	srv.tts = &speech.TTS{AI: voice, Blobs: srv.cfg.Blobs, DB: srv.db, LeadIn: srv.cfg.LeadIn}
	var speechAI speech.SpeechAI = client
	if srv.cfg.SpeechAI != nil {
		speechAI = srv.cfg.SpeechAI
	}
	srv.assessor = &speech.Assessor{
		DB:          srv.db,
		Blobs:       srv.cfg.Blobs,
		AI:          speechAI,
		PhonemesURL: srv.cfg.PhonemesURL,
		HTTP:        httpClient,
		Now:         srv.cfg.Now,
	}
	models := append([]ai.Model{first}, ai.Ladder("idiomas-gerar")...)
	srv.contextAssessor = &langs.ContextAssessor{
		DB:      srv.db,
		AI:      writer,
		Models:  models,
		Speech:  srv.assessor,
		Catalog: langs.NewCatalog(srv.db, srv.cfg.Blobs),
		Now:     srv.cfg.Now,
	}
	srv.conversationEngine = &langs.ConversationEngine{
		DB:     srv.db,
		AI:     writer,
		Models: models,
		Speech: srv.assessor,
		Now:    srv.cfg.Now,
	}
	srv.immersionEngine = &langs.ImmersionEngine{
		DB:     srv.db,
		AI:     writer,
		Models: models,
		Speech: srv.assessor,
		Now:    srv.cfg.Now,
	}
}

// ResumeLanguages puts back in the queue the texts left generating when the server stopped.
func (srv *Server) ResumeLanguages() {
	pending, err := langs.PendingTexts(srv.db)
	if err != nil {
		return
	}
	for _, row := range pending {
		srv.generator.Enqueue(row[0], row[2])
	}
}

// WaitLanguages is for the tests: every generation done.
func (srv *Server) WaitLanguages() { srv.generator.Wait() }

func (srv *Server) listLanguages(w http.ResponseWriter, _ *http.Request, s *Session) {
	list, err := langs.Languages(srv.db, s.User.ID, srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"languages": list})
}

func (srv *Server) addLanguage(w http.ResponseWriter, r *http.Request, s *Session) {
	var body struct {
		Code   string `json:"code"`
		Name   string `json:"name"`
		Locale string `json:"locale"`
	}
	if !readJSON(r, &body) {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	language, err := langs.AddLanguage(srv.db, s.User.ID, body.Code, body.Name, body.Locale, srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, language)
}

func (srv *Server) getLanguage(w http.ResponseWriter, r *http.Request, s *Session) {
	detail, err := langs.LanguageDetail(srv.db, s.User.ID, r.PathValue("code"), srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	// constitution IV: a text generating says how far it is
	for i, text := range detail.Texts {
		if text.Status == "generating" {
			detail.Texts[i].Generation = srv.generator.ProgressOf(text.ID)
		}
	}
	writeJSON(w, http.StatusOK, detail)
}

func (srv *Server) addText(w http.ResponseWriter, r *http.Request, s *Session) {
	var body struct {
		Title string `json:"title"`
		Text  string `json:"text"`
		URL   string `json:"url"`
	}
	if !readJSON(r, &body) {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	if body.Text == "" && body.URL != "" {
		// reading a link comes in a next delivery; until then, only the text itself
		fail(w, http.StatusUnprocessableEntity, "link_unreadable", nil)
		return
	}
	id, err := langs.AddText(srv.db, s.User.ID, r.PathValue("code"), body.Title, body.Text, srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	srv.generator.Enqueue(s.User.ID, id)
	writeJSON(w, http.StatusAccepted, map[string]any{"id": id, "status": "generating"})
}

func (srv *Server) getText(w http.ResponseWriter, r *http.Request, s *Session) {
	text, status, err := langs.TextOut(srv.db, s.User.ID, r.PathValue("code"), r.PathValue("id"))
	if errors.Is(err, langs.ErrNotReady) {
		data := map[string]any{"status": status.Status}
		if status.Error != "" {
			data["reason"] = status.Error
		}
		fail(w, http.StatusConflict, "not_ready", data)
		return
	}
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, text)
}

func (srv *Server) retryText(w http.ResponseWriter, r *http.Request, s *Session) {
	if err := langs.Retry(srv.db, s.User.ID, r.PathValue("code"), r.PathValue("id")); err != nil {
		languageFail(w, err)
		return
	}
	srv.generator.Enqueue(s.User.ID, r.PathValue("id"))
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "generating"})
}

func (srv *Server) deleteText(w http.ResponseWriter, r *http.Request, s *Session) {
	if err := langs.DeleteText(srv.db, s.User.ID, r.PathValue("code"), r.PathValue("id")); err != nil {
		languageFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (srv *Server) addAnswer(w http.ResponseWriter, r *http.Request, s *Session) {
	var answer langs.Answer
	if !readJSON(r, &answer) {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	if err := langs.RecordAnswer(srv.db, s.User.ID, r.PathValue("code"), answer, srv.cfg.Now()); err != nil {
		languageFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (srv *Server) getKnowledge(w http.ResponseWriter, r *http.Request, s *Session) {
	knowledge, err := langs.Knowledge(srv.db, s.User.ID, r.PathValue("code"), srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, knowledge)
}

func (srv *Server) getProgress(w http.ResponseWriter, r *http.Request, s *Session) {
	state, updated, err := langs.Progress(srv.db, s.User.ID, r.PathValue("code"), r.PathValue("id"))
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": state, "updatedAt": updated})
}

func (srv *Server) putProgress(w http.ResponseWriter, r *http.Request, s *Session) {
	var body struct {
		State json.RawMessage `json:"state"`
	}
	if !readJSON(r, &body) {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	if err := langs.SaveProgress(srv.db, s.User.ID, r.PathValue("code"), r.PathValue("id"), body.State, srv.cfg.Now()); err != nil {
		languageFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// reportCard: "Reportar" (wireframe C); the card is made again another way in the background.
func (srv *Server) reportCard(w http.ResponseWriter, r *http.Request, s *Session) {
	var body struct {
		Reason string `json:"reason"`
		Note   string `json:"note"`
	}
	if !readJSON(r, &body) || len(body.Note) > 1000 {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	if err := srv.generator.Report(s.User.ID, r.PathValue("code"), r.PathValue("id"), r.PathValue("card"), body.Reason, body.Note); err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "remaking"})
}

// speak is the model voice saying a sentence (cached; the same for every account).
func (srv *Server) speak(w http.ResponseWriter, r *http.Request, s *Session) {
	var body struct {
		Text   string `json:"text"`
		Locale string `json:"locale"`
		Voice  string `json:"voice"`
	}
	if !readJSON(r, &body) {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	if body.Locale == "" {
		body.Locale = "en-US"
	}
	audio, err := srv.tts.Say(r.Context(), body.Text, body.Locale, body.Voice)
	if err != nil {
		languageFail(w, err)
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(audio)))
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(audio)
}

// addTerms adds 1..50 standalone words or multi-word terms (global catalog reuse first, 1 AI batch for new ones).
func (srv *Server) addTerms(w http.ResponseWriter, r *http.Request, s *Session) {
	var body struct {
		Terms []string `json:"terms"`
		Text  string   `json:"text"`
	}
	if !readJSON(r, &body) {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	raw := body.Terms
	if len(raw) == 0 && strings.TrimSpace(body.Text) != "" {
		raw = []string{body.Text}
	}
	res, err := srv.generator.AddTerms(r.Context(), s.User.ID, r.PathValue("code"), raw)
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (srv *Server) listTerms(w http.ResponseWriter, r *http.Request, s *Session) {
	terms, err := langs.ListStandaloneTerms(srv.db, s.User.ID, r.PathValue("code"), srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"terms": terms})
}

func (srv *Server) deleteTerm(w http.ResponseWriter, r *http.Request, s *Session) {
	if err := langs.DeleteStandaloneTerm(srv.db, s.User.ID, r.PathValue("code"), r.PathValue("id")); err != nil {
		languageFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// getReview returns due/relearning cards across stages 1..3 (all texts + standalone terms), never stage 4 context.
func (srv *Server) getReview(w http.ResponseWriter, r *http.Request, s *Session) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	stage := langs.ParseStage(q.Get("stage"))
	if stage == langs.StageContext {
		stage = 0
	}
	rev, err := langs.Review(srv.db, s.User.ID, r.PathValue("code"), langs.ReviewOptions{
		Limit:  limit,
		Stage:  stage,
		Source: strings.TrimSpace(q.Get("source")),
	}, srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rev)
}

// assessSpeech evaluates learner pronunciation with independent proofs (local phonemes + Whisper + Gemini listener).
func (srv *Server) assessSpeech(w http.ResponseWriter, r *http.Request, s *Session) {
	var (
		audio    []byte
		expected string
		langCode string
		cardID   string
		accept   []string
	)
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(speech.MaxAudioBytes + (256 << 10)); err != nil {
			fail(w, http.StatusRequestEntityTooLarge, "audio_too_long", nil)
			return
		}
		file, _, err := r.FormFile("audio")
		if err != nil {
			fail(w, http.StatusUnprocessableEntity, "audio_invalid", nil)
			return
		}
		defer file.Close()
		audio, err = io.ReadAll(io.LimitReader(file, speech.MaxAudioBytes+1))
		if err != nil {
			fail(w, http.StatusUnprocessableEntity, "audio_invalid", nil)
			return
		}
		expected = r.FormValue("expected")
		langCode = r.FormValue("lang")
		cardID = r.FormValue("cardId")
		if rawAcc := strings.TrimSpace(r.FormValue("accept")); rawAcc != "" {
			_ = json.Unmarshal([]byte(rawAcc), &accept)
		}
	} else {
		var body struct {
			Audio    string   `json:"audio"`
			Expected string   `json:"expected"`
			Lang     string   `json:"lang"`
			CardID   string   `json:"cardId"`
			Accept   []string `json:"accept"`
		}
		if !readJSON(r, &body) {
			fail(w, http.StatusBadRequest, "invalid_body", nil)
			return
		}
		decoded, err := base64.StdEncoding.DecodeString(body.Audio)
		if err != nil {
			fail(w, http.StatusUnprocessableEntity, "audio_invalid", nil)
			return
		}
		audio, expected, langCode, cardID, accept = decoded, body.Expected, body.Lang, body.CardID, body.Accept
	}

	res, err := srv.assessor.Assess(langs.WithContextMeta(r.Context(), s.User.ID, "speech_assess"), speech.AssessRequest{
		UserID:   s.User.ID,
		Lang:     langCode,
		CardID:   cardID,
		Expected: expected,
		Accept:   accept,
		Audio:    audio,
	})
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (srv *Server) getRecording(w http.ResponseWriter, r *http.Request, s *Session) {
	audio, err := srv.assessor.GetRecording(r.Context(), s.User.ID, r.PathValue("id"))
	if err != nil {
		languageFail(w, err)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Length", strconv.Itoa(len(audio)))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(audio)
}

// --- Spec 013: Tutor Dinâmico, Etapa 0 (Fundação), Desafios de Situação Real, Roadmap A1-C2 e Preferências ---

func (srv *Server) getTutorPreferences(w http.ResponseWriter, _ *http.Request, s *Session) {
	prefs, err := langs.GetTutorPreferences(srv.db, s.User.ID)
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prefs)
}

func (srv *Server) putTutorPreferences(w http.ResponseWriter, r *http.Request, s *Session) {
	var body langs.TutorPreferences
	if !readJSON(r, &body) {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	prefs, err := langs.SaveTutorPreferences(srv.db, s.User.ID, body, srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prefs)
}

func (srv *Server) getTutorSession(w http.ResponseWriter, r *http.Request, s *Session) {
	q := r.URL.Query()
	minutes, _ := strconv.Atoi(q.Get("minutes"))
	focus := langs.TutorFocus{
		TextID: strings.TrimSpace(q.Get("textId")),
		Source: strings.TrimSpace(q.Get("source")),
		Area:   strings.TrimSpace(q.Get("area")),
		Stage:  strings.TrimSpace(q.Get("stage")),
	}
	sess, err := srv.generator.BuildProactiveTutorSessionWithFocus(r.Context(), s.User.ID, r.PathValue("code"), focus, minutes, srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (srv *Server) completeFoundation(w http.ResponseWriter, r *http.Request, s *Session) {
	var body struct {
		ItemID          string `json:"itemId"`
		TextID          string `json:"textId"`
		CompletedDrills int    `json:"completedDrills"`
	}
	if !readJSON(r, &body) {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	st, err := langs.CompleteFoundation(srv.db, s.User.ID, r.PathValue("code"), body.ItemID, body.TextID, body.CompletedDrills, srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (srv *Server) assessContext(w http.ResponseWriter, r *http.Request, s *Session) {
	req := langs.AssessContextRequest{
		UserID:   s.User.ID,
		Language: r.PathValue("code"),
	}
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(speech.MaxAudioBytes + (256 << 10)); err != nil {
			fail(w, http.StatusRequestEntityTooLarge, "audio_too_long", nil)
			return
		}
		if file, _, err := r.FormFile("audio"); err == nil {
			defer file.Close()
			audio, err := io.ReadAll(io.LimitReader(file, speech.MaxAudioBytes+1))
			if err != nil {
				fail(w, http.StatusUnprocessableEntity, "audio_invalid", nil)
				return
			}
			req.Audio = audio
		}
		req.ChallengeID = r.FormValue("challengeId")
		req.ChallengeKey = r.FormValue("challengeKey")
		req.Channel = r.FormValue("channel")
		if req.Channel == "" {
			req.Channel = "speak"
		}
		req.Response = r.FormValue("response")
		req.Unexpected = r.FormValue("unexpected") == "true" || r.FormValue("unexpected") == "1"
	} else {
		if !readJSON(r, &req) {
			fail(w, http.StatusBadRequest, "invalid_body", nil)
			return
		}
		req.UserID = s.User.ID
		req.Language = r.PathValue("code")
	}

	res, err := srv.contextAssessor.Assess(r.Context(), req)
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (srv *Server) getRoadmap(w http.ResponseWriter, r *http.Request, s *Session) {
	view, err := langs.GetRoadmap(srv.db, s.User.ID, r.PathValue("code"), srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// --- Spec 014: 4 Fluency Engines (Callan Gear 2, Real Ear, Live Multi-Turn Conversation 60s, Immersion i+1 45s->30s) ---

func (srv *Server) answerCallan(w http.ResponseWriter, r *http.Request, s *Session) {
	var req langs.CallanAttemptRequest
	var audio []byte
	code := r.PathValue("code")

	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(speech.MaxAudioBytes + (256 << 10)); err != nil {
			fail(w, http.StatusRequestEntityTooLarge, "audio_too_long", nil)
			return
		}
		if file, _, err := r.FormFile("audio"); err == nil {
			defer file.Close()
			raw, err := io.ReadAll(io.LimitReader(file, speech.MaxAudioBytes+1))
			if err != nil {
				fail(w, http.StatusUnprocessableEntity, "audio_invalid", nil)
				return
			}
			audio = raw
		}
		req.ItemID = r.FormValue("itemId")
		req.DrillIdx, _ = strconv.Atoi(r.FormValue("drillIdx"))
		req.Gear, _ = strconv.Atoi(r.FormValue("gear"))
		req.Channel = r.FormValue("channel")
		if req.Channel == "" {
			req.Channel = "speak"
		}
		req.Response = r.FormValue("response")
		req.ReactionMs, _ = strconv.Atoi(r.FormValue("reactionMs"))
		req.UsedHelp = r.FormValue("usedHelp") == "true" || r.FormValue("usedHelp") == "1"
	} else {
		var body struct {
			langs.CallanAttemptRequest
			Audio string `json:"audio"`
		}
		if !readJSONLimit(r, &body, 6<<20) {
			fail(w, http.StatusBadRequest, "invalid_body", nil)
			return
		}
		req = body.CallanAttemptRequest
		if strings.TrimSpace(body.Audio) != "" {
			decoded, err := base64.StdEncoding.DecodeString(body.Audio)
			if err != nil {
				fail(w, http.StatusUnprocessableEntity, "audio_invalid", nil)
				return
			}
			audio = decoded
		}
	}

	if len(audio) > 0 && strings.TrimSpace(req.Response) == "" {
		tr, err := srv.assessor.TranscribeLong(langs.WithContextMeta(r.Context(), s.User.ID, "speech_assess"), s.User.ID, code, req.ItemID, audio, 15.0)
		if err != nil {
			languageFail(w, err)
			return
		}
		req.Response = tr.Transcript
		if req.Channel == "" {
			req.Channel = "speak"
		}
	}

	var eval langs.CallanSemanticEvaluator
	if srv.generator != nil {
		eval = srv.generator.MakeCallanEvaluator(r.Context(), s.User.ID)
	}
	res, err := langs.RecordCallanAttemptWithEvaluator(srv.db, s.User.ID, code, req, srv.cfg.Now(), eval)
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (srv *Server) answerEar(w http.ResponseWriter, r *http.Request, s *Session) {
	var req langs.EarAttemptRequest
	if !readJSON(r, &req) {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	res, err := langs.RecordEarAttempt(srv.db, s.User.ID, r.PathValue("code"), req, srv.cfg.Now())
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (srv *Server) startConversation(w http.ResponseWriter, r *http.Request, s *Session) {
	var body struct {
		TargetItemIDs []string `json:"targetItemIds"`
		Channel       string   `json:"channel"`
	}
	if r.ContentLength > 0 && !readJSON(r, &body) {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	conv, err := srv.conversationEngine.StartConversation(r.Context(), s.User.ID, r.PathValue("code"), body.TargetItemIDs, body.Channel)
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, conv)
}

func (srv *Server) submitConversationTurn(w http.ResponseWriter, r *http.Request, s *Session) {
	req := langs.ConversationTurnRequest{
		UserID:         s.User.ID,
		Language:       r.PathValue("code"),
		ConversationID: r.PathValue("id"),
	}
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(speech.MaxLongAudioBytes + (256 << 10)); err != nil {
			fail(w, http.StatusRequestEntityTooLarge, "audio_too_long", nil)
			return
		}
		if file, _, err := r.FormFile("audio"); err == nil {
			defer file.Close()
			audio, err := io.ReadAll(io.LimitReader(file, speech.MaxLongAudioBytes+1))
			if err != nil {
				fail(w, http.StatusUnprocessableEntity, "audio_invalid", nil)
				return
			}
			req.Audio = audio
		}
		req.Channel = r.FormValue("channel")
		if req.Channel == "" {
			req.Channel = "speak"
		}
		req.Text = r.FormValue("text")
		req.Finish = r.FormValue("finish") == "true" || r.FormValue("finish") == "1"
	} else {
		var body struct {
			Channel string `json:"channel"`
			Text    string `json:"text"`
			Finish  bool   `json:"finish"`
			Audio   string `json:"audio"`
		}
		if !readJSONLimit(r, &body, 6<<20) {
			fail(w, http.StatusBadRequest, "invalid_body", nil)
			return
		}
		req.Channel = body.Channel
		req.Text = body.Text
		req.Finish = body.Finish
		if strings.TrimSpace(body.Audio) != "" {
			decoded, err := base64.StdEncoding.DecodeString(body.Audio)
			if err != nil {
				fail(w, http.StatusUnprocessableEntity, "audio_invalid", nil)
				return
			}
			req.Audio = decoded
		}
	}

	conv, err := srv.conversationEngine.SubmitTurn(r.Context(), req)
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, conv)
}

func (srv *Server) assessImmersion(w http.ResponseWriter, r *http.Request, s *Session) {
	req := langs.ImmersionAssessRequest{
		UserID:   s.User.ID,
		Language: r.PathValue("code"),
	}
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(speech.MaxLongAudioBytes + (256 << 10)); err != nil {
			fail(w, http.StatusRequestEntityTooLarge, "audio_too_long", nil)
			return
		}
		if file, _, err := r.FormFile("audio"); err == nil {
			defer file.Close()
			audio, err := io.ReadAll(io.LimitReader(file, speech.MaxLongAudioBytes+1))
			if err != nil {
				fail(w, http.StatusUnprocessableEntity, "audio_invalid", nil)
				return
			}
			req.Audio = audio
		}
		req.ImmersionKey = r.FormValue("immersionKey")
		req.Round, _ = strconv.Atoi(r.FormValue("round"))
		req.PreviousWPM, _ = strconv.Atoi(r.FormValue("previousWpm"))
		req.Transcript = r.FormValue("transcript")
	} else {
		var body struct {
			ImmersionKey string `json:"immersionKey"`
			Round        int    `json:"round"`
			PreviousWPM  int    `json:"previousWpm"`
			Transcript   string `json:"transcript"`
			Audio        string `json:"audio"`
		}
		if !readJSONLimit(r, &body, 6<<20) {
			fail(w, http.StatusBadRequest, "invalid_body", nil)
			return
		}
		req.ImmersionKey = body.ImmersionKey
		req.Round = body.Round
		req.PreviousWPM = body.PreviousWPM
		req.Transcript = body.Transcript
		if strings.TrimSpace(body.Audio) != "" {
			decoded, err := base64.StdEncoding.DecodeString(body.Audio)
			if err != nil {
				fail(w, http.StatusUnprocessableEntity, "audio_invalid", nil)
				return
			}
			req.Audio = decoded
		}
	}

	res, err := srv.immersionEngine.AssessRound(r.Context(), req)
	if err != nil {
		languageFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
