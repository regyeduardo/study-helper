package generate

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207: the Ata by steps as src/lib/generation/ata.ts writes it.

type fakeAta struct {
	mu     sync.Mutex
	asked  map[string]string
	answer func(system, user string) string
}

func (f *fakeAta) HasVision() bool { return false }
func (f *fakeAta) Text(_ context.Context, pass, system, user string, _ TextOptions) (string, error) {
	f.mu.Lock()
	f.asked[pass+"|"+system[:min(40, len(system))]] = user
	f.mu.Unlock()
	return f.answer(system, user), nil
}
func (f *fakeAta) See(context.Context, []string, string, int) (string, error) { return "", nil }
func (f *fakeAta) Models() map[string]string                                  { return map[string]string{} }
func (f *fakeAta) Cost() *float64                                             { return nil }

func meeting() transcribe.Recording {
	return transcribe.Recording{
		Blocks: []transcribe.Block{
			{Speaker: "speaker_0", Start: 10, End: 14, Text: "Natalia, você atualiza a planilha do orçamento até sexta?"},
			{Speaker: "mic", Start: 15, End: 18, Text: "Pode deixar, eu atualizo a planilha do orçamento até sexta."},
		},
		Speakers: []transcribe.Speaker{{ID: "speaker_0", Name: "Falante 1"}, {ID: "mic", Name: "Natália"}},
	}
}

func TestTheAtaIsWrittenByPartsWithTheTasksProvedBySpeech(t *testing.T) {
	ai := &fakeAta{asked: map[string]string{}, answer: func(system, user string) string {
		switch {
		case strings.HasPrefix(system, AtaPrompt("ENTENDER")[:40]):
			return `{"assunto": "Orçamento", "contexto": "Revisão do orçamento.", "pessoas": [{"nome": "Natália", "papel": "financeiro"}], "glossario": []}`
		case strings.HasPrefix(system, AtaPrompt("ESTADO_FINAL")[:40]):
			return `{"assuntos": [{"assunto": "Planilha", "estado_final": "Natália atualiza até sexta", "importancia": "alta"}]}`
		case strings.HasPrefix(system, AtaPrompt("CANDIDATAS")[:40]):
			return `{"tarefas": [{"minuto": "00:10", "o_que": "Atualizar a planilha", "pedida_por": "Participante 1", "dono": "Natália", "prazo": "sexta", "situacao": "aceita", "citacao": "atualiza a planilha do orçamento até sexta"}]}`
		case strings.HasPrefix(system, AtaPrompt("JUNTAR")[:40]):
			return `{"tarefas": [{"titulo": "atualizar a planilha do orçamento", "candidatas": ["c1"], "momentos": ["00:10"]}]}`
		case strings.HasPrefix(system, AtaPrompt("REVISAR")[:40]):
			return `{"decisoes": [{"n": 1, "decisao": "fica"}]}`
		case strings.HasPrefix(system, AtaPrompt("VERIFICAR")[:40]):
			return `{"manter": true, "titulo": "atualizar a planilha do orçamento", "dono": "Natália", "prazo": "sexta", "situacao": "aceita", "aceite": {"quem": "Natália", "minuto": "00:15", "citacao": "eu atualizo a planilha do orçamento até sexta"}, "prova_fala": {"minuto": "00:10", "citacao": "atualiza a planilha do orçamento até sexta"}, "base": []}`
		case strings.HasPrefix(system, AtaPrompt("ESCREVER_TAREFA")[:40]):
			return "**Dono:** Natália · sexta [▸ 00:15]"
		case strings.HasPrefix(system, AtaPrompt("ESCREVER_GERAL")[:40]):
			return `{"titulo": "Orçamento do trimestre", "contexto": ["Revisão do orçamento."], "glossario": []}`
		case strings.HasPrefix(system, AtaPrompt("PENDENCIAS")[:40]):
			return `{"sem_dono": []}`
		case strings.HasPrefix(system, AtaPrompt("BASE")[:40]):
			return "# Orçamento\n\n## Pontos\n\n- Natalia atualiza a planilha [▸ 0:15]"
		}
		return "{}"
	}}
	done, err := BuildAta(context.Background(), AtaRequest{Recording: meeting(), Parts: []string{"tarefas", "resumo"}, StartedAt: time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC), Marks: []MarkedMoment{{ID: "m1", At: 16, Kind: "note", Text: "prazo"}}}, ai)
	if err != nil {
		t.Fatal(err)
	}
	md := done.Markdown
	for _, want := range []string{
		"> Participantes: Participante 1 e Natália (gravou).",
		"# Orçamento do trimestre",
		"## Resumo\n\n### Pontos\n\n- Natália atualiza a planilha [▸ 00:15](#t=15)",
		"## Levantamento de tarefas",
		"- [ ] [Atualizar a planilha do orçamento](#t1) · Natália · sexta · [▸ 00:15](#t=15)",
		"#### 1. Atualizar a planilha do orçamento",
		"## Marcados durante a gravação",
		"- [▸ 00:16](#t=16) **prazo** · Falando:",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("missing %q in\n%s", want, md)
		}
	}
	if strings.Index(md, "## Resumo") > strings.Index(md, "## Levantamento de tarefas") || done.Title != "Orçamento do trimestre" {
		t.Fatalf("order or title\n%s", md)
	}
}

func TestAnAtaModelIsOneDocumentInItsSkeleton(t *testing.T) {
	name, prompt, ok := AtaModel("fathom")
	if !ok || name != "Fathom" || !strings.Contains(prompt, AtaPrompt("ABERTURA_MODELO")) {
		t.Fatalf("%s %v", name, ok)
	}
	ai := &fakeAta{asked: map[string]string{}, answer: func(system, user string) string {
		if system == prompt {
			return "<think>x</think>```markdown\n# Reunião do orçamento\n\n- Planilha [▸ 00:15](#t=15)\n```"
		}
		return "{}"
	}}
	done, err := BuildAta(context.Background(), AtaRequest{Recording: meeting(), Model: "fathom", StartedAt: time.Now()}, ai)
	if err != nil || done.Title != "Reunião do orçamento" || !strings.Contains(done.Markdown, "- Planilha [00:15]") {
		t.Fatalf("%v %+v", err, done)
	}
}
