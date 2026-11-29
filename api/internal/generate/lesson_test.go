package generate

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/prompts"
)

// T207 + Spec 009 US2: legacy JSON lesson validation still retries on invalid elements,
// draws valid diagrams, and cleanly omits failed diagrams (zero TableFallback).
func TestALessonIsCheckedAskedAgainWithTheErrorAndItsDiagramsDrawn(t *testing.T) {
	var mu sync.Mutex
	tries := 0
	systems := []string{}
	diagram2Tries := 0
	var events []string

	ctx := WithCallProfile(context.Background(), CallProfile{
		OnEvent: func(ev string) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})

	chat := func(_ context.Context, user, system string, _ int) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if system == prompts.Text("DIAGRAM_PROMPT") {
			if strings.Contains(user, "O diagrama deve mostrar: Etapas. Entrada, saída") {
				diagram2Tries++
				return `{"nada": true}`, nil
			}
			return `{"nodes": [{"id": "a", "text": "Início"}], "links": []}`, nil
		}
		tries++
		systems = append(systems, system)
		if tries == 1 {
			return `{"markdown": {"elements": [{"type": "heading", "text": "Aula", "level": 9}]}}`, nil
		}
		return "```json\n" + `{"markdown": {"elements": [
			{"type": "heading", "text": "Limites", "level": 1},
			{"type": "paragraph", "text": "Veja [a fonte](https://exemplo.com) e www.site.com ."},
			{"type": "diagram", "diagramIndex": 0},
			{"type": "diagram", "diagramIndex": 1},
			{"type": "alert", "style": "tip", "text": "Dica\nboa"},
			{"type": "table", "headers": ["a", "b"], "rows": [["1"]]},
			{"type": "codeBlock", "language": "go", "text": "x := \"https://exemplo.com\""}
		], "diagrams": [{"type": "flowchart", "hint": "Fluxo"}, {"type": "flowchart", "hint": "Etapas. Entrada, saída"}]}}` + "\n```", nil
	}
	markdown, err := Content(ctx, chat, "Material", "ESCREVA A AULA")
	if err != nil {
		t.Fatal(err)
	}
	if tries != 2 || !strings.Contains(systems[1], "[Auto-Correção]\nErro na tentativa anterior: elemento[0] (heading) precisa de 'level' entre 1 e 6\n--- PROMPT ORIGINAL (não modificar) ---\nESCREVA A AULA") {
		t.Fatalf("%d %q", tries, systems)
	}
	if diagram2Tries != 2 {
		t.Fatalf("expected 2 diagram retry attempts, got %d", diagram2Tries)
	}
	if strings.Contains(markdown, "| Conceito |") {
		t.Fatalf("TableFallback must never be emitted: %q", markdown)
	}
	want := "# Limites\n\nVeja a fonte e.\n\n```mermaid\nflowchart TD\na[\"Início\"]\n```\n\n> [!TIP]\n> Dica\n> boa\n\n| a | b |\n|---|---|\n| 1 | |\n\n```go\nx := \"https://exemplo.com\"\n```\n"
	if markdown != want {
		t.Fatalf("got:\n%q\nwant:\n%q", markdown, want)
	}
	if len(events) != 1 || events[0] != "diagram_omitted" {
		t.Fatalf("expected [diagram_omitted], got %v", events)
	}
}

func TestServerPromptsStructure(t *testing.T) {
	if !strings.Contains(ServerLessonPrompt, "Você é o Agente Aula") {
		t.Fatalf("ServerLessonPrompt must keep Agente Aula identity")
	}
	if strings.Contains(ServerLessonPrompt, `"elements"`) || strings.Contains(ServerLessonPrompt, `"suggestion"`) {
		t.Fatalf("ServerLessonPrompt must not use JSON elements/suggestion wrapper")
	}
	if !strings.Contains(ServerLessonPrompt, "<!-- diagram:0") {
		t.Fatalf("ServerLessonPrompt must instruct diagram comment markers")
	}

	if !strings.Contains(ServerExplanationPrompt, "Você é o Agente Explicação") {
		t.Fatalf("ServerExplanationPrompt must keep Agente Explicação identity")
	}
	if strings.Contains(ServerExplanationPrompt, `"elements"`) || strings.Contains(ServerExplanationPrompt, `"suggestion"`) {
		t.Fatalf("ServerExplanationPrompt must not use JSON elements/suggestion wrapper")
	}

	if !strings.Contains(ServerMeetingPrompt, "Você é o Agente Reunião") {
		t.Fatalf("ServerMeetingPrompt must keep Agente Reunião identity")
	}
	if strings.Contains(ServerMeetingPrompt, "NÃO existe lista fixa de seções") || strings.Contains(ServerMeetingPrompt, `"elements"`) {
		t.Fatalf("ServerMeetingPrompt must not include contradictory lesson rules or JSON wrapper")
	}
	if !strings.Contains(ServerMeetingPrompt, "Decisões") || !strings.Contains(ServerMeetingPrompt, "A fazer") || !strings.Contains(ServerMeetingPrompt, "Descartado na reunião") {
		t.Fatalf("ServerMeetingPrompt missing required meeting sections")
	}

	if strings.TrimSpace(ServerOutlinePrompt) == "" {
		t.Fatalf("ServerOutlinePrompt must not be empty")
	}
}

