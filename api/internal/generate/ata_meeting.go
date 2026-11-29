package generate

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// The Ata by steps in Go (T207; src/lib/generation/ata.ts, meeting-material.ts, summary.ts, tasks.ts): what every part reads (the
// meeting's data, the speech with real names, the screen), the context and glossary pass, the parts and the task survey.

//go:embed ata_prompts.json
var ataPromptsRaw []byte

var ataPrompts = func() struct {
	Prompts map[string]string `json:"prompts"`
	Models  map[string]struct {
		Name   string `json:"name"`
		Prompt string `json:"prompt"`
	} `json:"models"`
} {
	var out struct {
		Prompts map[string]string `json:"prompts"`
		Models  map[string]struct {
			Name   string `json:"name"`
			Prompt string `json:"prompt"`
		} `json:"models"`
	}
	if err := json.Unmarshal(ataPromptsRaw, &out); err != nil {
		panic("ata_prompts.json: " + err.Error())
	}
	return out
}()

// AtaPrompt is an instruction of the Ata (ata-prompts.ts) by name; it panics on a name that does not exist (caught by the tests).
func AtaPrompt(name string) string {
	text, ok := ataPrompts.Prompts[name]
	if !ok {
		panic("ata: no prompt " + name)
	}
	return text
}

// AtaModel is a "Modelo da ata": its name and instruction; ok false when there is none of that id.
func AtaModel(id string) (string, string, bool) {
	model, ok := ataPrompts.Models[id]
	return model.Name, model.Prompt, ok
}

// TextOptions are the knobs of one text pass of the Ata.
type TextOptions struct {
	Max          int
	JSON         bool
	JSONSchema   *transcribe.JSONSchemaSpec
	Temperature  *float64
	SharedPrefix string
	CacheSystem  bool
}

// harmonizeAtaPrompt resolves minor internal contradictions in server-composed Ata prompts
// (consistent 500-word limit, consistent [▸ mm:ss] marker for part-based Atas, and clarifying
// "Você" vs "(você)") without altering the embedded ata_prompts.json used for client parity.
func harmonizeAtaPrompt(prompt string, usePlayMarker bool) string {
	out := strings.ReplaceAll(prompt, "até umas 450 palavras", "até 500 palavras")
	out = strings.ReplaceAll(
		out,
		`Nunca escreva "Você" nem "Falante N".`,
		`Nunca escreva "Você" sozinho como nome de pessoa nem "Falante N" (use sempre o nome real; quando o formato pedir para marcar quem gravou, use "<Nome> (você)").`,
	)
	if usePlayMarker {
		out = strings.ReplaceAll(out, `"[mm:ss] → [mm:ss]"`, `"[▸ mm:ss] → [▸ mm:ss]"`)
		out = strings.ReplaceAll(out, `[mm:ss] → [mm:ss]`, `[▸ mm:ss] → [▸ mm:ss]`)
		out = strings.ReplaceAll(out, `minuto [mm:ss]`, `minuto [▸ mm:ss]`)
		out = strings.ReplaceAll(
			out,
			`Minutos [mm:ss] do tempo da gravação; depois de 60 minutos, [64:28].`,
			`Minutos [▸ mm:ss] do tempo da gravação; depois de 60 minutos, [▸ 64:28] (e após 99 minutos, [▸ 105:12]).`,
		)
	} else {
		out = strings.ReplaceAll(
			out,
			`depois de 60 minutos, [64:28].`,
			`depois de 60 minutos, [64:28] (e após 99 minutos, [105:12]).`,
		)
	}
	return out
}

func ataPartSystem(part string) string {
	return harmonizeAtaPrompt(AtaPrompt("BASE")+"\n\n"+AtaPrompt(partNames[part]), true)
}

func ataModelSystem(prompt string) string {
	return harmonizeAtaPrompt(prompt, false)
}

