package speech

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/blobs"
)

var (
	ErrAudioTooLong      = errors.New("audio_too_long")
	ErrAudioInvalid      = errors.New("audio_invalid")
	ErrRecordingNotFound = errors.New("recording_not_found")
	ErrRecordingExpired  = errors.New("recording_expired")
)

const (
	MaxAudioSeconds     = 10.0
	MaxLongAudioSeconds = 65.0
	MinAudioSeconds     = 0.15
	MaxAudioBytes       = 2 << 20 // 2 MiB hard cap for short utterances (<= 10 s)
	MaxLongAudioBytes   = 4 << 20 // 4 MiB hard cap for 30-60 s continuous speech (Conversation & Immersion 45s->30s)
	RecordingKeepDays   = 30
	minRMS              = 0.004 // rejects pure digital silence
)

// SpeechAI abstracts ASR transcription and phonetic listening for testing and production.
type SpeechAI interface {
	Transcribe(ctx context.Context, model ai.Model, audio []byte, lang string) (string, error)
	ListenAudio(ctx context.Context, model ai.Model, audio []byte, prompt, format string) (string, ai.ChatUsage, error)
}

// Assessor evaluates learner pronunciation using independent proofs:
// 1. Local phoneme recognizer (phonemes/app.py, $0 cost)
// 2. Whisper ASR (idiomas-fala)
// 3. Phonetic listener (idiomas-ouvinte, Gemini) — skipped when proofs 1 & 2 already prove failure (Principle VI).
type Assessor struct {
	DB          *sql.DB
	Blobs       blobs.Store
	AI          SpeechAI
	PhonemesURL string
	HTTP        *http.Client
	Now         func() time.Time
}

type AssessRequest struct {
	UserID         string
	Lang           string
	CardID         string
	Expected       string
	Accept         []string
	Audio          []byte
	MaxDurationSec float64
}

// TranscribeLongResponse is returned by TranscribeLong for multi-turn conversation (up to 60 s)
// and 45s->30s time-compressed speech fluency rounds.
type TranscribeLongResponse struct {
	Transcript   string `json:"transcript"`
	DurationMs   int    `json:"durationMs"`
	WordCount    int    `json:"wordCount"`
	WPM          int    `json:"wpm"`
	RecordingID  string `json:"recordingId,omitempty"`
	RecordingURL string `json:"recordingUrl,omitempty"`
}

type SpeechIssue struct {
	Kind     string `json:"kind"`
	Word     string `json:"word"`
	Expected string `json:"expected,omitempty"`
	Heard    string `json:"heard,omitempty"`
	Tip      string `json:"tip"`
}

type WordFeedback struct {
	Word   string `json:"word"`
	Status string `json:"status"` // "ok" | "issue"
	Tip    string `json:"tip,omitempty"`
}

type ProofResult struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Pass   *bool  `json:"pass"`
	Detail string `json:"detail,omitempty"`
}

type AssessResponse struct {
	Pass         *bool          `json:"pass"`
	Transcript   string         `json:"transcript,omitempty"`
	RecordingID  string         `json:"recordingId,omitempty"`
	RecordingURL string         `json:"recordingUrl,omitempty"`
	Words        []WordFeedback `json:"words"`
	Issues       []SpeechIssue  `json:"issues"`
	Proofs       []ProofResult  `json:"proofs"`
}

func (a *Assessor) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Assessor) httpClient() *http.Client {
	if a.HTTP != nil {
		return a.HTTP
	}
	return &http.Client{Timeout: 8 * time.Second}
}

func newRecordingID() string {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	return "rec_" + base64.RawURLEncoding.EncodeToString(buf)
}

func recordingStamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// ParseAndValidateWAV validates a PCM 16-bit WAV file (<= 10 s, >= 0.15 s, non-silent).
func ParseAndValidateWAV(raw []byte) (int, error) {
	return ParseAndValidateWAVWithLimit(raw, MaxAudioSeconds, MaxAudioBytes)
}

