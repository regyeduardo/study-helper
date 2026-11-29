package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// T207 (FR-084; dono: "escolha nunca cai calada"): what still fell to the Chromium and is neither the media sent to the AI, nor the
// screen read by the frames, nor a source to read (a link, a PDF, a YouTube video) runs in Go, or the job fails at once saying why.

// fallbackAccount is an account whose jobs never wait for a Chromium: one that would go there ends at once, and is counted.
func fallbackAccount(t *testing.T, h *harness) (*http.Client, string, *sync.Map, *sync.Map) {
	t.Helper()
	ai, seen := transcribingWriter(t, map[string]string{
		"Você é o Agente Aula":  `{"markdown": {"elements": [{"type": "paragraph", "text": "Aula escrita."}]}}`,
		"Você sugere etiquetas": `{"etiquetas": []}`,
	})
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"deepinfra": "di", "openrouter": "or"}, Origins: map[string]string{"deepinfra": ai.URL, "openrouter": ai.URL}}
	chromium := &sync.Map{}
	h.srv.cfg.JobRunner = func(ctx context.Context, start JobStart) error {
		chromium.Store(start.ID, true)
		return errors.New("foi ao Chromium")
	}
	useDefaults(t, h, `"transcricao":"di::openai/whisper-large-v3-turbo","estudo":"or::texto"`)
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	return ana, anaID, seen, chromium
}

func useDefaults(t *testing.T, h *harness, defaults string) {
	t.Helper()
	uses := `{"providers":[{"id":"di","type":"deepinfra"},{"id":"or","type":"openrouter"},{"id":"gq","type":"groq"}],"models":[{"uid":"di::openai/whisper-large-v3-turbo","pid":"di","mid":"openai/whisper-large-v3-turbo"},{"uid":"or::texto","pid":"or","mid":"texto"},{"uid":"gq::whisper-large-v3","pid":"gq","mid":"whisper-large-v3"}],"defaults":{` + defaults + `}}`
	if _, err := h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, uses); err != nil {
		t.Fatal(err)
	}
}

// recordingIn is an audio note of a recording; `media` its media in the App ("" none).
func recordingIn(t *testing.T, h *harness, userID, id, media string) {
	t.Helper()
	meta := `{"id":"` + id + `","name":"Reunião ` + id + `","type":"audio","origin":{"input":"recording","name":"Reunião ` + id + `.webm","mime":"audio/webm","storage":"app","storedFileId":"app:` + id + `"}}`
	var column any
	bytes := 0
	if media != "" {
		audio := audioOf(t)
		key := "u/" + userID + "/m/" + id + "/m1"
		if err := h.blobs.Put(context.Background(), key, audio, "audio/webm", nil); err != nil {
			t.Fatal(err)
		}
		bytes = len(audio)
		column = `{"id":"m1","key":"` + key + `","mime":"audio/webm","bytes":` + strconv.Itoa(bytes) + `,"status":"` + media + `"}`
	}
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, media, media_bytes, created_at, updated_at, rev, seq) VALUES (?, ?, 'file', 'audio', ?, 'app', 0, ?, ?, ?, '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 1)`,
		userID, id, "Reunião "+id, meta, column, bytes); err != nil {
		t.Fatal(err)
	}
}

type fallbackCase struct {
	name, call, fileID string
	args               []any
	// failed: the reason the job fails with ("" the job is done)
	failed string
}

func runFallbacks(t *testing.T, h *harness, who *http.Client, chromium *sync.Map, cases []fallbackCase) map[string]map[string]any {
	t.Helper()
	jobs := map[string]map[string]any{}
	for _, c := range cases {
		body := map[string]any{"call": c.call, "args": c.args, "title": c.name}
		if c.fileID != "" {
			body["fileId"] = c.fileID
		}
		_, created := h.do(who, call{method: http.MethodPost, path: "/v1/jobs", body: body})
		id, _ := created["id"].(string)
		job := waitJob(t, h, who, id)
		reason, _ := job["error"].(string)
		_, toChromium := chromium.Load(id)
		switch {
		case toChromium:
			t.Errorf("%s: went to the Chromium", c.name)
		case c.failed == "" && job["state"] != "done":
			t.Errorf("%s: %v %q", c.name, job["state"], reason)
		case c.failed != "" && (job["state"] != "failed" || !strings.Contains(reason, c.failed)):
			t.Errorf("%s: %v %q, want the reason %q", c.name, job["state"], reason, c.failed)
		}
		jobs[c.name] = job
	}
	return jobs
}

