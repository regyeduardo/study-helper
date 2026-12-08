package speech

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/blobs"
	"github.com/regyeduardo/study-helper/api/internal/store"
)

func makeTestWAV(sampleRate int, durationSec float64, amp float64) []byte {
	n := int(float64(sampleRate) * durationSec)
	dataLen := n * 2
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataLen))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // mono
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataLen))
	for i := 0; i < n; i++ {
		v := int16(amp * 32767 * math.Sin(2*math.Pi*440*float64(i)/float64(sampleRate)))
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}
	return buf.Bytes()
}

type fakeSpeechAI struct {
	transcript    string
	transcribeErr error
	listenJSON    string
	listenErr     error
	listenCalls   int
}

func (f *fakeSpeechAI) Transcribe(_ context.Context, _ ai.Model, _ []byte, _ string) (string, error) {
	return f.transcript, f.transcribeErr
}

func (f *fakeSpeechAI) ListenAudio(_ context.Context, _ ai.Model, _ []byte, _, _ string) (string, ai.ChatUsage, error) {
	f.listenCalls++
	return f.listenJSON, ai.ChatUsage{}, f.listenErr
}

func TestAssessValidationAndProofsAndRetention(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "estudo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	stamp := now.Format("2006-01-02T15:04:05.000Z")
	_, _ = db.Exec(`INSERT INTO user (id, email, name, status, app_enabled, created_at, updated_at) VALUES ('u1', 'u1@test.com', 'U1', 'enabled', 1, ?, ?)`, stamp, stamp)
	_, _ = db.Exec(`INSERT INTO user (id, email, name, status, app_enabled, created_at, updated_at) VALUES ('u2', 'u2@test.com', 'U2', 'enabled', 1, ?, ?)`, stamp, stamp)

	phonemesOK := true
	phonemesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if phonemesOK {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "issues": []any{}, "heard": "aɪ θɪŋk soʊ"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": false,
			"issues": []map[string]any{{
				"kind": "pronunciation", "word": "think", "expected": "θɪŋk", "heard": "sɪŋk",
				"tip": "Coloque a ponta da língua entre os dentes no 'th'.",
			}},
		})
	}))
	defer phonemesSrv.Close()

	mem := blobs.NewMemory()
	fakeAI := &fakeSpeechAI{
		transcript: "I think so",
		listenJSON: `{"ok": true, "issues": []}`,
	}
	assessor := &Assessor{
		DB:          db,
		Blobs:       mem,
		AI:          fakeAI,
		PhonemesURL: phonemesSrv.URL,
		Now:         func() time.Time { return now },
	}

	// 1. Validation: invalid WAV -> ErrAudioInvalid (422)
	if _, err := assessor.Assess(ctx, AssessRequest{UserID: "u1", Lang: "en", Expected: "I think so", Audio: []byte("not-a-wav")}); !errors.Is(err, ErrAudioInvalid) {
		t.Fatalf("expected ErrAudioInvalid, got %v", err)
	}
	// 2. Validation: > 10s WAV -> ErrAudioTooLong (413)
	if _, err := assessor.Assess(ctx, AssessRequest{UserID: "u1", Lang: "en", Expected: "I think so", Audio: makeTestWAV(16000, 10.5, 0.2)}); !errors.Is(err, ErrAudioTooLong) {
		t.Fatalf("expected ErrAudioTooLong, got %v", err)
	}
	// 3. Validation: silent WAV -> ErrAudioInvalid (422)
	if _, err := assessor.Assess(ctx, AssessRequest{UserID: "u1", Lang: "en", Expected: "I think so", Audio: makeTestWAV(16000, 1.0, 0.0)}); !errors.Is(err, ErrAudioInvalid) {
		t.Fatalf("expected ErrAudioInvalid for silence, got %v", err)
	}

	// 4. All proofs pass -> pass = true + recording stored privately for 30 days.
	wav := makeTestWAV(16000, 1.2, 0.25)
	res, err := assessor.Assess(ctx, AssessRequest{UserID: "u1", Lang: "en", CardID: "c1", Expected: "I think so", Audio: wav})
	if err != nil {
		t.Fatalf("Assess pass: %v", err)
	}
	if res.Pass == nil || !*res.Pass || res.RecordingID == "" {
		t.Fatalf("expected pass=true with recordingId, got %+v", res)
	}
	gotAudio, err := assessor.GetRecording(ctx, "u1", res.RecordingID)
	if err != nil || len(gotAudio) != len(wav) {
		t.Fatalf("GetRecording owner: len=%d err=%v", len(gotAudio), err)
	}
	if _, err := assessor.GetRecording(ctx, "u2", res.RecordingID); !errors.Is(err, ErrRecordingNotFound) {
		t.Fatalf("other user must not access recording: %v", err)
	}

	// 5. Principle VI token economy: when both local phonemes and Whisper already confirm failure, listener is skipped!
	phonemesOK = false
	fakeAI.transcript = "I sink so"
	callsBefore := fakeAI.listenCalls
	resFail, err := assessor.Assess(ctx, AssessRequest{UserID: "u1", Lang: "en", CardID: "c1", Expected: "I think so", Audio: wav})
	if err != nil {
		t.Fatalf("Assess fail: %v", err)
	}
	if resFail.Pass == nil || *resFail.Pass {
		t.Fatalf("expected pass=false, got %+v", resFail)
	}
	if fakeAI.listenCalls != callsBefore {
		t.Fatalf("expected listener skipped when phonemes+whisper already proved failure (Principle VI)")
	}
	if len(resFail.Issues) == 0 || resFail.Issues[0].Tip == "" {
		t.Fatalf("expected Portuguese pronunciation tip in issues: %+v", resFail.Issues)
	}

	// 6. Expiry after 30 days -> 410 ErrRecordingExpired + CleanExpired removes it.
	assessor.Now = func() time.Time { return now.Add(31 * 24 * time.Hour) }
	if _, err := assessor.GetRecording(ctx, "u1", res.RecordingID); !errors.Is(err, ErrRecordingExpired) {
		t.Fatalf("expected ErrRecordingExpired after 30d, got %v", err)
	}
	deleted, err := assessor.CleanExpired(ctx)
	if err != nil || deleted < 2 {
		t.Fatalf("CleanExpired: deleted=%d err=%v", deleted, err)
	}

	// 7. Long continuous speech (45-60 s for Conversation & Immersion 45s->30s) passes TranscribeLong and computes WPM.
	fakeAI.transcript = "She is working from home today because her office is closed for repairs and everyone is meeting online"
	longWav := makeTestWAV(16000, 45.0, 0.2)
	longRes, err := assessor.TranscribeLong(ctx, "u1", "en", "conv_1", longWav, 65.0)
	if err != nil {
		t.Fatalf("TranscribeLong 45s: %v", err)
	}
	if longRes.WordCount != 18 || longRes.WPM != 24 || longRes.RecordingID == "" {
		t.Fatalf("unexpected TranscribeLong result: %+v (want words=18, wpm=24)", longRes)
	}
	if _, err := assessor.TranscribeLong(ctx, "u1", "en", "conv_1", makeTestWAV(16000, 66.0, 0.2), 65.0); !errors.Is(err, ErrAudioTooLong) {
		t.Fatalf("expected ErrAudioTooLong above 65s, got %v", err)
	}
}
