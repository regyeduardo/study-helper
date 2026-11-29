package generate

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207: the Ata by steps as src/lib/generation/ata.ts writes it.

type fakeCall struct {
	pass   string
	system string
	user   string
	opts   TextOptions
}

type fakeAta struct {
	mu      sync.Mutex
	asked   map[string]string
	calls   []fakeCall
	answer  func(system, user string) string
	answerE func(pass, system, user string, opts TextOptions) (string, error)
}

func (f *fakeAta) HasVision() bool { return false }
func (f *fakeAta) Text(_ context.Context, pass, system, user string, o TextOptions) (string, error) {
	fullUser := user
	if o.SharedPrefix != "" {
		if fullUser != "" {
			fullUser = o.SharedPrefix + "\n\n" + fullUser
		} else {
			fullUser = o.SharedPrefix
		}
	}
	f.mu.Lock()
	if f.asked == nil {
		f.asked = map[string]string{}
	}
	f.asked[pass+"|"+system[:min(40, len(system))]] = fullUser
	f.calls = append(f.calls, fakeCall{pass: pass, system: system, user: user, opts: o})
	f.mu.Unlock()
	if f.answerE != nil {
		return f.answerE(pass, system, user, o)
	}
	return f.answer(system, fullUser), nil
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
		switch {
		case strings.HasPrefix(system, AtaPrompt("ESTADO_FINAL")[:40]):
			return `{"assuntos": []}`
		case strings.HasPrefix(system, AtaPrompt("ABERTURA_MODELO")[:40]):
			return "<think>x</think>```markdown\n# Reunião do orçamento\n\n- Planilha [▸ 00:15](#t=15)\n```"
		}
		return "{}"
	}}
	done, err := BuildAta(context.Background(), AtaRequest{Recording: meeting(), Model: "fathom", StartedAt: time.Now()}, ai)
	if err != nil || done.Title != "Reunião do orçamento" || !strings.Contains(done.Markdown, "- Planilha [00:15]") {
		t.Fatalf("%v %+v", err, done)
	}
}

func TestAtaPromptHarmonizationResolvesContradictions(t *testing.T) {
	resumo := ataPartSystem("resumo")
	if strings.Contains(resumo, "450 palavras") {
		t.Fatalf("expected harmonized resumo prompt not to mention 450 palavras")
	}
	if !strings.Contains(resumo, "até 500 palavras") {
		t.Fatalf("expected harmonized resumo prompt to mention consistent 500 palavras limit")
	}
	if strings.Contains(resumo, "minuto [mm:ss]") || strings.Contains(resumo, "[mm:ss] → [mm:ss]") {
		t.Fatalf("expected harmonized resumo prompt to consistently use [▸ mm:ss] marker")
	}
	if !strings.Contains(resumo, "[▸ mm:ss]") {
		t.Fatalf("expected harmonized resumo prompt to contain [▸ mm:ss]")
	}
	if strings.Contains(resumo, `Nunca escreva "Você" nem "Falante N".`) {
		t.Fatalf(`expected harmonized resumo prompt to resolve contradiction between 'Nunca escreva "Você"' and '(você)'`)
	}

	_, rawFathom, ok := AtaModel("fathom")
	if !ok {
		t.Fatal("missing fathom model")
	}
	harmonizedModel := ataModelSystem(rawFathom)
	if strings.Contains(harmonizedModel, "450 palavras") {
		t.Fatalf("expected harmonized model prompt not to mention 450 palavras")
	}
	if !strings.Contains(harmonizedModel, "até 500 palavras") {
		t.Fatalf("expected harmonized model prompt to mention consistent 500 palavras limit")
	}
	// Raw embedded prompt must stay intact for parity with src/lib/generation/
	if !strings.Contains(AtaPrompt("METODO"), "450 palavras") {
		t.Fatalf("raw AtaPrompt(METODO) should remain untouched")
	}
}