// ParseAndValidateWAVWithLimit validates a PCM 16-bit WAV file with custom duration/byte limits
// (e.g. up to 65 s / 4 MiB for Live Multi-Turn Conversation and Immersion 45s->30s speech).
func ParseAndValidateWAVWithLimit(raw []byte, maxSeconds float64, maxBytes int) (int, error) {
	if maxSeconds <= 0 {
		maxSeconds = MaxAudioSeconds
	}
	if maxBytes <= 0 {
		maxBytes = MaxAudioBytes
	}
	if len(raw) > maxBytes {
		return 0, ErrAudioTooLong
	}
	if len(raw) < 44 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return 0, ErrAudioInvalid
	}
	var (
		audioFormat   uint16
		channels      uint16
		sampleRate    uint32
		bitsPerSample uint16
		dataChunk     []byte
		foundFmt      bool
	)
	offset := 12
	for offset+8 <= len(raw) {
		chunkID := string(raw[offset : offset+4])
		chunkSize := int(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
		offset += 8
		if chunkSize < 0 || offset+chunkSize > len(raw) {
			break
		}
		chunk := raw[offset : offset+chunkSize]
		switch chunkID {
		case "fmt ":
			if len(chunk) < 16 {
				return 0, ErrAudioInvalid
			}
			audioFormat = binary.LittleEndian.Uint16(chunk[0:2])
			channels = binary.LittleEndian.Uint16(chunk[2:4])
			sampleRate = binary.LittleEndian.Uint32(chunk[4:8])
			bitsPerSample = binary.LittleEndian.Uint16(chunk[14:16])
			foundFmt = true
		case "data":
			dataChunk = chunk
		}
		offset += chunkSize
		if chunkSize%2 == 1 {
			offset++
		}
	}
	if !foundFmt || audioFormat != 1 || channels < 1 || channels > 2 || sampleRate < 8000 || sampleRate > 96000 || bitsPerSample != 16 || len(dataChunk) < 2 {
		return 0, ErrAudioInvalid
	}
	bytesPerSample := int(channels) * int(bitsPerSample/8)
	samples := len(dataChunk) / bytesPerSample
	durationSec := float64(samples) / float64(sampleRate)
	if durationSec > maxSeconds+0.05 {
		return 0, ErrAudioTooLong
	}
	if durationSec < MinAudioSeconds {
		return 0, ErrAudioInvalid
	}
	// Compute RMS energy + speech-band (300–3400 Hz) active-frame VAD to reject silence, low-frequency fan/mains hum, and clicks.
	var (
		sumSq       float64
		bandSumSq   float64
		frameBandSq float64
		frameCount  int
		voicedFrame int
	)
	totalSamples := len(dataChunk) / (2 * int(channels))
	if totalSamples <= 0 {
		return 0, ErrAudioInvalid
	}
	sr := float64(sampleRate)
	dt := 1.0 / sr
	rcHP := 1.0 / (2.0 * math.Pi * 240.0)
	alphaHP := rcHP / (rcHP + dt)
	rcLP := 1.0 / (2.0 * math.Pi * 3600.0)
	alphaLP := dt / (rcLP + dt)
	var hp1PrevX, hp1PrevY, hp2PrevX, hp2PrevY, lpPrevY float64

	frameLen := max(int(sampleRate)/50, 1) // 20 ms frames
	stride := 2 * int(channels)
	sampleIdx := 0
	for i := 0; i+1 < len(dataChunk); i += stride {
		s := float64(int16(binary.LittleEndian.Uint16(dataChunk[i:i+2]))) / 32768.0
		sumSq += s * s

		// 2-stage cascaded high-pass (~240 Hz) + 1-stage low-pass (~3600 Hz) isolates human voice band
		hp1 := alphaHP * (hp1PrevY + s - hp1PrevX)
		hp1PrevX, hp1PrevY = s, hp1
		hp2 := alphaHP * (hp2PrevY + hp1 - hp2PrevX)
		hp2PrevX, hp2PrevY = hp1, hp2
		bp := lpPrevY + alphaLP*(hp2-lpPrevY)
		lpPrevY = bp

		bandSumSq += bp * bp
		frameBandSq += bp * bp
		frameCount++
		if frameCount >= frameLen {
			if math.Sqrt(frameBandSq/float64(frameCount)) >= 0.006 {
				voicedFrame++
			}
			frameBandSq = 0
			frameCount = 0
		}
		sampleIdx++
	}
	if frameCount > 0 && math.Sqrt(frameBandSq/float64(frameCount)) >= 0.006 {
		voicedFrame++
	}
	rms := math.Sqrt(sumSq / float64(max(sampleIdx, 1)))
	bandRMS := math.Sqrt(bandSumSq / float64(max(sampleIdx, 1)))
	if rms < minRMS || bandRMS < 0.0045 || voicedFrame == 0 {
		return 0, ErrAudioInvalid
	}
	return int(math.Round(durationSec * 1000)), nil
}