func TestEveryOtherGenerationRunsInGoOrFailsSayingWhy(t *testing.T) {
	h := newHarness(t)
	ana, anaID, seen, chromium := fallbackAccount(t, h)
	noteIn(t, h, anaID, "t1", "Aula de limites", `{"id":"t1","name":"Aula de limites"}`, "Limites laterais.")
	noteIn(t, h, anaID, "r1", "Reunião r1", `{"id":"r1","name":"Reunião r1","type":"audio","origin":{"input":"recording","name":"Reunião r1.webm","mime":"audio/webm"}}`, "")
	if _, err := h.srv.writePart(context.Background(), anaID, "r1", "transcript", []byte(`{"recording":{"blocks":[{"speaker":"speaker_0","start":1,"end":3,"text":"Fica para sexta."}],"speakers":[{"id":"speaker_0","name":"Ana"}],"marks":[]},"transcript":null}`)); err != nil {
		t.Fatal(err)
	}
	noteIn(t, h, anaID, "v1", "Vídeo v1", `{"id":"v1","name":"Vídeo v1","type":"video","origin":{"input":"file","name":"v1.webm","mime":"video/webm","storage":"app","storedFileId":"app:v1"}}`, "")
	undefined := map[string]any{"$indefinido": true}
	jobs := runFallbacks(t, h, ana, chromium, []fallbackCase{
		{name: "artifact of no kind", call: "generateArtifact", fileID: "t1", args: []any{map[string]any{"fileId": "t1", "artifact": "tutor"}}, failed: "mapa ou cartões"},
		{name: "selection by an unknown agent", call: "generateFromSelection", fileID: "t1", args: []any{"t1", "Limites laterais.", "poema", nil, nil, ""}, failed: "“poema”"},
		{name: "note by an unknown agent", call: "generateFromNote", fileID: "t1", args: []any{"t1", "poema", nil, "home", ""}, failed: "“poema”"},
		{name: "note gone", call: "generateFromNote", fileID: "zz", args: []any{"zz", "lesson", nil, "home", ""}, failed: "A nota não está mais lá."},
		// an argument the device left undefined is the app's default ("home": the note's own folder)
		{name: "place left undefined", call: "generateFromNote", fileID: "t1", args: []any{"t1", "lesson", nil, undefined, ""}},
		{name: "second tab of a note gone", call: "generateSecondTab", fileID: "zz", args: []any{"zz", "lesson", nil, ""}, failed: "A nota não está mais lá."},
		{name: "second tab by an unknown agent", call: "generateSecondTab", fileID: "r1", args: []any{"r1", "poema", nil, ""}, failed: "“poema”"},
		{name: "second tab without a transcription", call: "generateSecondTab", fileID: "t1", args: []any{"t1", "lesson", nil, ""}, failed: "não tem transcrição"},
		{name: "pending of a note gone", call: "generatePending", fileID: "zz", args: []any{"zz"}, failed: "A nota não está mais lá."},
		{name: "regenerate a note gone", call: "regenerate", fileID: "zz", args: []any{"zz"}, failed: "A nota não está mais lá."},
		{name: "ata with nothing chosen", call: "generateAta", fileID: "r1", args: []any{"r1", []string{}, nil, map[string]any{}, "home", ""}, failed: "Escolha"},
		{name: "ata of an unknown model", call: "generateAta", fileID: "r1", args: []any{"r1", []string{}, "inexistente", map[string]any{}, "home", ""}, failed: "“inexistente”"},
		{name: "ata of a note gone", call: "generateAta", fileID: "zz", args: []any{"zz", []string{"resumo"}, nil, map[string]any{}, "home", ""}, failed: "A nota não está mais lá."},
		{name: "ata of a text", call: "generateAta", fileID: "t1", args: []any{"t1", []string{"resumo"}, nil, map[string]any{}, "home", ""}, failed: "não tem transcrição"},
		{name: "transcription of a note gone", call: "transcribeNote", fileID: "zz", args: []any{"zz"}, failed: "A nota não está mais lá."},
		{name: "ata by an unknown analysis", call: "generateAta", fileID: "v1", args: []any{"v1", []string{"resumo"}, nil, map[string]any{}, "home", "", nil, "cheiro"}, failed: "“cheiro”"},
		{name: "note by an unknown analysis", call: "generateFromNote", fileID: "v1", args: []any{"v1", "lesson", nil, "home", "", "cheiro"}, failed: "“cheiro”"},
		{name: "a request of no note", call: "transcribeNote", args: []any{}, failed: "A nota não está mais lá."},
		// "Leitura" is not a note the AI writes (NoteAgent): asking it took the whole server down
		{name: "note by the reading", call: "generateFromNote", fileID: "t1", args: []any{"t1", "reading", nil, "home", ""}, failed: "“reading”"},
		{name: "selection by the reading", call: "generateFromSelection", fileID: "t1", args: []any{"t1", "Limites laterais.", "reading", nil, nil, ""}, failed: "“reading”"},
		{name: "second tab by the reading", call: "generateSecondTab", fileID: "r1", args: []any{"r1", "reading", nil, ""}, failed: "“reading”"},
	})
	if asked, _ := seen.Load("Você é o Agente Aula"); asked != "# Conteúdo\n\nLimites laterais." {
		t.Fatalf("asked %q", asked)
	}
	// "Gerar agora" without an instruction (left undefined) keeps the note's own
	noteIn(t, h, anaID, "p1", "Lição p1", `{"id":"p1","name":"Lição p1","status":"pending","made":{"instruction":"foco nos laterais"}}`, "")
	runFallbacks(t, h, ana, chromium, []fallbackCase{{name: "pending, instruction undefined", call: "generatePending", fileID: "p1", args: []any{"p1", nil, undefined}}})
	if asked, _ := seen.Load("Você é o Agente Aula"); !strings.HasSuffix(asked.(string), "foco nos laterais") {
		t.Fatalf("asked %q", asked)
	}
	placed, _ := jobs["place left undefined"]["result"].(string)
	lesson, _ := findRow(h.db, anaID, placed)
	source, _ := findRow(h.db, anaID, "t1")
	if lesson == nil || lesson.FolderID == nil || source.FolderID == nil || *lesson.FolderID != *source.FolderID {
		t.Fatalf("lesson %+v source %+v", lesson, source)
	}
}