func TestParseTimestampSecondsAndChronologicalSortOver99Minutes(t *testing.T) {
	cases := []struct {
		line string
		want int
		ok   bool
	}{
		{"00:15 | Ana: oi", 15, true},
		{"99:50 | Bruno: prazo sexta", 5990, true},
		{"100:05 | Natália: vamos rever o prazo", 6005, true},
		{"105:12 | Natália: fechado", 6312, true},
		{"- Item [▸ 105:12]", 6312, true},
		{"sem timestamp aqui", 0, false},
	}
	for _, tc := range cases {
		got, ok := ParseTimestampSeconds(tc.line)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("ParseTimestampSeconds(%q) = (%d, %v), want (%d, %v)", tc.line, got, ok, tc.want, tc.ok)
		}
	}

	lines := []string{
		"100:05 | Natália: na verdade não vai dar sexta",
		"99:50 | Bruno: então fecha sexta?",
		"105:12 | Natália: combinado terça",
		"00:30 | Bruno: abertura",
	}
	sortSpeechLines(lines)
	wantOrder := []string{"00:30", "99:50", "100:05", "105:12"}
	for i, prefix := range wantOrder {
		if !strings.HasPrefix(lines[i], prefix) {
			t.Fatalf("line %d = %q, want prefix %q; all=%v", i, lines[i], prefix, lines)
		}
	}

	// End-to-end check through verifyTasks on a >100 min recording
	rec := transcribe.Recording{
		Blocks: []transcribe.Block{
			{Speaker: "s1", Start: 5990, End: 5995, Text: "Natália, atualiza a planilha do orçamento até sexta?"},
			{Speaker: "mic", Start: 6005, End: 6012, Text: "Na verdade não consigo sexta, entrego na terça."},
		},
		Speakers: []transcribe.Speaker{{ID: "s1", Name: "Bruno"}, {ID: "mic", Name: "Natália"}},
	}
	m := MeetingMaterial(rec, time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC), nil, "")
	var capturedUser string
	ai := &fakeAta{answer: func(system, user string) string {
		if strings.HasPrefix(system, AtaPrompt("VERIFICAR")[:40]) {
			capturedUser = user
			return `{"manter": true, "titulo": "Atualizar planilha", "dono": "Natália", "prazo": "terça", "situacao": "aceita", "aceite": {"quem": "Natália", "minuto": "100:05", "citacao": "entrego na terça"}, "prova_fala": {"minuto": "99:50", "citacao": "atualiza a planilha do orçamento até sexta"}, "base": []}`
		}
		return "{}"
	}}
	plan := &taskPlan{tasks: []Json{{"titulo": "Atualizar planilha", "momentos": []any{"99:50", "100:05"}, "_cands": []Json{{"minuto": "99:50", "citacao": "atualiza a planilha do orçamento até sexta"}}}}}
	_, err := verifyTasks(context.Background(), m, Context{}, ai, plan, nil, saidInMaterial(m))
	if err != nil {
		t.Fatal(err)
	}
	idx99 := strings.Index(capturedUser, "99:50 | Bruno:")
	idx100 := strings.Index(capturedUser, "100:05 | Natália:")
	if idx99 < 0 || idx100 < 0 || idx99 >= idx100 {
		t.Fatalf("expected 99:50 before 100:05 in VERIFICAR prompt, got idx99=%d idx100=%d\n%s", idx99, idx100, capturedUser)
	}
}

func TestCitedMinuteCapturesThreeDigitTimestamps(t *testing.T) {
	body := "**Base:** [▸ 105:12] \"combinado na terça\""
	found := citedMinute.FindAllStringSubmatch(body, -1)
	if len(found) != 1 || found[0][1] != "105:12" {
		t.Fatalf("expected citedMinute to capture 105:12, got %v", found)
	}
	s := saidIn([]string{"vamos entregar o relatório final combinado na terça"})
	pending := Json{
		"sem_dono": []any{
			Json{
				"assunto": "Relatório",
				"texto":   "já coberto",
				"base":    []any{Json{"minuto": "105:12", "citacao": "entregar o relatório final combinado na terça"}},
			},
		},
	}
	if got := unowned(pending, []string{body}, s); len(got) != 0 {
		t.Fatalf("expected pending item already cited at 105:12 to be deduplicated, got %v", got)
	}
}

