package server

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
)

// T207: a map or deck asked of a note that still keeps the old single map and deck (the part `documents`) runs in Go: the old ones
// become artifacts first, as the app migrates them when it opens the note (src/lib/artifacts.ts, migrated and withoutOldFields; the ids
// are the app's own, the FNV-1a of the old map and of the card ids, so another device never doubles them).

func artifactJob(t *testing.T, h *harness, who *http.Client, args map[string]any) map[string]any {
	t.Helper()
	_, body := h.do(who, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateArtifact", "args": []any{args}, "fileId": args["fileId"], "title": "Mapa"}})
	return waitJob(t, h, who, body["id"].(string))
}

func partJSON(t *testing.T, h *harness, userID, fileID, part string) map[string]any {
	t.Helper()
	row, _ := findRow(h.db, userID, fileID)
	var out map[string]any
	if err := json.Unmarshal([]byte(h.srv.readPart(context.Background(), userID, row, part)), &out); err != nil {
		t.Fatalf("%s: %v", part, err)
	}
	return out
}

func TestTheOldMapAndDeckOfANoteBecomeArtifactsInGoAsTheAppMigratesThem(t *testing.T) {
	h := newHarness(t)
	ana, anaID, _, chromium := writerAccount(t, h, map[string]string{
		"Você faz o mapa de uma nota": `{"nome": "Limites", "forma": "arvore", "raiz": {"texto": "Limites", "filhos": [{"texto": "Laterais", "filhos": []}]}}`,
	})
	noteIn(t, h, anaID, "n1", "Aula de limites", `{"id":"n1","name":"Aula de limites","updated":{"at":"2026-11-01T10:00:00.000Z"}}`, "Limites laterais.")
	// written by the Go (an Ata over the note keeps its old map): <, > and & escaped, which the app's JSON.stringify never does
	documents := `{"documents":null,"cards":[{"id":"c1","front":"A","back":"B","box":1,"due":"2026-11-20"},{"id":"c2","front":"C","back":"D","box":2,"due":"2026-11-25"}],` +
		`"mindmap":{"title":"Limites <ε>","children":[{"title":"Laterais & ` + " " + ` é","children":[]}]}}`
	if _, err := h.srv.writePart(context.Background(), anaID, "n1", "documents", []byte(documents)); err != nil {
		t.Fatal(err)
	}
	job := artifactJob(t, h, ana, map[string]any{"fileId": "n1", "artifact": "mapa"})
	if job["state"] != "done" || *chromium {
		t.Fatalf("job %v, chromium %v", job, *chromium)
	}
	made, _ := job["result"].(map[string]any)
	oldMap, oldDeck := "mapa-antigo-1ysb6v9", "cartoes-antigos-1wvszvm"
	row, _ := findRow(h.db, anaID, "n1")
	if row.Parts["documents"] != "" || row.Parts["artifacts/"+oldMap] == "" || row.Parts["artifacts/"+oldDeck] == "" || row.Parts["artifacts/"+made["id"].(string)] == "" {
		t.Fatalf("parts %v", row.Parts)
	}
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	ids, names := []string{}, []string{}
	for _, item := range asListOfMaps(meta["artifacts"]) {
		ids, names = append(ids, item["id"].(string)), append(names, item["name"].(string))
	}
	if !reflect.DeepEqual(ids, []string{oldMap, oldDeck, made["id"].(string)}) || !reflect.DeepEqual(names, []string{"Mapa mental", "Cartões", "Limites"}) {
		t.Fatalf("list %v %v", ids, names)
	}
	if !reflect.DeepEqual(stringsOf(meta["cardDue"]), []string{"2026-11-20", "2026-11-25"}) || meta["hasMindmap"] != true {
		t.Fatalf("meta %v", meta)
	}
	mapa := partJSON(t, h, anaID, "n1", "artifacts/"+oldMap)
	diagram, _ := mapa["diagram"].(map[string]any)
	root, _ := diagram["root"].(map[string]any)
	children, _ := root["children"].([]any)
	child, _ := children[0].(map[string]any)
	if mapa["kind"] != "mapa" || mapa["provisionalName"] != true || mapa["createdAt"] != "2026-11-01T10:00:00.000Z" || mapa["updatedAt"] != "2026-11-01T10:00:00.000Z" ||
		diagram["form"] != "radial" || root["text"] != "Limites <ε>" || root["id"] == "" || child["text"] != "Laterais &   é" || mapa["versions"] == nil || mapa["chat"] == nil {
		t.Fatalf("old map %v", mapa)
	}
	deck := partJSON(t, h, anaID, "n1", "artifacts/"+oldDeck)
	cards, _ := deck["cards"].([]any)
	if deck["kind"] != "cartoes" || deck["name"] != "Cartões" || deck["provisionalName"] != true || len(cards) != 2 || cards[1].(map[string]any)["due"] != "2026-11-25" {
		t.Fatalf("old deck %v", deck)
	}
}

func TestRedoingTheOldMapOfAnAtaReplacesItAndKeepsTheAtasDocument(t *testing.T) {
	h := newHarness(t)
	ana, anaID, _, chromium := writerAccount(t, h, map[string]string{
		"Você faz o mapa de uma nota":                  `{"nome": "Decisões", "forma": "radial", "raiz": {"texto": "Decisões", "filhos": [{"texto": "Sexta", "filhos": []}]}}`,
		"Você faz cartões de memorização (flashcards)": `{"cartoes": [{"frente": "Quando?", "verso": "Sexta."}]}`,
		"Você dá nome a um material":                   `{"nome": "Prazos"}`,
	})
	noteIn(t, h, anaID, "n2", "Ata: Reunião", `{"id":"n2","name":"Ata: Reunião","updated":{"at":"2026-11-02T09:00:00.000Z"}}`, "# Ata\n\nFica para sexta.")
	ata := `{"documents":[{"id":"d1","kind":"ata","markdown":"# Ata"}],"cards":null,"mindmap":{"title":"Ata","children":[]}}`
	if _, err := h.srv.writePart(context.Background(), anaID, "n2", "documents", []byte(ata)); err != nil {
		t.Fatal(err)
	}
	// "Fazer de novo" on the old map, "Substituir este": its place and id; its placeholder name gives way to the AI's
	job := artifactJob(t, h, ana, map[string]any{"fileId": "n2", "artifact": "mapa", "again": "mapa-antigo-vbtyka", "replace": true})
	made, _ := job["result"].(map[string]any)
	if job["state"] != "done" || *chromium || made["id"] != "mapa-antigo-vbtyka" || made["name"] != "Decisões" {
		t.Fatalf("job %v, chromium %v", job, *chromium)
	}
	row, _ := findRow(h.db, anaID, "n2")
	if got := h.srv.readPart(context.Background(), anaID, row, "documents"); got != `{"documents":[{"id":"d1","kind":"ata","markdown":"# Ata"}],"cards":null,"mindmap":null}` {
		t.Fatalf("documents %s", got)
	}
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	if list := asListOfMaps(meta["artifacts"]); len(list) != 1 || list[0]["id"] != "mapa-antigo-vbtyka" || list[0]["name"] != "Decisões" {
		t.Fatalf("list %v", meta["artifacts"])
	}
	// an Ata with no old map nor deck: its document stays as it was, and the deck is made in Go
	before := row.Parts["documents"]
	job = artifactJob(t, h, ana, map[string]any{"fileId": "n2", "artifact": "cartoes"})
	if job["state"] != "done" || *chromium {
		t.Fatalf("deck %v, chromium %v", job, *chromium)
	}
	if row, _ = findRow(h.db, anaID, "n2"); row.Parts["documents"] != before {
		t.Fatal("the Ata's document was written again")
	}
}
