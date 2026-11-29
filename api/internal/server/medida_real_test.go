package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/blobs"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T208 (SC-012 a SC-014): a medida de ponta a ponta no backend em Go, com a IA de verdade. A gravação de 1h30 (ESTUDO_MEDIDA_MIDIA) é
// transcrita com a leitura da tela pelo trabalho da conta, do pedido à nota pronta; depois (ESTUDO_MEDIDA_GERAR=1) a Ata, a Aula e a
// Prova, cada uma com o tempo, o custo e o pico de memória do processo (VmHWM, zerado entre as tarefas) e o do maior ffmpeg (getrusage
// dos filhos). O custo é o que os serviços disseram em cada resposta. As partes da nota e a mídia ficam num disco (ESTUDO_MEDIDA_DISCO),
// como no R2, nunca na memória medida. Com ESTUDO_MEDIDA_MARCAS (a pasta que TestMedidaPrepararMarcas fez), a gravação é a do app, com as
// telas marcadas; sem ela, um vídeo de fora. Sem ESTUDO_MEDIDA_MIDIA, pula. Roda travado, com o temporário num disco (tmpfs conta como
// memória):
//
//	go test -c -o medida ./internal/server
//	TMPDIR=<disco> ESTUDO_MEDIDA_MIDIA=<reunião.webm> ESTUDO_MEDIDA_DISCO=<disco> ESTUDO_MEDIDA_SAIDA=<pasta> systemd-run --user --scope \
//	  -p MemoryMax=256M -p MemorySwapMax=0 -p CPUQuota=100% ./medida -test.run TestMedidaReal -test.v -test.timeout 60m
//
// As chaves vêm de DEEPINFRA_API_KEY e OPENROUTER_API_KEY; os modelos, da escolha de produção de 28/11 (ESTUDO_MEDIDA_USOS troca).

const productionUses = `{"defaults":{"estudo":"deepinfra::deepseek-ai/DeepSeek-V4-Flash-0731","aula":"deepinfra::deepseek-ai/DeepSeek-V4-Flash-0731","explicacao":"deepinfra::deepseek-ai/DeepSeek-V4-Flash-0731","prova":"deepinfra::deepseek-ai/DeepSeek-V4-Flash-0731","web":"openrouter::deepseek/deepseek-v4-flash-0731","cartoes":"deepinfra::deepseek-ai/DeepSeek-V4-Flash-0731","mapa":"deepinfra::deepseek-ai/DeepSeek-V4-Flash-0731","tutor":"deepinfra::deepseek-ai/DeepSeek-V4-Flash-0731","curso":"deepinfra::deepseek-ai/DeepSeek-V4-Flash-0731","titulo":"deepinfra::deepseek-ai/DeepSeek-V4-Flash-0731","midia":"deepinfra::XiaomiMiMo/MiMo-V2.6-Flash","transcricao":"deepinfra::openai/whisper-large-v3-turbo","tela":"openrouter::google/gemini-3.8-flash","ata":"openrouter::openai/gpt-6-luna"},"models":[{"uid":"deepinfra::deepseek-ai/DeepSeek-V4-Flash-0731","pid":"deepinfra","mid":"deepseek-ai/DeepSeek-V4-Flash-0731"},{"uid":"openrouter::deepseek/deepseek-v4-flash-0731","pid":"openrouter","mid":"deepseek/deepseek-v4-flash-0731"},{"uid":"deepinfra::XiaomiMiMo/MiMo-V2.6-Flash","pid":"deepinfra","mid":"XiaomiMiMo/MiMo-V2.6-Flash"},{"uid":"deepinfra::openai/whisper-large-v3-turbo","pid":"deepinfra","mid":"openai/whisper-large-v3-turbo"},{"uid":"openrouter::google/gemini-3.8-flash","pid":"openrouter","mid":"google/gemini-3.8-flash"},{"uid":"openrouter::openai/gpt-6-luna","pid":"openrouter","mid":"openai/gpt-6-luna"}],"providers":[{"id":"deepinfra","type":"deepinfra"},{"id":"openrouter","type":"openrouter"}],"steps":{}}`

