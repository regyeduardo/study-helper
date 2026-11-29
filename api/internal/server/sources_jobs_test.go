package server

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/sources"
)

// T207: a generation whose material the app reads from the source (a link's page, a YouTube video's legenda or the video itself, a
// PDF kept in the App, a topic) runs in Go, or fails before spending saying why; nothing goes to the Chromium.

const (
	youtubeLink = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
	pageLink    = "https://exemplo.com/artigo"
	lessonJSON  = `{"markdown": {"elements": [{"type": "paragraph", "text": "Aula escrita."}]}}`
)

// sourceAsk is one request to the AI: the instruction and the user turn (a text, or the parts of a video).
type sourceAsk struct {
	path, system, user, key string
	parts                   []map[string]any
	native                  map[string]any
}

// sourceWorld is the AI (OpenRouter and Google Gemini) and the services the sources are read from, all fake.
type sourceWorld struct {
	mu       sync.Mutex
	asks     []sourceAsk
	services []string
	jina     int
}

func (w *sourceWorld) writes() []sourceAsk {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := []sourceAsk{}
	for _, ask := range w.asks {
		if strings.Contains(ask.system, "Você é o Agente") {
			out = append(out, ask)
		}
	}
	return out
}

func (w *sourceWorld) asked() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.services...)
}

func sourcesAccount(t *testing.T, h *harness) (*http.Client, string, *sourceWorld, *bool) {
	t.Helper()
	world := &sourceWorld{jina: http.StatusOK}
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		ask := sourceAsk{path: r.URL.Path, key: r.Header.Get("x-goog-api-key")}
		answer := lessonJSON
		if strings.HasSuffix(r.URL.Path, ":generateContent") {
			_ = json.Unmarshal(raw, &ask.native)
			instruction, _ := ask.native["system_instruction"].(map[string]any)
			parts, _ := instruction["parts"].([]any)
			if len(parts) > 0 {
				ask.system, _ = parts[0].(map[string]any)["text"].(string)
			}
			world.mu.Lock()
			world.asks = append(world.asks, ask)
			world.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]any{{"text": "pensando", "thought": true}, {"text": answer}}}}}, "usageMetadata": map[string]any{"promptTokenCount": 1200, "candidatesTokenCount": 80}})
			return
		}
		var body struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &body)
		for _, m := range body.Messages {
			var text string
			if json.Unmarshal(m.Content, &text) != nil {
				_ = json.Unmarshal(m.Content, &ask.parts)
				continue
			}
			if m.Role == "system" {
				ask.system = text
			} else {
				ask.user = text
			}
		}
		if strings.Contains(ask.system, "Você sugere etiquetas") {
			answer = `{"etiquetas": []}`
		}
		world.mu.Lock()
		world.asks = append(world.asks, ask)
		world.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": answer}}}, "usage": map[string]any{"cost": 0.0001}})
	}))
	t.Cleanup(ai.Close)
	services := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		world.mu.Lock()
		world.services = append(world.services, r.URL.RequestURI())
		status := world.jina
		world.mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/jina/"):
			if status != http.StatusOK {
				w.WriteHeader(status)
				return
			}
			_, _ = w.Write([]byte("Title: Página de Teste\n\nURL Source: " + pageLink + "\n\nMarkdown Content:\n# Olá\n\nTexto da página.\n"))
		case strings.HasPrefix(r.URL.Path, "/yt/"):
			_, _ = w.Write([]byte("Olá pessoal\nHoje vamos ver limites\n"))
		case r.URL.Path == "/oembed":
			_ = json.NewEncoder(w).Encode(map[string]string{"title": "Aula de Física"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(services.Close)
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"openrouter": "or", "gemini": "gm"}, Origins: map[string]string{"openrouter": ai.URL, "gemini": ai.URL}}
	h.srv.cfg.Sources = sources.Config{HTTP: services.Client(), Jina: services.URL + "/jina/", Transcript: services.URL + "/yt/transcript/", OEmbed: services.URL + "/oembed", NoEmbed: services.URL + "/noembed",
		Lookup: func(_ context.Context, host string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}}
	chromium := false
	h.srv.cfg.JobRunner = func(ctx context.Context, start JobStart) error { chromium = true; <-ctx.Done(); return nil }
	uses := `{"providers":[{"id":"or","type":"openrouter"},{"id":"gm","type":"gemini"}],"models":[{"uid":"or::texto","pid":"or","mid":"texto","name":"Texto"},{"uid":"or::gemini","pid":"or","mid":"google/gemini-2.5-flash","name":"Gemini Flash"},{"uid":"gm::gemini","pid":"gm","mid":"gemini-2.5-flash","name":"Gemini do Google"}],"defaults":{"estudo":"or::texto"}}`
	if _, err := h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, uses); err != nil {
		t.Fatal(err)
	}
	client, id := h.account("enabled", true, "ana@exemplo.com")
	return client, id, world, &chromium
}

