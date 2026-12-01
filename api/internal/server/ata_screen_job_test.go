package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/generate"
	"github.com/regyeduardo/study-helper/api/internal/prompts"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207 ("Transcrição + quadros do vídeo"; dono, 28/11: "mídia é mídia", "a escolha nunca cai calada"): the Ata and the Aula with the
// screen read by its frames run in Go, from the screens already kept (the recording's marks, or the index of the video), never the video
// and never the Chromium: who speaks by the call's tiles, the meaning of the screen, the prints marked, the screen reading in the material;
// the screen chosen that cannot be read fails the job before anything is written, saying why.

func jpegPhoto(t *testing.T, fill color.RGBA) string {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for i := 0; i < len(picture.Pix); i += 4 {
		picture.Pix[i], picture.Pix[i+1], picture.Pix[i+2], picture.Pix[i+3] = fill.R, fill.G, fill.B, 255
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, picture, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(out.Bytes())
}

// screenProviders is OpenRouter (and DeepInfra, for a transcription made first): the text passes answered by a piece of their
// instruction, the vision model by its question, everything asked kept in `seen`.
func screenProviders(t *testing.T, answers map[string]string) (*httptest.Server, *sync.Map) {
	seen := &sync.Map{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(content string) {
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": content}}}, "usage": map[string]any{"cost": 0.0001}})
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/v1/openai/audio/transcriptions"):
			_, _ = io.Copy(io.Discard, r.Body)
			seen.Store("whisper", true)
			_ = json.NewEncoder(w).Encode(map[string]any{"text": " parte.", "duration": 3, "words": []map[string]any{{"word": " parte", "start": 0.5, "end": 1}, {"word": " um.", "start": 1, "end": 1.5}}})
		case strings.HasSuffix(r.URL.Path, "/v1/inference/nvidia/Nemotron-3-Diarization"):
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"speaker_segments": []map[string]any{{"start": 0, "end": 8, "speaker": "speaker_0"}}, "inference_status": map[string]any{"cost": 0.002}})
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			raw, _ := io.ReadAll(r.Body)
			text := string(raw)
			if strings.Contains(text, "input_audio") {
				seen.Store("listener", true)
				reply("A planilha do orçamento fecha na sexta.")
				return
			}
			var body struct {
				Messages []struct {
					Role    string          `json:"role"`
					Content json.RawMessage `json:"content"`
				} `json:"messages"`
			}
			_ = json.Unmarshal(raw, &body)
			if strings.Contains(text, "image_url") {
				var parts []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				_ = json.Unmarshal(body.Messages[len(body.Messages)-1].Content, &parts)
				prompt := parts[len(parts)-1].Text
				if _, down := seen.Load("vision-down"); down && prompt != "Responda só: ok" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if _, refuse := seen.Load("refuse-vision"); refuse {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				switch {
				case prompt == "Responda só: ok":
					seen.Store("vision-tried", true)
					reply("ok")
				case strings.Contains(prompt, `"falantes":[`):
					seen.Store("tiles", true)
					reply(`{"falantes": [{"indice": 1, "nome": "Bruno Costa"}]}`)
				case strings.Contains(prompt, `"quadros":[`):
					seen.Store("meaning", prompt)
					reply(`{"quadros": [{"indice": 1, "tela": "Planilha do orçamento", "resumo": "a coluna de sexta", "a_fala_se_refere_a": "o prazo", "termos": ["Projeto Atlas"]},{"indice": 2, "tela": "Planilha do orçamento", "resumo": "a coluna de sexta", "a_fala_se_refere_a": "o prazo", "termos": []}]}`)
				default:
					seen.Store("screen-of-transcription", true)
					reply(`{"texto": "", "nome": ""}`)
				}
				return
			}
			system, user := "", ""
			for _, m := range body.Messages {
				var content string
				_ = json.Unmarshal(m.Content, &content)
				if m.Role == "system" {
					system = content
				} else {
					user = content
				}
			}
			if system == prompts.Text("SCREEN_ASKS_PROMPT") {
				reply(`{"horas": ["00:10"]}`)
				return
			}
			for piece, answer := range answers {
				if strings.Contains(system, piece) || strings.Contains(user, piece) {
					seen.Store(piece, user)
					reply(answer)
					return
				}
			}
			reply(`{"titulo": "Orçamento da sexta", "nomes": [], "correcoes": []}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, seen
}

var ataAnswersInGo = map[string]string{
	"ETAPA 1 — CONTEXTO, GLOSSÁRIO E ESTADO FINAL": `{"assunto": "Orçamento", "contexto": "Revisão.", "pessoas": [], "glossario": [], "assuntos": []}`,
	"ETAPA 2 — REDAÇÃO DA ATA":                     "# Orçamento da sexta\n\n- A planilha fecha na sexta [▸ 00:15]\n\n{{print 00:16 | a coluna de sexta}}",
	"Você é o Agente Aula":                         `{"markdown": {"elements": [{"type": "paragraph", "text": "Aula do orçamento."}]}}`,
	"Você sugere etiquetas":                        `{"etiquetas": []}`,
}

const screenUses = `{"providers":[{"id":"di","type":"deepinfra"},{"id":"or","type":"openrouter"}],"models":[{"uid":"di::openai/whisper-large-v3-turbo","pid":"di","mid":"openai/whisper-large-v3-turbo"},{"uid":"or::texto","pid":"or","mid":"texto"},{"uid":"or::visao","pid":"or","mid":"visao"}],"defaults":{"transcricao":"di::openai/whisper-large-v3-turbo","estudo":"or::texto","tela":"or::visao"}}`

// meetingWithScreens is a recorded meeting already transcribed, whose screens the recording marked: two screens, the photo of each in
// `telas/<n>`, a mark at 00:16; the video itself is not even kept.
func meetingWithScreens(t *testing.T, answers map[string]string) (*harness, *http.Client, string, *sync.Map, *bool) {
	t.Helper()
	h := newHarness(t)
	ai, seen := screenProviders(t, answers)
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"deepinfra": "di", "openrouter": "or"}, Origins: map[string]string{"deepinfra": ai.URL, "openrouter": ai.URL}}
	chromium := false
	h.srv.cfg.JobRunner = func(ctx context.Context, start JobStart) error { chromium = true; <-ctx.Done(); return nil }
	if _, err := h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, screenUses); err != nil {
		t.Fatal(err)
	}
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, created_at, updated_at, rev, seq) VALUES (?, 'v1', 'file', 'video', 'Reunião 28-11-2026', 'app', 0, ?, '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 1)`,
		anaID, `{"id":"v1","name":"Reunião 28-11-2026","type":"video","origin":{"input":"recording","name":"Reunião 28-11-2026.webm","mime":"video/webm"}}`); err != nil {
		t.Fatal(err)
	}
	transcript := `{"recording":{"blocks":[{"speaker":"speaker_0","start":10,"end":14,"text":"Natália, a planilha do orçamento fecha na sexta?"},{"speaker":"mic","start":15,"end":18,"text":"Fecha, eu atualizo a planilha até sexta."}],` +
		`"speakers":[{"id":"speaker_0","name":"Falante 1","suggested":false},{"id":"mic","name":"Natália","suggested":false}],"marks":[{"id":"m1","at":16,"kind":"note","text":"prazo"}],` +
		`"screenIndex":{"width":1280,"height":720,"area":{"x":0,"y":0,"w":1280,"h":720},"madeBy":"gravacao","screens":[{"at":0,"end":12,"texts":[{"text":"Projeto Atlas","confidence":0.96}]},{"at":12,"end":20}]}},` +
		`"transcript":"Falante 1 [00:10]: Natália, a planilha do orçamento fecha na sexta?\nNatália [00:15]: Fecha, eu atualizo a planilha até sexta.\n"}`
	parts := map[string]string{
		"transcript": transcript,
		"text":       "Falante 1 [00:10]: Natália, a planilha do orçamento fecha na sexta?\nNatália [00:15]: Fecha, eu atualizo a planilha até sexta.",
		"telas/000":  `{"image":"` + jpegPhoto(t, color.RGBA{230, 230, 230, 255}) + `"}`,
		"telas/001":  `{"image":"` + jpegPhoto(t, color.RGBA{40, 90, 200, 255}) + `"}`,
	}
	for part, body := range parts {
		if _, err := h.srv.writePart(context.Background(), anaID, "v1", part, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	return h, ana, anaID, seen, &chromium
}

func noteMeta(t *testing.T, h *harness, userID, id string) map[string]any {
	t.Helper()
	row, err := findRow(h.db, userID, id)
	if err != nil || row == nil {
		t.Fatalf("note %s: %v", id, err)
	}
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	return meta
}

func TestAnAtaWithTheScreenRunsInGoFromTheScreensTheRecordingMarked(t *testing.T) {
	h, ana, anaID, seen, chromium := meetingWithScreens(t, ataAnswersInGo)
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateAta", "args": []any{"v1", []string{"resumo"}, nil, map[string]any{"video": "or::visao"}, "home", "", nil, "quadros"}, "fileId": "v1", "title": "Ata"}})
	job := waitJob(t, h, ana, body["id"].(string))
	id, _ := job["result"].(string)
	if job["state"] != "done" || *chromium || id == "" {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	for _, step := range []string{"vision-tried", "tiles", "meaning"} {
		if _, ok := seen.Load(step); !ok {
			t.Fatalf("%s was not asked", step)
		}
	}
	ata, _ := findRow(h.db, anaID, id)
	text := h.srv.readPart(context.Background(), anaID, ata, "text")
	for _, want := range []string{"> Participantes: Bruno Costa e Natália (gravou).", "**prazo** · Na tela: Planilha do orçamento — a coluna de sexta"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in\n%s", want, text)
		}
	}
	// Marked prints (MARCAR) are disabled; residual print placeholders are stripped.
	if strings.Contains(text, "imagens/resumo-1.jpg") || strings.Contains(text, "{{img:") {
		t.Fatalf("unexpected print in\n%s", text)
	}
	var documents struct {
		Documents []struct {
			Images []struct {
				Name    string `json:"name"`
				DataURL string `json:"dataUrl"`
			} `json:"images"`
			Models map[string]string `json:"models"`
		} `json:"documents"`
	}
	_ = json.Unmarshal([]byte(h.srv.readPart(context.Background(), anaID, ata, "documents")), &documents)
	if len(documents.Documents) != 1 || len(documents.Documents[0].Images) != 0 || documents.Documents[0].Models["vision"] != "visao" {
		t.Fatalf("documents %+v", documents)
	}
	made, _ := noteMeta(t, h, anaID, id)["made"].(map[string]any)
	steps, _ := made["steps"].(map[string]any)
	if made["analyze"] != "quadros" || steps["video"] != "or::visao" {
		t.Fatalf("made %v", made)
	}
	// the voices named by the tiles AND the permanent vision cache (Option A) stay in the recording
	part := transcribed2(t, h, anaID, "v1")
	if !strings.Contains(part, `{"id":"speaker_0","name":"Bruno Costa","suggested":false}`) || !strings.Contains(part, `"transcript":"Bruno Costa [00:10]:`) {
		t.Fatalf("transcript %s", part)
	}
	if !strings.Contains(part, `"screenVision":true`) || !strings.Contains(part, `"screenSummary"`) {
		t.Fatalf("expected Option A permanent screenVision cache on media note, got %s", part)
	}
	// Second Ata with "quadros" on the same media note reuses the cached Leitura de tela with ZERO vision calls!
	seen.Delete("vision-tried")
	seen.Delete("tiles")
	seen.Delete("meaning")
	_, body2 := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateAta", "args": []any{"v1", []string{"resumo"}, nil, map[string]any{"video": "or::visao"}, "home", "", nil, "quadros"}, "fileId": "v1", "title": "Ata 2"}})
	job2 := waitJob(t, h, ana, body2["id"].(string))
	if job2["state"] != "done" {
		t.Fatalf("second Ata job failed: %v", job2)
	}
	for _, step := range []string{"vision-tried", "tiles", "meaning"} {
		if _, ok := seen.Load(step); ok {
			t.Fatalf("second Ata should have reused cached Leitura de tela without calling %s", step)
		}
	}
}

func transcribed2(t *testing.T, h *harness, userID, id string) string {
	t.Helper()
	row, err := findRow(h.db, userID, id)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	return h.srv.readPart(context.Background(), userID, row, "transcript")
}

func TestAnAtaWithTheScreenThatCannotBeReadFailsBeforeWriting(t *testing.T) {
	h, ana, anaID, seen, chromium := meetingWithScreens(t, ataAnswersInGo)
	seen.Store("refuse-vision", true)
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateAta", "args": []any{"v1", []string{"resumo"}, nil, map[string]any{"video": "or::visao"}, "home", "", nil, "quadros"}, "fileId": "v1", "title": "Ata"}})
	job := waitJob(t, h, ana, body["id"].(string))
	message, _ := job["error"].(string)
	if job["state"] != "failed" || *chromium || !strings.HasPrefix(message, "A tela não foi lida: O modelo de visão falhou no teste com um quadro do vídeo: ") || !strings.HasSuffix(message, ` Nada foi escrito. Para seguir sem a tela, faça de novo com "Só a transcrição".`) {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	if _, ok := seen.Load("Você escreve, em português do Brasil, uma parte"); ok {
		t.Fatal("the Ata was written")
	}
	for _, file := range h.srv.libraryOf(anaID).files {
		if strings.HasPrefix(file.Name, "Ata:") {
			t.Fatalf("an Ata was made: %s", file.Name)
		}
	}
}

func TestAnAulaWithTheScreenAddsTheScreenReadInGoToItsMaterial(t *testing.T) {
	h, ana, anaID, seen, chromium := meetingWithScreens(t, ataAnswersInGo)
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateFromNote", "args": []any{"v1", "lesson", nil, "home", "", "quadros", map[string]any{"video": "or::visao"}}, "fileId": "v1", "title": "Aula"}})
	job := waitJob(t, h, ana, body["id"].(string))
	id, _ := job["result"].(string)
	if job["state"] != "done" || *chromium || id == "" {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	asked, _ := seen.Load("Você é o Agente Aula")
	for _, want := range []string{"Leitura da tela (o que aparecia na tela do vídeo, lido pelos quadros):", "Projeto Atlas", "Planilha do orçamento · a coluna de sexta"} {
		if !strings.Contains(asked.(string), want) {
			t.Fatalf("missing %q in asked %q", want, asked)
		}
	}
	meta := noteMeta(t, h, anaID, id)
	made, _ := meta["made"].(map[string]any)
	steps, _ := made["steps"].(map[string]any)
	generation, _ := meta["generation"].(map[string]any)
	stages, _ := json.Marshal(generation["stages"])
	if made["analyze"] != "quadros" || steps["video"] != "or::visao" || !strings.Contains(string(stages), "Ler a tela do vídeo") {
		t.Fatalf("made %v generation %v", made, generation)
	}
}

func TestAnAulaWithTheScreenThatCannotBeReadIsNotWritten(t *testing.T) {
	h, ana, anaID, seen, chromium := meetingWithScreens(t, ataAnswersInGo)
	seen.Store("refuse-vision", true)
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateFromNote", "args": []any{"v1", "lesson", nil, "home", "", "quadros", map[string]any{"video": "or::visao"}}, "fileId": "v1", "title": "Aula"}})
	job := waitJob(t, h, ana, body["id"].(string))
	message, _ := job["error"].(string)
	if job["state"] != "failed" || *chromium || !strings.HasPrefix(message, "A tela não foi lida: O modelo de visão falhou no teste") || !strings.HasSuffix(message, `Nada foi escrito. Para seguir sem a tela, faça de novo com "Só a transcrição".`) {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	if _, ok := seen.Load("Você é o Agente Aula"); ok {
		t.Fatal("the Aula was written")
	}
	for _, file := range h.srv.libraryOf(anaID).files {
		if file.Name == "Aula: Reunião 28-11-2026" && noteMeta(t, h, anaID, file.ID)["status"] != "pending" {
			t.Fatalf("the Aula is %v", noteMeta(t, h, anaID, file.ID)["status"])
		}
	}
}

// T211: a video brought from outside, without marks, is read from the index of its screens made when it was kept: no ffmpeg, no video.
func TestAnAtaWithTheScreenOfAVideoReadsTheIndexOfItsScreens(t *testing.T) {
	h, ana, anaID, seen, chromium := meetingWithScreens(t, ataAnswersInGo)
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, media, media_bytes, created_at, updated_at, rev, seq) VALUES (?, 'v2', 'file', 'video', 'Aula importada', 'app', 0, ?, ?, 10, '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 1)`,
		anaID, `{"id":"v2","name":"Aula importada","type":"video","origin":{"input":"file","name":"Aula importada.webm","mime":"video/webm"}}`, `{"id":"m9","key":"u/`+anaID+`/m/v2/m9","mime":"video/webm","bytes":10,"status":"stored"}`); err != nil {
		t.Fatal(err)
	}
	// the pass over the video must not run: the index is kept
	before := indexVideo
	indexVideo = func(context.Context, string, string, string, func(float64)) (transcribe.IndexedVideo, error) {
		t.Error("the video was decoded again")
		return transcribe.IndexedVideo{}, errors.New("sem passada")
	}
	t.Cleanup(func() { indexVideo = before })
	parts := map[string]string{
		"transcript":      `{"recording":{"blocks":[{"speaker":"speaker_0","start":10,"end":14,"text":"A planilha do orçamento fecha na sexta?"}],"speakers":[{"id":"speaker_0","name":"Falante 1","suggested":false}],"marks":[]},"transcript":""}`,
		"telas/indice":    `{"width":1920,"height":1080,"area":{"x":0,"y":0,"w":1920,"h":1080},"madeBy":"servidor","screens":[{"at":1,"end":7},{"at":7,"end":20}],"media":"m9"}`,
		"telas/video/000": `{"at":1,"image":"` + jpegPhoto(t, color.RGBA{230, 230, 230, 255}) + `"}`,
		"telas/video/001": `{"at":7,"image":"` + jpegPhoto(t, color.RGBA{40, 90, 200, 255}) + `"}`,
	}
	for part, body := range parts {
		if _, err := h.srv.writePart(context.Background(), anaID, "v2", part, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateAta", "args": []any{"v2", []string{"resumo"}, nil, map[string]any{}, "home", "", nil, "quadros"}, "fileId": "v2", "title": "Ata"}})
	job := waitJob(t, h, ana, body["id"].(string))
	id, _ := job["result"].(string)
	if job["state"] != "done" || *chromium || id == "" {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	if _, ok := seen.Load("meaning"); !ok {
		t.Fatal("the screen was not read")
	}
	ata, _ := findRow(h.db, anaID, id)
	if text := h.srv.readPart(context.Background(), anaID, ata, "text"); !strings.Contains(text, "A planilha fecha na sexta") || strings.Contains(text, "imagens/resumo-1.jpg") {
		t.Fatalf("ata %s", text)
	}
	if asked, _ := seen.Load("ETAPA 2 — REDAÇÃO DA ATA"); !strings.Contains(asked.(string), "Planilha do orçamento · a coluna de sexta") {
		t.Fatalf("asked %q", asked)
	}
}

// the transcription made first reads the screen the person chose (screenFor: "quadros" reads it or stops before spending)
func TestAnAtaWithTheScreenOfARecordingNotYetTranscribedTranscribesReadingTheScreenFirst(t *testing.T) {
	h, ana, anaID, seen, chromium := meetingWithScreens(t, ataAnswersInGo)
	audio := audioOf(t)
	if err := h.blobs.Put(context.Background(), "u/"+anaID+"/m/v1/m1", audio, "video/webm", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`UPDATE library_items SET media = ?, media_bytes = ? WHERE id = 'v1'`, `{"id":"m1","key":"u/`+anaID+`/m/v1/m1","mime":"video/webm","bytes":`+strconv.Itoa(len(audio))+`,"status":"stored"}`, len(audio)); err != nil {
		t.Fatal(err)
	}
	marked := `{"recording":{"blocks":[],"speakers":[],"marks":[{"id":"m1","at":2,"kind":"note","text":"prazo"}],"screenIndex":{"width":1280,"height":720,"area":{"x":0,"y":0,"w":1280,"h":720},"madeBy":"gravacao","screens":[{"at":0,"end":4,"texts":[{"text":"Projeto Atlas","confidence":0.96}]},{"at":4,"end":8}]}},"transcript":""}`
	if _, err := h.srv.writePart(context.Background(), anaID, "v1", "transcript", []byte(marked)); err != nil {
		t.Fatal(err)
	}
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateAta", "args": []any{"v1", []string{"resumo"}, nil, map[string]any{"video": "or::visao"}, "home", "", nil, "quadros"}, "fileId": "v1", "title": "Ata"}})
	job := waitJob(t, h, ana, body["id"].(string))
	if job["state"] != "done" || *chromium {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	if part := transcribed2(t, h, anaID, "v1"); !strings.Contains(part, `"heard":{"screen":true,"vision":"or::visao"}`) {
		t.Fatalf("transcript %s", part)
	}
	if _, ok := seen.Load("whisper"); !ok {
		t.Fatal("not transcribed")
	}
}

// the vision going down after the check, with the screen chosen: nothing is written (T193)
func TestAnAtaWithTheScreenWhoseVisionGoesDownInTheMiddleIsNotWritten(t *testing.T) {
	h, ana, _, seen, chromium := meetingWithScreens(t, ataAnswersInGo)
	seen.Store("vision-down", true)
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateAta", "args": []any{"v1", []string{"resumo"}, nil, map[string]any{}, "home", "", nil, "quadros"}, "fileId": "v1", "title": "Ata"}})
	job := waitJob(t, h, ana, body["id"].(string))
	message, _ := job["error"].(string)
	if job["state"] != "failed" || *chromium || strings.Count(message, "A tela não foi lida") != 1 || !strings.HasSuffix(message, ` Nada foi escrito. Para seguir sem a tela, faça de novo com "Só a transcrição".`) {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	for _, step := range []string{"Você prepara o CONTEXTO de uma reunião", "Você escreve, em português do Brasil, uma parte"} {
		if _, ok := seen.Load(step); ok {
			t.Fatalf("%s was asked", step)
		}
	}
}

// a video without an explicit analyze choice defaults to "Só a transcrição" (0 vision calls, reusing cached OCR/terms).
func TestAnAtaOfAVideoWithoutAChoiceDefaultsToTranscriptionOnly(t *testing.T) {
	h, _, anaID, seen, _ := meetingWithScreens(t, ataAnswersInGo)
	if _, err := h.db.Exec(`UPDATE library_items SET media = ?, media_bytes = 10 WHERE id = 'v1'`, `{"id":"m1","key":"u/`+anaID+`/m/v1/m1","mime":"video/webm","bytes":10,"status":"stored"}`); err != nil {
		t.Fatal(err)
	}
	args := []json.RawMessage{}
	for _, arg := range []any{"v1", []string{"resumo"}, nil, map[string]any{}, "home", "", nil, nil} {
		raw, _ := json.Marshal(arg)
		args = append(args, raw)
	}
	run := h.srv.ataPlan(withoutMedia(context.Background()), anaID, args)
	if run == nil {
		t.Fatal("no plan")
	}
	if err := run(context.Background(), JobStart{ID: "x", UserID: anaID}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, step := range []string{"vision-tried", "tiles", "meaning"} {
		if _, ok := seen.Load(step); ok {
			t.Fatalf("default video Ata without explicit quadros opt-in must not call vision (%s)", step)
		}
	}
	made := false
	for _, file := range h.srv.libraryOf(anaID).files {
		if strings.HasPrefix(file.Name, "Ata:") {
			made = true
		}
	}
	if !made {
		t.Fatal("no Ata created")
	}
}

// what keeps the screen chosen from being read is said before any question, and never goes to the Chromium
func TestTheScreenChosenThatIsNotThereIsSaidBeforeAnythingIsSpent(t *testing.T) {
	suffix := ` Nada foi escrito. Para seguir sem a tela, faça de novo com "Só a transcrição".`
	cases := map[string]struct {
		change func(h *harness, userID string)
		want   string
	}{
		"the video is not kept": {func(h *harness, userID string) {
			_, _ = h.srv.writePart(context.Background(), userID, "v1", "transcript", []byte(`{"recording":{"blocks":[{"speaker":"mic","start":1,"end":2,"text":"Oi."}],"speakers":[{"id":"mic","name":"Ana"}],"marks":[]},"transcript":""}`))
		}, "A tela não foi lida: o vídeo desta nota não está mais guardado." + suffix},
		"the video is still going up": {func(h *harness, userID string) {
			_, _ = h.srv.writePart(context.Background(), userID, "v1", "transcript", []byte(`{"recording":{"blocks":[{"speaker":"mic","start":1,"end":2,"text":"Oi."}],"speakers":[{"id":"mic","name":"Ana"}],"marks":[]},"transcript":""}`))
			_, _ = h.db.Exec(`UPDATE library_items SET media = '{"id":"m1","key":"k","mime":"video/webm","bytes":10,"status":"uploading"}' WHERE id = 'v1'`)
		}, "A tela não foi lida: o vídeo desta nota ainda está subindo: peça de novo quando o envio terminar." + suffix},
		"a photo is missing": {func(h *harness, userID string) {
			_, _ = h.srv.writePart(context.Background(), userID, "v1", "telas/001", []byte(`{}`))
		}, "A tela não foi lida: O vídeo não deixa ler os quadros: A foto da tela marcada 2 da gravação não veio." + suffix},
		"everything is dark": {func(h *harness, userID string) {
			for _, part := range []string{"telas/000", "telas/001"} {
				_, _ = h.srv.writePart(context.Background(), userID, "v1", part, []byte(`{"image":"`+jpegPhoto(t, color.RGBA{15, 15, 15, 255})+`"}`))
			}
		}, "A tela não foi lida: " + darkScreen + suffix},
		"nobody reads the screen": {func(h *harness, userID string) {
			_, _ = h.db.Exec(`UPDATE app_settings SET value = replace(value, ',"tela":"or::visao"', '') WHERE key = 'ai_uses'`)
			raw := strings.Replace(transcribed2(t, h, userID, "v1"), `,"texts":[{"text":"Projeto Atlas","confidence":0.96}]`, "", 1)
			_, _ = h.srv.writePart(context.Background(), userID, "v1", "transcript", []byte(raw))
		}, "A tela não foi lida: " + noReader + suffix},
		"nobody writes": {func(h *harness, userID string) {
			_, _ = h.db.Exec(`UPDATE app_settings SET value = replace(value, '"estudo":"or::texto",', '') WHERE key = 'ai_uses'`)
		}, "Nenhum modelo de IA do servidor lê a tela e escreve: escolha um em Configurações › Inteligência artificial."},
	}
	for name, c := range cases {
		h, ana, anaID, seen, chromium := meetingWithScreens(t, ataAnswersInGo)
		c.change(h, anaID)
		_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateAta", "args": []any{"v1", []string{"resumo"}, nil, map[string]any{}, "home", "", nil, "quadros"}, "fileId": "v1", "title": "Ata"}})
		job := waitJob(t, h, ana, body["id"].(string))
		if job["state"] != "failed" || *chromium || job["error"] != c.want {
			t.Fatalf("%s: %v (%v), chromium %v", name, job["error"], job["state"], *chromium)
		}
		for _, step := range []string{"vision-tried", "tiles", "meaning", "Você prepara o CONTEXTO de uma reunião"} {
			if _, ok := seen.Load(step); ok {
				t.Fatalf("%s: %s was asked", name, step)
			}
		}
	}
}

// an old note with the text of its transcription and no moments: the screen chosen is never left out without a word
func TestAnAulaWithTheScreenOfANoteWithoutMomentsSaysSo(t *testing.T) {
	h, ana, anaID, seen, chromium := meetingWithScreens(t, ataAnswersInGo)
	if _, err := h.srv.writePart(context.Background(), anaID, "v1", "transcript", []byte(`{"transcript":"Ana: a planilha fecha na sexta."}`)); err != nil {
		t.Fatal(err)
	}
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateFromNote", "args": []any{"v1", "lesson", nil, "home", "", "quadros", nil}, "fileId": "v1", "title": "Aula"}})
	job := waitJob(t, h, ana, body["id"].(string))
	if message, _ := job["error"].(string); job["state"] != "failed" || *chromium || !strings.HasPrefix(message, "A tela não foi lida: esta nota não tem os momentos da fala") {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	if _, ok := seen.Load("Você é o Agente Aula"); ok {
		t.Fatal("the Aula was written")
	}
}

// the names of the tiles change only the voices and the text of the part, whatever its order and whatever is inside its texts
func TestTheNamesOfTheTilesChangeOnlyTheVoicesOfTheRecording(t *testing.T) {
	for _, order := range []string{
		`{"transcript":"antes","recording":{"frames":[{"at":1,"image":"data:x","text":"\"speakers\":[{]}"}],"speakers": [{"id":"a","name":"Falante 1","suggested":true}],"blocks":[{"speaker":"a","start":1,"end":2,"text":"Oi \\"}],"marks":[]},"extra":{"speakers":[1]}}`,
		`{"recording":{"blocks":[{"speaker":"a","start":1,"end":2,"text":"Oi \\"}],"speakers":[],"marks":[]},"transcript":null}`,
	} {
		h, _, anaID, _, _ := meetingWithScreens(t, ataAnswersInGo)
		if _, err := h.srv.writePart(context.Background(), anaID, "v1", "transcript", []byte(order)); err != nil {
			t.Fatal(err)
		}
		if err := h.srv.keepTileNames(context.Background(), anaID, "v1", []transcribe.Speaker{{ID: "a", Name: "Bruno Costa"}}); err != nil {
			t.Fatal(err)
		}
		var before, after map[string]any
		_ = json.Unmarshal([]byte(order), &before)
		if err := json.Unmarshal([]byte(transcribed2(t, h, anaID, "v1")), &after); err != nil {
			t.Fatal(err)
		}
		before["transcript"] = "Bruno Costa [00:01]: Oi \\\n"
		before["recording"].(map[string]any)["speakers"] = []any{map[string]any{"id": "a", "name": "Bruno Costa", "suggested": false}}
		want, _ := json.Marshal(before)
		got, _ := json.Marshal(after)
		if string(want) != string(got) {
			t.Fatalf("got  %s\nwant %s", got, want)
		}
		row, _ := findRow(h.db, anaID, "v1")
		if text := h.srv.readPart(context.Background(), anaID, row, "text"); text != `Bruno Costa [00:01]: Oi \` {
			t.Fatalf("text %q", text)
		}
	}
}

func TestServerAtaAIDoublesMaxTokensOnLengthTruncationAndRetriesWithoutJSONMode(t *testing.T) {
	beforeDelay := ataRetryDelay
	ataRetryDelay = time.Millisecond
	t.Cleanup(func() { ataRetryDelay = beforeDelay })

	var calls []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, body)
		switch len(calls) {
		case 1:
			// reasoning model exhausted max_tokens thinking -> truncated empty reply
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": ""}, "finish_reason": "length"}},
				"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 12000},
			})
		case 2:
			// truncated JSON cut off mid-response -> must NOT accept salvaged half-JSON when finish_reason == "length"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": `{"assunto":"Parcial","itens":[1,2`}, "finish_reason": "length"}},
				"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 24000},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": `{"assunto":"Completo"}`}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 500, "cost": 0.01},
			})
		}
	}))
	defer server.Close()

	h := newHarness(t)
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"openrouter": "or"}, Origins: map[string]string{"openrouter": server.URL}}
	uses := `{"providers":[{"id":"or","type":"openrouter"}],"models":[{"uid":"or::openai/gpt-6-luna","pid":"or","mid":"openai/gpt-6-luna"}],"defaults":{"ata":"or::openai/gpt-6-luna"}}`
	if _, err := h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, uses); err != nil {
		t.Fatal(err)
	}
	ai := &serverAtaAI{srv: h.srv, used: map[string]string{}}
	got, err := ai.Text(context.Background(), "context", "Devolva SOMENTE um JSON", "reunião", generate.TextOptions{Max: 6000, JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	if got != `{"assunto":"Completo"}` {
		t.Fatalf("got %q", got)
	}
	if len(calls) != 3 {
		t.Fatalf("expected 3 calls, got %d", len(calls))
	}
	// gpt-6-luna is a reasoning model -> starts at 12000, doubles to 24000, then 48000
	if calls[0]["max_tokens"] != float64(12000) || calls[1]["max_tokens"] != float64(24000) || calls[2]["max_tokens"] != float64(48000) {
		t.Fatalf("max_tokens progression: %v, %v, %v", calls[0]["max_tokens"], calls[1]["max_tokens"], calls[2]["max_tokens"])
	}
	// attempt 2+ on JSON failure should try without response_format
	if calls[2]["response_format"] != nil {
		t.Fatalf("expected response_format dropped on retry, got %v", calls[2]["response_format"])
	}
}

func TestSeeingAtaAIKeepsThinkingEnabledAndDoublesTokensOnLength(t *testing.T) {
	beforeDelay := ataRetryDelay
	ataRetryDelay = time.Millisecond
	t.Cleanup(func() { ataRetryDelay = beforeDelay })

	var calls []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, body)
		if len(calls) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": ""}, "finish_reason": "length"}},
				"usage":   map[string]any{"cost": 0.001},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": `{"tela":"Jira"}`}, "finish_reason": "stop"}},
			"usage":   map[string]any{"cost": 0.002},
		})
	}))
	defer server.Close()

	h := newHarness(t)
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"openrouter": "or"}, Origins: map[string]string{"openrouter": server.URL}}
	ai := &seeingAtaAI{serverAtaAI: &serverAtaAI{srv: h.srv, used: map[string]string{}}, provider: "openrouter", model: "google/gemini-3.8-flash"}
	got, err := ai.See(context.Background(), []string{"data:image/jpeg;base64,AAA"}, "Leia a tela", 2000)
	if err != nil || got != `{"tela":"Jira"}` {
		t.Fatalf("got %q err %v", got, err)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 calls, got %d", len(calls))
	}
	if _, has := calls[0]["reasoning"]; !has {
		t.Fatalf("Ata vision must disable/minimize reasoning to prevent thinking-token blowups, got %v", calls[0])
	}
	if calls[0]["max_tokens"] != float64(2000) || calls[1]["max_tokens"] != float64(4000) {
		t.Fatalf("max_tokens %v -> %v", calls[0]["max_tokens"], calls[1]["max_tokens"])
	}
}
