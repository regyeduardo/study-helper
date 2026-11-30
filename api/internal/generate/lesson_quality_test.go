package generate

import (
	"context"
	"strings"
	"testing"
)

func TestValidateLessonMarkdownCatchesStructuralDefects(t *testing.T) {
	badCode := "# Aula\n\n```python\nprint(1)\n"
	if issues := ValidateLessonMarkdown(badCode, ""); len(issues) == 0 {
		t.Fatalf("expected unclosed code fence to be flagged")
	}

	badMath := "# Aula\n\n$$\nx^2 + y^2 = 1\n"
	if issues := ValidateLessonMarkdown(badMath, ""); len(issues) == 0 {
		t.Fatalf("expected unbalanced $$ math block to be flagged")
	}

	badMarker := "# Aula\n\n<!-- diagram:0 kind=\"flowchart\" hint=\"x\" -->\n"
	if issues := ValidateLessonMarkdown(badMarker, ""); len(issues) == 0 {
		t.Fatalf("expected unresolved diagram marker to be flagged")
	}

	good := "# Aula de Limites\n\n```python\ndef f(x): return x + 1\n```\n\n$$\n\\lim_{x \\to 0} x = 0\n$$\n"
	if issues := ValidateLessonMarkdown(good, "limite f(x) = x + 1"); len(issues) != 0 {
		t.Fatalf("expected clean markdown to pass, got issues: %v", issues)
	}
}

func TestExplainGapsIncludesRichQuestionAndSourceContext(t *testing.T) {
	var capturedUser, capturedSystem string
	fakeAsk := func(_ context.Context, user, system string, _ int) (string, error) {
		capturedUser = user
		capturedSystem = system
		return "# Explicação das lacunas\n\nTexto detalhado.", nil
	}
	_, err := ExplainGapsDetailed(context.Background(), fakeAsk, "Texto fonte: alíquota efetiva é 12,5% no regime X.", []string{"Cálculo de alíquota"}, []GapQuestionDetail{
		{Question: "Qual a alíquota do regime X?", Chosen: "10%", Correct: "12,5%", Explanation: "Regime X aplica 12,5%"},
	})
	if err != nil {
		t.Fatalf("ExplainGapsDetailed: %v", err)
	}
	if !strings.Contains(capturedUser, "12,5%") || !strings.Contains(capturedUser, "Qual a alíquota") || !strings.Contains(capturedUser, "10%") {
		t.Fatalf("expected wrong question, chosen answer, correct key and source in prompt, got:\n%s", capturedUser)
	}
	if !strings.Contains(strings.ToLower(capturedSystem), "lacuna") {
		t.Fatalf("unexpected system prompt: %s", capturedSystem)
	}
}