// itemIn is a note of the App of that type and meta.
func itemIn(t *testing.T, h *harness, userID, id, noteType, name, meta string) {
	t.Helper()
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, created_at, updated_at, rev, seq) VALUES (?, ?, 'file', ?, ?, 'app', 0, ?, '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 1)`, userID, id, noteType, name, meta); err != nil {
		t.Fatal(err)
	}
}

// runJob asks a call of the account and waits for its end.
func runJob(t *testing.T, h *harness, who *http.Client, name string, args []any) map[string]any {
	t.Helper()
	_, body := h.do(who, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": name, "args": args, "fileId": args[0], "title": name}})
	return waitJob(t, h, who, body["id"].(string))
}

func metaOf(t *testing.T, h *harness, userID, id string) (*libraryRow, map[string]any) {
	t.Helper()
	row, err := findRow(h.db, userID, id)
	if err != nil || row == nil {
		t.Fatalf("%s: %v", id, err)
	}
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	return row, meta
}

func childrenOf(t *testing.T, h *harness, userID, parent string) []string {
	t.Helper()
	rows, err := h.db.Query(`SELECT id FROM library_items WHERE user_id = ? AND json_extract(meta, '$.parentFileId') = ? ORDER BY created_at, id`, userID, parent)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		out = append(out, id)
	}
	return out
}

