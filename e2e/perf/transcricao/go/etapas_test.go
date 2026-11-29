package transcribe

// T208 (SC-015, FR-083): a transcrição no Go etapa por etapa, para achar onde se perdem palavras. Não fica no pacote do repositório:
// e2e/perf/transcricao/medir-etapas.sh copia este arquivo para uma cópia de api/ e roda. Cada etapa sai como a parte "transcript" de
// uma nota ({recording: {blocks}}), para o avaliador (avaliar.mjs) medir todas com a mesma régua:
//   tempos.json   só as palavras do Whisper (os tempos)
//   ouvinte.json  só o texto do modelo que ouve
//   juntado.json  o texto sobre os tempos, como Run junta (WordsInSpeech + AlignWords + BlocksFromWords)
//   revisado.json depois da revisão (Polish), com o modelo do título
// Variantes por ambiente: ESTUDO_ETAPAS_TEMPOS, ESTUDO_ETAPAS_OUVINTE, ESTUDO_ETAPAS_PARTE (segundos); ESTUDO_ETAPAS_VOZES guarda as
// vozes da separação (pagas uma vez por mídia).

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEtapas(t *testing.T) {
	media, out := os.Getenv("ESTUDO_ETAPAS_MIDIA"), os.Getenv("ESTUDO_ETAPAS_SAIDA")
	if media == "" || out == "" {
		t.Skip("sem ESTUDO_ETAPAS_MIDIA e ESTUDO_ETAPAS_SAIDA")
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	seconds, _ := strconv.Atoi(os.Getenv("ESTUDO_ETAPAS_PARTE"))
	cfg := Config{Keys: map[string]string{"deepinfra": os.Getenv("DEEPINFRA_API_KEY"), "openrouter": os.Getenv("OPENROUTER_API_KEY")}, Language: "pt",
		TimesModel: os.Getenv("ESTUDO_ETAPAS_TEMPOS"), Listener: os.Getenv("ESTUDO_ETAPAS_OUVINTE"), PartSeconds: seconds}.withDefaults()
	ctx := context.Background()
	cut, err := Cut(ctx, cfg.FFmpeg, media, t.TempDir(), cfg.PartSeconds)
	if err != nil {
		t.Fatal(err)
	}
	spent := &spending{}
	started := time.Now()
	type heard struct {
		Start, End float64
		Times      []Word
		Text       string
		Error      string
	}
	parts := make([]heard, len(cut.Parts))
	var wg sync.WaitGroup
	for k, part := range cut.Parts {
		wg.Add(2)
		parts[k].Start, parts[k].End = part.Start, part.End
		go func() {
			defer wg.Done()
			times, err := cfg.whisper(ctx, part, k, len(cut.Parts), spent)
			if err != nil {
				parts[k].Error += "whisper: " + err.Error() + " "
			}
			parts[k].Times = times
		}()
		go func() {
			defer wg.Done()
			text, err := cfg.listen(ctx, part, cut.Format, spent)
			if err != nil {
				parts[k].Error += "ouvinte: " + err.Error()
			}
			parts[k].Text = text
		}()
	}
	wg.Wait()
	heardIn := time.Since(started)

	var turns []Turn
	voices := os.Getenv("ESTUDO_ETAPAS_VOZES")
	if raw, err := os.ReadFile(voices); err == nil {
		_ = json.Unmarshal(raw, &turns)
	} else {
		turns, err = cfg.splitVoices(ctx, cut, spent)
		if err != nil {
			t.Fatal(err)
		}
		if voices != "" {
			raw, _ := json.Marshal(turns)
			_ = os.WriteFile(voices, raw, 0o600)
		}
	}

	write := func(name string, rec Recording) {
		raw, _ := json.MarshalIndent(map[string]any{"recording": rec}, "", " ")
		if err := os.WriteFile(filepath.Join(out, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	allTimes, listened, joined := []Word{}, []Block{}, []Word{}
	for k, part := range cut.Parts {
		allTimes = append(allTimes, parts[k].Times...)
		listened = append(listened, Block{Speaker: "?", Start: part.Start, End: part.End, Text: parts[k].Text})
		base := parts[k].Times
		if spoken := WordsInSpeech(base, turns); len(spoken)*2 >= len(base) {
			base = spoken
		}
		joined = append(joined, AlignWords(base, parts[k].Text, part.Start, part.Start+float64(cfg.PartSeconds))...)
	}
	timesBlocks := BlocksFromWords(allTimes, turns, nil)
	write("tempos.json", Recording{Blocks: timesBlocks, Speakers: SpeakersOf(timesBlocks, "")})
	write("ouvinte.json", Recording{Blocks: listened})
	blocks := BlocksFromWords(joined, turns, nil)
	rec := Recording{Blocks: blocks, Speakers: SpeakersOf(blocks, "")}
	write("juntado.json", rec)
	raw, _ := json.MarshalIndent(parts, "", " ")
	_ = os.WriteFile(filepath.Join(out, "partes.json"), raw, 0o600)

	reviewed := 0.0
	if os.Getenv("ESTUDO_ETAPAS_REVISAR") != "" {
		chat := cfg.ChatWith("deepinfra", "deepseek-ai/DeepSeek-V4-Flash-0731", func(usd float64) { reviewed += usd })
		polished, _ := Polish(ctx, rec, chat, "", "")
		write("revisado.json", polished)
	}
	summary, _ := json.Marshal(map[string]any{"partes": len(cut.Parts), "segundos_ouvir": heardIn.Seconds(), "custo_usd": spent.usd + reviewed, "tempos": cfg.TimesModel, "ouvinte": cfg.Listener, "parte_s": cfg.PartSeconds,
		"erros": strings.TrimSpace(func() string {
			s := ""
			for _, p := range parts {
				s += p.Error
			}
			return s
		}())})
	_ = os.WriteFile(filepath.Join(out, "etapas.medida.json"), summary, 0o600)
	t.Logf("%s", summary)
}