var nonWord = regexp.MustCompile(`[^\p{L}\p{N}']+`)

func normalizeSpeechWords(s string) []string {
	cleaned := nonWord.ReplaceAllString(strings.ToLower(s), " ")
	return strings.Fields(cleaned)
}

func wordsMatchExpected(transcript, expected string, accept []string) (bool, []SpeechIssue) {
	candidates := append([]string{expected}, accept...)
	heardWords := normalizeSpeechWords(transcript)
	if len(heardWords) == 0 {
		return false, []SpeechIssue{{Kind: "missing", Word: expected, Tip: "Não foi possível ouvir a frase com clareza. Fale um pouco mais perto do microfone."}}
	}
	bestMissing := []SpeechIssue(nil)
	for _, cand := range candidates {
		expWords := normalizeSpeechWords(cand)
		if len(expWords) == 0 {
			continue
		}
		heardSet := map[string]int{}
		for _, w := range heardWords {
			heardSet[w]++
		}
		missing := []SpeechIssue{}
		for _, w := range expWords {
			if heardSet[w] > 0 {
				heardSet[w]--
				continue
			}
			missing = append(missing, SpeechIssue{
				Kind:     "word",
				Word:     w,
				Expected: w,
				Heard:    transcript,
				Tip:      fmt.Sprintf("A palavra \"%s\" não ficou clara na fala. Ouça o modelo e tente pronunciá-la com calma.", w),
			})
		}
		if len(missing) == 0 {
			return true, nil
		}
		if bestMissing == nil || len(missing) < len(bestMissing) {
			bestMissing = missing
		}
	}
	return false, bestMissing
}

type phonemesResp struct {
	OK     *bool         `json:"ok"`
	Issues []SpeechIssue `json:"issues"`
	Heard  string        `json:"heard"`
}

func (a *Assessor) checkPhonemes(ctx context.Context, audio []byte, expected, lang string) (*bool, []SpeechIssue, string) {
	baseURL := strings.TrimRight(strings.TrimSpace(a.PhonemesURL), "/")
	if baseURL == "" {
		return nil, nil, "Serviço local de fonemas não configurado"
	}
	pCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	payload, _ := json.Marshal(map[string]string{
		"audio": base64.StdEncoding.EncodeToString(audio),
		"text":  expected,
		"lang":  lang,
	})
	req, err := http.NewRequestWithContext(pCtx, http.MethodPost, baseURL+"/assess", bytes.NewReader(payload))
	if err != nil {
		return nil, nil, "Indisponível"
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.httpClient().Do(req)
	if err != nil {
		return nil, nil, "Serviço de fonemas indisponível"
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, nil, fmt.Sprintf("Erro %d no serviço de fonemas", resp.StatusCode)
	}
	var out phonemesResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, nil, "Resposta inválida"
	}
	detail := out.Heard
	if detail == "" && out.OK != nil {
		if *out.OK {
			detail = "Fonemas compatíveis"
		} else {
			detail = "Diferença fonética detectada"
		}
	}
	return out.OK, out.Issues, detail
}

func (a *Assessor) checkWhisper(ctx context.Context, audio []byte, expected string, accept []string, lang string) (*bool, string, []SpeechIssue, string) {
	if a.AI == nil {
		return nil, "", nil, "ASR não configurado"
	}
	model, ok := ai.ModelFor("idiomas-fala", lang)
	if !ok {
		return nil, "", nil, "Modelo ASR não configurado"
	}
	wCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	text, err := a.AI.Transcribe(wCtx, model, audio, lang)
	if err != nil {
		return nil, "", nil, "ASR indisponível"
	}
	text = ai.CleanWhisperHallucination(text)
	matched, issues := wordsMatchExpected(text, expected, accept)
	return &matched, text, issues, text
}