func ataReviewPrompt() string {
	return AtaPrompt("REVISAR") + "\nSe uma decisão for genuinamente limítrofe ou ambígua, inclua \"incerto\": true no item correspondente (caso contrário omita ou use false)."
}

// AtaAI is the AI the Ata talks to: the text passes (each with the model of its step) and the vision model.
type AtaAI interface {
	HasVision() bool
	Text(ctx context.Context, pass, system, user string, o TextOptions) (string, error)
	See(ctx context.Context, images []string, prompt string, max int) (string, error)
	Models() map[string]string
	Cost() *float64
}

// Json is a loose JSON object as the AI answers it.
type Json = map[string]any

func mmss(s float64) string {
	return fmt.Sprintf("%02d:%02d", int(math.Floor(s/60)), int(math.Floor(math.Mod(s, 60))))
}

var mmssRe = regexp.MustCompile(`(\d{1,3}):(\d{2})`)

func secsOf(value any) float64 {
	found := mmssRe.FindStringSubmatch(jsText(value))
	if found == nil {
		return math.NaN()
	}
	m, _ := strconv.Atoi(found[1])
	s, _ := strconv.Atoi(found[2])
	return float64(m*60 + s)
}

func short(value any, n int) string {
	text := strings.TrimSpace(runsOf.ReplaceAllString(jsText(value), " "))
	if runes := []rune(text); len(runes) > n {
		return string(runes[:n-1]) + "…"
	}
	return text
}

func oneLine(value any) string { return strings.TrimSpace(runsOf.ReplaceAllString(jsText(value), " ")) }

func plainOf(text string) string {
	return strings.TrimSpace(notLetters.ReplaceAllString(transcribe.WithoutAccents(text), " "))
}

var thinking = regexp.MustCompile(`(?is)<think>.*?</think>|<thinking>.*?</thinking>`)

// JSONIn is the JSON of an answer: without <think>/<thinking>, without fences, and a JSON cut by the limit of tokens closed.
func JSONIn(text string) Json {
	return ExtractJSONWithSalvage(text, true)
}