func TestAnAulaOfAYoutubeEntradaIsWrittenInGoFromItsLegenda(t *testing.T) {
	h := newHarness(t)
	ana, anaID, world, chromium := sourcesAccount(t, h)
	itemIn(t, h, anaID, "y1", "video", "Aula de Física", `{"id":"y1","name":"Aula de Física","type":"video","kept":"registro","origin":{"input":"youtube","name":"Aula de Física","url":"`+youtubeLink+`","storage":"none"}}`)
	job := runJob(t, h, ana, "generateFromNote", []any{"y1", "lesson", nil, "home", ""})
	id, _ := job["result"].(string)
	if job["state"] != "done" || *chromium || id == "" {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	writes := world.writes()
	if len(writes) != 1 || writes[0].user != "# Aula de Física\n\nOlá pessoal\nHoje vamos ver limites" {
		t.Fatalf("asked %+v", writes)
	}
	if asked := world.asked(); len(asked) < 1 || asked[0] != "/yt/transcript/dQw4w9WgXcQ.txt?lang=pt" {
		t.Fatalf("services %v", asked)
	}
	row, meta := metaOf(t, h, anaID, id)
	if row.Name != "Aula: Aula de Física" || meta["parentFileId"] != "y1" || meta["status"] != "ready" || h.srv.readPart(context.Background(), anaID, row, "text") != "Aula escrita.\n" {
		t.Fatalf("note %s %v", row.Name, meta)
	}
}

func TestOnlyTheVideoOfAYoutubeEntradaGoesToAGeminiAsItsLink(t *testing.T) {
	h := newHarness(t)
	ana, anaID, world, chromium := sourcesAccount(t, h)
	itemIn(t, h, anaID, "y1", "video", "Aula de Física", `{"id":"y1","name":"Aula de Física","type":"video","origin":{"input":"youtube","name":"Aula de Física","url":"`+youtubeLink+`","storage":"none"}}`)
	video := map[string]any{"type": "video_url", "video_url": map[string]any{"url": youtubeLink}}

	// "Só o vídeo" by OpenRouter: the link as a video_url part, the legenda never read
	job := runJob(t, h, ana, "generateFromNote", []any{"y1", "lesson", "or::gemini", "home", "", "video"})
	if job["state"] != "done" || *chromium {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	writes := world.writes()
	want, _ := json.Marshal([]map[string]any{video, {"type": "text", "text": sources.Assistir()}})
	if got, _ := json.Marshal(writes[0].parts); len(writes) != 1 || string(got) != string(want) {
		t.Fatalf("parts %s", got)
	}
	if len(world.asked()) != 0 {
		t.Fatalf("a service was asked: %v", world.asked())
	}
	_, meta := metaOf(t, h, anaID, job["result"].(string))
	made, _ := meta["made"].(map[string]any)
	generation, _ := meta["generation"].(map[string]any)
	stages, _ := generation["stages"].([]any)
	if made["analyze"] != "video" || made["model"] != "or::gemini" || len(stages) != 1 || stages[0].(map[string]any)["name"] != "Escrever direto da mídia" {
		t.Fatalf("meta %v", meta)
	}

	// "Transcrição + vídeo": the legenda read, then the video and the legenda in the same call
	job = runJob(t, h, ana, "generateFromNote", []any{"y1", "lesson", "or::gemini", "home", "", "ambos"})
	writes = world.writes()
	want, _ = json.Marshal([]map[string]any{video, {"type": "text", "text": sources.AssistirELer()}, {"type": "text", "text": "# Transcrição do vídeo\n\n# Aula de Física\n\nOlá pessoal\nHoje vamos ver limites"}})
	if got, _ := json.Marshal(writes[1].parts); job["state"] != "done" || string(got) != string(want) {
		t.Fatalf("both %v %s", job, got)
	}

	// by Google Gemini: its own API, the link as file_data
	job = runJob(t, h, ana, "generateFromNote", []any{"y1", "lesson", "gm::gemini", "home", "foco em limites", "video"})
	writes = world.writes()
	native := writes[2]
	contents, _ := native.native["contents"].([]any)
	parts, _ := contents[0].(map[string]any)["parts"].([]any)
	if job["state"] != "done" || native.path != "/v1beta/models/gemini-2.5-flash:generateContent" || native.key != "gm" || len(parts) != 3 ||
		parts[0].(map[string]any)["file_data"].(map[string]any)["file_uri"] != youtubeLink || parts[1].(map[string]any)["text"] != sources.Assistir() ||
		parts[2].(map[string]any)["text"] != "## Instrução de quem pediu (siga com prioridade, sem inventar nada)\n\nfoco em limites" {
		t.Fatalf("native %v %+v", job, native)
	}
	row, meta := metaOf(t, h, anaID, job["result"].(string))
	generation, _ = meta["generation"].(map[string]any)
	if h.srv.readPart(context.Background(), anaID, row, "text") != "Aula escrita.\n" || generation["inputTokens"] != float64(1200) || generation["provider"] != "gemini" {
		t.Fatalf("gemini note %v", meta)
	}

	// a model that does not watch YouTube: the job says why before making anything or spending
	before := len(childrenOf(t, h, anaID, "y1"))
	job = runJob(t, h, ana, "generateFromNote", []any{"y1", "lesson", "or::texto", "home", "", "video"})
	if job["state"] != "failed" || *chromium || job["error"] != "A geração não começou. O Texto não assiste vídeo do YouTube: só um Gemini assiste, pelo Google Gemini ou pelo OpenRouter." || len(world.writes()) != 3 || len(childrenOf(t, h, anaID, "y1")) != before {
		t.Fatalf("not watching: %v", job)
	}
}

// pdfWith is a one-page PDF with that line.
func pdfWith(line string) []byte {
	var packed bytes.Buffer
	writer := zlib.NewWriter(&packed)
	_, _ = writer.Write([]byte("BT /F1 12 Tf 72 720 Td (" + line + ") Tj ET"))
	_ = writer.Close()
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", packed.Len(), packed.String()),
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := []int{}
	for i, object := range objects {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return out.Bytes()
}

func TestTheMaterialAnEntradaDoesNotHoldIsReadInGo(t *testing.T) {
	h := newHarness(t)
	ana, anaID, world, chromium := sourcesAccount(t, h)
	itemIn(t, h, anaID, "l1", "link", "Artigo", `{"id":"l1","name":"Artigo","type":"link","origin":{"input":"url","name":"Artigo","url":"`+pageLink+`","storage":"none"}}`)
	itemIn(t, h, anaID, "t1", "topic", "Limites laterais", `{"id":"t1","name":"Limites laterais","type":"topic","origin":{"input":"topic","name":"Limites laterais","storage":"none"}}`)
	itemIn(t, h, anaID, "p1", "pdf", "aula.pdf", `{"id":"p1","name":"aula.pdf","type":"pdf","origin":{"input":"file","name":"aula.pdf","mime":"application/pdf","storage":"drive","storedFileId":"app:p1:m1"}}`)
	file := pdfWith("Limites laterais e continuidade")
	if err := h.blobs.Put(context.Background(), "u/"+anaID+"/m/p1/m1", file, "application/pdf", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`UPDATE library_items SET media = ?, media_bytes = ? WHERE id = 'p1'`, `{"id":"m1","key":"u/`+anaID+`/m/p1/m1","mime":"application/pdf","bytes":`+strconv.Itoa(len(file))+`,"status":"stored"}`, len(file)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ id, asked string }{
		{"l1", "# Página de Teste\n\n# Olá\n\nTexto da página."},
		{"t1", "Limites laterais"},
		{"p1", "# Conteúdo\n\nLimites laterais e continuidade"},
	} {
		job := runJob(t, h, ana, "generateFromNote", []any{c.id, "lesson", nil, "home", ""})
		writes := world.writes()
		if job["state"] != "done" || *chromium || len(writes) == 0 || writes[len(writes)-1].user != c.asked {
			t.Fatalf("%s: %v %+v", c.id, job, writes)
		}
		row, meta := metaOf(t, h, anaID, job["result"].(string))
		if meta["status"] != "ready" || h.srv.readPart(context.Background(), anaID, row, "text") != "Aula escrita.\n" {
			t.Fatalf("%s: %v", c.id, meta)
		}
	}
	if asked := world.asked(); len(asked) != 1 || asked[0] != "/jina/"+pageLink {
		t.Fatalf("services %v", asked)
	}

	// what cannot be read fails saying why, before making the note or spending
	itemIn(t, h, anaID, "e1", "text", "texto colado", `{"id":"e1","name":"texto colado","type":"text","origin":{"input":"text","name":"texto colado","storage":"none"}}`)
	itemIn(t, h, anaID, "a1", "audio", "Reunião", `{"id":"a1","name":"Reunião","type":"audio","origin":{"input":"recording","name":"Reunião.webm","mime":"audio/webm","storage":"none"}}`)
	itemIn(t, h, anaID, "i1", "link", "Intranet", `{"id":"i1","name":"Intranet","type":"link","origin":{"input":"url","name":"Intranet","url":"http://169.254.169.254/latest/meta-data","storage":"none"}}`)
	itemIn(t, h, anaID, "l2", "link", "Bloqueado", `{"id":"l2","name":"Bloqueado","type":"link","origin":{"input":"url","name":"Bloqueado","url":"https://exemplo.com/bloqueado","storage":"none"}}`)
	writes := len(world.writes())
	for _, c := range []struct{ id, reason string }{
		{"e1", "Esta nota não tem texto nem arquivo para a IA ler."},
		{"a1", "Esta nota não tem transcrição, e a mídia não pôde ser transcrita."},
		{"i1", "Esse endereço é de uma rede interna: só dá para ler sites públicos."},
		{"l2", "O site não pôde ser lido (451)."},
	} {
		world.mu.Lock()
		world.jina = http.StatusUnavailableForLegalReasons
		world.mu.Unlock()
		job := runJob(t, h, ana, "generateFromNote", []any{c.id, "lesson", nil, "home", ""})
		if job["state"] != "failed" || *chromium || job["error"] != "A geração não começou. "+c.reason || len(childrenOf(t, h, anaID, c.id)) != 0 {
			t.Fatalf("%s: %v", c.id, job)
		}
	}
	if len(world.writes()) != writes {
		t.Fatal("the AI was asked")
	}
	for _, asked := range world.asked() {
		if strings.Contains(asked, "169.254") {
			t.Fatalf("the internal address went to the reader: %v", asked)
		}
	}
}

func TestAPendingNoteWhoseSourceIsALinkIsReadInGo(t *testing.T) {
	h := newHarness(t)
	ana, anaID, world, chromium := sourcesAccount(t, h)
	itemIn(t, h, anaID, "n1", "class", "Aula: Página de Teste", `{"id":"n1","name":"Aula: Página de Teste","type":"class","status":"pending","origin":{"input":"url","name":"Página de Teste","url":"`+pageLink+`","storage":"none"},"source":{"kind":"link","url":"`+pageLink+`","title":"Página de Teste","at":"2026-11-28T10:00:00.000Z"}}`)
	job := runJob(t, h, ana, "generatePending", []any{"n1", nil, nil})
	writes := world.writes()
	if job["state"] != "done" || *chromium || len(writes) != 1 || writes[0].user != "# Página de Teste\n\n# Olá\n\nTexto da página." {
		t.Fatalf("job %v %+v", job, writes)
	}
	row, meta := metaOf(t, h, anaID, "n1")
	if meta["status"] != "ready" || h.srv.readPart(context.Background(), anaID, row, "text") != "Aula escrita.\n" {
		t.Fatalf("meta %v", meta)
	}

	// a source without its link: why, and the note stays as it was
	itemIn(t, h, anaID, "n2", "class", "Aula sem fonte", `{"id":"n2","name":"Aula sem fonte","type":"class","status":"pending","source":{"kind":"link","at":"2026-11-28T10:00:00.000Z"}}`)
	job = runJob(t, h, ana, "generatePending", []any{"n2", nil, nil})
	if _, meta := metaOf(t, h, anaID, "n2"); job["state"] != "failed" || *chromium || job["error"] != "A geração não começou. Esta nota não guardou de onde veio: não há o que a IA ler." || meta["status"] != "pending" {
		t.Fatalf("no link: %v %v", job, meta)
	}

	// "Gerar as aulas que faltam" with a lesson whose source is a link: all of it in Go
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, name, position, meta, created_at, updated_at, rev, seq) VALUES (?, 'pasta', 'folder', 'Pasta', 0, '{}', '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 1)`, anaID); err != nil {
		t.Fatal(err)
	}
	itemIn(t, h, anaID, "n3", "class", "Aula da pasta", `{"id":"n3","name":"Aula da pasta","type":"class","status":"pending","source":{"kind":"link","url":"`+pageLink+`","at":"2026-11-28T10:00:00.000Z"}}`)
	if _, err := h.db.Exec(`UPDATE library_items SET folder_id = 'pasta' WHERE id = 'n3'`); err != nil {
		t.Fatal(err)
	}
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateRemaining", "args": []any{"pasta", nil, nil}, "title": "Aulas"}})
	if job := waitJob(t, h, ana, body["id"].(string)); job["state"] != "done" || *chromium {
		t.Fatalf("remaining: %v", job)
	}
	if row, _ := metaOf(t, h, anaID, "n3"); h.srv.readPart(context.Background(), anaID, row, "text") != "Aula escrita.\n" {
		t.Fatal("n3 not written")
	}
}

func TestGenerateFromASelectionThatIsALinkRunsInGo(t *testing.T) {
	h := newHarness(t)
	ana, anaID, world, chromium := sourcesAccount(t, h)
	itemIn(t, h, anaID, "s1", "class", "Notas de cálculo", `{"id":"s1","name":"Notas de cálculo","type":"class"}`)

	// a site's link: its page is read and the note keeps the link as its source
	job := runJob(t, h, ana, "generateFromSelection", []any{"s1", "(" + pageLink + ").", "lesson", nil, nil, ""})
	id, _ := job["result"].(string)
	if job["state"] != "done" || *chromium || id == "" {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	row, meta := metaOf(t, h, anaID, id)
	origin, _ := meta["origin"].(map[string]any)
	source, _ := meta["source"].(map[string]any)
	if row.Name != "Aula: Página de Teste" || meta["description"] != "gerado de Notas de cálculo" || meta["parentFileId"] != "s1" || origin["input"] != "url" || origin["url"] != pageLink || origin["name"] != "Página de Teste" ||
		source["kind"] != "link" || source["url"] != pageLink || source["title"] != "Página de Teste" || h.srv.readPart(context.Background(), anaID, row, "text") != "Aula escrita.\n" {
		t.Fatalf("note %s %v", row.Name, meta)
	}
	if writes := world.writes(); writes[0].user != "# Página de Teste\n\n# Olá\n\nTexto da página." {
		t.Fatalf("asked %q", writes[0].user)
	}

	// a YouTube link: an entrada of the video inside the note, and the new note born of it; asked again, the same entrada
	for round := 0; round < 2; round++ {
		job = runJob(t, h, ana, "generateFromSelection", []any{"s1", "https://youtu.be/dQw4w9WgXcQ", "lesson", nil, nil, ""})
		if job["state"] != "done" || *chromium {
			t.Fatalf("youtube %v", job)
		}
	}
	entries := []string{}
	for _, child := range childrenOf(t, h, anaID, "s1") {
		if row, meta := metaOf(t, h, anaID, child); row.NoteType != nil && *row.NoteType == "video" {
			origin, _ := meta["origin"].(map[string]any)
			if row.Name != "Aula de Física" || meta["kept"] != "registro" || meta["description"] != "https://youtu.be/dQw4w9WgXcQ" || origin["input"] != "youtube" || origin["url"] != "https://youtu.be/dQw4w9WgXcQ" {
				t.Fatalf("entrada %s %v", row.Name, meta)
			}
			entries = append(entries, child)
		}
	}
	if len(entries) != 1 {
		t.Fatalf("entradas %v", entries)
	}
	notes := childrenOf(t, h, anaID, entries[0])
	if len(notes) != 2 {
		t.Fatalf("notes of the video %v", notes)
	}
	names := []string{}
	for _, note := range notes {
		row, _ := metaOf(t, h, anaID, note)
		names = append(names, row.Name)
	}
	if !strings.Contains(strings.Join(names, "|"), "Aula: Aula de Física") {
		t.Fatalf("names %v", names)
	}
	if writes := world.writes(); writes[len(writes)-1].user != "# Aula de Física\n\nOlá pessoal\nHoje vamos ver limites" {
		t.Fatalf("asked %q", writes[len(writes)-1].user)
	}
}