func TestUnderstandMeetingEstadoFinalReliable(t *testing.T) {
	m := MeetingMaterial(meeting(), time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC), nil, "")

	t.Run("uses JSON true, low temperature, SharedPrefix and accepts partial keys", func(t *testing.T) {
		var finalOpts TextOptions
		finalCalls := 0
		ai := &fakeAta{answerE: func(pass, system, user string, opts TextOptions) (string, error) {
			if strings.HasPrefix(system, AtaPrompt("ENTENDER")[:40]) {
				return `{"assunto": "Orçamento", "contexto": "Revisão.", "pessoas": [], "glossario": []}`, nil
			}
			if strings.HasPrefix(system, AtaPrompt("ESTADO_FINAL")[:40]) {
				finalCalls++
				finalOpts = opts
				// Only prazos key present (no assuntos or compromissos)
				return `{"prazos": [{"o_que": "Planilha", "prazo_dito": "sexta", "minuto": "00:10", "vale_no_fim": false, "mudou": "adiado para terça"}]}`, nil
			}
			return "{}", nil
		}}
		c, err := UnderstandMeeting(context.Background(), m, ai)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if finalCalls != 1 {
			t.Fatalf("expected 1 ESTADO_FINAL call, got %d", finalCalls)
		}
		if !finalOpts.JSON {
			t.Fatalf("expected ESTADO_FINAL to set JSON: true")
		}
		if finalOpts.Temperature == nil || *finalOpts.Temperature > 0.2 {
			t.Fatalf("expected low temperature (~0.15) on ESTADO_FINAL, got %v", finalOpts.Temperature)
		}
		if finalOpts.SharedPrefix == "" || !finalOpts.CacheSystem {
			t.Fatalf("expected SharedPrefix and CacheSystem on ESTADO_FINAL, got %+v", finalOpts)
		}
		if !strings.Contains(c.ContextoGeral, "Prazos que NÃO valem mais") {
			t.Fatalf("expected partial prazos key to be accepted into ContextoGeral:\n%s", c.ContextoGeral)
		}
	})

	t.Run("performs one corrective retry when first attempt is invalid JSON", func(t *testing.T) {
		finalCalls := 0
		ai := &fakeAta{answerE: func(pass, system, user string, opts TextOptions) (string, error) {
			if strings.HasPrefix(system, AtaPrompt("ENTENDER")[:40]) {
				return `{"assunto": "Orçamento", "contexto": "Revisão.", "pessoas": [], "glossario": []}`, nil
			}
			if strings.HasPrefix(system, AtaPrompt("ESTADO_FINAL")[:40]) {
				finalCalls++
				if finalCalls == 1 {
					return "não consegui formatar", nil
				}
				return `{"nao_ficou_claro": ["Escopo do relatório 00:15"]}`, nil
			}
			return "{}", nil
		}}
		c, err := UnderstandMeeting(context.Background(), m, ai)
		if err != nil {
			t.Fatalf("expected corrective retry to succeed, got %v", err)
		}
		if finalCalls != 2 {
			t.Fatalf("expected 2 ESTADO_FINAL calls (1 + 1 corrective retry), got %d", finalCalls)
		}
		if !strings.Contains(c.ContextoGeral, "Escopo do relatório") {
			t.Fatalf("expected retry output in ContextoGeral:\n%s", c.ContextoGeral)
		}
	})

	t.Run("returns explicit error instead of silently swallowing nil timeline", func(t *testing.T) {
		finalCalls := 0
		ai := &fakeAta{answerE: func(pass, system, user string, opts TextOptions) (string, error) {
			if strings.HasPrefix(system, AtaPrompt("ENTENDER")[:40]) {
				return `{"assunto": "Orçamento", "contexto": "Revisão.", "pessoas": [], "glossario": []}`, nil
			}
			if strings.HasPrefix(system, AtaPrompt("ESTADO_FINAL")[:40]) {
				finalCalls++
				return "{}", nil // missing all structural keys
			}
			return "{}", nil
		}}
		_, err := UnderstandMeeting(context.Background(), m, ai)
		if err == nil {
			t.Fatal("expected error when ESTADO_FINAL fails after retry, got nil")
		}
		if finalCalls != 2 {
			t.Fatalf("expected 2 attempts before failing, got %d", finalCalls)
		}
	})

	t.Run("propagates AI error on ESTADO_FINAL instead of swallowing", func(t *testing.T) {
		ai := &fakeAta{answerE: func(pass, system, user string, opts TextOptions) (string, error) {
			if strings.HasPrefix(system, AtaPrompt("ENTENDER")[:40]) {
				return `{"assunto": "Orçamento", "contexto": "Revisão.", "pessoas": [], "glossario": []}`, nil
			}
			if strings.HasPrefix(system, AtaPrompt("ESTADO_FINAL")[:40]) {
				return "", errors.New("provider 503")
			}
			return "{}", nil
		}}
		_, err := UnderstandMeeting(context.Background(), m, ai)
		if err == nil || !strings.Contains(err.Error(), "provider 503") {
			t.Fatalf("expected provider 503 error, got %v", err)
		}
	})
}