func (a *Assessor) checkListener(ctx context.Context, audio []byte, expected, lang string) (*bool, []SpeechIssue, string) {
	if a.AI == nil {
		return nil, nil, "Ouvinte não configurado"
	}
	model, ok := ai.ModelFor("idiomas-ouvinte", lang)
	if !ok {
		return nil, nil, "Modelo ouvinte não configurado"
	}
	lCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	prompt := fmt.Sprintf(`You are a strict pronunciation coach for a Brazilian learning %s.
The learner tried to say: %q.
Listen carefully to the audio and answer ONLY with JSON:
{"ok": true|false, "issues": [{"kind":"pronunciation","word":"...","expected":"...","heard":"...","tip":"dica curta e prática em português do Brasil"}]}
Be fair to natural accents, but flag clear word substitutions, missing words, or confusing vowel/consonant swaps (like th/s, ship/sheep, walk/work).`, lang, expected)

	raw, _, err := a.AI.ListenAudio(lCtx, model, audio, prompt, "wav")
	if err != nil {
		return nil, nil, "Ouvinte indisponível"
	}
	cleaned := ai.StripReasoning(raw)
	var parsed struct {
		OK     *bool         `json:"ok"`
		Issues []SpeechIssue `json:"issues"`
	}
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		if obj := ai.ExtractJSON(raw); obj != nil {
			b, _ := json.Marshal(obj)
			_ = json.Unmarshal(b, &parsed)
		}
	}
	if parsed.OK == nil {
		return nil, nil, "Ouvinte não conclusivo"
	}
	detail := "Pronúncia clara"
	if !*parsed.OK {
		detail = "Ajuste de pronúncia sugerido"
	}
	return parsed.OK, parsed.Issues, detail
}