func TestATranscriptionTheGoCannotMakeFailsAtOnceSayingWhy(t *testing.T) {
	h := newHarness(t)
	ana, anaID, seen, chromium := fallbackAccount(t, h)
	recordingIn(t, h, anaID, "m0", "")
	recordingIn(t, h, anaID, "m1", "uploading")
	recordingIn(t, h, anaID, "g1", "stored")
	runFallbacks(t, h, ana, chromium, []fallbackCase{
		{name: "media not kept", call: "transcribeNote", fileID: "m0", args: []any{"m0"}, failed: "A mídia desta nota não está mais guardada"},
		{name: "media still going up", call: "transcribeNote", fileID: "m1", args: []any{"m1"}, failed: "ainda está subindo"},
		{name: "a model whose provider has no key here", call: "transcribeNote", fileID: "g1", args: []any{"g1", nil, "gq::whisper-large-v3", "", nil}, failed: "falta a chave de groq no servidor"},
	})
	// the account's Transcrição model is not one the server hears with: the Ata and the Aula that transcribe first say so too
	useDefaults(t, h, `"transcricao":"gq::whisper-large-v3","estudo":"or::texto"`)
	runFallbacks(t, h, ana, chromium, []fallbackCase{
		{name: "ata that transcribes first", call: "generateAta", fileID: "g1", args: []any{"g1", []string{"resumo"}, nil, map[string]any{}, "home", ""}, failed: "falta a chave de groq no servidor"},
		{name: "aula that transcribes first", call: "generateFromNote", fileID: "g1", args: []any{"g1", "lesson", nil, "home", ""}, failed: "falta a chave de groq no servidor"},
	})
	useDefaults(t, h, `"estudo":"or::texto"`)
	runFallbacks(t, h, ana, chromium, []fallbackCase{
		{name: "no Transcrição model", call: "transcribeNote", fileID: "g1", args: []any{"g1"}, failed: "Escolha um modelo de Transcrição"},
	})
	useDefaults(t, h, `"transcricao":"di::openai/whisper-large-v3-turbo","estudo":"or::texto"`)
	h.srv.cfg.AI.Keys = map[string]string{"openrouter": "or"}
	runFallbacks(t, h, ana, chromium, []fallbackCase{
		{name: "no DeepInfra key", call: "transcribeNote", fileID: "g1", args: []any{"g1"}, failed: "falta a chave de deepinfra no servidor"},
	})
	if _, ok := seen.Load("whisper"); ok {
		t.Fatal("something was spent")
	}
}

// every call the app sends to the account has a runner in Go (or its refusal): none is left to the Chromium, even with nothing in it
func TestNoCallOfTheAppIsLeftWithoutARunnerInGo(t *testing.T) {
	h := newHarness(t)
	_, anaID, _, _ := fallbackAccount(t, h)
	recordingIn(t, h, anaID, "g1", "stored")
	noteIn(t, h, anaID, "t1", "Aula de limites", `{"id":"t1","name":"Aula de limites"}`, "Limites laterais.")
	for call := range jobCalls {
		for n, request := range []string{`{"args":[]}`, `{"args":["zz"]}`, `{"args":["t1"]}`, `{"args":["g1"]}`, `{"args":[{"fileId":"t1","artifact":"mapa"}]}`, `nada`} {
			id := call + strconv.Itoa(n)
			if _, err := h.db.Exec(`INSERT INTO jobs (id, user_id, call, kind, title, request, state, attempt, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, 'done', 1, '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z')`, id, anaID, call, call, call, request); err != nil {
				t.Fatal(err)
			}
			if h.srv.goGenerationOf(id, anaID) == nil {
				t.Errorf("%s %s: no runner in Go", call, request)
			}
		}
	}
	if h.srv.goGenerationOf("inexistente", anaID) == nil {
		t.Error("a job that cannot be read has no runner in Go")
	}
}
