package generate

import (
	"context"
	"strings"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

func TestCanonicalTileNameDeduplication(t *testing.T) {
	short := "Samila Xavier | Consultar Sol..."
	full := "Samila Xavier | Consultar Soluções Empresariais"
	if !SamePersonName(short, full) {
		t.Fatalf("expected truncated tile %q and full tile %q to match as same person", short, full)
	}
	if got := CanonicalPersonName(short, full); got != full {
		t.Fatalf("expected canonical name %q, got %q", full, got)
	}
	if SamePersonName("Samila Xavier", "Natália Silva") {
		t.Fatalf("distinct names must not match")
	}
}

func TestResolveSpeakersByVocativesFixesRegyVsSamila(t *testing.T) {
	rec := transcribe.Recording{
		Speakers: []transcribe.Speaker{
			{ID: "s1", Name: "Natália"},
			{ID: "s2", Name: "Samila Xavier | Consultar Sol..."},
		},
		Blocks: []transcribe.Block{
			{Speaker: "s1", Start: 100, End: 105, Text: "Ô Regy, você consegue fazer o backup domingo?"},
			{Speaker: "s2", Start: 106, End: 112, Text: "Consigo sim, pode deixar comigo que eu faço o backup."},
			{Speaker: "s1", Start: 200, End: 205, Text: "Ei Regy, e a validação de cargo por alocação?"},
			{Speaker: "s2", Start: 207, End: 214, Text: "Vou investigar isso hoje ainda."},
			{Speaker: "s2", Start: 220, End: 225, Text: "Não é não, Samila!?"},
		},
	}
	resolved, notes := ResolveSpeakersByVocatives(rec, []string{"Natália", "Samila Xavier", "Regy"})
	gotS2 := ""
	for _, s := range resolved.Speakers {
		if s.ID == "s2" {
			gotS2 = s.Name
		}
	}
	if !strings.Contains(strings.ToLower(gotS2), "regy") {
		t.Fatalf("expected s2 to be corrected to Regy by vocative evidence, got %q (notes=%v)", gotS2, notes)
	}
}

func TestScanMeetingTriggersCapturesCommitmentsReversalsAndAlerts(t *testing.T) {
	blocks := []transcribe.Block{
		{Speaker: "s1", Start: 315, End: 325, Text: "Me avisa antes de qualquer mudança visual na Receita NOVO."},
		{Speaker: "s2", Start: 3776, End: 3785, Text: "Vou começar a deixar explícito na planilha se pede código ou nome."},
		{Speaker: "s1", Start: 4400, End: 4410, Text: "Esquece o upload de rubricas, não precisa fazer isso agora."},
		{Speaker: "s2", Start: 5246, End: 5260, Text: "Tem que recadastrar os centros de custo do F&I em produção senão fica zerado."},
	}
	speakers := map[string]string{"s1": "Natália", "s2": "Regy"}
	triggers := ScanMeetingTriggers(blocks, speakers)
	if len(triggers) < 4 {
		t.Fatalf("expected >= 4 triggers captured, got %d: %+v", len(triggers), triggers)
	}
	index := FormatTriggerIndex(triggers)
	for _, want := range []string{"05:15", "62:56", "73:20", "87:26"} {
		if !strings.Contains(index, want) {
			t.Fatalf("expected trigger timestamp %s in index:\n%s", want, index)
		}
	}
}

func TestFilterClosedFromPendingBlocksDiscardedAndRefusedItems(t *testing.T) {
	closed := []ClosedItem{
		{Summary: "Upload de rubricas no Pessoal NOVO", Reason: "pedido_recusado", Minute: "73:20"},
		{Summary: "Migrar módulo antigo de descontos", Reason: "descartado", Minute: "35:10"},
	}
	candidates := []string{
		"- [Pedido] Fazer upload de rubricas no Pessoal NOVO (Natália) [▸ 73:20]",
		"- [Bug] Corrigir data vazia no campo Mês de aplicação em homologação [▸ 50:51]",
		"- [Tarefa] Migrar módulo antigo de descontos antes de sexta [▸ 35:10]",
	}
	filtered, removed := FilterClosedFromPending(candidates, closed)
	if len(filtered) != 1 {
		t.Fatalf("expected exactly 1 active item remaining, got %d: %v", len(filtered), filtered)
	}
	if !strings.Contains(filtered[0], "Mês de aplicação") {
		t.Fatalf("expected Mês de aplicação bug to remain, got %v", filtered)
	}
	if len(removed) != 2 {
		t.Fatalf("expected 2 closed items blocked, got %d", len(removed))
	}
}

func TestVerifyAtaCitationsReanchorsMisalignedTimestamps(t *testing.T) {
	rec := transcribe.Recording{
		Speakers: []transcribe.Speaker{{ID: "s1", Name: "Natália"}},
		Blocks: []transcribe.Block{
			{Speaker: "s1", Start: 2968, End: 2980, Text: "Aqui a gente faz o de-para entre rubrica e conta contábil."},
			{Speaker: "s1", Start: 4210, End: 4235, Text: "Na consolidação da DRE apareceu R$ 6.300 em janeiro só depois que trocou a filial."},
		},
	}
	// Line wrongly points to 49:28 (2968s, which talks about de-para), whereas DRE/6.300/filial is at 70:10 (4210s)
	md := "## Bugs abertos\n- Consolidação da DRE mostrou R$ 6.300 em janeiro após trocar a filial [▸ 49:28]\n"
	fixed := VerifyAtaCitations(md, rec)
	if strings.Contains(fixed, "49:28") {
		t.Fatalf("expected misaligned timestamp 49:28 to be re-anchored, got:\n%s", fixed)
	}
	if !strings.Contains(fixed, "70:10") {
		t.Fatalf("expected re-anchored timestamp 70:10, got:\n%s", fixed)
	}
}

func TestAuditCoverageDetectsMissingCommitmentAndDynamicWordBudget(t *testing.T) {
	timeline := Json{
		"compromissos": []any{
			map[string]any{"quem": "Regy", "o_que": "Recadastrar centros de custo do F&I em produção", "minuto": "87:26", "vale_no_fim": true},
			map[string]any{"quem": "Natália", "o_que": "Confirmar com Adilson servidores ligados no domingo", "minuto": "89:10", "vale_no_fim": true},
		},
	}
	draft := "# Ata\n\n## Próximos passos\n- Regy: recadastrar centros de custo do F&I em produção [▸ 87:26]\n"
	missing := AuditCoverage(timeline, draft)
	if len(missing) != 1 || !strings.Contains(missing[0], "Adilson") {
		t.Fatalf("expected Adilson commitment to be flagged as missing, got %+v", missing)
	}
	if AtaWordBudget(15*60) > 500 || AtaWordBudget(40*60) < 750 || AtaWordBudget(91*60) < 1300 {
		t.Fatalf("unexpected dynamic budgets: 15m=%d, 40m=%d, 91m=%d", AtaWordBudget(15*60), AtaWordBudget(40*60), AtaWordBudget(91*60))
	}
}

func TestBuildLongMeetingWindowsSlicesOverlapping18MinChunks(t *testing.T) {
	var blocks []transcribe.Block
	for sec := 0; sec <= 5400; sec += 60 {
		blocks = append(blocks, transcribe.Block{
			Speaker: "s1",
			Start:   float64(sec),
			End:     float64(sec + 45),
			Text:    "Discussão contínua sobre o sistema no minuto correspondente.",
		})
	}
	windows := SliceMeetingWindows(blocks, 18*60, 2*60)
	if len(windows) < 5 {
		t.Fatalf("expected >= 5 overlapping 18-min windows for 90-min meeting, got %d", len(windows))
	}
	// Verify overlap between window 0 and window 1
	if windows[1].StartSec >= windows[0].EndSec {
		t.Fatalf("expected 2-min overlap between consecutive windows: w0=[%.0f,%.0f], w1=[%.0f,%.0f]",
			windows[0].StartSec, windows[0].EndSec, windows[1].StartSec, windows[1].EndSec)
	}
	_ = context.Background()
}