// TranscribeLong validates long continuous learner speech (up to 65 s / 4 MiB), runs fast Whisper STT,
// stores the private 30-day recording, and computes speaking rate (words per minute).
func (a *Assessor) TranscribeLong(ctx context.Context, userID, lang, refID string, audio []byte, maxSeconds float64) (TranscribeLongResponse, error) {
	if maxSeconds <= 0 || maxSeconds > MaxLongAudioSeconds {
		maxSeconds = MaxLongAudioSeconds
	}
	durationMs, err := ParseAndValidateWAVWithLimit(audio, maxSeconds, MaxLongAudioBytes)
	if err != nil {
		return TranscribeLongResponse{}, err
	}
	lang = strings.ToLower(strings.TrimSpace(lang))
	if lang == "" {
		lang = "en"
	}
	if a.AI == nil {
		return TranscribeLongResponse{}, ai.ErrNoKey
	}
	model, ok := ai.ModelFor("idiomas-fala", lang)
	if !ok {
		return TranscribeLongResponse{}, ai.ErrNoKey
	}
	wCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	text, err := a.AI.Transcribe(wCtx, model, audio, lang)
	if err != nil {
		return TranscribeLongResponse{}, err
	}
	text = ai.CleanWhisperHallucination(text)
	words := normalizeSpeechWords(text)
	wpm := 0
	if len(words) > 0 && durationMs > 0 {
		wpm = int(math.Round(float64(len(words)) * 60000.0 / float64(max(durationMs, 1000))))
	}
	var recID, recURL string
	if userID != "" && a.DB != nil {
		recID = newRecordingID()
		r2Key := "lang/recordings/" + userID + "/" + recID + ".wav"
		if a.Blobs != nil {
			_ = a.Blobs.Put(ctx, r2Key, audio, "audio/wav", nil)
		}
		now := a.now()
		expires := now.Add(RecordingKeepDays * 24 * time.Hour)
		_, _ = a.DB.ExecContext(ctx, `INSERT INTO lang_recordings (id, user_id, language, card_id, r2_key, bytes, duration_ms, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			recID, userID, lang, refID, r2Key, len(audio), durationMs, recordingStamp(now), recordingStamp(expires))
		recURL = "/v1/speech/recordings/" + recID
	}
	return TranscribeLongResponse{
		Transcript:   text,
		DurationMs:   durationMs,
		WordCount:    len(words),
		WPM:          wpm,
		RecordingID:  recID,
		RecordingURL: recURL,
	}, nil
}

// Assess validates the audio, runs independent pronunciation proofs, saves the private recording for 30 days, and returns structured feedback.
func (a *Assessor) Assess(ctx context.Context, req AssessRequest) (AssessResponse, error) {
	expected := strings.TrimSpace(req.Expected)
	if expected == "" {
		return AssessResponse{}, ErrInvalidText
	}
	maxSec := MaxAudioSeconds
	maxBytes := MaxAudioBytes
	if req.MaxDurationSec > MaxAudioSeconds {
		maxSec = min(req.MaxDurationSec, MaxLongAudioSeconds)
		maxBytes = MaxLongAudioBytes
	}
	durationMs, err := ParseAndValidateWAVWithLimit(req.Audio, maxSec, maxBytes)
	if err != nil {
		return AssessResponse{}, err
	}
	lang := strings.ToLower(strings.TrimSpace(req.Lang))
	if lang == "" {
		lang = "en"
	}

	// Run Proof 1 (local phonemes, $0) and Proof 2 (Whisper ASR) in parallel.
	var (
		wg            sync.WaitGroup
		phonPass      *bool
		phonIssues    []SpeechIssue
		phonDetail    string
		whisperPass   *bool
		whisperText   string
		whisperIssues []SpeechIssue
		whisperDetail string
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		phonPass, phonIssues, phonDetail = a.checkPhonemes(ctx, req.Audio, expected, lang)
	}()
	go func() {
		defer wg.Done()
		whisperPass, whisperText, whisperIssues, whisperDetail = a.checkWhisper(ctx, req.Audio, expected, req.Accept, lang)
	}()
	wg.Wait()

	// Constitution Principle VI:
	// 1. Skip paid phonetic listener when blind Whisper ASR already matched 100% of expected words (and local phonemes did not fail),
	//    saving tokens/latency and preventing false-negative vetoes ("Ouvimos X -> Erro: diga X").
	// 2. Skip paid phonetic listener if both local phonemes AND Whisper already conclusively proved failure.
	var (
		listPass   *bool
		listIssues []SpeechIssue
		listDetail string
	)
	if whisperPass != nil && *whisperPass && (phonPass == nil || *phonPass) {
		listDetail = "Dispensado (inteligibilidade comprovada na transcrição cega)"
	} else if phonPass != nil && !*phonPass && whisperPass != nil && !*whisperPass {
		listDetail = "Dispensado (erro já confirmado)"
	} else {
		listPass, listIssues, listDetail = a.checkListener(ctx, req.Audio, expected, lang)
	}

	proofs := []ProofResult{
		{Name: "phonemes", Label: "Fonemas (local)", Pass: phonPass, Detail: phonDetail},
		{Name: "whisper", Label: "Transcrição (Whisper)", Pass: whisperPass, Detail: whisperDetail},
		{Name: "listener", Label: "Ouvinte fonético", Pass: listPass, Detail: listDetail},
	}

	// Combine proofs conservatively: any explicit false fails; pass=true requires at least one true and zero false; otherwise null.
	anyTrue, anyFalse := false, false
	for _, p := range proofs {
		if p.Pass == nil {
			continue
		}
		if *p.Pass {
			anyTrue = true
		} else {
			anyFalse = true
		}
	}
	var verdict *bool
	if anyFalse {
		v := false
		verdict = &v
	} else if anyTrue {
		v := true
		verdict = &v
	}

	// Merge issues deduplicated by lowercase word, prioritizing rich phonetic tips from phonemes/listener.
	issueByWord := map[string]SpeechIssue{}
	issues := []SpeechIssue{}
	addIssues := func(list []SpeechIssue) {
		for _, iss := range list {
			w := strings.ToLower(strings.TrimSpace(iss.Word))
			if w == "" {
				w = "__sentence__"
			}
			if existing, ok := issueByWord[w]; ok {
				if existing.Tip == "" && iss.Tip != "" {
					issueByWord[w] = iss
				}
				continue
			}
			if iss.Tip == "" {
				iss.Tip = fmt.Sprintf("Ouça o modelo e repita \"%s\" devagar.", iss.Word)
			}
			issueByWord[w] = iss
			issues = append(issues, iss)
		}
	}
	if verdict != nil && !*verdict {
		addIssues(phonIssues)
		addIssues(listIssues)
		addIssues(whisperIssues)
	}

	// Build word-level feedback for wireframe A (colored words + icons).
	rawWords := strings.Fields(expected)
	wordFeedback := make([]WordFeedback, 0, len(rawWords))
	for _, rw := range rawWords {
		cleanW := strings.ToLower(strings.Trim(rw, ".,!?;:\"'()[]"))
		if iss, bad := issueByWord[cleanW]; bad {
			wordFeedback = append(wordFeedback, WordFeedback{Word: rw, Status: "issue", Tip: iss.Tip})
		} else {
			wordFeedback = append(wordFeedback, WordFeedback{Word: rw, Status: "ok"})
		}
	}

	// Store private recording in R2 + lang_recordings (30-day expiry).
	var recID, recURL string
	if req.UserID != "" && a.DB != nil {
		recID = newRecordingID()
		r2Key := "lang/recordings/" + req.UserID + "/" + recID + ".wav"
		if a.Blobs != nil {
			_ = a.Blobs.Put(ctx, r2Key, req.Audio, "audio/wav", nil)
		}
		now := a.now()
		expires := now.Add(RecordingKeepDays * 24 * time.Hour)
		_, _ = a.DB.ExecContext(ctx, `INSERT INTO lang_recordings (id, user_id, language, card_id, r2_key, bytes, duration_ms, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			recID, req.UserID, lang, req.CardID, r2Key, len(req.Audio), durationMs, recordingStamp(now), recordingStamp(expires))
		recURL = "/v1/speech/recordings/" + recID
	}

	return AssessResponse{
		Pass:         verdict,
		Transcript:   whisperText,
		RecordingID:  recID,
		RecordingURL: recURL,
		Words:        wordFeedback,
		Issues:       issues,
		Proofs:       proofs,
	}, nil
}

// GetRecording returns a user's private WAV recording, or ErrRecordingExpired (410) after 30 days.
func (a *Assessor) GetRecording(ctx context.Context, userID, id string) ([]byte, error) {
	if a.DB == nil || strings.TrimSpace(id) == "" {
		return nil, ErrRecordingNotFound
	}
	var r2Key, expiresAt string
	err := a.DB.QueryRowContext(ctx, `SELECT r2_key, expires_at FROM lang_recordings WHERE id = ? AND user_id = ?`, id, userID).Scan(&r2Key, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRecordingNotFound
	}
	if err != nil {
		return nil, err
	}
	if expiresAt <= recordingStamp(a.now()) {
		return nil, ErrRecordingExpired
	}
	if a.Blobs == nil {
		return nil, ErrRecordingNotFound
	}
	reader, _, err := a.Blobs.Get(ctx, r2Key, nil)
	if err != nil {
		return nil, ErrRecordingNotFound
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

// CleanExpired deletes recordings older than 30 days from both R2 and lang_recordings.
func (a *Assessor) CleanExpired(ctx context.Context) (int, error) {
	if a == nil || a.DB == nil {
		return 0, nil
	}
	at := recordingStamp(a.now())
	rows, err := a.DB.QueryContext(ctx, `SELECT id, r2_key FROM lang_recordings WHERE expires_at <= ?`, at)
	if err != nil {
		return 0, err
	}
	type expired struct{ id, key string }
	var list []expired
	for rows.Next() {
		var e expired
		if rows.Scan(&e.id, &e.key) == nil {
			list = append(list, e)
		}
	}
	rows.Close()
	for _, e := range list {
		if a.Blobs != nil {
			_ = a.Blobs.Delete(ctx, e.key)
		}
		_, _ = a.DB.ExecContext(ctx, `DELETE FROM lang_recordings WHERE id = ?`, e.id)
	}
	return len(list), nil
}
