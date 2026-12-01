package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/generate"
)

// T207 ("a mídia direto à IA"; src/stores/jobs.ts: entryMedia, directMedia, hearsAudio; src/lib/generation/from-media.ts): an Aula, an
// Explicação or an Ata of a video whose media goes straight to the writer ("Só o vídeo"/"Tudo numa chamada", "Transcrição + vídeo", and
// a video without a choice whose media is kept) runs in Go: the writer hears the light audio in ONE call when the provider's list says
// it hears audio; what the person chose that cannot be met fails before anything is spent, in the app's words; nothing goes to the
// Chromium.

// heardWriter is OpenRouter and DeepInfra: their lists of models ("ouve" and "di-ouve" hear audio, "surdo" does not), the transcription
// (Whisper, the voices, the listener), and the writer: a call with the audio is kept and answered as an Aula or an Ata; a text call by
// the piece of its instruction in `answers` (else the review of the transcription).
type heardCalls struct {
	mu      sync.Mutex
	heard   []map[string]any
	texts   []string
	whisper int
}

func heardWriter(t *testing.T, answers map[string]string) (*httptest.Server, *heardCalls) {
	calls := &heardCalls{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := func(text string) {
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": text}}}, "usage": map[string]any{"prompt_tokens": 1200, "completion_tokens": 80, "cost": 0.0021}})
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"ouve","architecture":{"input_modalities":["text","image","audio"]}},{"id":"surdo","architecture":{"input_modalities":["text"]}}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/models/list":
			_, _ = io.WriteString(w, `[{"model_name":"di-ouve","type":"text-generation","tags":["multimodal","input-audio"]},{"model_name":"openai/whisper-large-v3-turbo","type":"automatic-speech-recognition"}]`)
		case strings.HasSuffix(r.URL.Path, "/v1/openai/audio/transcriptions"):
			_, _ = io.Copy(io.Discard, r.Body)
			calls.mu.Lock()
			calls.whisper++
			calls.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"text": " parte.", "duration": 3, "words": []map[string]any{{"word": " parte", "start": 0.5, "end": 1}, {"word": " um.", "start": 1, "end": 1.5}}})
		case strings.HasSuffix(r.URL.Path, "/v1/inference/nvidia/Nemotron-3-Diarization"):
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"speaker_segments": []map[string]any{{"start": 0, "end": 8, "speaker": "speaker_0"}}})
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			system, user := "", any(nil)
			for _, m := range body["messages"].([]any) {
				message := m.(map[string]any)
				if message["role"] == "system" {
					system, _ = message["content"].(string)
				} else {
					user = message["content"]
				}
			}
			if _, ok := user.([]any); ok {
				// the transcription's listener has no instruction of its own
				if system == "" {
					answer("O orçamento fecha na sexta.")
					return
				}
				calls.mu.Lock()
				calls.heard = append(calls.heard, body)
				calls.mu.Unlock()
				if strings.Contains(system, generate.MediaText("PARTES")) {
					answer("<think>ouvindo</think>\n# Ata: Orçamento\n\n## Resumo\n\nO orçamento fecha na sexta [▸ 00:03].\n{{print 00:04 | tela}}\n")
					return
				}
				answer(`{"markdown": {"elements": [{"type": "paragraph", "text": "Aula ouvida da gravação."}]}}`)
				return
			}
			calls.mu.Lock()
			calls.texts = append(calls.texts, system)
			calls.mu.Unlock()
			userText, _ := user.(string)
			for piece, reply := range answers {
				if strings.Contains(system, piece) || strings.Contains(userText, piece) {
					answer(reply)
					return
				}
			}
			if strings.Contains(system, "Você sugere etiquetas") {
				answer(`{"etiquetas": []}`)
				return
			}
			answer(`{"titulo": "Orçamento da sexta", "nomes": [], "correcoes": []}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, calls
}

// heardAccount: the server's AI on the fake providers, the Estudo model `writer`, and an account whose jobs never wait for a Chromium.
func heardAccount(t *testing.T, h *harness, writer string, answers map[string]string) (*http.Client, string, *heardCalls, *bool) {
	t.Helper()
	ai, calls := heardWriter(t, answers)
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"deepinfra": "di", "openrouter": "or"}, Origins: map[string]string{"deepinfra": ai.URL, "openrouter": ai.URL}}
	chromium := false
	h.srv.cfg.JobRunner = func(ctx context.Context, start JobStart) error { chromium = true; return nil }
	uses := `{"providers":[{"id":"di","type":"deepinfra"},{"id":"or","type":"openrouter"}],"models":[{"uid":"di::openai/whisper-large-v3-turbo","pid":"di","mid":"openai/whisper-large-v3-turbo"},{"uid":"or::ouve","pid":"or","mid":"ouve"},{"uid":"or::surdo","pid":"or","mid":"surdo"},{"uid":"di::di-ouve","pid":"di","mid":"di-ouve"}],"defaults":{"transcricao":"di::openai/whisper-large-v3-turbo","estudo":"` + writer + `"}}`
	if _, err := h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, uses); err != nil {
		t.Fatal(err)
	}
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	return ana, anaID, calls, &chromium
}

var heardMovie struct {
	once  sync.Once
	bytes []byte
	err   error
}

// heardVideo is 6 s of a red screen with the sound of a meeting (VP8 and Opus in WebM, as the browser records).
func heardVideo(t *testing.T) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("sem ffmpeg nesta máquina")
	}
	heardMovie.once.Do(func() {
		heardMovie.bytes, heardMovie.err = exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=red:s=160x90:r=5:d=6", "-f", "lavfi", "-i", "sine=frequency=440:duration=6",
			"-ac", "2", "-c:v", "libvpx", "-b:v", "50k", "-c:a", "libopus", "-b:a", "32k", "-shortest", "-f", "webm", "pipe:1").Output()
	})
	if heardMovie.err != nil {
		t.Fatalf("ffmpeg: %v", heardMovie.err)
	}
	return heardMovie.bytes
}

// videoNote is the video "v1" of a meeting (28/11/2026 10:00, 125 s), its media kept in the App (unless `kept` is false), transcribed
// when `said` is not "".
func heardVideoNote(t *testing.T, h *harness, userID string, kept bool, said string) {
	t.Helper()
	meta := `{"id":"v1","name":"Reunião da obra","type":"video","origin":{"input":"file","name":"Reunião 28-11-2026, 10-00-00.webm","mime":"video/webm","durationSeconds":125}}`
	var media any
	size := 0
	if kept {
		video := heardVideo(t)
		key := "u/" + userID + "/m/v1/m1"
		if err := h.blobs.Put(context.Background(), key, video, "video/webm", nil); err != nil {
			t.Fatal(err)
		}
		size = len(video)
		media = `{"id":"m1","key":"` + key + `","mime":"video/webm","bytes":` + strconv.Itoa(size) + `,"status":"stored"}`
	}
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, media, media_bytes, created_at, updated_at, rev, seq) VALUES (?, 'v1', 'file', 'video', 'Reunião da obra', 'app', 0, ?, ?, ?, '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 1)`,
		userID, meta, media, size); err != nil {
		t.Fatal(err)
	}
	if said != "" {
		part, _ := json.Marshal(map[string]any{"recording": map[string]any{"blocks": []map[string]any{{"speaker": "speaker_0", "start": 3, "end": 5, "text": said}}, "speakers": []map[string]any{{"id": "speaker_0", "name": "Ana"}}, "marks": []any{}}, "transcript": nil})
		if _, err := h.srv.writePart(context.Background(), userID, "v1", "transcript", part); err != nil {
			t.Fatal(err)
		}
	}
}

