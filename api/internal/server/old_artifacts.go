package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/regyeduardo/study-helper/api/internal/generate"
)

// T207: the old single map and deck of a note (the part `documents`: {documents, cards, mindmap}) become artifacts in Go before a new map
// or deck is made, as the app does when it opens the note (src/stores/library.ts, migrate; src/lib/artifacts.ts, artifactsOf, migrated
// and withoutOldFields): the list is saved with the old fields still there, and only then are they cleared. The names stay the
// placeholders ("Mapa mental", "Cartões"); the app names them when the note is opened, as it does with any provisional name.

// given is a field of the part as the app reads it: nil when absent or null.
func given(raw json.RawMessage) json.RawMessage {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && string(trimmed) != "null" {
		return trimmed
	}
	return nil
}

// hashOf is the app's FNV-1a over the UTF-16 code units of the text, in base 36: the same old map or deck gets the same id everywhere.
func hashOf(text string) string {
	hash := uint32(0x811c9dc5)
	for _, unit := range utf16.Encode([]rune(text)) {
		hash = (hash ^ uint32(unit)) * 0x01000193
	}
	return strconv.FormatUint(uint64(hash), 36)
}

// jsQuote is a string as JavaScript's JSON.stringify writes it (only ", \ and the control characters escaped; never <, > nor &).
func jsQuote(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range text {
		switch r {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&out, `\u%04x`, r)
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}

// jsNumber is a number as JavaScript writes it.
func jsNumber(number json.Number) string {
	value, err := strconv.ParseFloat(string(number), 64)
	if err != nil {
		return string(number)
	}
	if value == 0 {
		return "0"
	}
	if abs := math.Abs(value); abs >= 1e21 || abs < 1e-6 {
		text := strconv.FormatFloat(value, 'e', -1, 64)
		mantissa, exponent, _ := strings.Cut(text, "e")
		sign := exponent[:1]
		digits := strings.TrimLeft(exponent[1:], "0")
		return mantissa + "e" + sign + digits
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// jsStringify is JSON.stringify(JSON.parse(raw)): the same keys in the same order, written as JavaScript writes them (a part written by
// the Go has <, > and & escaped, which would change the id).
func jsStringify(raw []byte) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var out strings.Builder
	var value func() error
	value = func() error {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		switch v := token.(type) {
		case json.Delim:
			closing := byte('}')
			if v == '[' {
				closing = ']'
			}
			out.WriteByte(byte(v))
			for first := true; decoder.More(); first = false {
				if !first {
					out.WriteByte(',')
				}
				if v == '{' {
					key, err := decoder.Token()
					if err != nil {
						return err
					}
					out.WriteString(jsQuote(fmt.Sprint(key)) + ":")
				}
				if err := value(); err != nil {
					return err
				}
			}
			if _, err := decoder.Token(); err != nil {
				return err
			}
			out.WriteByte(closing)
		case string:
			out.WriteString(jsQuote(v))
		case json.Number:
			out.WriteString(jsNumber(v))
		case bool:
			out.WriteString(strconv.FormatBool(v))
		default:
			out.WriteString("null")
		}
		return nil
	}
	err := value()
	return out.String(), err
}

// oldNode is a node of the old single map (MindNode).
type oldNode struct {
	Title    any       `json:"title"`
	Children []oldNode `json:"children"`
}

// mapFromOld is the old map as a diagram (src/lib/generation/mindmap.ts, mapFromOld): radial, a new id for each node.
func mapFromOld(old oldNode) generate.MapDiagram {
	var node func(item oldNode) *generate.MapNode
	node = func(item oldNode) *generate.MapNode {
		text, _ := item.Title.(string)
		out := &generate.MapNode{ID: generate.NewID(), Text: text, Children: []*generate.MapNode{}}
		for _, child := range item.Children {
			out.Children = append(out.Children, node(child))
		}
		return out
	}
	return generate.MapDiagram{Form: "radial", Root: node(old)}
}

// oldArtifacts are the old map and deck as artifacts (oldArtifacts in artifacts.ts), with their ids.
func oldArtifacts(mindmap, cards json.RawMessage, at any) []map[string]any {
	kept := func(item map[string]any) map[string]any {
		item["provisionalName"] = true
		if at != nil {
			item["createdAt"], item["updatedAt"] = at, at
		}
		return item
	}
	out := []map[string]any{}
	if mindmap != nil {
		var old oldNode
		if text, err := jsStringify(mindmap); err == nil && json.Unmarshal(mindmap, &old) == nil {
			out = append(out, kept(map[string]any{"id": "mapa-antigo-" + hashOf(text), "kind": "mapa", "name": "Mapa mental", "diagram": mapFromOld(old), "versions": []any{}, "chat": []any{}}))
		}
	}
	var deck []json.RawMessage
	if cards != nil && json.Unmarshal(cards, &deck) == nil && len(deck) > 0 {
		ids := make([]string, len(deck))
		for i, raw := range deck {
			var card struct {
				ID any `json:"id"`
			}
			_ = json.Unmarshal(raw, &card)
			switch id := card.ID.(type) {
			case string:
				ids[i] = id
			case float64:
				ids[i] = jsNumber(json.Number(strconv.FormatFloat(id, 'g', -1, 64)))
			case nil:
			default:
				ids[i] = fmt.Sprint(id)
			}
		}
		out = append(out, kept(map[string]any{"id": "cartoes-antigos-" + hashOf(strings.Join(ids, ",")), "kind": "cartoes", "name": "Cartões", "cards": deck}))
	}
	return out
}

// summaryOf is what the note's meta keeps of an artifact (summaryOf in artifacts.ts).
func summaryOf(artifact map[string]any) map[string]any {
	out := map[string]any{"id": artifact["id"], "kind": artifact["kind"], "name": artifact["name"], "updatedAt": artifact["updatedAt"]}
	if artifact["kind"] == "tutor" && artifact["scope"] != nil {
		out["scope"] = artifact["scope"]
	}
	return out
}

// migrateOldArtifacts moves the old map and deck of a note into its artifacts and then clears them from the part `documents` (an Ata's
// own document stays). Nothing to move, nothing written.
func (srv *Server) migrateOldArtifacts(ctx context.Context, userID, fileID string) error {
	row, err := findRow(srv.db, userID, fileID)
	if err != nil || row == nil || row.RemovedAt != nil || row.Parts["documents"] == "" {
		return nil
	}
	var kept map[string]json.RawMessage
	if json.Unmarshal([]byte(srv.readPart(ctx, userID, row, "documents")), &kept) != nil {
		return nil
	}
	documents, cards, mindmap := given(kept["documents"]), given(kept["cards"]), given(kept["mindmap"])
	if cards == nil && mindmap == nil {
		return nil
	}
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	updated, _ := meta["updated"].(map[string]any)
	// the list as the app reads it: the parts `artifacts/<id>`, in the order the map gives them (by name)
	saved := []string{}
	for part := range row.Parts {
		if strings.HasPrefix(part, "artifacts/") {
			saved = append(saved, part)
		}
	}
	sort.Strings(saved)
	list := []map[string]any{}
	have := map[string]bool{}
	for _, part := range saved {
		var artifact map[string]any
		if json.Unmarshal([]byte(srv.readPart(ctx, userID, row, part)), &artifact) == nil && artifact != nil {
			list = append(list, artifact)
			have[fmt.Sprint(artifact["id"])] = true
		}
	}
	fresh := []map[string]any{}
	for _, artifact := range oldArtifacts(mindmap, cards, updated["at"]) {
		if !have[artifact["id"].(string)] {
			fresh = append(fresh, artifact)
		}
	}
	// first step: the list saved with the old fields still there, when it grew (or the note had none)
	if len(fresh) > 0 || len(saved) == 0 {
		for _, artifact := range fresh {
			body, _ := json.Marshal(artifact)
			if _, err := srv.writePart(ctx, userID, fileID, "artifacts/"+artifact["id"].(string), body); err != nil {
				return err
			}
		}
		list = append(list, fresh...)
		summaries, due, mindmaps := []any{}, []string{}, false
		for _, artifact := range list {
			summaries = append(summaries, summaryOf(artifact))
			switch artifact["kind"] {
			case "mapa":
				mindmaps = true
			case "cartoes":
				raw, _ := json.Marshal(artifact["cards"])
				var deck []generate.Card
				if json.Unmarshal(raw, &deck) == nil {
					for _, card := range deck {
						due = append(due, card.Due)
					}
				}
			}
		}
		if err := srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
			meta["artifacts"], meta["cardDue"], meta["hasMindmap"] = summaries, due, mindmaps
			return row.Name, true
		}); err != nil {
			return err
		}
	}
	// second step: the old fields go, their artifacts being in the list now; an Ata's document stays where it was
	if documents != nil {
		body := append(append([]byte(`{"documents":`), documents...), []byte(`,"cards":null,"mindmap":null}`)...)
		_, err := srv.writePart(ctx, userID, fileID, "documents", body)
		return err
	}
	return srv.dropPart(ctx, userID, fileID, "documents")
}