// pool runs `run` on every item, `size` at once, keeping the order of the results.
func pool[T, R any](items []T, size int, run func(item T, index int) (R, error)) ([]R, error) {
	out := make([]R, len(items))
	errs := make([]error, len(items))
	slots := make(chan struct{}, max(1, size))
	var wg sync.WaitGroup
	for i, item := range items {
		wg.Add(1)
		go func(i int, item T) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			out[i], errs[i] = run(item, i)
		}(i, item)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// Speech is a sentence of the meeting: when, who and what.
type Speech struct {
	At, End float64
	Who     string
	Text    string
}

// ScreenGroup is one screen of the meeting with what was read on it.
type ScreenGroup struct {
	At, End float64
	Ats     []float64
	Tela    string
	Resumo  string
	Text    string
}

// Material is what every part of the Ata reads.
type Material struct {
	Recording    transcribe.Recording
	People       []string
	Recorder     string
	Participants string
	Dados        string
	Blocks       []Speech
	Falas        string
	Screen       []ScreenGroup
	Tela         string
	End          float64
	catalogo     string
	catalogoCur  string
}

var (
	noise         = regexp.MustCompile(`(?i)^(\s*(tchau|obrigad[oa]|amém|e aí|hum+|boa noite|até mais|♪[^♪]*)[.,!?…]*\s*)+$`)
	sentenceEnd   = regexp.MustCompile(`[.?!…]["')\]]*$`)
	days          = []string{"domingo", "segunda", "terça", "quarta", "quinta", "sexta", "sábado"}
	microphoneID  = "mic"
	sentenceGapS  = 1.5
	participantRe = regexp.MustCompile(`^Falante \d+$`)
)

func dateOf(d time.Time) string { return d.Format("02/01/2006") }

func spanOf(at, end float64) string {
	if end-at >= 2 {
		return mmss(at) + "–" + mmss(end)
	}
	return mmss(at)
}

// joinBrokenSentences: the pieces of one sentence the labels split word by word are one sentence, of the voice that said most of it.
func joinBrokenSentences(blocks []Speech) []Speech {
	out := []Speech{}
	type count struct {
		who   string
		words int
	}
	words := []count{}
	for _, block := range blocks {
		if n := len(out); n > 0 && !sentenceEnd.MatchString(out[n-1].Text) && block.At-out[n-1].End <= sentenceGapS {
			out[n-1].Text = out[n-1].Text + " " + block.Text
			out[n-1].End = math.Max(out[n-1].End, block.End)
		} else {
			out = append(out, block)
			words = nil
		}
		added := len(strings.Split(block.Text, " "))
		found := false
		for i := range words {
			if words[i].who == block.Who {
				words[i].words += added
				found = true
			}
		}
		if !found {
			words = append(words, count{block.Who, added})
		}
		best := words[0]
		for _, w := range words[1:] {
			if w.words > best.words {
				best = w
			}
		}
		out[len(out)-1].Who = best.who
	}
	return out
}

// MeetingMaterial is the material of the Ata (meetingMaterial); `written` the exact screen terms, after the screen reading.
func MeetingMaterial(rec transcribe.Recording, startedAt time.Time, screen []ScreenGroup, written string) Material {
	nameOf := map[string]string{}
	for _, s := range rec.Speakers {
		nameOf[s.ID] = s.Name
	}
	name := func(id string) string {
		if n, ok := nameOf[id]; ok {
			return n
		}
		return id
	}
	raw := []Speech{}
	for _, b := range rec.Blocks {
		text := strings.TrimSpace(b.Text)
		if text == "" || noise.MatchString(text) {
			continue
		}
		who := "?"
		if b.Speaker != "" {
			who = name(b.Speaker)
		}
		raw = append(raw, Speech{At: b.Start, End: b.End, Who: who, Text: text})
	}
	blocks := joinBrokenSentences(raw)
	people := []string{}
	seen := map[string]bool{}
	for _, b := range blocks {
		if b.Who != "?" && !seen[b.Who] {
			seen[b.Who] = true
			people = append(people, b.Who)
		}
	}
	recorder := ""
	for _, b := range rec.Blocks {
		if b.Speaker == microphoneID {
			recorder = name(microphoneID)
			break
		}
	}
	ordered := []string{}
	for _, p := range people {
		if p != recorder {
			ordered = append(ordered, p)
		}
	}
	if recorder != "" && seen[recorder] {
		ordered = append(ordered, recorder)
	}
	role := func(n string) string {
		if n == recorder {
			return n + " (gravou)"
		}
		return n
	}
	participants := ""
	if len(ordered) > 1 {
		head := []string{}
		for _, p := range ordered[:len(ordered)-1] {
			head = append(head, role(p))
		}
		participants = strings.Join(head, ", ") + " e " + role(ordered[len(ordered)-1])
	} else if len(ordered) == 1 {
		participants = role(ordered[0])
	}
	end := 0.0
	for _, b := range rec.Blocks {
		end = math.Max(end, b.End)
	}
	calendar := []string{}
	for i := 0; i < 15; i++ {
		d := startedAt.AddDate(0, 0, i)
		item := days[d.Weekday()] + " " + dateOf(d)
		if i == 0 {
			item += " (dia da reunião)"
		} else if i == 1 {
			item += " (amanhã)"
		}
		calendar = append(calendar, item)
	}
	who := participants
	if who == "" {
		who = "não identificados"
	}
	dados := fmt.Sprintf("DADOS DA REUNIÃO: %s (%s), %02d:%02d, %d min. Participantes: %s. Calendário: %s.", dateOf(startedAt), days[startedAt.Weekday()], startedAt.Hour(), startedAt.Minute(), max(1, int(math.Round(end/60))), who, strings.Join(calendar, "; "))
	lines := []string{}
	for _, b := range blocks {
		lines = append(lines, mmss(b.At)+" | "+b.Who+": "+b.Text)
	}
	tela := ""
	if len(screen) > 0 {
		rows := []string{}
		for _, g := range screen {
			rows = append(rows, spanOf(g.At, g.End)+" | "+g.Text)
		}
		tela = strings.Join(rows, "\n")
	} else {
		rows := []string{}
		for _, f := range rec.Frames {
			rows = append(rows, mmss(f.At)+" | tela: "+short(f.Text, 400))
		}
		tela = strings.Join(rows, "\n")
		if tela == "" {
			tela = "Sem leitura da tela."
		}
	}
	if written != "" {
		tela += "\n" + written
	}
	catalogo, curto := []string{}, []string{}
	for _, s := range screen {
		catalogo = append(catalogo, spanOf(s.At, s.End)+" | "+s.Tela+" — "+s.Resumo)
		curto = append(curto, spanOf(s.At, s.End)+" | "+s.Tela)
	}
	return Material{Recording: rec, People: people, Recorder: recorder, Participants: participants, Dados: dados, Blocks: blocks, Falas: strings.Join(lines, "\n"), Screen: screen, Tela: tela, End: end, catalogo: strings.Join(catalogo, "\n"), catalogoCur: strings.Join(curto, "\n")}
}

// FalasEntre is the speech between two moments.
func (m Material) FalasEntre(a, z float64) string {
	lines := []string{}
	for _, b := range m.Blocks {
		if b.End >= a && b.At <= z {
			lines = append(lines, mmss(b.At)+" | "+b.Who+": "+b.Text)
		}
	}
	return strings.Join(lines, "\n")
}

func (m Material) screenWhere(keep func(s ScreenGroup) bool) string {
	lines := []string{}
	for _, s := range m.Screen {
		if keep(s) {
			lines = append(lines, spanOf(s.At, s.End)+" | "+s.Text)
		}
	}
	return strings.Join(lines, "\n")
}

// TelaEntre is the screen read between two moments (falls back to transcription frames when no fresh screen reading ran).
func (m Material) TelaEntre(a, z float64) string {
	if len(m.Screen) == 0 && len(m.Recording.Frames) > 0 {
		lines := []string{}
		for _, f := range m.Recording.Frames {
			if f.At >= a && f.At <= z {
				lines = append(lines, mmss(f.At)+" | tela: "+short(f.Text, 400))
			}
		}
		return strings.Join(lines, "\n")
	}
	return m.screenWhere(func(s ScreenGroup) bool { return s.End >= a && s.At <= z })
}

// TelaJanelas is the screen read around these moments (falls back to transcription frames when no fresh screen reading ran).
func (m Material) TelaJanelas(moments []float64) string {
	if len(m.Screen) == 0 && len(m.Recording.Frames) > 0 {
		lines := []string{}
		for _, f := range m.Recording.Frames {
			for _, at := range moments {
				if f.At >= at-60 && f.At <= at+20 {
					lines = append(lines, mmss(f.At)+" | tela: "+short(f.Text, 400))
					break
				}
			}
		}
		return strings.Join(lines, "\n")
	}
	return m.screenWhere(func(s ScreenGroup) bool {
		for _, at := range moments {
			if s.End >= at-60 && s.At <= at+20 {
				return true
			}
		}
		return false
	})
}

// Context is the context and glossary of the meeting, as each pass reads it.
type Context struct {
	Brief         Json
	Contexto      string
	ContextoCurto string
	Glossario     string
	ContextoGeral string
}

func listOfJSON(value any) []Json { return itemsOf(value) }

func stringsIn(value any) []string {
	out := []string{}
	for _, item := range anyList(value) {
		out = append(out, jsText(item))
	}
	return out
}

// SharedContext returns the stable shared prefix (meeting data, spoken turns and screen reading)
// reused identically across Ata passes for provider prompt caching.
func (m Material) SharedContext() string {
	return m.Dados + "\n\nFALAS:\n" + m.Falas + "\n\nLEITURA DA TELA:\n" + m.Tela
}

var finalStateKeys = []string{
	"assuntos",
	"compromissos",
	"prazos",
	"pedidos_sem_aceite",
	"nao_ficou_claro",
	"conflitos_com_a_tela",
}

func validFinalState(obj Json) bool {
	if obj == nil {
		return false
	}
	for _, key := range finalStateKeys {
		if _, ok := obj[key]; ok {
			return true
		}
	}
	return false
}

var ataFinalStateSchema = &transcribe.JSONSchemaSpec{
	Name: "ata_final_state",
	Schema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"assuntos": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"assunto":      map[string]any{"type": "string"},
						"importancia":  map[string]any{"type": "string"},
						"passos":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"estado_final": map[string]any{"type": "string"},
						"descartado": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"era":     map[string]any{"type": "string"},
									"ficou":   map[string]any{"type": "string"},
									"minutos": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								},
							},
						},
					},
				},
			},
			"prazos": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"o_que":       map[string]any{"type": "string"},
						"prazo_dito":  map[string]any{"type": "string"},
						"minuto":      map[string]any{"type": "string"},
						"vale_no_fim": map[string]any{"type": "boolean"},
						"mudou":       map[string]any{"type": "string"},
					},
				},
			},
			"compromissos": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"quem":        map[string]any{"type": "string"},
						"o_que":       map[string]any{"type": "string"},
						"prazo":       map[string]any{"type": "string"},
						"minuto":      map[string]any{"type": "string"},
						"vale_no_fim": map[string]any{"type": "boolean"},
						"mudou":       map[string]any{"type": "string"},
					},
				},
			},
			"pedidos_sem_aceite": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"o_que":      map[string]any{"type": "string"},
						"pedido_por": map[string]any{"type": "string"},
						"minuto":     map[string]any{"type": "string"},
					},
				},
			},
			"nao_ficou_claro":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"conflitos_com_a_tela": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		},
	},
}

