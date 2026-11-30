package generate

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// chunkOverlap is how much of the end of a piece the next one repeats (src/lib/generation/minutes.ts, CHUNK_OVERLAP).
const chunkOverlap = 800

// InstructionHead marks the "Instrução extra para a IA" at the end of what the model reads (src/lib/generation/instruction.ts).
const InstructionHead = "## Instrução de quem pediu (siga com prioridade, sem inventar nada)"

// Chunks splits long text along natural boundaries (headings, turns, paragraphs, code/tables intact).
func Chunks(text string) []string {
	return SplitNatural(text, DefaultSplitOptions())
}

// WithInstruction is the request with the instruction of whoever asked below it; an empty one leaves it as it was.
func WithInstruction(content, instruction string) string {
	said := strings.TrimSpace(instruction)
	if said == "" {
		return content
	}
	return content + "\n\n" + InstructionHead + "\n\n" + said
}

// NewID is an id as the app makes them (src/lib/ids.ts, newId: a UUID v4).
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type streamSnapshotKey struct{}

// StreamSnapshotFn receives progressive markdown snapshots during generation (Spec 010 US1).
type StreamSnapshotFn func(phase, markdown string, doneParts, totalParts int)

// WithStreamSnapshot attaches a progressive snapshot callback to ctx for generators like Minutes.
func WithStreamSnapshot(ctx context.Context, fn StreamSnapshotFn) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, streamSnapshotKey{}, fn)
}

func emitStreamSnapshot(ctx context.Context, phase, markdown string, doneParts, totalParts int) {
	if fn, ok := ctx.Value(streamSnapshotKey{}).(StreamSnapshotFn); ok && fn != nil && strings.TrimSpace(markdown) != "" {
		fn(phase, markdown, doneParts, totalParts)
	}
}

func cancelled(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil
}

const namePrompt = `Você dá nome a um material de estudo feito a partir de uma nota, em português do Brasil: um mapa mental, um baralho de cartões de memorização ou uma conversa com o tutor. Você recebe o tipo e o conteúdo do material e, às vezes, a instrução de quem pediu. Responda só com JSON no formato {"nome": "..."}. O nome diz do que trata ESTE material, com 2 a 6 palavras, sem aspas e sem ponto final, sem repetir o tipo (nada de "Mapa mental de…" ou "Cartões sobre…"). Se houver instrução, o nome mostra o foco dela. Use os nomes de conceitos, matérias, projetos e pessoas que aparecem no conteúdo. Se o conteúdo não tiver assunto claro, devolva {"nome": ""}.`

var kindLabels = map[string]string{"mapa": "mapa mental", "cartoes": "cartões de memorização", "tutor": "conversa com o tutor"}

// NameArtifact is a short, specific name for an artifact from its own content (src/lib/generation/artifact-name.ts); "" when the AI
// fails or has none. Uses 512 tokens + minimal reasoning + low temperature so reasoning models never return empty.
func NameArtifact(ctx context.Context, chat Chat, content, kind, instruction string) (string, error) {
	opening := Chunks(strings.TrimSpace(content))[0]
	if opening == "" {
		return "", nil
	}
	callCtx := WithCallProfile(ctx, CallProfile{
		Stage:           "artifact_name",
		Temperature:     floatPtr(0.15),
		ReasoningEffort: "none",
		JSONMode:        true,
	})
	answer, err := chat(callCtx, WithInstruction("Tipo: "+kindLabels[kind]+"\n\nConteúdo:\n"+opening, instruction), namePrompt, 512)
	if err != nil {
		if cancelled(ctx, err) {
			return "", err
		}
		return "", nil
	}
	return transcribe.CleanTitle(ExtractJSON(answer)["nome"]), nil
}