func TestMermaidSanitizeID(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"a", "a"},
		{"inicio", "inicio"},
		{"end", "n_end"},
		{"END", "n_END"},
		{"subgraph", "n_subgraph"},
		{"graph", "n_graph"},
		{"flowchart", "n_flowchart"},
		{"class", "n_class"},
		{"state", "n_state"},
		{"click", "n_click"},
		{"style", "n_style"},
		{"Início do Fluxo", "Inicio_do_Fluxo"},
		{"usuário-final (v2)", "usuario_final_v2"},
		{"Ação & Reação!", "Acao_Reacao"},
		{"   ", ""},
		{"!!!", ""},
	}
	for _, tc := range cases {
		if got := sanitizeID(tc.in); got != tc.want {
			t.Errorf("sanitizeID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMermaidCleanLabel(t *testing.T) {
	got := cleanLabel("Linha 1\nLinha 2 [a] {b} | c; \"d\" (e)")
	for _, bad := range []string{"\n", "\r", "[", "]", "{", "}", "|", ";", `"`, "(", ")"} {
		if strings.Contains(got, bad) {
			t.Errorf("cleanLabel left forbidden char %q in %q", bad, got)
		}
	}
	if !strings.Contains(got, "Linha 1") || !strings.Contains(got, "Linha 2") {
		t.Errorf("cleanLabel lost text: %q", got)
	}
}

func TestMermaidFlowchartSanitizesIDsAndEdgesConsistently(t *testing.T) {
	code, err := Diagram("flowchart", map[string]any{
		"direction": "LR",
		"nodes": []any{
			map[string]any{"id": "Início 1", "text": "Começo [A]\nPasso 1"},
			map[string]any{"id": "end", "text": "Fim | Final;"},
		},
		"links": []any{
			map[string]any{"from": "Início 1", "to": "end", "text": "vai [x] | ok"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(code, `Inicio_1["Começo A Passo 1"]`) {
		t.Fatalf("missing sanitized start node in:\n%s", code)
	}
	if !strings.Contains(code, `n_end["Fim Final,"]`) && !strings.Contains(code, `n_end["Fim Final"]`) {
		t.Fatalf("missing sanitized end node in:\n%s", code)
	}
	if !strings.Contains(code, "Inicio_1 -->|vai x ok| n_end") {
		t.Fatalf("missing sanitized link in:\n%s", code)
	}
}

func TestMermaidFlowchartSubgraphsOnly(t *testing.T) {
	code, err := Diagram("flowchart", map[string]any{
		"direction": "TD",
		"subgraphs": []any{
			map[string]any{
				"id":    "fase 1",
				"title": "Fase [1]",
				"nodes": []any{
					map[string]any{"id": "entrada", "text": "Entrada"},
					map[string]any{"id": "end", "text": "Saída"},
				},
				"links": []any{
					map[string]any{"from": "entrada", "to": "end"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("subgraphs-only flowchart should succeed, got: %v", err)
	}
	if !strings.Contains(code, "subgraph fase_1") {
		t.Fatalf("missing subgraph header:\n%s", code)
	}
	if !strings.Contains(code, "fase_1_entrada --> fase_1_n_end") {
		t.Fatalf("missing sanitized subgraph link:\n%s", code)
	}
}

func TestMermaidFlowchartSubgraphValidatesBeforePrefix(t *testing.T) {
	_, err := Diagram("flowchart", map[string]any{
		"subgraphs": []any{
			map[string]any{
				"id": "sg",
				"nodes": []any{
					map[string]any{"id": "", "text": "Sem ID"},
				},
			},
		},
	})
	if err == nil {
		t.Fatalf("expected error for empty node id inside subgraph")
	}

	_, err = Diagram("flowchart", map[string]any{
		"subgraphs": []any{
			map[string]any{
				"id": "sg",
				"nodes": []any{
					map[string]any{"id": "a", "text": "A"},
				},
				"links": []any{
					map[string]any{"from": "a", "to": ""},
				},
			},
		},
	})
	if err == nil {
		t.Fatalf("expected error for empty link target inside subgraph")
	}
}

func TestMermaidStateDiagramAllowsStartEndMarker(t *testing.T) {
	code, err := Diagram("state", map[string]any{
		"states": []any{
			map[string]any{"id": "Em Análise", "description": "Verificando [dados]"},
			map[string]any{"id": "end", "description": "Concluído"},
		},
		"transitions": []any{
			map[string]any{"from": "[*]", "to": "Em Análise", "description": "inicia"},
			map[string]any{"from": "Em Análise", "to": "end", "description": "aprova"},
			map[string]any{"from": "end", "to": "[*]"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(code, "[*] --> Em_Analise : inicia") {
		t.Fatalf("expected [*] start transition in:\n%s", code)
	}
	if !strings.Contains(code, "Em_Analise --> n_end : aprova") {
		t.Fatalf("expected sanitized state transition in:\n%s", code)
	}
	if !strings.Contains(code, "n_end --> [*]") {
		t.Fatalf("expected [*] end transition in:\n%s", code)
	}
}

func TestMermaidDataListSkipsNonObjects(t *testing.T) {
	code, err := Diagram("flowchart", map[string]any{
		"nodes": []any{
			"stray-string",
			42.0,
			nil,
			map[string]any{"id": "ok", "text": "Válido"},
		},
		"links": []any{
			"bad-link",
			nil,
		},
	})
	if err != nil {
		t.Fatalf("expected non-object list items to be skipped cleanly, got: %v", err)
	}
	if !strings.Contains(code, `ok["Válido"]`) {
		t.Fatalf("missing valid node in:\n%s", code)
	}
}

func TestMermaidERAndTimeline(t *testing.T) {
	erCode, err := Diagram("er", map[string]any{
		"entities": []any{
			map[string]any{
				"name": "Usuário Final",
				"attributes": []any{
					map[string]any{"type": "int", "name": "id", "key": "PK"},
				},
			},
			map[string]any{"name": "Pedido"},
		},
		"relations": []any{
			map[string]any{"from": "Usuário Final", "to": "Pedido", "cardinality": "||--o{", "label": "faz"},
		},
	})
	if err != nil {
		t.Fatalf("er diagram failed: %v", err)
	}
	if !strings.HasPrefix(erCode, "erDiagram\n") || !strings.Contains(erCode, "Usuario_Final ||--o{ Pedido : \"faz\"") {
		t.Fatalf("unexpected er output:\n%s", erCode)
	}

	tlCode, err := Diagram("timeline", map[string]any{
		"title": "História da Web",
		"sections": []any{
			map[string]any{
				"name": "Anos 90",
				"events": []any{
					map[string]any{"period": "1991", "items": []any{"HTML inicial", "HTTP 0.9"}},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("timeline diagram failed: %v", err)
	}
	if !strings.HasPrefix(tlCode, "timeline\n") || !strings.Contains(tlCode, "1991 : HTML inicial : HTTP 0.9") {
		t.Fatalf("unexpected timeline output:\n%s", tlCode)
	}
}

func TestContentDirectStreamingAndDiagrams(t *testing.T) {
	var (
		mu             sync.Mutex
		snapshots      []struct{ phase, md string }
		progressStages []string
		phase1Profile  CallProfile
		diagProfiles   []CallProfile
		inFlight       atomic.Int32
		maxInFlight    atomic.Int32
	)

	ctx := WithProgress(context.Background(), func(stage string, done, total int) {
		mu.Lock()
		progressStages = append(progressStages, stage)
		mu.Unlock()
	})

	chat := func(callCtx context.Context, user, system string, _ int) (string, error) {
		p, _ := CallProfileFromContext(callCtx)
		if system == prompts.Text("DIAGRAM_PROMPT") {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
			inFlight.Add(-1)

			mu.Lock()
			diagProfiles = append(diagProfiles, p)
			mu.Unlock()

			if strings.Contains(user, "Fluxo HTTP") {
				return `{"nodes": [{"id": "req", "text": "Request"}, {"id": "end", "text": "Response"}], "links": [{"from": "req", "to": "end"}]}`, nil
			}
			return `{"actors": [{"id": "cli", "name": "Cliente"}, {"id": "srv", "name": "Servidor"}], "messages": [{"from": "cli", "to": "srv", "text": "GET"}]}`, nil
		}

		mu.Lock()
		phase1Profile = p
		mu.Unlock()

		chunks := []string{
			"# Como o HTTP funciona\n\nVeja [exemplo](https://exemplo.com) na prática.\n\n",
			"<!-- diagram:0 kind=\"flowchart\" hint=\"Fluxo HTTP\" -->\n\n",
			"Texto intermediário.\n\n",
			"<!-- diagram:1 hint='Troca de mensagens' kind=sequence -->\n\n",
			"```go\nurl := \"https://permitido.dev\"\n", // intentionally unclosed fence
		}
		var full strings.Builder
		for _, ch := range chunks {
			full.WriteString(ch)
			if p.OnDelta != nil {
				p.OnDelta(ch)
			}
		}
		return full.String(), nil
	}

	md, err := ContentDirect(ctx, chat, "Material sobre HTTP", "lesson", "Foque em exemplos", func(phase, snap string) {
		mu.Lock()
		snapshots = append(snapshots, struct{ phase, md string }{phase, snap})
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("ContentDirect failed: %v", err)
	}

	if phase1Profile.Stage != "write_lesson" || phase1Profile.Temperature == nil || *phase1Profile.Temperature != 0.65 {
		t.Fatalf("unexpected phase1 profile: %+v", phase1Profile)
	}
	if len(diagProfiles) != 2 {
		t.Fatalf("expected 2 diagram calls, got %d", len(diagProfiles))
	}
	for _, dp := range diagProfiles {
		if dp.Temperature == nil || *dp.Temperature != 0.15 || dp.ReasoningEffort != "none" || !dp.JSONMode {
			t.Fatalf("unexpected diagram profile: %+v", dp)
		}
	}
	if maxInFlight.Load() < 2 {
		t.Fatalf("expected parallel diagram execution, maxInFlight=%d", maxInFlight.Load())
	}

	// Verify writing snapshots and placeholder snapshot were delivered
	writingCount := 0
	sawPlaceholder := false
	for _, s := range snapshots {
		if s.phase == "writing" {
			writingCount++
		}
		if s.phase == "diagrams" && strings.Contains(s.md, "<!-- diagram:0 -->") && strings.Contains(s.md, "<!-- diagram:1 -->") {
			sawPlaceholder = true
		}
	}
	if writingCount < 2 {
		t.Fatalf("expected streaming writing snapshots, got %d", writingCount)
	}
	if !sawPlaceholder {
		t.Fatalf("expected diagrams snapshot with normalized <!-- diagram:N --> placeholders")
	}

	// Verify unclosed code fence was closed, external link outside fence stripped, link inside fence kept
	if strings.Contains(md, "https://exemplo.com") {
		t.Fatalf("external link outside code fence was not stripped:\n%s", md)
	}
	if !strings.Contains(md, `url := "https://permitido.dev"`) {
		t.Fatalf("URL inside code fence should be preserved:\n%s", md)
	}
	if strings.Count(md, "```")%2 != 0 {
		t.Fatalf("unclosed code fence was not closed:\n%s", md)
	}
	if !strings.Contains(md, "```mermaid\nflowchart TD\n") || !strings.Contains(md, "req --> n_end") {
		t.Fatalf("missing rendered flowchart in:\n%s", md)
	}
	if !strings.Contains(md, "```mermaid\nsequenceDiagram\n") {
		t.Fatalf("missing rendered sequence diagram in:\n%s", md)
	}
	if strings.Contains(md, "<!-- diagram:") {
		t.Fatalf("leftover diagram placeholder in final markdown:\n%s", md)
	}

	sawDiagProgress := false
	for _, st := range progressStages {
		if strings.HasPrefix(st, "Desenhando os diagramas (") {
			sawDiagProgress = true
		}
	}
	if !sawDiagProgress {
		t.Fatalf("expected diagram progress reports, got %v", progressStages)
	}
}

func TestContentDirectDiagramFailureNoTableFallback(t *testing.T) {
	var (
		mu       sync.Mutex
		attempts int
		events   []string
	)
	ctx := WithCallProfile(context.Background(), CallProfile{
		OnEvent: func(ev string) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})

	chat := func(_ context.Context, user, system string, _ int) (string, error) {
		if system == prompts.Text("DIAGRAM_PROMPT") {
			mu.Lock()
			attempts++
			mu.Unlock()
			return `not valid json at all`, nil
		}
		return "# Título\n\nAntes.\n\n<!-- diagram:0 kind=\"flowchart\" hint=\"Etapas. A, B, C\" -->\n\nDepois.\n", nil
	}

	md, err := ContentDirect(ctx, chat, "Texto base", "explanation", "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected max 2 attempts per failing diagram, got %d", attempts)
	}
	if strings.Contains(md, "| Conceito |") {
		t.Fatalf("TableFallback must never be produced:\n%s", md)
	}
	if strings.Contains(md, "<!-- diagram:") {
		t.Fatalf("failed diagram marker must be removed cleanly:\n%s", md)
	}
	if !strings.Contains(md, "Antes.") || !strings.Contains(md, "Depois.") {
		t.Fatalf("surrounding prose must be preserved:\n%s", md)
	}
	if len(events) != 1 || events[0] != "diagram_omitted" {
		t.Fatalf("expected degradation event diagram_omitted, got %v", events)
	}
}

func TestContentDirectLongSourceOutlineMapReduce(t *testing.T) {
	// Build a >36k rune document with unique markers in head, middle, and tail.
	pad := strings.Repeat("Conteúdo técnico detalhado sobre sistemas distribuídos e consistência eventual. ", 180)
	longDoc := "# Parte Inicial\nMARCADOR_INICIO_ALPHA\n\n" + pad +
		"\n\n# Parte Central\nMARCADOR_MEIO_BETA\n\n" + pad +
		"\n\n# Parte Final\nMARCADOR_FIM_GAMMA\n\n" + pad
	if len([]rune(longDoc)) <= 36000 {
		t.Fatalf("test fixture too short: %d runes", len([]rune(longDoc)))
	}

	var (
		mu             sync.Mutex
		outlineCalls   int
		outlineProfs   []CallProfile
		phase1User     string
		progressStages []string
	)

	ctx := WithProgress(context.Background(), func(stage string, done, total int) {
		mu.Lock()
		progressStages = append(progressStages, stage)
		mu.Unlock()
	})

	chat := func(callCtx context.Context, user, system string, _ int) (string, error) {
		p, _ := CallProfileFromContext(callCtx)
		if system == ServerOutlinePrompt {
			mu.Lock()
			outlineCalls++
			outlineProfs = append(outlineProfs, p)
			mu.Unlock()
			out := "## Cobertura\n"
			if strings.Contains(user, "MARCADOR_INICIO_ALPHA") {
				out += "- Tópico ALPHA\n"
			}
			if strings.Contains(user, "MARCADOR_MEIO_BETA") {
				out += "- Tópico BETA\n"
			}
			if strings.Contains(user, "MARCADOR_FIM_GAMMA") {
				out += "- Tópico GAMMA\n"
			}
			return out, nil
		}
		mu.Lock()
		phase1User = user
		mu.Unlock()
		return "# Sistemas Distribuídos\n\nCobrindo ALPHA, BETA e GAMMA.\n", nil
	}

	md, err := ContentDirect(ctx, chat, longDoc, "lesson", "Mantenha rigor técnico", nil)
	if err != nil {
		t.Fatalf("ContentDirect long doc failed: %v", err)
	}
	if outlineCalls < 2 {
		t.Fatalf("expected multi-part outline extraction, got %d calls", outlineCalls)
	}
	for _, op := range outlineProfs {
		if op.Temperature == nil || *op.Temperature != 0.2 || op.ReasoningEffort != "none" {
			t.Fatalf("unexpected outline profile: %+v", op)
		}
	}
	for _, marker := range []string{"ALPHA", "BETA", "GAMMA"} {
		if !strings.Contains(phase1User, marker) {
			t.Fatalf("phase 1 user prompt missing balanced coverage marker %s:\n%s", marker, phase1User)
		}
	}
	if !strings.Contains(phase1User, "Mantenha rigor técnico") {
		t.Fatalf("phase 1 user prompt missing instruction")
	}
	sawOutlineProgress := false
	for _, st := range progressStages {
		if strings.HasPrefix(st, "Analisando o material (") {
			sawOutlineProgress = true
		}
	}
	if !sawOutlineProgress {
		t.Fatalf("expected outline progress reports, got %v", progressStages)
	}
	if !strings.Contains(md, "ALPHA") {
		t.Fatalf("unexpected final markdown: %q", md)
	}
}

func TestContentUpgradesLegacyPromptAndAcceptsDirectMarkdown(t *testing.T) {
	var seenSystem string
	chat := func(_ context.Context, user, system string, _ int) (string, error) {
		if system == prompts.Text("DIAGRAM_PROMPT") {
			return `{"nodes": [{"id": "n1", "text": "Passo 1"}], "links": []}`, nil
		}
		seenSystem = system
		return fmt.Sprintf("# Derivadas\n\nA derivada mede taxa de variação.\n\n<!-- diagram:0 kind=\"flowchart\" hint=\"Regra da cadeia\" -->\n"), nil
	}
	md, err := Content(context.Background(), chat, "Cálculo I", prompts.Text("LESSON_PROMPT"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if seenSystem != ServerLessonPrompt {
		t.Fatalf("expected prompts.Text(LESSON_PROMPT) to upgrade to ServerLessonPrompt")
	}
	if !strings.Contains(md, "# Derivadas") || !strings.Contains(md, "```mermaid\nflowchart TD\n") {
		t.Fatalf("unexpected markdown:\n%s", md)
	}
}

func TestContentDirectDiagramCapCodeBlockAndThinkStripping(t *testing.T) {
	var diagCalls atomic.Int32
	chat := func(_ context.Context, user, system string, _ int) (string, error) {
		if system == prompts.Text("DIAGRAM_PROMPT") {
			diagCalls.Add(1)
			return `{"nodes": [{"id": "a", "text": "A"}], "links": []}`, nil
		}
		var b strings.Builder
		b.WriteString("<think>raciocínio interno que não deve vazar</think>\n")
		b.WriteString("# Título\n\n")
		b.WriteString("```markdown\n<!-- diagram:99 kind=\"flowchart\" hint=\"Literal no código\" -->\n```\n\n")
		for i := 0; i < 7; i++ {
			fmt.Fprintf(&b, "<!-- diagram:%d kind=\"flowchart\" hint=\"Diagrama %d\" -->\n\n", i, i)
		}
		return b.String(), nil
	}

	md, err := ContentDirect(context.Background(), chat, "Material", "lesson", "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if diagCalls.Load() != 5 {
		t.Fatalf("expected diagram calls capped at 5, got %d", diagCalls.Load())
	}
	if strings.Contains(md, "raciocínio interno") || strings.Contains(md, "<think>") {
		t.Fatalf("think block leaked into output:\n%s", md)
	}
	if !strings.Contains(md, `<!-- diagram:99 kind="flowchart" hint="Literal no código" -->`) {
		t.Fatalf("diagram marker inside fenced code block must be preserved:\n%s", md)
	}
	if strings.Count(md, "```mermaid") != 5 {
		t.Fatalf("expected 5 rendered mermaid blocks, got %d:\n%s", strings.Count(md, "```mermaid"), md)
	}
}

func TestMermaidSequenceAndClassSanitizeIDs(t *testing.T) {
	seq, err := Diagram("sequence", map[string]any{
		"actors": []any{
			map[string]any{"id": "Usuário Web"},
			map[string]any{"id": "end", "name": "Serviço Final"},
		},
		"messages": []any{
			map[string]any{"from": "Usuário Web", "to": "end", "text": "POST [dados]\nok"},
		},
	})
	if err != nil {
		t.Fatalf("sequence error: %v", err)
	}
	if !strings.Contains(seq, "participant Usuario_Web as Usuário Web") || !strings.Contains(seq, "Usuario_Web->>n_end: POST dados ok") {
		t.Fatalf("unexpected sequence output:\n%s", seq)
	}

	cls, err := Diagram("class", map[string]any{
		"classes": []any{
			map[string]any{"name": "class"},
			map[string]any{"name": "Pedido Online"},
		},
		"relations": []any{
			map[string]any{"from": "Pedido Online", "to": "class", "type": "inheritance"},
		},
	})
	if err != nil {
		t.Fatalf("class error: %v", err)
	}
	if !strings.Contains(cls, "class n_class") || !strings.Contains(cls, "Pedido_Online --|> n_class") {
		t.Fatalf("unexpected class output:\n%s", cls)
	}
}