// UnderstandMeeting is the context and glossary pass, with the internal timeline beside it (understandMeeting).
func UnderstandMeeting(ctx context.Context, m Material, ai AtaAI) (Context, error) {
	shared := m.SharedContext()
	var brief Json
	var briefErr error
	var timeline Json
	var timelineErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		answer, err := ai.Text(ctx, "context", AtaPrompt("ENTENDER"), "Produza o JSON de CONTEXTO e GLOSSÁRIO desta reunião conforme as instruções.", TextOptions{
			Max:          8000,
			JSON:         true,
			SharedPrefix: shared,
			CacheSystem:  true,
		})
		brief, briefErr = JSONIn(answer), err
	}()
	go func() {
		defer wg.Done()
		temp := 0.15
		promptsByAttempt := []string{
			"Produza o JSON do ESTADO FINAL (linha do tempo interna) desta reunião conforme as instruções.",
			"A resposta anterior não trouxe um JSON estruturado válido do ESTADO FINAL. Devolva SOMENTE um objeto JSON válido com as chaves esperadas (assuntos, prazos, compromissos, pedidos_sem_aceite, nao_ficou_claro, conflitos_com_a_tela), usando listas vazias [] quando não houver itens.",
		}
		var lastErr error
		for attempt, prompt := range promptsByAttempt {
			if attempt > 0 {
				emitDegradation(ctx, "final_state_retried")
			}
			answer, err := ai.Text(ctx, "context", AtaPrompt("ESTADO_FINAL"), prompt, TextOptions{
				Max:          8000,
				JSON:         true,
				JSONSchema:   ataFinalStateSchema,
				Temperature:  &temp,
				SharedPrefix: shared,
				CacheSystem:  true,
			})
			if err != nil {
				lastErr = err
				if cancelled(ctx, err) {
					timelineErr = err
					return
				}
				continue
			}
			if found := JSONIn(answer); validFinalState(found) {
				timeline = found
				return
			}
			lastErr = fmt.Errorf("estado final da reunião não retornou JSON estruturado válido")
		}
		if lastErr != nil {
			timelineErr = lastErr
		} else {
			timelineErr = fmt.Errorf("estado final da reunião não retornou JSON estruturado válido")
		}
	}()
	wg.Wait()
	if briefErr != nil {
		return Context{}, briefErr
	}
	if timelineErr != nil {
		return Context{}, timelineErr
	}
	if ctx.Err() != nil {
		return Context{}, ctx.Err()
	}
	if brief == nil {
		brief = Json{}
	}
	return contextOf(brief, m, timeline), nil
}

