package generate

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/prompts"
)

// Spec 009 (FR-007, FR-009): tags use 512 tokens, minimal reasoning, low temp, and balanced head+mid+tail sampling.
func TestTheTagsAreSuggestedWithSpec009Safeguards(t *testing.T) {
	var asked, system string
	var tokens int
	var gotProfile CallProfile
	chat := func(ctx context.Context, user, instruction string, maxTokens int) (string, error) {
		asked, system, tokens = user, instruction, maxTokens
		gotProfile, _ = CallProfileFromContext(ctx)
		return "```json\n{\"etiquetas\": [\"#Limites\", \"continuidade de funções\", \"limites\", 3, \"a\", \"b\", \"c\"]}\n```", nil
	}
	tags, err := Tags(context.Background(), chat, "  Aula de limites  ", []string{"cálculo", "provas"})
	if err != nil || !reflect.DeepEqual(tags, []string{"limites", "continuidade-de-funções", "a", "b"}) {
		t.Fatalf("%v %v", tags, err)
	}
	if asked != "Etiquetas que a pessoa já usa: cálculo, provas\n\nAula de limites" || system != prompts.Text("TAGS_PROMPT") || tokens != 512 {
		t.Fatalf("%q %d", asked, tokens)
	}
	if gotProfile.ReasoningEffort != "none" || gotProfile.Temperature == nil || *gotProfile.Temperature > 0.2 {
		t.Fatalf("expected reasoning=none and low temperature, got %+v", gotProfile)
	}
	// nothing to read, or the AI down: no tags, and the note goes on
	if tags, _ := Tags(context.Background(), chat, "   ", nil); tags != nil {
		t.Fatalf("%v", tags)
	}
	down := func(context.Context, string, string, int) (string, error) { return "", errors.New("fora do ar") }
	if tags, err := Tags(context.Background(), down, "texto", nil); tags != nil || err != nil {
		t.Fatalf("%v %v", tags, err)
	}
	if _, err := Tags(context.Background(), func(context.Context, string, string, int) (string, error) { return "", context.Canceled }, "texto", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}

	// Long note sampling preserves head, middle, and tail
	longDoc := "INICIO_UNICO " + strings.Repeat("a", 8000) + " MEIO_UNICO " + strings.Repeat("b", 8000) + " FIM_UNICO"
	var sampled string
	_, _ = Tags(context.Background(), func(_ context.Context, user, _ string, _ int) (string, error) { sampled = user; return "{}", nil }, longDoc, nil)
	if !strings.Contains(sampled, "INICIO_UNICO") || !strings.Contains(sampled, "MEIO_UNICO") || !strings.Contains(sampled, "FIM_UNICO") {
		t.Fatalf("expected head+middle+tail sampling in long tags input")
	}
}