func heardJob(t *testing.T, h *harness, client *http.Client, name string, args ...any) map[string]any {
	t.Helper()
	res, body := h.do(client, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": name, "args": args, "fileId": "v1", "title": name}})
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("job: %d %v", res.StatusCode, body)
	}
	return waitJob(t, h, client, body["id"].(string))
}

// partsOf is what the writer got in its one call: the system's instruction and the parts of the user's turn (the audio as "audio:<format>").
func heardParts(t *testing.T, body map[string]any) (string, []string, []byte) {
	t.Helper()
	system, parts := "", []string{}
	var sound []byte
	for _, m := range body["messages"].([]any) {
		message := m.(map[string]any)
		if message["role"] == "system" {
			system = message["content"].(string)
			continue
		}
		for _, p := range message["content"].([]any) {
			part := p.(map[string]any)
			if part["type"] == "input_audio" {
				audio := part["input_audio"].(map[string]any)
				sound, _ = base64.StdEncoding.DecodeString(audio["data"].(string))
				parts = append(parts, "audio:"+audio["format"].(string))
				continue
			}
			parts = append(parts, part["text"].(string))
		}
	}
	return system, parts, sound
}

func heardNote(t *testing.T, h *harness, userID, id string) (*libraryRow, map[string]any, string) {
	t.Helper()
	row, err := findRow(h.db, userID, id)
	if err != nil || row == nil {
		t.Fatalf("note %s: %v", id, err)
	}
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	return row, meta, h.srv.readPart(context.Background(), userID, row, "text")
}

