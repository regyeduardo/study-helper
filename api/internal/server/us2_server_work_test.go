package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func makeMinimalDocx(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>`+text+`</w:t></w:r></w:p></w:body></w:document>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func setupUS2FakeAI(t *testing.T, h *harness, reply string) {
	t.Helper()
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": reply}}},
			"usage":   map[string]any{"prompt_tokens": 12, "completion_tokens": 8},
		})
	}))
	t.Cleanup(aiSrv.Close)
	h.srv.cfg.AI = AIConfig{
		Keys:    map[string]string{"deepinfra": "sk-test"},
		Origins: map[string]string{"deepinfra": aiSrv.URL},
	}
	uses, _ := json.Marshal(map[string]any{
		"providers": []map[string]any{{"id": "deepinfra", "type": "deepinfra", "name": "DeepInfra"}},
		"models":    []map[string]any{{"uid": "m1", "pid": "deepinfra", "id": "meta-llama/test", "name": "Test"}},
		"defaults": map[string]any{
			"escrita":  "m1",
			"tutor":    "m1",
			"prova":    "m1",
			"artefato": "m1",
		},
	})
	_, _ = h.db.Exec(`INSERT INTO app_settings (key, value) VALUES ('ai_uses', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, string(uses))
}

// Spec 008 (T021, FR-008, FR-009): startNewContent runs end-to-end in Go (text, docx temp upload with immediate cleanup).
func TestUS2StartNewContentDocxAndTempCleanup(t *testing.T) {
	h := newHarness(t)
	h.srv.cfg.PartSize = 1 << 20
	setupUS2FakeAI(t, h, "# Fotossíntese\n\nResumo completo gerado no servidor Go.")
	client, userID := h.account("enabled", true, "ana@test.local")

	docx := makeMinimalDocx(t, "Fotossíntese converte luz solar em energia química.")
	uRes, uBody := h.do(client, call{method: http.MethodPost, path: "/v1/uploads", body: map[string]any{
		"purpose": "temp",
		"media":   "doc1",
		"name":    "biologia.docx",
		"mime":    "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"bytes":   len(docx),
	}})
	if uRes.StatusCode != http.StatusCreated {
		t.Fatalf("upload start = %d %v", uRes.StatusCode, uBody)
	}
	upID := uBody["upload"].(string)
	req, _ := http.NewRequest(http.MethodPut, h.api.URL+"/v1/uploads/"+upID+"/parts/1", bytes.NewReader(docx))
	req.Header.Set("X-Estudo", "1")
	req.Header.Set("Origin", appOrigin)
	pRes, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	pRes.Body.Close()
	cRes, cBody := h.do(client, call{method: http.MethodPost, path: "/v1/uploads/" + upID + "/complete", body: map[string]any{}})
	if cRes.StatusCode != http.StatusOK {
		t.Fatalf("complete = %d %v", cRes.StatusCode, cBody)
	}
	tempKey := cBody["key"].(string)

	// Start startNewContent with storage: "none"
	jRes, jBody := h.do(client, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{
		"call":  "startNewContent",
		"title": "Novo conteúdo · biologia.docx",
		"args": []any{map[string]any{
			"input":    "file",
			"uploadId": upID,
			"fileName": "biologia.docx",
			"mime":     "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
			"storage":  "none",
			"agent":    "explanation",
		}},
	}})
	if jRes.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/jobs startNewContent = %d %v", jRes.StatusCode, jBody)
	}
	done := waitState(t, h, client, jBody["id"].(string), "done")
	resMap, ok := done["result"].(map[string]any)
	if !ok || resMap["fileId"] == "" {
		t.Fatalf("unexpected startNewContent result: %v", done["result"])
	}
	// Temp upload object MUST be deleted immediately after job completion (FR-009)
	if _, _, err := h.blobs.Get(context.Background(), tempKey, nil); err == nil {
		t.Fatalf("expected temp upload %q to be deleted after startNewContent finished", tempKey)
	}
	// Account must have the created note in library_items
	var count int
	_ = h.db.QueryRow(`SELECT COUNT(*) FROM library_items WHERE user_id = ? AND id = ?`, userID, resMap["fileId"]).Scan(&count)
	if count != 1 {
		t.Fatalf("expected created note %v in library_items", resMap["fileId"])
	}
}

// Spec 008 (T022, FR-011): POST /v1/notes/{id}/tutor and /v1/notes/{id}/map-chat work via REST (App note & Local inline note).
func TestUS2TutorAndMapChatREST(t *testing.T) {
	h := newHarness(t)
	setupUS2FakeAI(t, h, "Resposta direta do servidor Go.")
	client, userID := h.account("enabled", true, "bia@test.local")

	// Seed an App note
	noteID, err := h.srv.createNoteInApp(context.Background(), userID, "", "Física", "explanation", "Leis de Newton.", nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Tutor on App note
	tRes, tBody := h.do(client, call{method: http.MethodPost, path: "/v1/notes/" + noteID + "/tutor", body: map[string]any{
		"messages": []map[string]any{{"role": "user", "content": "Explique a primeira lei."}},
	}})
	if tRes.StatusCode != http.StatusOK || !strings.Contains(tBody["reply"].(string), "Resposta direta") {
		t.Fatalf("tutor = %d %v", tRes.StatusCode, tBody)
	}

	// 2. Map-chat on Local inline note (FR-011, FR-027)
	mRes, mBody := h.do(client, call{method: http.MethodPost, path: "/v1/notes/local/map-chat", body: map[string]any{
		"messages":  []map[string]any{{"role": "user", "content": "Resuma o mapa."}},
		"localNote": map[string]any{"name": "Nota Local", "content": "Conteúdo local", "map": "graph TD; A-->B"},
	}})
	if mRes.StatusCode != http.StatusOK || !strings.Contains(mBody["reply"].(string), "Resposta direta") {
		t.Fatalf("map-chat local = %d %v", mRes.StatusCode, mBody)
	}

	// Verify AI usage was counted
	var calls int
	_ = h.db.QueryRow(`SELECT COALESCE(SUM(calls), 0) FROM ai_usage WHERE user_id = ?`, userID).Scan(&calls)
	if calls < 2 {
		t.Fatalf("expected ai_usage calls >= 2, got %d", calls)
	}
}

// Spec 008 (T023, FR-012, FR-014): Auxiliary jobs run in Go and /v1/ai/{provider}/{path...} is closed (410 ai_proxy_closed).
func TestUS2AuxiliaryJobsAndClosedAIProxy(t *testing.T) {
	h := newHarness(t)
	setupUS2FakeAI(t, h, `{"title":"Mapa da Fotossíntese","diagnosis":"Revise ciclo de Calvin","content":"# Explicação das lacunas\n\nDetalhes.","questions":[{"question":"O que é ATP?","options":["A","B"],"answer":0}]}`)
	client, userID := h.account("enabled", true, "carla@test.local")

	noteID, err := h.srv.createNoteInApp(context.Background(), userID, "", "Biologia", "explanation", "Texto sobre fotossíntese e ATP.", nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, callName := range []string{"provisionalTitle", "examDiagnosis", "explainGaps", "readingExam", "acceptCourse", "rejectCourse"} {
		res, body := h.do(client, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{
			"call":   callName,
			"fileId": noteID,
			"title":  callName,
			"args":   []any{map[string]any{"fileId": noteID, "artifactKind": "mapa", "gaps": []string{"ATP"}, "plan": map[string]any{"title": "Curso Bio", "modules": []map[string]any{{"title": "M1", "lessons": []map[string]any{{"title": "Aula 1"}}}}}}},
		}})
		if res.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /v1/jobs %s = %d %v", callName, res.StatusCode, body)
		}
		done := waitState(t, h, client, body["id"].(string), "done")
		if done["result"] == nil {
			t.Fatalf("%s returned nil result", callName)
		}
	}

	// Open AI proxy MUST be closed with 410 ai_proxy_closed (FR-014)
	pRes, pBody := h.do(client, call{
		method: http.MethodPost,
		path:   "/v1/ai/openai/v1/chat/completions",
		body:   map[string]any{"model": "gpt-4o", "messages": []any{}},
	})
	if pRes.StatusCode != http.StatusGone || pBody["error"] != "ai_proxy_closed" {
		t.Fatalf("open proxy status=%d body=%v, want 410 ai_proxy_closed", pRes.StatusCode, pBody)
	}
}
