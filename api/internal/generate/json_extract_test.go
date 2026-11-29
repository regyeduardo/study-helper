package generate

import (
	"testing"
)

func TestExtractJSONRobust(t *testing.T) {
	t.Run("unbalanced braces inside code and latex strings", func(t *testing.T) {
		raw := `{"cartoes":[{"frente":"Como declarar função em Go?","verso":"Use func f() { return } ou bloco incompleto: if x { e fórmula \\frac{1}{2} + \\{"}]}`
		got := ExtractJSON(raw)
		if got == nil {
			t.Fatal("expected valid JSON object despite unbalanced braces in string values")
		}
		cards, ok := got["cartoes"].([]any)
		if !ok || len(cards) != 1 {
			t.Fatalf("expected 1 card, got %#v", got["cartoes"])
		}
	})

	t.Run("strips closed think block with json-like content inside", func(t *testing.T) {
		raw := `<think>Vou montar o formato {errado: sem aspas} e pensar em {"falso": 1}</think>
Aqui está o resultado:
` + "```json\n" + `{"nome":"Algoritmos de Grafos","cartoes":[{"frente":"BFS","verso":"Busca em largura"}]}` + "\n```"
		got := ExtractJSON(raw)
		if got == nil {
			t.Fatal("expected JSON after think block")
		}
		if got["nome"] != "Algoritmos de Grafos" {
			t.Fatalf("expected nome='Algoritmos de Grafos', got %#v", got["nome"])
		}
	})

	t.Run("strips unclosed thinking tag before json", func(t *testing.T) {
		raw := `<thinking>Analisando o conteúdo com {chaves soltas}
{"nome":"Título Real","tags":["go","concorrência"]}`
		got := ExtractJSON(raw)
		if got == nil || got["nome"] != "Título Real" {
			t.Fatalf("expected JSON after unclosed thinking tag, got %#v", got)
		}
	})

	t.Run("skips invalid first brace block and finds valid json later", func(t *testing.T) {
		raw := `Conforme pedido para o objeto {exemplo_invalido}, segue o resultado:
{"ok":true,"valor":"func() { return 1 }"}
Fim da resposta {nota}.`
		got := ExtractJSON(raw)
		if got == nil || got["ok"] != true {
			t.Fatalf("expected second valid JSON object, got %#v", got)
		}
	})

	t.Run("salvages truncated json when allowed", func(t *testing.T) {
		raw := `{"assuntos":[{"titulo":"Deploy","status":"ativo"},{"titulo":"Cortado`
		if got := ExtractJSONWithSalvage(raw, false); got != nil {
			t.Fatalf("expected nil when salvage disabled, got %#v", got)
		}
		got := ExtractJSONWithSalvage(raw, true)
		if got == nil {
			t.Fatal("expected salvaged object when allowSalvage=true")
		}
		items, ok := got["assuntos"].([]any)
		if !ok || len(items) == 0 {
			t.Fatalf("expected salvaged assuntos array, got %#v", got["assuntos"])
		}
	})
}