// dropPart removes a part of a note, over whatever version it is at.
func (srv *Server) dropPart(ctx context.Context, userID, id, part string) error {
	for round := 0; round < 4; round++ {
		row, err := findRow(srv.db, userID, id)
		if err != nil || row == nil || row.RemovedAt != nil {
			return errors.New("a nota não está mais lá")
		}
		base := row.Parts[part]
		if base == "" {
			return nil
		}
		seq, err := srv.swapPart(userID, id, part, base, "", -srv.sizeOf(ctx, partKey(userID, id, part, base)))
		if errors.Is(err, errStale) {
			continue
		}
		if err != nil {
			return err
		}
		srv.notifyMap(userID, seq)
		srv.notifySpace(userID)
		return nil
	}
	return errors.New("a nota mudou ao mesmo tempo; tente de novo")
}

// runArtifactOfOld: generateArtifact of a note that may keep the old map and deck: they become artifacts first ("Fazer de novo" of the
// old map then finds it, as in the app), then the new one is made.
func (srv *Server) runArtifactOfOld(ctx context.Context, start JobStart, userID string, asked artifactRequest) error {
	if err := srv.migrateOldArtifacts(ctx, userID, asked.FileID); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return srv.jobFailed(start, userID, artifactWords[asked.Artifact].failed+" O mapa e os cartões antigos da nota não passaram para a lista: "+err.Error())
	}
	return srv.runArtifact(ctx, start, userID, asked)
}