// diskBlobs keeps the objects in a folder, as R2 would keep them away from the server, and serves the recording from its file.
type diskBlobs struct {
	*blobs.Memory
	dir, mediaKey, media string
}

func (d diskBlobs) path(key string) string { return filepath.Join(d.dir, filepath.FromSlash(key)) }

func (d diskBlobs) Put(_ context.Context, key string, body []byte, _ string, _ map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(d.path(key)), 0o700); err != nil {
		return err
	}
	return os.WriteFile(d.path(key), body, 0o600)
}

func (d diskBlobs) Get(_ context.Context, key string, _ *blobs.Range) (io.ReadCloser, blobs.Info, error) {
	path := d.path(key)
	if key == d.mediaKey {
		path = d.media
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, blobs.Info{}, blobs.ErrNotFound
	}
	stat, _ := file.Stat()
	return file, blobs.Info{Size: stat.Size()}, nil
}

func (d diskBlobs) Head(_ context.Context, key string) (blobs.Info, error) {
	path := d.path(key)
	if key == d.mediaKey {
		path = d.media
	}
	stat, err := os.Stat(path)
	if err != nil {
		return blobs.Info{}, blobs.ErrNotFound
	}
	return blobs.Info{Size: stat.Size()}, nil
}

func (d diskBlobs) Delete(_ context.Context, key string) error {
	_ = os.Remove(d.path(key))
	return nil
}

func (d diskBlobs) List(_ context.Context, prefix string) ([]blobs.Object, error) {
	out := []blobs.Object{}
	_ = filepath.Walk(d.dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		key := filepath.ToSlash(strings.TrimPrefix(path, d.dir+string(filepath.Separator)))
		if strings.HasPrefix(key, prefix) {
			out = append(out, blobs.Object{Key: key, Size: info.Size()})
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// billed adds up what each service said a call cost (OpenRouter usage.cost, DeepInfra usage.estimated_cost or inference_status.cost).
type billed struct {
	mu      sync.Mutex
	usd     float64
	calls   int
	plain   int // answers with no cost in them
	byModel map[string]float64
	counted map[string]int
}

func (b *billed) take() (float64, int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	usd, calls, plain := b.usd, b.calls, b.plain
	b.usd, b.calls, b.plain = 0, 0, 0
	return usd, calls, plain
}

// models is what each model cost and how many calls, since the last time.
func (b *billed) models() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]string{}
	for model, usd := range b.byModel {
		out[model] = fmt.Sprintf("US$ %.4f em %d chamadas", usd, b.counted[model])
	}
	b.byModel, b.counted = map[string]float64{}, map[string]int{}
	return out
}

type billedBody struct {
	io.ReadCloser
	seen bytes.Buffer
	bill *billed
}

func (b *billedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if room := 1<<20 - b.seen.Len(); room > 0 {
		b.seen.Write(p[:min(n, room)])
	}
	return n, err
}

func (b *billedBody) Close() error {
	var answer struct {
		Model string `json:"model"`
		Usage struct {
			Cost          *float64 `json:"cost"`
			EstimatedCost *float64 `json:"estimated_cost"`
		} `json:"usage"`
		Status struct {
			Cost *float64 `json:"cost"`
		} `json:"inference_status"`
	}
	_ = json.Unmarshal(b.seen.Bytes(), &answer)
	b.bill.mu.Lock()
	b.bill.calls++
	cost := 0.0
	switch {
	case answer.Usage.Cost != nil:
		cost = *answer.Usage.Cost
	case answer.Usage.EstimatedCost != nil:
		cost = *answer.Usage.EstimatedCost
	case answer.Status.Cost != nil:
		cost = *answer.Status.Cost
	default:
		b.bill.plain++
	}
	b.bill.usd += cost
	model := answer.Model
	if model == "" {
		model = "(sem nome: Whisper ou separação de vozes)"
	}
	if b.bill.byModel == nil {
		b.bill.byModel, b.bill.counted = map[string]float64{}, map[string]int{}
	}
	b.bill.byModel[model] += cost
	b.bill.counted[model]++
	b.bill.mu.Unlock()
	return b.ReadCloser.Close()
}

type billing struct{ bill *billed }

func (t billing) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && res.StatusCode < 300 {
		res.Body = &billedBody{ReadCloser: res.Body, bill: t.bill}
	}
	return res, err
}

