package server

import (
	"bytes"
	"net/http"
	"testing"
)

func TestStartNewContentLinkMeetingAndLessonTypes(t *testing.T) {
	h := newHarness(t)
	h.srv.cfg.PartSize = 1 << 20
	setupUS2FakeAI(t, h, "# Ata da reunião\n\nDecisões tomadas.")
	client, userID := h.account("enabled", true, "carla@test.local")

	// 1. Text with agent "meeting" -> noteType "meeting"
	jRes, jBody := h.do(client, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{
		"call":  "startNewContent",
		"title": "Novo conteúdo",
		"args": []any{map[string]any{
			"agent": "meeting",
			"name":  "Alinhamento semanal",
			"input": map[string]any{"kind": "text", "text": "Decidimos lançar o módulo na sexta-feira."},
		}},
	}})
	if jRes.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/jobs meeting text = %d %v", jRes.StatusCode, jBody)
	}
	done := waitState(t, h, client, jBody["id"].(string), "done")
	resMap, ok := done["result"].(map[string]any)
	if !ok || resMap["noteType"] != "meeting" || resMap["fileId"] == "" {
		t.Fatalf("expected meeting noteType, got %v", done["result"])
	}
	var noteType string
	if err := h.db.QueryRow(`SELECT note_type FROM library_items WHERE user_id = ? AND id = ?`, userID, resMap["fileId"]).Scan(&noteType); err != nil || noteType != "meeting" {
		t.Fatalf("db note_type = %q err=%v, want meeting", noteType, err)
	}

	// 2. Text with agent "lesson" -> noteType "class"
	lRes, lBody := h.do(client, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{
		"call":  "startNewContent",
		"title": "Novo conteúdo",
		"args": []any{map[string]any{
			"agent": "lesson",
			"name":  "Aula de redes",
			"input": map[string]any{"kind": "text", "text": "TCP garante entrega ordenada de pacotes."},
		}},
	}})
	if lRes.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/jobs lesson text = %d %v", lRes.StatusCode, lBody)
	}
	lDone := waitState(t, h, client, lBody["id"].(string), "done")
	lMap, ok := lDone["result"].(map[string]any)
	if !ok || lMap["noteType"] != "class" {
		t.Fatalf("expected class noteType, got %v", lDone["result"])
	}

	// 3. Temp upload with text/markdown MIME is accepted and cleaned up after startNewContent
	md := []byte("# Pauta\n\nDefinir escopo do trimestre.")
	uRes, uBody := h.do(client, call{method: http.MethodPost, path: "/v1/uploads", body: map[string]any{
		"purpose": "temp",
		"media":   "md1",
		"name":    "pauta.md",
		"mime":    "text/markdown",
		"bytes":   len(md),
	}})
	if uRes.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/uploads markdown = %d %v", uRes.StatusCode, uBody)
	}
	upID := uBody["upload"].(string)
	req, _ := http.NewRequest(http.MethodPut, h.api.URL+"/v1/uploads/"+upID+"/parts/1", bytes.NewReader(md))
	req.Header.Set("X-Estudo", "1")
	req.Header.Set("Origin", appOrigin)
	pRes, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	pRes.Body.Close()
	cRes, cBody := h.do(client, call{method: http.MethodPost, path: "/v1/uploads/" + upID + "/complete", body: map[string]any{}})
	if cRes.StatusCode != http.StatusOK {
		t.Fatalf("complete markdown = %d %v", cRes.StatusCode, cBody)
	}
	fRes, fBody := h.do(client, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{
		"call":  "startNewContent",
		"title": "Novo conteúdo",
		"args": []any{map[string]any{
			"agent":    "meeting",
			"input":    map[string]any{"kind": "file"},
			"uploadId": upID,
			"fileName": "pauta.md",
			"mime":     "text/markdown",
			"storage":  "drive",
		}},
	}})
	if fRes.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/jobs md file = %d %v", fRes.StatusCode, fBody)
	}
	fDone := waitState(t, h, client, fBody["id"].(string), "done")
	fMap, ok := fDone["result"].(map[string]any)
	if !ok || fMap["noteType"] != "meeting" || fMap["fileId"] == "" {
		t.Fatalf("expected meeting note from markdown, got %v", fDone["result"])
	}

	// 4. Input kind "link" is recognized (not rejected as unknown input type)
	linkRes, linkBody := h.do(client, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{
		"call":  "startNewContent",
		"title": "Novo conteúdo",
		"args": []any{map[string]any{
			"agent": "meeting",
			"input": map[string]any{"kind": "link", "url": ""},
		}},
	}})
	if linkRes.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/jobs link = %d %v", linkRes.StatusCode, linkBody)
	}
	linkDone := waitState(t, h, client, linkBody["id"].(string), "failed")
	if got, _ := linkDone["error"].(string); got != "Informe um link para gerar o conteúdo." {
		t.Fatalf("expected link validation error (not unknown input), got %q", got)
	}
}