func minutesOf(value any) string {
	list, ok := value.([]any)
	if !ok {
		return ""
	}
	out := []string{}
	for _, item := range list {
		if text := jsText(item); text != "" {
			out = append(out, text)
		}
	}
	return strings.Join(out, " → ")
}

// finalState is the final state of the meeting, as every writer reads it.
func finalState(timeline Json) string {
	if timeline == nil {
		return ""
	}
	subjects := []string{}
	for _, a := range listOfJSON(timeline["assuntos"]) {
		dropped := []string{}
		for _, d := range listOfJSON(a["descartado"]) {
			item := oneLine(d["era"]) + " → " + oneLine(d["ficou"])
			if minutes := minutesOf(d["minutos"]); minutes != "" {
				item += " (" + minutes + ")"
			}
			dropped = append(dropped, item)
		}
		importance := []rune(jsText(a["importancia"]))
		mark := "?"
		if len(importance) > 0 {
			mark = string(importance[0])
		}
		line := "- [" + mark + "] " + oneLine(a["assunto"]) + ": " + oneLine(a["estado_final"])
		if len(dropped) > 0 {
			line += " Descartado: " + strings.Join(dropped, "; ") + "."
		}
		subjects = append(subjects, line)
	}
	deadlines := []string{}
	for _, d := range listOfJSON(timeline["prazos"]) {
		if d["vale_no_fim"] != false {
			continue
		}
		item := oneLine(d["o_que"]) + " · " + oneLine(d["prazo_dito"]) + " · " + oneLine(d["minuto"])
		if changed := oneLine(d["mudou"]); changed != "" {
			item += " (" + changed + ")"
		}
		deadlines = append(deadlines, item)
	}
	line := func(c Json) string {
		deadline := oneLine(c["prazo"])
		if deadline == "" {
			deadline = "sem prazo"
		}
		item := oneLine(c["quem"]) + ": " + oneLine(c["o_que"]) + " · " + deadline + " · " + oneLine(c["minuto"])
		if changed := oneLine(c["mudou"]); changed != "" {
			item += " (" + changed + ")"
		}
		return item
	}
	valid, gone := []string{}, []string{}
	for _, c := range listOfJSON(timeline["compromissos"]) {
		if c["vale_no_fim"] == false {
			gone = append(gone, line(c))
		} else {
			valid = append(valid, line(c))
		}
	}
	asked := []string{}
	for _, p := range listOfJSON(timeline["pedidos_sem_aceite"]) {
		by := oneLine(p["pedido_por"])
		if by == "" {
			by = "?"
		}
		asked = append(asked, oneLine(p["o_que"])+" (pedido por "+by+", "+oneLine(p["minuto"])+")")
	}
	loose := func(key string) []string {
		out := []string{}
		for _, item := range anyList(timeline[key]) {
			if text := oneLine(jsText(item)); text != "" {
				out = append(out, text)
			}
		}
		return out
	}
	parts := []string{"ESTADO FINAL DA REUNIÃO (linha do tempo interna; vale acima do que foi dito antes, e não é para copiar):"}
	if len(deadlines) > 0 {
		parts = append(parts, "Prazos que NÃO valem mais (decisão: vai no topo): "+strings.Join(deadlines, " | "))
	}
	parts = append(parts, subjects...)
	if len(valid) > 0 {
		parts = append(parts, "Compromissos que valem no fim: "+strings.Join(valid, " | "))
	}
	if len(gone) > 0 {
		parts = append(parts, "Compromissos que NÃO valem mais: "+strings.Join(gone, " | "))
	}
	if len(asked) > 0 {
		parts = append(parts, "Pedidos sem aceite: "+strings.Join(asked, " | "))
	}
	if items := loose("nao_ficou_claro"); len(items) > 0 {
		parts = append(parts, "Não ficou claro: "+strings.Join(items, " | "))
	}
	if items := loose("conflitos_com_a_tela"); len(items) > 0 {
		parts = append(parts, "Conflitos com a tela: "+strings.Join(items, " | "))
	}
	return strings.Join(parts, "\n")
}

