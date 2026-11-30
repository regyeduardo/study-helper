package generate

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestSelectRelevantContextPreservesHeadTailAndLateMeetingMatches(t *testing.T) {
	// Build a >120k rune synthetic 91-minute meeting transcript
	var b strings.Builder
	b.WriteString("00:05 Natália: Abertura da reunião sobre homologação do Pessoal NOVO.\n")
	for i := 1; i <= 1600; i++ {
		if i == 1350 {
			b.WriteString("82:15 Regy: O valor de R$ 6.300 na DRE só apareceu depois que trocamos a filial na homologação.\n")
		} else {
			fmt.Fprintf(&b, "%02d:%02d Participante: Discussão rotineira de preenchimento da tela e conferência de cadastro item %d.\n", i/20, i%60, i)
		}
	}
	b.WriteString("90:40 Regy: Fechamento final — vou investigar cargo repetido em alocações diferentes antes de publicar domingo.\n")
	full := b.String()
	if len([]rune(full)) < 110000 {
		t.Fatalf("test fixture too short: %d runes", len([]rune(full)))
	}

	selected := SelectRelevantContext(full, "Por que apareceu R$ 6.300 na DRE após trocar a filial?", 30000)
	if !strings.Contains(selected, "Abertura da reunião") {
		t.Fatalf("expected head (15%%) to be preserved")
	}
	if !strings.Contains(selected, "cargo repetido em alocações diferentes") {
		t.Fatalf("expected tail (20%%) to be preserved")
	}
	if !strings.Contains(selected, "82:15 Regy: O valor de R$ 6.300") {
		t.Fatalf("expected minute 82 relevant match to be retrieved, not truncated out!")
	}
}

func TestTutorReplyUsesCacheAndDeepAnalyticalPrompt(t *testing.T) {
	var sawProfile CallProfile
	var hasProfile bool
	var capturedSystem string
	fakeAsk := func(ctx context.Context, user, system string, _ int) (string, error) {
		sawProfile, hasProfile = CallProfileFromContext(ctx)
		capturedSystem = system
		return "Análise completa com [▸ 82:15].", nil
	}
	_, err := TutorReply(context.Background(), fakeAsk, "Ata: Reunião Q1", "00:05 Ana: Decidimos subir domingo.\n82:15 Regy: DRE R$ 6.300.", []ChatMessage{
		{Role: "user", Content: "O que aconteceu com a DRE?"},
	})
	if err != nil {
		t.Fatalf("TutorReply: %v", err)
	}
	if !hasProfile || !sawProfile.CacheSystem || strings.TrimSpace(sawProfile.SharedPrefix) == "" {
		t.Fatalf("expected CacheSystem=true and non-empty SharedPrefix, got has=%v profile=%+v", hasProfile, sawProfile)
	}
	if !strings.Contains(capturedSystem, "[▸ mm:ss]") {
		t.Fatalf("expected analytical prompt to require [▸ mm:ss] citations, got:\n%s", capturedSystem)
	}
}
