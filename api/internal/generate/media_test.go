package generate

import (
	"strings"
	"testing"
)

// T207: the Ata straight from the media (src/lib/generation/from-media.ts, ataPrompt and ataDocument): the instructions are the app's,
// from media_prompts.json and ata_prompts.json, never retyped.

func TestTheAtaFromTheMediaAsksTheCheckedPartsInTheAppsOrder(t *testing.T) {
	got := AtaFromMediaPrompt("", []string{"perguntas", "tarefas", "resumo"}, " foco ")
	want := AtaPrompt("BASE") + "\n\n" + MediaText("PARTES") + "\n\n" +
		"## Resumo\n" + AtaPrompt("RESUMO") + "\n\n" +
		"## Levantamento de tarefas\n" + MediaText("TAREFAS") + "\n\n" +
		"## Perguntas em aberto\n" + AtaPrompt("PERGUNTAS") +
		"\n\n" + InstructionHead + "\n\nfoco"
	if got != want {
		t.Fatalf("prompt\n%q\nwant\n%q", got, want)
	}
	// the length the app's ataPrompt gives for the same parts and instruction (7745 letters, measured with vite-node)
	if n := len([]rune(got)); n != 7745 {
		t.Fatalf("letters %d", n)
	}
	_, fathom, _ := AtaModel("fathom")
	if got := AtaFromMediaPrompt("fathom", nil, ""); got != fathom {
		t.Fatalf("model prompt %q", got)
	}
	if got := AtaFromMediaPrompt("fathom", nil, "x"); got != fathom+"\n\n"+InstructionHead+"\n\nx" {
		t.Fatalf("model prompt with instruction %q", got)
	}
}

func TestTheAtaFromTheMediaKeepsNoThinkingFencesOrPrintsAndItsMinutesPlay(t *testing.T) {
	raw := "<think>pensando</think>\n```markdown\n# Ata: Tabela\n\n## Resumo\n\nNatália ajusta a tabela [▸ 00:30] e [▸ 1:05, 12:40].\n  {{print 00:40 | campo}}  \n\n\n\nFim\n```\n"
	// what the app's ataDocument gives for the same answer
	if got := AtaFromMediaDocument(raw, ""); got != "# Ata: Tabela\n\n## Resumo\n\nNatália ajusta a tabela [▸ 00:30](#t=30) e [▸ 01:05](#t=65) [▸ 12:40](#t=760).\n\nFim\n" {
		t.Fatalf("document %q", got)
	}
	if got := AtaFromMediaDocument(raw, "fathom"); got != "# Ata: Tabela\n\n## Resumo\n\nNatália ajusta a tabela [00:30] e [1:05, 12:40].\n  {{print 00:40 | campo}}  \n\nFim\n" {
		t.Fatalf("model document %q", got)
	}
}

func TestTheTextsOfTheMediaAreTheApps(t *testing.T) {
	if !strings.HasPrefix(MediaText("OUVIR"), "O material é a gravação em áudio acima, no lugar da transcrição") || !strings.HasPrefix(MediaText("OUVIR_E_LER"), "O material é a gravação em áudio acima e, abaixo dela, a transcrição") {
		t.Fatal("OUVIR")
	}
	if MaxAudioBytes != 14_000_000 {
		t.Fatalf("limit %d", MaxAudioBytes)
	}
}
