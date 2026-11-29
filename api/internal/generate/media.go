package generate

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// T207: the generation straight from the media (src/lib/generation/from-media.ts): the light audio of a recording goes to the writer in
// ONE call, with what to do with it. The texts come from from-media.ts through media_prompts.json (scripts/media-prompts-go.ts; checked by
// src/test/generation/prompts-go.test.ts).

//go:embed media_prompts.json
var mediaRaw []byte

var mediaPrompts = func() (out struct {
	Prompts       map[string]string `json:"prompts"`
	MaxAudioBytes int64             `json:"maxAudioBytes"`
}) {
	if err := json.Unmarshal(mediaRaw, &out); err != nil {
		panic(fmt.Sprintf("media_prompts.json: %v", err))
	}
	return out
}()

// MaxAudioBytes is the largest light audio sent to a writer (MAX_AUDIO_BYTES: Google AI Studio takes ~20 MB a request and NVIDIA ~25 MB;
// base64 grows the audio by a third).
var MaxAudioBytes = mediaPrompts.MaxAudioBytes

// MediaText is a text of the generation from the media ("OUVIR", "OUVIR_E_LER", "TAREFAS", "PARTES"); it panics on a name that does
// not exist.
func MediaText(name string) string {
	text, ok := mediaPrompts.Prompts[name]
	if !ok {
		panic("media: no text " + name)
	}
	return text
}

// AtaFromMediaPrompt is the instruction of the Ata from the audio (ataPrompt): the chosen model's skeleton, or the checked parts in order,
// each under its "## " title; the instruction of who asked at the end.
func AtaFromMediaPrompt(model string, parts []string, instruction string) string {
	if model != "" {
		_, prompt, _ := AtaModel(model)
		return WithInstruction(prompt, instruction)
	}
	asked := []string{}
	for _, part := range ChosenParts(parts) {
		what := MediaText("TAREFAS")
		if part != "tarefas" {
			what = AtaPrompt(partNames[part])
		}
		asked = append(asked, "## "+PartLabel[part]+"\n"+what)
	}
	return WithInstruction(AtaPrompt("BASE")+"\n\n"+MediaText("PARTES")+"\n\n"+strings.Join(asked, "\n\n"), instruction)
}

var printSlot = regexp.MustCompile(`(?m)^[ \t]*\{\{[^}]*\}\}[ \t]*$`)

// AtaFromMediaDocument is the answer as the Ata keeps it (ataDocument): no thinking or fences; no print slots (no frames here); the
// minutes of the parts become links that play the media. A model's Ata as the models write it.
func AtaFromMediaDocument(raw, model string) string {
	if model != "" {
		return modelDocument(raw)
	}
	text := thinking.ReplaceAllString(raw, "")
	text = modelFence.ReplaceAllString(text, "")
	text = printSlot.ReplaceAllString(text, "")
	text = strings.TrimSpace(threeLines.ReplaceAllString(text, "\n\n"))
	return LinkMoments(text) + "\n"
}