func TestAnAulaOfOnlyTheVideoIsWrittenInGoFromTheAudioTheWriterHears(t *testing.T) {
	h := newHarness(t)
	ana, anaID, calls, chromium := heardAccount(t, h, "or::ouve", nil)
	heardVideoNote(t, h, anaID, true, "")
	job := heardJob(t, h, ana, "generateFromNote", "v1", "lesson", nil, "home", " foco no prazo ", "video")
	id, _ := job["result"].(string)
	if job["state"] != "done" || *chromium || id == "" {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	row, meta, text := heardNote(t, h, anaID, id)
	if row.Name != "Aula: Reunião da obra" || text != "Aula ouvida da gravação.\n" {
		t.Fatalf("note %q %q", row.Name, text)
	}
	made, _ := meta["made"].(map[string]any)
	generation, _ := meta["generation"].(map[string]any)
	stages, _ := generation["stages"].([]any)
	if made["model"] != "or::ouve" || made["analyze"] != "video" || made["instruction"] != "foco no prazo" || generation["model"] != "ouve" || generation["inputTokens"] != float64(1200) || len(stages) != 1 || stages[0].(map[string]any)["name"] != "Escrever direto da mídia" {
		t.Fatalf("made %v generation %v", made, generation)
	}
	// ONE call with the light audio (the Opus track as Ogg, OpenRouter), what to do with it, and the instruction last; nothing transcribed
	if len(calls.heard) != 1 || calls.whisper != 0 {
		t.Fatalf("heard %d whisper %d", len(calls.heard), calls.whisper)
	}
	system, parts, sound := heardParts(t, calls.heard[0])
	if !strings.HasPrefix(system, "Você é o Agente Aula") || len(parts) != 3 || parts[0] != "audio:ogg" || parts[1] != generate.MediaText("OUVIR") || parts[2] != generate.InstructionHead+"\n\nfoco no prazo" || string(sound[:4]) != "OggS" {
		t.Fatalf("system %.40q parts %q", system, parts)
	}
}

func TestTranscricaoMaisVideoSendsTheTranscriptionWithTheAudio(t *testing.T) {
	h := newHarness(t)
	ana, anaID, calls, chromium := heardAccount(t, h, "or::ouve", nil)
	heardVideoNote(t, h, anaID, true, "Fica para sexta.")
	job := heardJob(t, h, ana, "generateFromNote", "v1", "explanation", nil, "home", "", "ambos")
	if job["state"] != "done" || *chromium {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	if len(calls.heard) != 1 {
		t.Fatalf("heard %d", len(calls.heard))
	}
	system, parts, _ := heardParts(t, calls.heard[0])
	if !strings.HasPrefix(system, "Você é o Agente Explicação") || len(parts) != 3 || parts[0] != "audio:ogg" || parts[1] != generate.MediaText("OUVIR_E_LER") || parts[2] != "# Transcrição da gravação\n\nAna [00:03]: Fica para sexta.\n" {
		t.Fatalf("system %.40q parts %q", system, parts)
	}
	_, meta, _ := heardNote(t, h, anaID, job["result"].(string))
	if made, _ := meta["made"].(map[string]any); made["analyze"] != "ambos" {
		t.Fatalf("made %v", made)
	}
}

// "escolha nunca cai calada": the video chosen goes to a writer that hears it, or fails at once saying why, before anything is spent
func TestOnlyTheVideoToAWriterThatDoesNotHearFailsBeforeSpending(t *testing.T) {
	h := newHarness(t)
	ana, anaID, calls, chromium := heardAccount(t, h, "or::surdo", nil)
	heardVideoNote(t, h, anaID, true, "Fica para sexta.")
	for _, asked := range []string{"video", "ambos"} {
		job := heardJob(t, h, ana, "generateFromNote", "v1", "lesson", nil, "home", "", asked)
		if job["state"] != "failed" || *chromium || job["error"] != `O modelo escolhido não ouve a mídia: escolha um que ouça áudio, ou "Só a transcrição".` {
			t.Fatalf("%s: job %v chromium %v", asked, job, *chromium)
		}
	}
	job := heardJob(t, h, ana, "generateAta", "v1", []string{"resumo"}, nil, map[string]any{}, "home", "", nil, "video")
	if job["state"] != "failed" || *chromium || job["error"] != `O modelo escolhido não ouve a mídia: escolha um que ouça áudio, ou "Só a transcrição".` {
		t.Fatalf("ata: job %v chromium %v", job, *chromium)
	}
	if len(calls.heard) != 0 || len(calls.texts) != 0 {
		t.Fatalf("spent: %d %v", len(calls.heard), calls.texts)
	}
	if lib := h.srv.libraryOf(anaID); len(lib.files) != 1 {
		t.Fatalf("a note was made: %d", len(lib.files))
	}
}

func TestTheMediaGoneOrTooLongToGoSaysWhy(t *testing.T) {
	h := newHarness(t)
	ana, anaID, calls, chromium := heardAccount(t, h, "or::ouve", nil)
	heardVideoNote(t, h, anaID, false, "Fica para sexta.")
	job := heardJob(t, h, ana, "generateFromNote", "v1", "lesson", nil, "home", "", "video")
	if job["state"] != "failed" || *chromium || job["error"] != `A mídia desta nota não está mais guardada: use "Só a transcrição".` {
		t.Fatalf("gone: job %v chromium %v", job, *chromium)
	}
	h2 := newHarness(t)
	ana2, anaID2, calls2, chromium2 := heardAccount(t, h2, "or::ouve", nil)
	heardVideoNote(t, h2, anaID2, true, "")
	saved := generate.MaxAudioBytes
	generate.MaxAudioBytes = 100
	t.Cleanup(func() { generate.MaxAudioBytes = saved })
	job = heardJob(t, h2, ana2, "generateAta", "v1", []string{"resumo"}, nil, map[string]any{}, "home", "", nil, "video")
	if job["state"] != "failed" || *chromium2 || job["error"] != `Não deu para mandar a mídia ao modelo (longa demais ou sem áudio): use "Só a transcrição".` {
		t.Fatalf("too long: job %v chromium %v", job, *chromium2)
	}
	if len(calls.heard)+len(calls2.heard) != 0 {
		t.Fatal("the writer was asked")
	}
}

// DeepInfra refuses Ogg with a 422: it hears a mono 16 kHz MP3
func TestAWriterOfDeepInfraHearsAnMP3(t *testing.T) {
	h := newHarness(t)
	ana, anaID, calls, chromium := heardAccount(t, h, "or::surdo", nil)
	heardVideoNote(t, h, anaID, true, "")
	job := heardJob(t, h, ana, "generateFromNote", "v1", "lesson", "di::di-ouve", "home", "", "video")
	if job["state"] != "done" || *chromium || len(calls.heard) != 1 {
		t.Fatalf("job %v chromium %v heard %d", job, *chromium, len(calls.heard))
	}
	// an MPEG audio frame from the first byte (sync 0xFFE), as lamejs writes it: no tags
	if _, parts, sound := heardParts(t, calls.heard[0]); parts[0] != "audio:mp3" || len(sound) < 4 || sound[0] != 0xff || sound[1]&0xe0 != 0xe0 {
		t.Fatalf("parts %q", parts)
	}
	if calls.heard[0]["model"] != "di-ouve" {
		t.Fatalf("model %v", calls.heard[0]["model"])
	}
}

// without a choice, a kept video goes to a writer that hears it; one that does not keeps the transcription, still in Go
func TestAVideoWithoutAChoiceGoesToAWriterThatHearsElseByItsTranscription(t *testing.T) {
	h := newHarness(t)
	ana, anaID, calls, chromium := heardAccount(t, h, "or::ouve", map[string]string{"Você é o Agente Aula": `{"markdown": {"elements": [{"type": "paragraph", "text": "Aula lida."}]}}`})
	heardVideoNote(t, h, anaID, true, "Fica para sexta.")
	job := heardJob(t, h, ana, "generateFromNote", "v1", "lesson", nil, "home", "")
	if job["state"] != "done" || *chromium || len(calls.heard) != 1 {
		t.Fatalf("heard: job %v chromium %v heard %d", job, *chromium, len(calls.heard))
	}
	_, meta, _ := heardNote(t, h, anaID, job["result"].(string))
	if made, _ := meta["made"].(map[string]any); made["analyze"] != nil {
		t.Fatalf("made %v", made)
	}
	job = heardJob(t, h, ana, "generateFromNote", "v1", "lesson", "or::surdo", "home", "")
	if job["state"] != "done" || *chromium || len(calls.heard) != 1 {
		t.Fatalf("not heard: job %v chromium %v heard %d", job, *chromium, len(calls.heard))
	}
	_, _, text := heardNote(t, h, anaID, job["result"].(string))
	if text != "Aula lida.\n" {
		t.Fatalf("text %q", text)
	}
}

func TestTheAtaOfOnlyTheVideoIsWrittenInOneCallFromTheMedia(t *testing.T) {
	h := newHarness(t)
	ana, anaID, calls, chromium := heardAccount(t, h, "or::ouve", nil)
	heardVideoNote(t, h, anaID, true, "")
	job := heardJob(t, h, ana, "generateAta", "v1", []string{"tarefas", "resumo"}, nil, map[string]any{}, "home", "só o essencial", nil, "video")
	id, _ := job["result"].(string)
	if job["state"] != "done" || *chromium || id == "" || len(calls.heard) != 1 || calls.whisper != 0 {
		t.Fatalf("job %v chromium %v heard %d whisper %d", job, *chromium, len(calls.heard), calls.whisper)
	}
	system, parts, _ := heardParts(t, calls.heard[0])
	if system != generate.AtaFromMediaPrompt("", []string{"resumo", "tarefas"}, "só o essencial") {
		t.Fatalf("system %q", system)
	}
	// the date and length the audio does not say (a model left alone invents them)
	if len(parts) != 3 || parts[0] != "audio:ogg" || parts[1] != generate.MediaText("OUVIR") || parts[2] != "Dados da reunião: sábado, 28/11/2026, 10:00, 2 min." {
		t.Fatalf("parts %q", parts)
	}
	row, meta, text := heardNote(t, h, anaID, id)
	want := "# Ata: Orçamento\n\n## Resumo\n\nO orçamento fecha na sexta [▸ 00:03](#t=3).\n"
	if row.Name != "Ata: Reunião da obra" || text != want || row.NoteType == nil || *row.NoteType != "meeting" {
		t.Fatalf("ata %q %q", row.Name, text)
	}
	var documents struct {
		Documents []map[string]any `json:"documents"`
	}
	_ = json.Unmarshal([]byte(h.srv.readPart(context.Background(), anaID, row, "documents")), &documents)
	if len(documents.Documents) != 1 {
		t.Fatalf("documents %v", documents)
	}
	document := documents.Documents[0]
	models, _ := document["models"].(map[string]any)
	stages, _ := document["stages"].([]any)
	if document["kind"] != "ata" || document["markdown"] != want || len(document["images"].([]any)) != 0 || models["write"] != "ouve" || len(models) != 1 || document["costUsd"] != nil ||
		len(stages) != 1 || stages[0].(map[string]any)["name"] != "Ata direto da mídia" || strings.Join(stringsOf(document["parts"]), ",") != "resumo,tarefas" {
		t.Fatalf("document %v", document)
	}
	made, _ := meta["made"].(map[string]any)
	if made["model"] != "or::ouve" || made["analyze"] != "video" || made["instruction"] != "só o essencial" || strings.Join(stringsOf(made["parts"]), ",") != "resumo,tarefas" || made["steps"] != nil {
		t.Fatalf("made %v", made)
	}
}

// "Transcrição + vídeo" of a video not yet transcribed: transcribed in Go first, then the audio and the transcription in one call
func TestTheAtaOfTranscricaoMaisVideoIsTranscribedFirstInGo(t *testing.T) {
	h := newHarness(t)
	ana, anaID, calls, chromium := heardAccount(t, h, "or::surdo", nil)
	heardVideoNote(t, h, anaID, true, "")
	job := heardJob(t, h, ana, "generateAta", "v1", nil, "fathom", map[string]any{"model": "or::ouve"}, "home", "", nil, "ambos")
	if job["state"] != "done" || *chromium || len(calls.heard) != 1 || calls.whisper == 0 {
		t.Fatalf("job %v chromium %v heard %d whisper %d", job, *chromium, len(calls.heard), calls.whisper)
	}
	source, _, _ := heardNote(t, h, anaID, "v1")
	if part := h.srv.readPart(context.Background(), anaID, source, "transcript"); !strings.Contains(part, "O orçamento fecha na sexta.") {
		t.Fatalf("transcript %s", part)
	}
	system, parts, _ := heardParts(t, calls.heard[0])
	_, fathom, _ := generate.AtaModel("fathom")
	if system != fathom || len(parts) != 4 || parts[1] != generate.MediaText("OUVIR_E_LER") || !strings.HasPrefix(parts[2], "# Transcrição da gravação\n\n") || !strings.Contains(parts[2], "O orçamento fecha na sexta.") || !strings.HasPrefix(parts[3], "Dados da reunião: ") {
		t.Fatalf("system %.60q parts %q", system, parts)
	}
	_, meta, _ := heardNote(t, h, anaID, job["result"].(string))
	if made, _ := meta["made"].(map[string]any); made["model"] != "or::ouve" || made["ataModel"] != "fathom" || made["analyze"] != "ambos" {
		t.Fatalf("made %v", made)
	}
}

// without a choice and with a writer that does not hear, the Ata of a kept video is the Ata from the transcription, still in Go
func TestTheAtaWithoutAChoiceOfAWriterThatDoesNotHearIsWrittenFromTheTranscriptionInGo(t *testing.T) {
	h := newHarness(t)
	ana, anaID, calls, chromium := heardAccount(t, h, "or::surdo", map[string]string{
		"ETAPA 1 — CONTEXTO, GLOSSÁRIO E ESTADO FINAL": `{"assunto": "Orçamento", "contexto": "Revisão.", "pessoas": [], "glossario": [], "assuntos": [{"assunto": "Orçamento", "estado_final": "fecha na sexta"}]}`,
		"ETAPA 2 — REDAÇÃO DA ATA":                     "# Orçamento da sexta\n\n- O orçamento fecha na sexta [▸ 00:03]",
	})
	heardVideoNote(t, h, anaID, true, "Fica para sexta.")
	job := heardJob(t, h, ana, "generateAta", "v1", []string{"resumo"}, nil, map[string]any{}, "home", "")
	if job["state"] != "done" || *chromium || len(calls.heard) != 0 {
		t.Fatalf("job %v chromium %v heard %d", job, *chromium, len(calls.heard))
	}
	_, meta, text := heardNote(t, h, anaID, job["result"].(string))
	if !strings.Contains(text, "## Resumo") || !strings.Contains(text, "O orçamento fecha na sexta") {
		t.Fatalf("ata %q", text)
	}
	if made, _ := meta["made"].(map[string]any); made["analyze"] != nil {
		t.Fatalf("made %v", made)
	}
}

// zero Chromium (dono, 28/11): what the server cannot do for these choices fails at once saying why, with nothing spent
func TestTheTextNeededThatTheServerCannotTranscribeFailsSayingWhy(t *testing.T) {
	h := newHarness(t)
	ana, anaID, calls, chromium := heardAccount(t, h, "or::ouve", nil)
	heardVideoNote(t, h, anaID, true, "")
	// no Transcrição model in the administration's choice
	if _, err := h.db.Exec(`UPDATE app_settings SET value = replace(value, '"transcricao":"di::openai/whisper-large-v3-turbo",', '') WHERE key = 'ai_uses'`); err != nil {
		t.Fatal(err)
	}
	for _, job := range []map[string]any{
		heardJob(t, h, ana, "generateFromNote", "v1", "lesson", nil, "home", "", "ambos"),
		heardJob(t, h, ana, "generateAta", "v1", []string{"resumo"}, nil, map[string]any{}, "home", "", nil, "ambos"),
	} {
		if why, _ := job["error"].(string); job["state"] != "failed" || *chromium || !strings.Contains(why, "Transcrição") {
			t.Fatalf("job %v chromium %v", job, *chromium)
		}
	}
	if len(calls.heard)+len(calls.texts)+calls.whisper != 0 {
		t.Fatal("something was spent")
	}
	// without a choice, the writer that hears does not need the text
	if job := heardJob(t, h, ana, "generateFromNote", "v1", "lesson", nil, "home", ""); job["state"] != "done" || *chromium || len(calls.heard) != 1 {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
}

func TestTheMediaThatIsNotInTheAppFailsSayingWhereItIs(t *testing.T) {
	for name, c := range map[string]struct{ media, origin, why string }{
		"no Drive":     {``, `,"storedFileId":"1AbC"`, `A mídia desta nota não está guardada no App, e o modelo só ouve a que está lá: guarde-a no App, ou use "Só a transcrição".`},
		"num endereço": {``, `,"storedUrl":"https://litter.catbox.moe/x.webm"`, `A mídia desta nota não está guardada no App, e o modelo só ouve a que está lá: guarde-a no App, ou use "Só a transcrição".`},
		"tirada":       {``, `,"storedFileId":"1AbC","removedAt":"2026-11-20T10:00:00Z"`, `A mídia desta nota não está mais guardada: use "Só a transcrição".`},
		"subindo":      {`{"id":"m1","key":"u/x/m/v1/m1","mime":"video/webm","bytes":10,"status":"uploading"}`, ``, `A mídia desta nota ainda está subindo: peça de novo quando o envio terminar.`},
	} {
		h := newHarness(t)
		ana, anaID, calls, chromium := heardAccount(t, h, "or::ouve", nil)
		heardVideoNote(t, h, anaID, false, "Fica para sexta.")
		var media any
		if c.media != "" {
			media = c.media
		}
		if _, err := h.db.Exec(`UPDATE library_items SET media = ?, meta = replace(meta, ',"durationSeconds":125', ?) WHERE id = 'v1'`, media, `,"durationSeconds":125`+c.origin); err != nil {
			t.Fatal(err)
		}
		if job := heardJob(t, h, ana, "generateFromNote", "v1", "lesson", nil, "home", "", "video"); job["state"] != "failed" || *chromium || job["error"] != c.why || len(calls.heard) != 0 {
			t.Fatalf("%s: job %v chromium %v", name, job, *chromium)
		}
	}
}