func TestTolerantTaskAnchoringAndStrictRejection(t *testing.T) {
	t.Run("normalizes contractions, oral fillers, accents, punctuation and numbers", func(t *testing.T) {
		s := saidIn([]string{"Então, né, eu vou mandar, tipo, dois relatórios pra diretoria pro fechamento que tá pendente."})
		if !s.some("eu vou mandar 2 relatorios para diretoria para o fechamento que esta pendente") {
			t.Fatal("expected normalized quote with contractions, fillers and number 2<->dois to match")
		}
		if !s.all("mandar 2 relatórios para diretoria... fechamento que está pendente") {
			t.Fatal("expected s.all to accept normalized multi-piece quote")
		}
	})

	t.Run("sliding window accepts >= 75% significant tokens and strictly rejects hallucinations", func(t *testing.T) {
		s := saidIn([]string{"Natália vai atualizar a planilha financeira do orçamento trimestral até sexta-feira."})
		// 4 of 5 significant tokens match (planilha, financeira, orcamento, sexta) despite ASR typo "atualisa"
		if !s.some("atualisa a planilha financeira do orçamento até sexta") {
			t.Fatal("expected >= 75% sliding token window match to pass")
		}
		// Hallucinated task must be strictly rejected
		if s.some("Bruno vai contratar novo fornecedor de servidores na terça") {
			t.Fatal("expected hallucinated quote to be strictly rejected")
		}
		// Partial unrelated overlap (< 75%) must also be strictly rejected
		if s.some("atualizar apresentação comercial de clientes novos na segunda") {
			t.Fatal("expected < 75% overlapping quote to be rejected")
		}
		hallucinatedTask := Json{
			"manter":     true,
			"titulo":     "Contratar fornecedor",
			"dono":       "Bruno",
			"situacao":   "aceita",
			"prova_fala": Json{"minuto": "00:10", "quem": "Bruno", "citacao": "Bruno vai contratar novo fornecedor de servidores"},
			"base":       []any{},
		}
		out := enforce(hallucinatedTask, s)
		if out["manter"] != false {
			t.Fatalf("expected enforce to drop hallucinated task, got %+v", out)
		}
	})

	t.Run("accepts legitimate short spoken commitments for aceite and rejects ungrounded ones", func(t *testing.T) {
		rec := transcribe.Recording{
			Blocks: []transcribe.Block{
				{Speaker: "s1", Start: 10, End: 14, Text: "Natália, você atualiza a planilha do orçamento até sexta?"},
				{Speaker: "mic", Start: 15, End: 16, Text: "Combinado!"},
				{Speaker: "s1", Start: 20, End: 23, Text: "E manda o resumo pro cliente também?"},
				{Speaker: "mic", Start: 24, End: 25, Text: "Eu faço."},
			},
			Speakers: []transcribe.Speaker{{ID: "s1", Name: "Bruno"}, {ID: "mic", Name: "Natália"}},
		}
		m := MeetingMaterial(rec, time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC), nil, "")
		s := saidInMaterial(m)

		for _, shortQuote := range []string{"Combinado", "Eu faço"} {
			if !s.accepts(shortQuote) {
				t.Fatalf("expected short commitment %q to be accepted", shortQuote)
			}
		}
		if s.accepts("Fechado") {
			t.Fatal("expected short commitment NOT spoken in transcript to be rejected")
		}

		task := Json{
			"manter":     true,
			"titulo":     "Atualizar planilha do orçamento",
			"dono":       "Natália",
			"situacao":   "aceita",
			"prova_fala": Json{"minuto": "00:10", "quem": "Bruno", "citacao": "atualiza a planilha do orçamento até sexta"},
			"aceite":     Json{"minuto": "00:15", "quem": "Natália", "citacao": "Combinado"},
			"base": []any{
				Json{"minuto": "00:10", "quem": "Bruno", "citacao": "atualiza a planilha do orçamento até sexta"},
				Json{"minuto": "00:15", "quem": "Natália", "citacao": "Combinado"},
			},
		}
		enforced := enforce(task, s)
		if enforced["manter"] != true || enforced["situacao"] != "aceita" {
			t.Fatalf("expected short spoken commitment 'Combinado' to keep situacao=aceita, got %+v", enforced)
		}

		// Wrong speaker trying to claim acceptance must be demoted to "pedida"
		wrongSpeaker := copyJSON(task)
		wrongSpeaker["dono"] = "Bruno"
		wrongSpeaker["aceite"] = Json{"minuto": "00:15", "quem": "Bruno", "citacao": "Combinado"}
		enforcedWrong := enforce(wrongSpeaker, s)
		if enforcedWrong["situacao"] != "pedida" {
			t.Fatalf("expected short commitment not spoken by Bruno to demote to pedida, got %+v", enforcedWrong)
		}
	})

	t.Run("screen text serves as secondary evidence for task quotes but never fakes spoken aceite", func(t *testing.T) {
		rec := transcribe.Recording{
			Blocks: []transcribe.Block{
				{Speaker: "s1", Start: 10, End: 14, Text: "Olha esse cartão aqui na tela, precisa entregar sexta."},
			},
			Speakers: []transcribe.Speaker{{ID: "s1", Name: "Bruno"}},
		}
		screen := []ScreenGroup{{
			At: 8, End: 18, Tela: "Jira",
			Text: `CARTÃO #412 "Migrar API VGV legado" · resp. Natália · prazo sexta · Combinado`,
		}}
		m := MeetingMaterial(rec, time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC), screen, "")
		s := saidInMaterial(m)

		if !s.some("CARTÃO #412 Migrar API VGV legado") {
			t.Fatal("expected screen text quote to match via secondary screen evidence")
		}
		if s.accepts("Combinado") {
			t.Fatal("screen text must NEVER satisfy spoken aceite")
		}
	})
}

