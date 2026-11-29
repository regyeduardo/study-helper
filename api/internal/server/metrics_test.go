package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

func TestAdminMetricsAndRealAIUsage(t *testing.T) {
	h := newHarness(t)
	admin, _ := h.admin()
	user, userID := h.account("enabled", true, "aluno@test.local")

	// Non-admin receives 404 (adminOnly)
	resp, _ := h.do(user, call{path: "/v1/admin/metrics"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for non-admin, got %d", resp.StatusCode)
	}

	// Record metrics (1 ok streaming call + 1 fallback degraded call)
	ttft := int64(1400)
	cost1 := 0.004
	cost2 := 0.002
	h.srv.metrics.Record(MetricEntry{
		UserID:            userID,
		JobKind:           "aula",
		UseName:           "aula",
		Stage:             "write_lesson",
		Provider:          "deepinfra",
		Model:             "deepseek-v4",
		Status:            "ok",
		FinishReason:      "stop",
		Attempts:          1,
		DurationMs:        6000,
		TTFTMs:            &ttft,
		InputTokens:       2000,
		OutputTokens:      800,
		CachedInputTokens: 500,
		CostUSD:           &cost1,
	})
	h.srv.metrics.Record(MetricEntry{
		UserID:            userID,
		JobKind:           "cartoes",
		UseName:           "cartoes",
		Stage:             "cards_part",
		Provider:          "openrouter",
		Model:             "glm-5.3",
		IsFallback:        true,
		FallbackFromModel: "deepseek-v4",
		FallbackReason:    "provider_5xx",
		Status:            "degraded",
		FinishReason:      "stop",
		Attempts:          2,
		DurationMs:        3000,
		InputTokens:       1000,
		OutputTokens:      300,
		CachedInputTokens: 200,
		CostUSD:           &cost2,
		DegradationEvents: []string{"fallback_used", "part_retried"},
	})

	resp, body := h.do(admin, call{path: "/v1/admin/metrics?window=24h"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on admin metrics, got %d: %+v", resp.StatusCode, body)
	}
	summary, _ := body["summary"].(map[string]any)
	if summary["totalCalls"] != float64(2) || summary["fallbackCount"] != float64(1) {
		t.Fatalf("unexpected summary counts: %+v", summary)
	}
	if summary["totalInputTokens"] != float64(3000) || summary["totalCachedInputTokens"] != float64(700) {
		t.Fatalf("unexpected token totals: %+v", summary)
	}
	if summary["avgTtftMs"] != float64(1400) {
		t.Fatalf("expected avgTtftMs=1400, got %+v", summary["avgTtftMs"])
	}

	// Filter onlyFallback=1
	respFB, bodyFB := h.do(admin, call{path: "/v1/admin/metrics?window=24h&onlyFallback=1"})
	if respFB.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on filtered metrics, got %d", respFB.StatusCode)
	}
	sumFB, _ := bodyFB["summary"].(map[string]any)
	if sumFB["totalCalls"] != float64(1) {
		t.Fatalf("expected 1 fallback call, got %+v", sumFB)
	}

	// Verify ai_usage was updated automatically in GET /v1/admin/accounts
	respAcc, bodyAcc := h.do(admin, call{path: "/v1/admin/accounts"})
	if respAcc.StatusCode != http.StatusOK {
		t.Fatalf("accounts failed: %d", respAcc.StatusCode)
	}
	rawAcc, _ := json.Marshal(bodyAcc)
	if !strings.Contains(string(rawAcc), `"cachedInputTokens":700`) || !strings.Contains(string(rawAcc), `"calls":2`) {
		t.Fatalf("expected real ai_usage in accounts, got %s", string(rawAcc))
	}
}

func TestHybridFallbackManualAndRecommendedLadder(t *testing.T) {
	var primaryHits, reserveHits atomic.Int32
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer primarySrv.Close()

	reserveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			reserveHits.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20}}`))
	}))
	defer reserveSrv.Close()

	h := newHarness(t)
	h.srv.cfg.AI = AIConfig{
		Keys:    map[string]string{"deepinfra": "k1", "openrouter": "k2"},
		Origins: map[string]string{"deepinfra": primarySrv.URL, "openrouter": reserveSrv.URL},
	}
	h.srv.catalog = ai.NewModelCatalogCache(primarySrv.Client(), h.srv.cfg.AI.Origins, h.srv.cfg.AI.Keys)
	admin, adminID := h.admin()

	// Configure primary on deepinfra + manual reserve on openrouter
	cfgPayload := map[string]any{
		"uses": map[string]any{
			"providers": []map[string]any{
				{"id": "p1", "type": "deepinfra", "name": "DeepInfra", "key": "", "base": ""},
				{"id": "p2", "type": "openrouter", "name": "OpenRouter", "key": "", "base": ""},
			},
			"models": []map[string]any{
				{"uid": "m1", "pid": "p1", "mid": "deepseek-ai/DeepSeek-V4-Flash-0731", "name": "DS"},
				{"uid": "m2", "pid": "p2", "mid": "z-ai/glm-5.3-flash", "name": "GLM"},
			},
			"defaults":  map[string]string{"estudo": "m1"},
			"steps":     map[string]string{},
			"fallbacks": map[string][]string{"estudo": {"m2"}},
		},
	}
	resp, body := h.do(admin, call{method: http.MethodPut, path: "/v1/admin/ai", body: cfgPayload})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /v1/admin/ai failed: %d %+v", resp.StatusCode, body)
	}

	// Verify /v1/admin/ai returns capabilities using `mid` (bug fix!) + recommendedFallbacks
	respGet, bodyGet := h.do(admin, call{path: "/v1/admin/ai"})
	if respGet.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/admin/ai failed: %d", respGet.StatusCode)
	}
	caps, _ := bodyGet["capabilities"].(map[string]any)
	if caps["m1"] == nil {
		t.Fatalf("expected capabilities populated for m1 (mid bug fix), got %+v", caps)
	}

	// AskWithFallback should hit primary (3 single-layer retries) then succeed on reserve m2
	ctx := withMetricScope(context.Background(), MetricScope{UserID: adminID, JobKind: "cartoes", UseName: "cartoes", Stage: "cards_part"})
	text, usage, fb, err := h.srv.AskWithFallback(ctx, "cartoes", "", "prompt", "system", transcribe.AskOptions{}, nil)
	if err != nil {
		t.Fatalf("expected fallback success, got err=%v", err)
	}
	if text != `{"ok":true}` || !fb.used || usage.Provider != "openrouter" || usage.Model != "z-ai/glm-5.3-flash" {
		t.Fatalf("unexpected fallback result: text=%q usage=%+v fb=%+v", text, usage, fb)
	}
	if primaryHits.Load() != 3 || reserveHits.Load() != 1 {
		t.Fatalf("expected 3 primary hits (single layer) + 1 reserve hit, got %d/%d", primaryHits.Load(), reserveHits.Load())
	}

	// Without manual fallbacks, built-in recommended ladder kicks in automatically
	cfgNoManual := map[string]any{
		"uses": map[string]any{
			"providers": []map[string]any{{"id": "p1", "type": "deepinfra", "name": "DeepInfra", "key": "", "base": ""}},
			"models":    []map[string]any{{"uid": "m1", "pid": "p1", "mid": "deepseek-ai/DeepSeek-V4-Flash-0731", "name": "DS"}},
			"defaults":  map[string]string{"estudo": "m1"},
			"steps":     map[string]string{},
		},
	}
	_, _ = h.do(admin, call{method: http.MethodPut, path: "/v1/admin/ai", body: cfgNoManual})
	chain := h.srv.ResolveFallbackChain("aula", "")
	if len(chain) < 2 || chain[0].Provider != "deepinfra" || chain[1].Provider != "openrouter" {
		t.Fatalf("expected built-in recommended ladder fallback to openrouter, got %+v", chain)
	}
}

func TestExtractNeighborhoodAndSelectionInputWithPrompt(t *testing.T) {
	doc := "# Título Geral\n\n" +
		strings.Repeat("Introdução inicial distante do trecho selecionado. ", 120) +
		"\n\n## Seção Crítica de Consenso\n\n" +
		"Antes do trecho: o protocolo Raft separa eleição de líder e replicação de log.\n\n" +
		"O quorum exige maioria estrita (N/2 + 1) para confirmar entradas no log distribuído.\n\n" +
		"Depois do trecho: partições de rede impedem dois líderes simultâneos no mesmo termo.\n\n" +
		strings.Repeat("Texto final muito depois. ", 120)

	row := &libraryRow{ID: "n1", Name: "Aula de Sistemas Distribuídos"}
	excerpt := "O quorum exige maioria estrita (N/2 + 1) para confirmar entradas no log distribuído."

	got := selectionInput(row, doc, library{}, excerpt, "Explique com exemplo de 5 nós", "context")
	if !strings.Contains(got, "Documento de origem: Aula de Sistemas Distribuídos") {
		t.Fatalf("expected origin preserved even with custom prompt, got: %s", got)
	}
	if !strings.Contains(got, "Seção Crítica de Consenso") || !strings.Contains(got, "protocolo Raft") || !strings.Contains(got, "partições de rede") {
		t.Fatalf("expected local neighborhood around middle excerpt, got: %s", got)
	}
	if !strings.Contains(got, "Explique com exemplo de 5 nós") {
		t.Fatalf("expected custom prompt included, got: %s", got)
	}
}

func TestRegeneratePlanReturnsToParentNoteSource(t *testing.T) {
	h := newHarness(t)
	_, userID := h.account("enabled", true, "regen@test.local")
	now := ts(time.Now())

	// Create parent note with original source text
	_, _ = h.db.Exec(`INSERT INTO library_items (id, user_id, item_kind, note_type, name, place, parts, meta, rev, seq, created_at, updated_at)
		VALUES ('parent1', ?, 'file', 'reading', 'Artigo Original', 'app', '{}', '{"type":"reading"}', 1, 1, ?, ?)`, userID, now, now)
	if _, err := h.srv.writePart(context.Background(), userID, "parent1", "text", []byte("Fato exclusivo da fonte original: fator K = 42.7.")); err != nil {
		t.Fatalf("write parent text: %v", err)
	}

	// Create child note with different previously generated text + original instruction in made
	childMeta := `{"type":"class","status":"ready","made":{"instruction":"Foque nos números exatos","parentFileId":"parent1"}}`
	_, _ = h.db.Exec(`INSERT INTO library_items (id, user_id, item_kind, note_type, name, parent_file_id, place, parts, meta, rev, seq, created_at, updated_at)
		VALUES ('child1', ?, 'file', 'class', 'Aula Filha', 'parent1', 'app', '{}', ?, 1, 2, ?, ?)`, userID, childMeta, now, now)
	if _, err := h.srv.writePart(context.Background(), userID, "child1", "text", []byte("Resumo anterior sem o número.")); err != nil {
		t.Fatalf("write child text: %v", err)
	}

	plan, pending := h.srv.regeneratePlan(context.Background(), userID, "child1")
	if pending || plan == nil {
		t.Fatalf("expected non-pending regenerate plan, got plan=%+v pending=%v", plan, pending)
	}
	if !strings.Contains(plan.content, "fator K = 42.7") {
		t.Fatalf("expected regeneratePlan to read parent note original text, got: %s", plan.content)
	}
	if plan.instruction != "Foque nos números exatos" {
		t.Fatalf("expected original instruction preserved, got %q", plan.instruction)
	}
}

func TestNoteStreamSnapshotAndRestEndpoint(t *testing.T) {
	h := newHarness(t)
	client, userID := h.account("enabled", true, "stream@test.local")

	resp, body := h.do(client, call{path: "/v1/notes/note-1/stream"})
	if resp.StatusCode != http.StatusOK || body["active"] != false {
		t.Fatalf("expected active:false, got %d %+v", resp.StatusCode, body)
	}

	seq1 := h.srv.live.publishStream(userID, "note-1", "job-1", "writing", "# Aula\n\nParágrafo 1")
	seq2 := h.srv.live.publishStream(userID, "note-1", "job-1", "diagrams", "# Aula\n\nParágrafo 1\n\n<!-- diagram:0 -->")
	if seq1 != 1 || seq2 != 2 {
		t.Fatalf("expected monotonic seq 1, 2; got %d, %d", seq1, seq2)
	}

	resp, body = h.do(client, call{path: "/v1/notes/note-1/stream"})
	if resp.StatusCode != http.StatusOK || body["active"] != true || body["seq"] != float64(2) {
		t.Fatalf("expected active stream seq=2, got %d %+v", resp.StatusCode, body)
	}

	h.srv.live.endStream(userID, "note-1", "job-1", "done")
	resp, body = h.do(client, call{path: "/v1/notes/note-1/stream"})
	if body["active"] != false {
		t.Fatalf("expected active:false after endStream, got %+v", body)
	}
}

func TestClassifyJobLaneTextVsMedia(t *testing.T) {
	h := newHarness(t)
	_, userID := h.account("enabled", true, "lane@test.local")
	now := ts(time.Now())
	_, _ = h.db.Exec(`INSERT INTO library_items (id, user_id, item_kind, name, place, parts, media, meta, rev, seq, created_at, updated_at)
		VALUES ('vid1', ?, 'file', 'Reunião.mp4', 'app', '{"transcript":"v1"}', '{"id":"m1","key":"k1","bytes":1000}', '{}', 1, 1, ?, ?)`, userID, now, now)

	argsTextAta := json.RawMessage(`["vid1",null,null,null,null,null,null,"transcricao"]`)
	if lane := h.srv.classifyJobLane(userID, "generateAta", "vid1", argsTextAta); lane != "text" {
		t.Fatalf("expected text lane for Ata Só da transcrição, got %q", lane)
	}
	argsVideoAta := json.RawMessage(`["vid1",null,null,null,null,null,null,"quadros"]`)
	if lane := h.srv.classifyJobLane(userID, "generateAta", "vid1", argsVideoAta); lane != "media" {
		t.Fatalf("expected media lane for Ata with quadros, got %q", lane)
	}
	if lane := h.srv.classifyJobLane(userID, "generateFromNote", "vid1", json.RawMessage(`["vid1","lesson"]`)); lane != "text" {
		t.Fatalf("expected text lane for generateFromNote on transcribed media note, got %q", lane)
	}
	if lane := h.srv.classifyJobLane(userID, "transcribeNote", "vid1", json.RawMessage(`["vid1"]`)); lane != "media" {
		t.Fatalf("expected media lane for transcribeNote, got %q", lane)
	}
}

func TestLanguagesRecordsMetricsAndRealAIUsage(t *testing.T) {
	langJSON := `{"equivalences":[],"items":{"hello":{"kind":"word","word":"hello","phonetic":"/həˈloʊ/","meaning":"olá","example":"Hello world.","exampleTranslation":"Olá mundo.","test":[{"id":"t1","kind":"choose","prompt":"O que significa hello?","options":["olá","adeus","obrigado","desculpa"],"answer":0,"say":"hello","explain":"Hello significa olá."}]}},"practice":[{"id":"p1","kind":"choose","prompt":"Como dizer olá?","options":["hello","bye","thanks","sorry"],"answer":0,"say":"hello","explain":"Hello é olá."}],"context":[]}`
	fakeAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]any{"content": langJSON},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":         800,
				"completion_tokens":     320,
				"prompt_tokens_details": map[string]any{"cached_tokens": 450},
				"cost":                  0.0025,
			},
		})
	}))
	defer fakeAI.Close()

	h := newHarness(t)
	h.srv.cfg.AI = AIConfig{
		Keys:    map[string]string{"deepinfra": "di-key", "openrouter": "or-key"},
		Origins: map[string]string{"deepinfra": fakeAI.URL, "openrouter": fakeAI.URL},
	}
	h.srv.startLanguages()
	user, userID := h.account("enabled", true, "idiomas-metrics@test.local")

	resp, _ := h.do(user, call{method: http.MethodPost, path: "/v1/languages", body: map[string]any{"code": "en", "name": "Inglês", "locale": "en-US"}})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add language: %d", resp.StatusCode)
	}
	resp, _ = h.do(user, call{method: http.MethodPost, path: "/v1/languages/en/texts", body: map[string]any{"title": "Saudações", "text": "Hello world."}})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("add text: %d", resp.StatusCode)
	}
	h.srv.WaitLanguages()

	var metricCount, cachedSum int
	if err := h.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(cached_input_tokens), 0) FROM generation_metrics WHERE user_id = ? AND job_kind = 'langs' AND stage = 'langs_generate'`, userID).Scan(&metricCount, &cachedSum); err != nil {
		t.Fatal(err)
	}
	if metricCount < 1 || cachedSum < 450 {
		t.Fatalf("expected langs generation_metrics with cached tokens >= 450, got count=%d cached=%d", metricCount, cachedSum)
	}
	var usageCalls, usageCached int
	var usageCost float64
	if err := h.db.QueryRow(`SELECT COALESCE(SUM(calls), 0), COALESCE(SUM(cached_input_tokens), 0), COALESCE(SUM(cost_usd), 0) FROM ai_usage WHERE user_id = ?`, userID).Scan(&usageCalls, &usageCached, &usageCost); err != nil {
		t.Fatal(err)
	}
	if usageCalls < 1 || usageCached < 450 || usageCost <= 0 {
		t.Fatalf("expected real ai_usage for langs, got calls=%d cached=%d cost=%f", usageCalls, usageCached, usageCost)
	}
}

