package generate

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

type streamingFakeAtaAI struct {
	mu           sync.Mutex
	streamCalled bool
	deltas       []string
}

func (f *streamingFakeAtaAI) HasVision() bool { return false }
func (f *streamingFakeAtaAI) See(context.Context, []string, string, int) (string, error) {
	return "", nil
}
func (f *streamingFakeAtaAI) Models() map[string]string { return map[string]string{"write": "fake"} }
func (f *streamingFakeAtaAI) Cost() *float64            { return nil }

func (f *streamingFakeAtaAI) Text(_ context.Context, pass, system, _ string, _ TextOptions) (string, error) {
	switch {
	case strings.HasPrefix(system, AtaPrompt("ENTENDER")[:30]):
		return `{"assunto":"Planejamento Q1","contexto":"Reunião de alinhamento.","pessoas":[{"nome":"Ana","papel":"Líder","participou":true,"prova":"00:05"}],"telas":[],"cartoes":[],"glossario":[],"erros_de_leitura_da_tela":[]}`, nil
	case strings.HasPrefix(system, AtaPrompt("ESTADO_FINAL")[:30]):
		return `{"assuntos":[{"assunto":"Entrega","importancia":"1","passos":["00:05 · decidido · Ana envia sexta"],"estado_final":"Ana envia sexta","descartado":[]}],"prazos":[],"compromissos":[{"quem":"Ana","o_que":"Enviar relatório","prazo":"sexta","minuto":"00:05","vale_no_fim":true,"mudou":""}],"pedidos_sem_aceite":[],"nao_ficou_claro":[],"conflitos_com_a_tela":[]}`, nil
	case pass == "write":
		return "# Planejamento Q1\n\n## Decisões\n- Ana envia relatório na sexta [▸ 00:05]\n", nil
	default:
		return "# Parte\n\n- Ponto registrado [▸ 00:05]\n", nil
	}
}

func (f *streamingFakeAtaAI) StreamText(ctx context.Context, pass, system, user string, o TextOptions, onDelta func(string)) (string, error) {
	f.mu.Lock()
	f.streamCalled = true
	f.mu.Unlock()
	chunks := []string{"# Planejamento Q1\n\n", "## Decisões\n", "- Ana envia relatório na sexta [▸ 00:05]\n"}
	var full strings.Builder
	for _, ch := range chunks {
		full.WriteString(ch)
		if onDelta != nil {
			onDelta(ch)
		}
	}
	return full.String(), nil
}

func TestBuildAtaModelStreamsProgressively(t *testing.T) {
	ai := &streamingFakeAtaAI{}
	rec := transcribe.Recording{
		Speakers: []transcribe.Speaker{{ID: "s1", Name: "Ana"}},
		Blocks:   []transcribe.Block{{Speaker: "s1", Start: 5, End: 12, Text: "Eu vou enviar o relatório na sexta."}},
	}
	var snapshots []string
	res, err := BuildAta(context.Background(), AtaRequest{
		Recording: rec,
		Model:     "ata-executiva",
		StartedAt: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
		OnStream: func(phase, md string, doneParts, totalParts int) {
			snapshots = append(snapshots, md)
		},
	}, ai)
	if err != nil {
		t.Fatalf("BuildAta model: %v", err)
	}
	if !ai.streamCalled {
		t.Fatalf("expected StreamingAtaAI.StreamText to be used in Model mode")
	}
	if len(snapshots) < 2 {
		t.Fatalf("expected >= 2 progressive stream snapshots, got %d", len(snapshots))
	}
	if !strings.Contains(res.Markdown, "Ana envia relatório") {
		t.Fatalf("unexpected final markdown: %s", res.Markdown)
	}
}

func TestBuildAtaPartsStreamsInOrder(t *testing.T) {
	ai := &streamingFakeAtaAI{}
	rec := transcribe.Recording{
		Speakers: []transcribe.Speaker{{ID: "s1", Name: "Ana"}},
		Blocks:   []transcribe.Block{{Speaker: "s1", Start: 5, End: 12, Text: "Eu vou enviar o relatório na sexta."}},
	}
	type snap struct {
		md    string
		done  int
		total int
	}
	var mu sync.Mutex
	var snaps []snap
	_, err := BuildAta(context.Background(), AtaRequest{
		Recording: rec,
		Parts:     []string{"resumo", "perguntas"},
		StartedAt: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
		OnStream: func(phase, md string, doneParts, totalParts int) {
			mu.Lock()
			snaps = append(snaps, snap{md: md, done: doneParts, total: totalParts})
			mu.Unlock()
		},
	}, ai)
	if err != nil {
		t.Fatalf("BuildAta parts: %v", err)
	}
	if len(snaps) < 2 {
		t.Fatalf("expected progressive snapshots as parts complete, got %d", len(snaps))
	}
	last := snaps[len(snaps)-1]
	if last.done != 2 || last.total != 2 {
		t.Fatalf("expected final snapshot done=2 total=2, got %+v", last)
	}
	idxRes := strings.Index(last.md, "## Resumo")
	idxPerg := strings.Index(last.md, "## Perguntas em aberto")
	if idxRes < 0 || idxPerg < 0 || idxRes > idxPerg {
		t.Fatalf("expected Resumo before Perguntas in streamed composite:\n%s", last.md)
	}
}

func TestMinutesStreamsProgressively(t *testing.T) {
	var snapshots []string
	ctx := WithStreamSnapshot(context.Background(), func(phase, md string, doneParts, totalParts int) {
		snapshots = append(snapshots, md)
	})
	fakeChat := func(_ context.Context, _ string, _ string, _ int) (string, error) {
		return `{"assunto":"Reunião Alpha","temas":[{"titulo":"Escopo","resumo":"Definido escopo.","pontos":[{"texto":"Aprovar fase 1","quem":"Ana","hora":"00:05","citacao":"aprovado"}]}],"passos":[{"texto":"Enviar cronograma","quem":"Ana","quando":"sexta","hora":"00:10","citacao":"envio sexta"}]}`, nil
	}
	md, subject, err := Minutes(ctx, fakeChat, "00:05 | Ana: aprovado\n00:10 | Ana: envio sexta", nil, "")
	if err != nil {
		t.Fatalf("Minutes: %v", err)
	}
	if subject != "Reunião Alpha" {
		t.Fatalf("subject = %q, want Reunião Alpha", subject)
	}
	if len(snapshots) == 0 {
		t.Fatalf("expected Minutes to emit at least 1 progressive snapshot")
	}
	if !strings.Contains(md, "Enviar cronograma") {
		t.Fatalf("unexpected minutes markdown: %s", md)
	}
}