func TestTaskReviewSingleDeterministicPassAndConditionalTieBreak(t *testing.T) {
	rec := meeting()
	m := MeetingMaterial(rec, time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC), nil, "")
	c := Context{Contexto: "CTX", ContextoCurto: "CTX"}
	s := saidInMaterial(m)
	cands := []Json{{
		"id": "c1", "minuto": "00:10", "o_que": "Atualizar planilha",
		"pedida_por": "Participante 1", "dono": "Natália", "prazo": "sexta",
		"situacao": "aceita", "citacao": "atualiza a planilha do orçamento até sexta",
	}}

	t.Run("clear review executes exactly 1 deterministic call", func(t *testing.T) {
		reviewCalls := 0
		var reviewOpts TextOptions
		ai := &fakeAta{answerE: func(pass, system, user string, opts TextOptions) (string, error) {
			switch {
			case strings.HasPrefix(system, AtaPrompt("JUNTAR")[:40]):
				return `{"tarefas": [{"titulo": "Atualizar a planilha do orçamento", "candidatas": ["c1"], "momentos": ["00:10"]}]}`, nil
			case strings.HasPrefix(system, AtaPrompt("REVISAR")[:40]):
				reviewCalls++
				reviewOpts = opts
				return `{"decisoes": [{"n": 1, "decisao": "fica", "de": 0, "motivo": "entrega própria", "incerto": false}]}`, nil
			}
			return "{}", nil
		}}
		plan, err := mergeAndReview(context.Background(), m, c, ai, cands, s)
		if err != nil {
			t.Fatal(err)
		}
		if reviewCalls != 1 {
			t.Fatalf("expected exactly 1 review call when clear, got %d", reviewCalls)
		}
		if reviewOpts.Temperature == nil || *reviewOpts.Temperature != 0.0 || !reviewOpts.JSON {
			t.Fatalf("expected Temperature=0.0 and JSON=true on review, got %+v", reviewOpts)
		}
		if len(plan.tasks) != 1 {
			t.Fatalf("expected 1 kept task, got %d", len(plan.tasks))
		}
	})

	t.Run("ambiguous review (incerto: true) runs exactly 1 extra tie-break call", func(t *testing.T) {
		reviewCalls := 0
		ai := &fakeAta{answerE: func(pass, system, user string, opts TextOptions) (string, error) {
			switch {
			case strings.HasPrefix(system, AtaPrompt("JUNTAR")[:40]):
				return `{"tarefas": [{"titulo": "Atualizar a planilha do orçamento", "candidatas": ["c1"], "momentos": ["00:10"]}]}`, nil
			case strings.HasPrefix(system, AtaPrompt("REVISAR")[:40]):
				reviewCalls++
				if reviewCalls == 1 {
					return `{"decisoes": [{"n": 1, "decisao": "fica", "de": 0, "motivo": "dúvida", "incerto": true}]}`, nil
				}
				return `{"decisoes": [{"n": 1, "decisao": "sai", "de": 0, "motivo": "já feito na reunião", "incerto": false}]}`, nil
			}
			return "{}", nil
		}}
		plan, err := mergeAndReview(context.Background(), m, c, ai, cands, s)
		if err != nil {
			t.Fatal(err)
		}
		if reviewCalls != 2 {
			t.Fatalf("expected 2 review calls (1 + 1 tie-break) when incerto:true, got %d", reviewCalls)
		}
		if len(plan.tasks) != 0 || len(plan.dropped) == 0 {
			t.Fatalf("expected tie-break 'sai' decision to be applied, got tasks=%d dropped=%d", len(plan.tasks), len(plan.dropped))
		}
	})
}

