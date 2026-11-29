package generate

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSplitNatural(t *testing.T) {
	t.Run("medium note under target stays single chunk", func(t *testing.T) {
		text := strings.Repeat("Parágrafo de estudo sobre sistemas distribuídos com acentuação.\n\n", 200)
		// ~13k runes < 20k target
		parts := SplitNatural(text, DefaultSplitOptions())
		if len(parts) != 1 {
			t.Fatalf("expected 1 chunk for ~13k rune note, got %d", len(parts))
		}
	})

	t.Run("splits at markdown heading boundary and preserves valid UTF-8", func(t *testing.T) {
		sec1 := "## Seção 1 — Introdução\n\n" + strings.Repeat("Texto com áéíóú çãõ em português. ", 350) + "\n\n"
		sec2 := "## Seção 2 — Arquitetura\n\n" + strings.Repeat("Mais conteúdo técnico detalhado. ", 350) + "\n\n"
		sec3 := "## Seção 3 — Conclusão\n\n" + strings.Repeat("Fechamento final da aula completa. ", 350)
		full := sec1 + sec2 + sec3

		opts := SplitOptions{TargetRunes: 12000, MaxRunes: 16000, OverlapRunes: 300}
		parts := SplitNatural(full, opts)
		if len(parts) < 2 {
			t.Fatalf("expected >= 2 parts, got %d", len(parts))
		}
		for i, p := range parts {
			if !utf8.ValidString(p) {
				t.Fatalf("part %d has invalid UTF-8", i)
			}
			if len([]rune(p)) > opts.MaxRunes+opts.OverlapRunes+200 {
				t.Fatalf("part %d too large: %d runes", i, len([]rune(p)))
			}
		}
		if !strings.Contains(parts[len(parts)-1], "Seção 3 — Conclusão") {
			t.Fatalf("expected last part to contain final section")
		}
	})

	t.Run("does not split inside fenced code block or markdown table", func(t *testing.T) {
		prefix := strings.Repeat("Linha normal de contexto.\n", 300) // ~7800 runes
		codeBlock := "```go\n" + strings.Repeat("func example() { fmt.Println(\"ok\") }\n", 80) + "```\n\n"
		table := "| Coluna A | Coluna B |\n| --- | --- |\n" + strings.Repeat("| valor1 | valor2 |\n", 80) + "\n"
		suffix := "## Próxima Seção\n\n" + strings.Repeat("Explicação posterior.\n", 300)

		opts := SplitOptions{TargetRunes: 9000, MaxRunes: 14000, OverlapRunes: 200}
		parts := SplitNatural(prefix+codeBlock+table+suffix, opts)
		if len(parts) < 2 {
			t.Fatalf("expected >= 2 parts, got %d", len(parts))
		}
		for i, p := range parts {
			if strings.Count(p, "```")%2 != 0 {
				t.Fatalf("part %d split inside fenced code block! fences=%d", i, strings.Count(p, "```"))
			}
		}
	})

	t.Run("splits on speaker turn boundaries for transcripts", func(t *testing.T) {
		var b strings.Builder
		for i := 0; i < 300; i++ {
			b.WriteString("[12:34] Ana: Discutimos a entrega do trimestre e revisamos os riscos principais.\n")
		}
		opts := SplitOptions{TargetRunes: 8000, MaxRunes: 10000, OverlapRunes: 300}
		parts := SplitNatural(b.String(), opts)
		if len(parts) < 2 {
			t.Fatalf("expected >= 2 transcript parts, got %d", len(parts))
		}
		// Part 1 should end cleanly at a newline / turn boundary, not mid-word
		if !strings.HasSuffix(strings.TrimRight(parts[0], " "), ".") && !strings.HasSuffix(parts[0], "\n") {
			tail := parts[0]
			if len(tail) > 60 {
				tail = tail[len(tail)-60:]
			}
			t.Fatalf("expected clean boundary at end of part 0, got tail: %q", tail)
		}
	})
}