func orEmpty(value any) string {
	if value == nil {
		return ""
	}
	return jsText(value)
}

func contextOf(brief Json, m Material, timeline Json) Context {
	state := finalState(timeline)
	withState := func(text string) string {
		if state != "" {
			return text + "\n" + state
		}
		return text
	}
	pessoas := listOfJSON(brief["pessoas"])
	glossario := listOfJSON(brief["glossario"])
	people := []string{}
	for _, p := range pessoas {
		item := jsText(p["nome"]) + " (" + orEmpty(p["papel"])
		if p["participou"] == false {
			item += ", não participou"
		}
		people = append(people, item+")")
	}
	telas := []string{}
	for _, t := range listOfJSON(brief["telas"]) {
		telas = append(telas, jsText(t["nome"])+" ["+orEmpty(t["caminho"])+"] "+orEmpty(t["o_que_tem"])+" ("+strings.Join(stringsIn(t["momentos"]), ", ")+")")
	}
	cards := func(long bool) string {
		out := []string{}
		for _, c := range listOfJSON(brief["cartoes"]) {
			item := jsText(c["numero"]) + ` "` + jsText(c["titulo"]) + `" resp. ` + strings.Join(stringsIn(c["responsaveis"]), ", ") + " prazo " + orEmpty(c["prazo"])
			if long {
				item += " — " + orEmpty(c["descricao"])
			}
			out = append(out, item+" ("+orEmpty(c["momento"])+")")
		}
		if long {
			return strings.Join(out, "\n  ")
		}
		return strings.Join(out, "; ")
	}
	gloss := func(long bool) string {
		out := []string{}
		for _, g := range glossario {
			item := jsText(g["termo"])
			if heard := stringsIn(g["ouvido_como"]); len(heard) > 0 {
				item += " (ouvido: " + strings.Join(heard, ", ") + ")"
			}
			if long {
				item += ": " + orEmpty(g["significado"])
			}
			out = append(out, item)
		}
		if long {
			return strings.Join(out, "\n  ")
		}
		return strings.Join(out, "; ")
	}
	misread := []string{}
	for _, e := range listOfJSON(brief["erros_de_leitura_da_tela"]) {
		misread = append(misread, jsText(e["lido"])+" → "+jsText(e["certo"]))
	}
	errorsRead := strings.Join(misread, "; ")
	if errorsRead == "" {
		errorsRead = "nenhum"
	}
	assunto, contexto := orEmpty(brief["assunto"]), orEmpty(brief["contexto"])
	full := strings.Join([]string{"CONTEXTO:", "Assunto: " + assunto, contexto, "Pessoas: " + strings.Join(people, "; "), "Telas: " + strings.Join(telas, "\n  "), "Cartões: " + cards(true), "Glossário: " + gloss(true), "Erros de leitura da tela: " + errorsRead}, "\n")
	curto := strings.Join([]string{"CONTEXTO:", "Assunto: " + assunto, contexto, "Pessoas: " + strings.Join(people, "; "), "Cartões: " + cards(false), "Glossário: " + gloss(false)}, "\n")
	heardText := " " + plainOf(m.Falas) + " "
	heardForms := func(g Json) []string {
		out := []string{}
		for _, o := range stringsIn(g["ouvido_como"]) {
			if p := plainOf(o); p != "" && p != plainOf(jsText(g["termo"])) && strings.Contains(heardText, " "+p+" ") {
				out = append(out, o)
			}
		}
		return out
	}
	glossText := []string{}
	for _, g := range glossario {
		item := "- " + jsText(g["termo"])
		if forms := heardForms(g); len(forms) > 0 {
			item += " (a transcrição escreve: " + strings.Join(forms, ", ") + ")"
		}
		glossText = append(glossText, item+": "+orEmpty(g["significado"]))
	}
	generalPeople := []string{}
	for _, p := range pessoas {
		first := strings.Split(jsText(p["nome"]), " ")[0]
		if p["participou"] != false || strings.Contains(m.Falas, first) {
			generalPeople = append(generalPeople, jsText(p["nome"])+" ("+orEmpty(p["papel"])+")")
		}
	}
	general := strings.Join([]string{"CONTEXTO:", "Assunto: " + assunto, contexto, "Pessoas: " + strings.Join(generalPeople, "; "), "GLOSSÁRIO (com o que a transcrição escreveu errado):\n" + strings.Join(glossText, "\n")}, "\n")
	return Context{Brief: brief, Contexto: withState(full), ContextoCurto: withState(curto), Glossario: strings.Join(glossText, "\n"), ContextoGeral: withState(general)}
}