func TestAtaPassesShareIdenticalCacheablePrefix(t *testing.T) {
	ai := &fakeAta{asked: map[string]string{}, answer: func(system, user string) string {
		switch {
		case strings.HasPrefix(system, AtaPrompt("ENTENDER")[:40]):
			return `{"assunto": "Orçamento", "contexto": "Revisão do orçamento.", "pessoas": [{"nome": "Natália", "papel": "financeiro"}], "glossario": []}`
		case strings.HasPrefix(system, AtaPrompt("ESTADO_FINAL")[:40]):
			return `{"assuntos": [{"assunto": "Planilha", "estado_final": "Natália atualiza até sexta", "importancia": "1"}]}`
		case strings.HasPrefix(system, AtaPrompt("CANDIDATAS")[:40]):
			return `{"tarefas": [{"minuto": "00:10", "o_que": "Atualizar a planilha", "pedida_por": "Participante 1", "dono": "Natália", "prazo": "sexta", "situacao": "aceita", "citacao": "atualiza a planilha do orçamento até sexta"}]}`
		case strings.HasPrefix(system, AtaPrompt("JUNTAR")[:40]):
			return `{"tarefas": [{"titulo": "atualizar a planilha do orçamento", "candidatas": ["c1"], "momentos": ["00:10"]}]}`
		case strings.HasPrefix(system, AtaPrompt("REVISAR")[:40]):
			return `{"decisoes": [{"n": 1, "decisao": "fica", "de": 0, "motivo": "entrega"}]}`
		case strings.HasPrefix(system, AtaPrompt("VERIFICAR")[:40]):
			return `{"manter": true, "titulo": "atualizar a planilha do orçamento", "dono": "Natália", "prazo": "sexta", "situacao": "aceita", "aceite": {"quem": "Natália", "minuto": "00:15", "citacao": "eu atualizo a planilha do orçamento até sexta"}, "prova_fala": {"minuto": "00:10", "citacao": "atualiza a planilha do orçamento até sexta"}, "base": []}`
		case strings.HasPrefix(system, AtaPrompt("ESCREVER_TAREFA")[:40]):
			return "**Dono:** Natália · sexta [▸ 00:15]"
		case strings.HasPrefix(system, AtaPrompt("ESCREVER_GERAL")[:40]):
			return `{"titulo": "Orçamento do trimestre", "contexto": ["Revisão do orçamento."], "glossario": []}`
		case strings.HasPrefix(system, AtaPrompt("PENDENCIAS")[:40]):
			return `{"sem_dono": []}`
		case strings.HasPrefix(system, AtaPrompt("BASE")[:40]):
			return "# Orçamento\n\n## Pontos\n\n- Natália atualiza a planilha [▸ 00:15]"
		}
		return "{}"
	}}
	_, err := BuildAta(context.Background(), AtaRequest{
		Recording: meeting(),
		Parts:     []string{"resumo", "tarefas", "perguntas"},
		StartedAt: time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC),
	}, ai)
	if err != nil {
		t.Fatal(err)
	}

	prefixes := map[string]string{}
	for _, call := range ai.calls {
		switch {
		case strings.HasPrefix(call.system, AtaPrompt("ENTENDER")[:40]):
			prefixes["ENTENDER"] = call.opts.SharedPrefix
		case strings.HasPrefix(call.system, AtaPrompt("ESTADO_FINAL")[:40]):
			prefixes["ESTADO_FINAL"] = call.opts.SharedPrefix
		case strings.HasPrefix(call.system, AtaPrompt("PENDENCIAS")[:40]):
			prefixes["PENDENCIAS"] = call.opts.SharedPrefix
		case strings.HasPrefix(call.system, AtaPrompt("BASE")[:40]):
			if strings.Contains(call.system, "Modelo RESUMO") {
				prefixes["RESUMO"] = call.opts.SharedPrefix
			} else if strings.Contains(call.system, "Modelo PERGUNTAS") {
				prefixes["PERGUNTAS"] = call.opts.SharedPrefix
			}
		}
	}
	wantPasses := []string{"ENTENDER", "ESTADO_FINAL", "RESUMO", "PERGUNTAS", "PENDENCIAS"}
	basePrefix := prefixes["ENTENDER"]
	if basePrefix == "" || !strings.Contains(basePrefix, "DADOS DA REUNIÃO:") || !strings.Contains(basePrefix, "FALAS:") || !strings.Contains(basePrefix, "LEITURA DA TELA:") {
		t.Fatalf("expected full shared prefix in ENTENDER, got %q", basePrefix)
	}
	for _, name := range wantPasses {
		if prefixes[name] != basePrefix {
			t.Fatalf("pass %s SharedPrefix differs from ENTENDER:\ngot:  %q\nwant: %q", name, prefixes[name], basePrefix)
		}
	}
}