// peakMB is the most memory the process held since the last reset, and resets it (/proc/self/clear_refs 5).
func peakMB() int {
	status, _ := os.ReadFile("/proc/self/status")
	kb := 0
	for _, line := range strings.Split(string(status), "\n") {
		if strings.HasPrefix(line, "VmHWM:") {
			kb, _ = strconv.Atoi(strings.Fields(line)[1])
		}
	}
	_ = os.WriteFile("/proc/self/clear_refs", []byte("5"), 0)
	return kb / 1024
}

func childrenPeakMB() int {
	var usage syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_CHILDREN, &usage)
	return int(usage.Maxrss / 1024)
}

// TestMedidaPrepararMarcas makes, in a process of its own (its ffmpeg stays out of the measure), the index of the screens of the video
// (IndexVideo, the same screens a recording of the app would mark) and the photo of each, into ESTUDO_MEDIDA_MARCAS.
func TestMedidaPrepararMarcas(t *testing.T) {
	media, dir := os.Getenv("ESTUDO_MEDIDA_MIDIA"), os.Getenv("ESTUDO_MEDIDA_MARCAS")
	if media == "" || dir == "" {
		t.Skip("sem ESTUDO_MEDIDA_MIDIA e ESTUDO_MEDIDA_MARCAS")
	}
	made, err := transcribe.IndexVideo(context.Background(), "ffmpeg", media, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	index := []map[string]any{}
	for n, screen := range made.Index.Screens {
		index = append(index, map[string]any{"at": screen.At, "end": screen.End, "photo": made.Photos[n]})
	}
	raw, _ := json.Marshal(index)
	if err := os.WriteFile(filepath.Join(dir, "marcas.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d telas marcadas", len(index))
}

func TestMedidaReal(t *testing.T) {
	media := os.Getenv("ESTUDO_MEDIDA_MIDIA")
	if media == "" {
		t.Skip("sem ESTUDO_MEDIDA_MIDIA: a medida com a IA de verdade não roda")
	}
	out := os.Getenv("ESTUDO_MEDIDA_SAIDA")
	if out == "" {
		out = t.TempDir()
	}
	disk := os.Getenv("ESTUDO_MEDIDA_DISCO")
	if disk == "" {
		disk = t.TempDir()
	}
	stat, err := os.Stat(media)
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	// the disk of the measuring machine may be nearly full: the copy of the media leaves 64 MB there (the server leaves 3 GiB)
	saved := thumbsDiskReserve
	thumbsDiskReserve = 64 << 20
	t.Cleanup(func() { thumbsDiskReserve = saved })
	bill := &billed{}
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"deepinfra": os.Getenv("DEEPINFRA_API_KEY"), "openrouter": os.Getenv("OPENROUTER_API_KEY")},
		Origins: map[string]string{"deepinfra": "https://api.deepinfra.com", "openrouter": "https://openrouter.ai"}}
	chromium := false
	h.srv.cfg.JobRunner = func(ctx context.Context, start JobStart) error { chromium = true; return fmt.Errorf("foi ao Chromium") }
	var logMu sync.Mutex
	logs := []string{}
	h.srv.cfg.Logf = func(format string, args ...any) {
		logMu.Lock()
		logs = append(logs, fmt.Sprintf(format, args...))
		logMu.Unlock()
	}
	uses := productionUses
	if path := os.Getenv("ESTUDO_MEDIDA_USOS"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		uses = string(raw)
	}
	if _, err := h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, uses); err != nil {
		t.Fatal(err)
	}
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	h.srv.cfg.HTTPClient = &http.Client{Transport: billing{bill: bill}}
	key := "u/" + anaID + "/m/r1/m1"
	h.srv.cfg.Blobs = diskBlobs{Memory: h.blobs, dir: disk, mediaKey: key, media: media}
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, media, media_bytes, created_at, updated_at, rev, seq) VALUES (?, 'r1', 'file', 'video', 'Reunião 27-11-2026', 'app', 0, ?, ?, ?, '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 1)`,
		anaID, `{"id":"r1","name":"Reunião 27-11-2026","type":"video","origin":{"input":"recording","name":"Reunião 27-11-2026.webm","mime":"video/webm"}}`, `{"id":"m1","key":"`+key+`","mime":"video/webm","bytes":`+strconv.FormatInt(stat.Size(), 10)+`,"status":"stored"}`, stat.Size()); err != nil {
		t.Fatal(err)
	}
	mode := "vídeo de fora (sem marcas)"
	if dir := os.Getenv("ESTUDO_MEDIDA_MARCAS"); dir != "" {
		// the recording of the app: the screens it marked (screenIndex) and the photo of each (parts telas/<n>), before the measure
		raw, err := os.ReadFile(filepath.Join(dir, "marcas.json"))
		if err != nil {
			t.Fatal(err)
		}
		var marks []struct {
			At    float64 `json:"at"`
			End   float64 `json:"end"`
			Photo string  `json:"photo"`
		}
		_ = json.Unmarshal(raw, &marks)
		screens := []map[string]any{}
		for n, mark := range marks {
			photo, err := transcribe.Shot{Path: mark.Photo}.Photo()
			if err != nil {
				t.Fatal(err)
			}
			part, _ := json.Marshal(map[string]any{"at": mark.At, "image": photo})
			if _, err := h.srv.writePart(context.Background(), anaID, "r1", fmt.Sprintf("telas/%03d", n), part); err != nil {
				t.Fatal(err)
			}
			screens = append(screens, map[string]any{"at": mark.At, "end": mark.End})
		}
		index, _ := json.Marshal(map[string]any{"recording": map[string]any{"blocks": []any{}, "speakers": []any{}, "marks": []any{}, "screenIndex": map[string]any{"width": 1920, "height": 1080, "area": map[string]any{"x": 0, "y": 0, "w": 1920, "h": 1080}, "madeBy": "gravacao", "screens": screens}}, "transcript": ""})
		if _, err := h.srv.writePart(context.Background(), anaID, "r1", "transcript", index); err != nil {
			t.Fatal(err)
		}
		mode = fmt.Sprintf("gravação do app (%d telas marcadas)", len(marks))
	}

	type measured struct {
		Tarefa   string            `json:"tarefa"`
		Estado   string            `json:"estado"`
		Segundos float64           `json:"segundos"`
		CustoUSD float64           `json:"custo_usd"`
		Chamadas int               `json:"chamadas"`
		SemCusto int               `json:"respostas_sem_custo"`
		RSSGoMB  int               `json:"rss_go_mb"`
		RSSFFmMB int               `json:"rss_ffmpeg_mb"`
		Erro     string            `json:"erro,omitempty"`
		Etapas   any               `json:"etapas,omitempty"`
		Modelos  map[string]string `json:"modelos,omitempty"`
	}
	results := []measured{}
	run := func(task string, body map[string]any) map[string]any {
		_, _, _ = bill.take()
		bill.models()
		peakMB()
		started := time.Now()
		res, asked := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: body})
		if res.StatusCode != http.StatusAccepted {
			t.Fatalf("%s: %d %v", task, res.StatusCode, asked)
		}
		id, _ := asked["id"].(string)
		var job map[string]any
		for deadline := time.Now().Add(20 * time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			_, job = h.do(ana, call{path: "/v1/jobs/" + id})
			if job["state"] == "done" || job["state"] == "failed" {
				break
			}
		}
		usd, calls, plain := bill.take()
		state, _ := job["state"].(string)
		failure, _ := job["error"].(string)
		m := measured{Tarefa: task, Estado: state, Segundos: time.Since(started).Seconds(), CustoUSD: usd, Chamadas: calls, SemCusto: plain, RSSGoMB: peakMB(), RSSFFmMB: childrenPeakMB(), Erro: failure, Modelos: bill.models()}
		results = append(results, m)
		raw, _ := json.Marshal(m)
		t.Logf("%s", raw)
		return job
	}
	noteOf := func(job map[string]any) string {
		id, _ := job["result"].(string)
		return id
	}
	part := func(id, name string) string {
		row, err := findRow(h.db, anaID, id)
		if err != nil || row == nil {
			return ""
		}
		return h.srv.readPart(context.Background(), anaID, row, name)
	}

	job := run("transcrição com a tela (1h30), "+mode, map[string]any{"call": "transcribeNote", "args": []any{"r1", nil, nil, "", map[string]any{"read": true}}, "fileId": "r1", "title": "Transcrição · Reunião"})
	if row, err := findRow(h.db, anaID, "r1"); err == nil && row != nil {
		var meta map[string]any
		_ = json.Unmarshal(row.Meta, &meta)
		if generation, ok := meta["generation"].(map[string]any); ok {
			results[len(results)-1].Etapas = generation["stages"]
			raw, _ := json.Marshal(results[len(results)-1])
			t.Logf("%s", raw)
		}
	}
	transcript := part("r1", "transcript")
	_ = os.WriteFile(filepath.Join(out, "transcript.json"), []byte(transcript), 0o600)
	var seen struct {
		Recording struct {
			Blocks   []json.RawMessage `json:"blocks"`
			Speakers []json.RawMessage `json:"speakers"`
			Frames   []struct {
				At   float64 `json:"at"`
				Text string  `json:"text"`
			} `json:"frames"`
			ScreenTerms []string        `json:"screenTerms"`
			Warning     string          `json:"warning"`
			Heard       json.RawMessage `json:"heard"`
		} `json:"recording"`
	}
	_ = json.Unmarshal([]byte(transcript), &seen)
	t.Logf("transcrição: %d blocos, %d vozes, %d telas lidas, %d termos da tela, heard %s, aviso %q", len(seen.Recording.Blocks), len(seen.Recording.Speakers), len(seen.Recording.Frames), len(seen.Recording.ScreenTerms), seen.Recording.Heard, seen.Recording.Warning)
	if job["state"] == "done" && os.Getenv("ESTUDO_MEDIDA_GERAR") != "" {
		job = run("Ata (resumo e tarefas)", map[string]any{"call": "generateAta", "args": []any{"r1", []string{"resumo", "tarefas"}, nil, map[string]any{}, "home", "", nil, "transcricao"}, "fileId": "r1", "title": "Ata"})
		_ = os.WriteFile(filepath.Join(out, "ata.md"), []byte(part(noteOf(job), "text")), 0o600)
		job = run("Aula", map[string]any{"call": "generateFromNote", "args": []any{"r1", "lesson", "", "home", "", "transcricao"}, "fileId": "r1", "title": "Aula"})
		lesson := noteOf(job)
		_ = os.WriteFile(filepath.Join(out, "aula.md"), []byte(part(lesson, "text")), 0o600)
		if lesson != "" {
			run("Prova da Aula", map[string]any{"call": "createQuestions", "args": []any{lesson, nil, "", ""}, "fileId": lesson, "title": "Prova"})
			_ = os.WriteFile(filepath.Join(out, "prova.json"), []byte(part(lesson, "exam")), 0o600)
		}
	}
	logMu.Lock()
	_ = os.WriteFile(filepath.Join(out, "log.txt"), []byte(strings.Join(logs, "\n")), 0o600)
	logMu.Unlock()
	summary, _ := json.MarshalIndent(results, "", "  ")
	_ = os.WriteFile(filepath.Join(out, "medida.json"), summary, 0o600)
	t.Logf("%s", summary)
	if chromium {
		t.Errorf("uma tarefa foi ao Chromium")
	}
	for _, m := range results {
		if m.Estado != "done" {
			t.Errorf("%s: %s %s", m.Tarefa, m.Estado, m.Erro)
		}
	}
}