func TestTranscriptionRecordsMetricsAndRealAIUsage(t *testing.T) {
	h := newHarness(t)
	providers, _ := fakeProviders(t)
	h.srv.cfg.AI = AIConfig{
		Keys:    map[string]string{"deepinfra": "di", "openrouter": "or"},
		Origins: map[string]string{"deepinfra": providers.URL, "openrouter": providers.URL},
	}
	ana, anaID := h.account("enabled", true, "transcribe-metrics@test.local")
	audio := audioOf(t)
	if err := h.blobs.Put(context.Background(), "u/"+anaID+"/m/n1/m1", audio, "audio/webm", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, media, media_bytes, created_at, updated_at, rev, seq) VALUES (?, 'n1', 'file', 'audio', 'Reunião 29-11-2026', 'app', 0, ?, ?, ?, '2026-11-29T10:00:00Z', '2026-11-29T10:00:00Z', 1, 1)`,
		anaID, `{"id":"n1","name":"Reunião 29-11-2026","origin":{"input":"recording","name":"Reunião 29-11-2026.webm"}}`, `{"id":"m1","key":"u/`+anaID+`/m/n1/m1","mime":"audio/webm","bytes":`+strconv.Itoa(len(audio))+`,"status":"stored"}`, len(audio)); err != nil {
		t.Fatal(err)
	}
	uses := `{"providers":[{"id":"di","type":"deepinfra"},{"id":"or","type":"openrouter"}],"models":[{"uid":"di::openai/whisper-large-v3-turbo","pid":"di","mid":"openai/whisper-large-v3-turbo"},{"uid":"or::texto","pid":"or","mid":"texto"}],"defaults":{"transcricao":"di::openai/whisper-large-v3-turbo","estudo":"or::texto"}}`
	if _, err := h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, uses); err != nil {
		t.Fatal(err)
	}
	res, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "transcribeNote", "args": []any{"n1", nil, nil, "", map[string]any{"read": false}}, "fileId": "n1", "title": "Transcrição · Reunião"}})
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("job: %d %v", res.StatusCode, body)
	}
	id, _ := body["id"].(string)
	deadline := time.Now().Add(20 * time.Second)
	var job map[string]any
	for time.Now().Before(deadline) {
		_, job = h.do(ana, call{path: "/v1/jobs/" + id})
		if job["state"] == "done" || job["state"] == "failed" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if job["state"] != "done" {
		t.Fatalf("expected transcribe job done, got %+v", job)
	}

	var audioStage, aiStage int
	_ = h.db.QueryRow(`SELECT COUNT(*) FROM generation_metrics WHERE user_id = ? AND job_id = ? AND job_kind = 'transcribe' AND stage = 'transcribe_audio'`, anaID, id).Scan(&audioStage)
	_ = h.db.QueryRow(`SELECT COUNT(*) FROM generation_metrics WHERE user_id = ? AND job_id = ? AND job_kind = 'transcribe' AND stage = 'transcribe_ai'`, anaID, id).Scan(&aiStage)
	if audioStage < 1 || aiStage < 1 {
		t.Fatalf("expected transcribe_audio (>=1) and transcribe_ai (>=1) metrics, got audio=%d ai=%d", audioStage, aiStage)
	}
	var usageCalls int
	var usageCost float64
	_ = h.db.QueryRow(`SELECT COALESCE(SUM(calls), 0), COALESCE(SUM(cost_usd), 0) FROM ai_usage WHERE user_id = ?`, anaID).Scan(&usageCalls, &usageCost)
	if usageCalls < 2 || usageCost <= 0 {
		t.Fatalf("expected real ai_usage for transcription (calls>=2, cost>0), got calls=%d cost=%f", usageCalls, usageCost)
	}
}
