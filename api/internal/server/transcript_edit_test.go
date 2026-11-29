package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestManualTranscriptEditPersistsAndRefusesNonOwner verifies FR-087 on the Go REST API:
// the owner saves an edited transcript part (preserving timestamps), live share reflects it,
// and another account or unauthenticated viewer of the live link cannot overwrite it.
func TestManualTranscriptEditPersistsAndRefusesNonOwner(t *testing.T) {
	h := newHarness(t)
	ana, _ := h.account("enabled", true, "ana@exemplo.com")
	beto, _ := h.account("enabled", true, "beto@exemplo.com")

	putRow(t, h, ana, "n1", row("Reunião", map[string]any{"noteType": "audio"}))
	initial := `{"recording":{"blocks":[{"speaker":"s1","start":252,"end":261,"text":"Falar com Tiago sobre 5 milhões."}],"speakers":[{"id":"s1","name":"Carla","suggested":false}],"marks":[]},"transcript":"Carla [04:12]: Falar com Tiago sobre 5 milhões."}`
	putRes, putOut := h.raw(ana, http.MethodPut, "/v1/library/items/n1/parts/transcript", []byte(initial), map[string]string{"If-None-Match": "*"})
	if putRes.StatusCode != http.StatusOK {
		t.Fatalf("initial putPart: %d %s", putRes.StatusCode, putOut)
	}
	var v1 struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(putOut, &v1)

	// Share live link
	shareRes, shareBody := h.do(ana, call{method: http.MethodPost, path: "/v1/shares", body: map[string]any{"item": "n1", "kind": "entrada"}})
	if shareRes.StatusCode != http.StatusOK && shareRes.StatusCode != http.StatusCreated {
		t.Fatalf("create share: %d %v", shareRes.StatusCode, shareBody)
	}
	shareID, _ := shareBody["id"].(string)

	// Another user or unauthenticated viewer cannot edit the owner's transcript
	edited := `{"recording":{"blocks":[{"speaker":"s1","start":252,"end":261,"text":"Falar com Thiago sobre 2,5 milhões."}],"speakers":[{"id":"s1","name":"Carla","suggested":false}],"marks":[]},"transcript":"Carla [04:12]: Falar com Thiago sobre 2,5 milhões."}`
	denied, _ := h.raw(beto, http.MethodPut, "/v1/library/items/n1/parts/transcript", []byte(edited), map[string]string{
		"Content-Type": "application/json",
		"If-Match":     `"` + v1.Version + `"`,
	})
	if denied.StatusCode != http.StatusNotFound && denied.StatusCode != http.StatusForbidden {
		t.Fatalf("expected non-owner edit refused, got %d", denied.StatusCode)
	}
	anonDenied, _ := h.raw(h.browser(), http.MethodPut, "/v1/library/items/n1/parts/transcript", []byte(edited), map[string]string{
		"Content-Type": "application/json",
		"If-Match":     `"` + v1.Version + `"`,
	})
	if anonDenied.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected unauthenticated edit refused (401), got %d", anonDenied.StatusCode)
	}

	// Owner saves the batch-edited transcript with If-Match
	okRes, okBody := h.raw(ana, http.MethodPut, "/v1/library/items/n1/parts/transcript", []byte(edited), map[string]string{
		"Content-Type": "application/json",
		"If-Match":     `"` + v1.Version + `"`,
	})
	if okRes.StatusCode != http.StatusOK {
		t.Fatalf("owner edit failed: %d %s", okRes.StatusCode, okBody)
	}
	var saved struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(okBody, &saved)

	// Reading back returns the corrected text and preserves timestamps
	gotRes, gotBody := h.raw(ana, http.MethodGet, "/v1/library/items/n1/parts/transcript?version="+saved.Version, nil, nil)
	if gotRes.StatusCode != http.StatusOK {
		t.Fatalf("get edited transcript: %d %s", gotRes.StatusCode, gotBody)
	}
	var parsed struct {
		Recording struct {
			Blocks []struct {
				Start float64 `json:"start"`
				End   float64 `json:"end"`
				Text  string  `json:"text"`
			} `json:"blocks"`
		} `json:"recording"`
		Transcript string `json:"transcript"`
	}
	if err := json.Unmarshal(gotBody, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(parsed.Recording.Blocks) != 1 || parsed.Recording.Blocks[0].Start != 252 || parsed.Recording.Blocks[0].End != 261 {
		t.Fatalf("timestamps not preserved: %+v", parsed.Recording.Blocks)
	}
	if parsed.Recording.Blocks[0].Text != "Falar com Thiago sobre 2,5 milhões." {
		t.Fatalf("unexpected text: %q", parsed.Recording.Blocks[0].Text)
	}

	// Live share immediately reflects the corrected transcript
	pubRes, pubBody := h.raw(h.browser(), http.MethodGet, "/s/"+shareID+".md", nil, nil)
	if pubRes.StatusCode != http.StatusOK || !strings.Contains(string(pubBody), "Falar com Thiago sobre 2,5 milhões.") {
		t.Fatalf("live share did not reflect edited transcript: %d %s", pubRes.StatusCode, pubBody)
	}
}