// AccentNames puts back the accents of known names ("Natalia Lenza" read on a card becomes "Natália Lenza").
func AccentNames(doc string, names []string) string {
	out := doc
	seen := map[string]bool{}
	for _, name := range names {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		stripped := transcribe.WithoutAccents(name)
		// only the accents go: keep the case of the name
		stripped = withCase(name, stripped)
		if stripped == name {
			continue
		}
		out = regexp.MustCompile(`\b`+regexp.QuoteMeta(stripped)+`\b`).ReplaceAllLiteralString(out, name)
	}
	return out
}

func withCase(original, lower string) string {
	or, lr := []rune(original), []rune(lower)
	if len(or) != len(lr) {
		return lower
	}
	for i, r := range or {
		if strings.ToUpper(string(r)) == string(r) && strings.ToLower(string(r)) != string(r) {
			lr[i] = []rune(strings.ToUpper(string(lr[i])))[0]
		}
	}
	return string(lr)
}

var momentRef = regexp.MustCompile(`\[▸\s*([^\]]+)\]`)

// LinkMoments turns "[▸ mm:ss]" into links the note's player understands.
func LinkMoments(s string) string {
	var out strings.Builder
	last := 0
	for _, at := range momentRef.FindAllStringSubmatchIndex(s, -1) {
		if at[1] < len(s) && s[at[1]] == '(' {
			continue
		}
		inner := s[at[2]:at[3]]
		links := []string{}
		for _, found := range mmssRe.FindAllStringSubmatch(inner, -1) {
			m, _ := strconv.Atoi(found[1])
			sec, _ := strconv.Atoi(found[2])
			minute := found[1]
			if len(minute) < 2 {
				minute = "0" + minute
			}
			links = append(links, fmt.Sprintf("[▸ %s:%s](#t=%d)", minute, found[2], m*60+sec))
		}
		out.WriteString(s[last:at[0]])
		if len(links) > 0 {
			out.WriteString(strings.Join(links, " "))
		} else {
			out.WriteString(s[at[0]:at[1]])
		}
		last = at[1]
	}
	out.WriteString(s[last:])
	return out.String()
}

func sortedFloats(values []float64) []float64 {
	out := append([]float64(nil), values...)
	sort.Float64s(out)
	return out
}
