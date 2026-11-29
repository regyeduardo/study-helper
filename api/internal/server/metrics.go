package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// MetricScope attaches job/user/kind/use/stage metadata to context so every AI call
// executed on the server automatically records generation_metrics and real ai_usage.
type MetricScope struct {
	JobID   string
	UserID  string
	JobKind string
	UseName string
	Stage   string
}

type metricScopeKey struct{}

func withMetricScope(ctx context.Context, s MetricScope) context.Context {
	return context.WithValue(ctx, metricScopeKey{}, s)
}

func metricScopeFrom(ctx context.Context) MetricScope {
	if ctx == nil {
		return MetricScope{}
	}
	s, _ := ctx.Value(metricScopeKey{}).(MetricScope)
	return s
}

func withStage(ctx context.Context, stage string) context.Context {
	s := metricScopeFrom(ctx)
	s.Stage = stage
	return withMetricScope(ctx, s)
}

// MetricEntry is one persisted row in generation_metrics.
type MetricEntry struct {
	JobID             string
	UserID            string
	JobKind           string
	UseName           string
	Stage             string
	Provider          string
	Model             string
	IsFallback        bool
	FallbackFromModel string
	FallbackReason    string
	Status            string // "ok" | "degraded" | "failed"
	FinishReason      string
	Attempts          int
	DurationMs        int64
	TTFTMs            *int64
	InputTokens       int
	OutputTokens      int
	CachedInputTokens int
	CacheWriteTokens  int
	ReasoningTokens   int
	CostUSD           *float64
	CostEstimated     bool
	DegradationEvents []string
	ErrorCode         string
	ErrorMessage      string
}

// MetricsRecorder writes structured generation metrics to SQLite and updates daily ai_usage.
type MetricsRecorder struct {
	srv *Server
}

func newMetricsRecorder(srv *Server) *MetricsRecorder {
	return &MetricsRecorder{srv: srv}
}

const metricsRetentionDays = 90

// Record persists one generation_metrics entry and updates ai_usage atomically when userID is set.
func (m *MetricsRecorder) Record(entry MetricEntry) {
	if m == nil || m.srv == nil || m.srv.db == nil || entry.UserID == "" {
		return
	}
	if entry.JobKind == "" {
		entry.JobKind = "outro"
	}
	if entry.UseName == "" {
		entry.UseName = entry.JobKind
	}
	if entry.Stage == "" {
		entry.Stage = "generate"
	}
	if entry.Provider == "" {
		entry.Provider = "unknown"
	}
	if entry.Model == "" {
		entry.Model = "unknown"
	}
	if entry.Status == "" {
		entry.Status = "ok"
	}
	if entry.Attempts < 1 {
		entry.Attempts = 1
	}
	if entry.DurationMs < 0 {
		entry.DurationMs = 0
	}
	isFallback := 0
	if entry.IsFallback {
		isFallback = 1
	}
	costEstimated := 0
	if entry.CostEstimated {
		costEstimated = 1
	}
	var jobID, fbFrom, fbReason, finishReason, degradJSON, errCode, errMsg any
	if entry.JobID != "" {
		jobID = entry.JobID
	}
	if entry.FallbackFromModel != "" {
		fbFrom = entry.FallbackFromModel
	}
	if entry.FallbackReason != "" {
		fbReason = entry.FallbackReason
	}
	if entry.FinishReason != "" {
		finishReason = entry.FinishReason
	}
	if len(entry.DegradationEvents) > 0 {
		raw, _ := json.Marshal(entry.DegradationEvents)
		degradJSON = string(raw)
	}
	if entry.ErrorCode != "" {
		errCode = entry.ErrorCode
	}
	if entry.ErrorMessage != "" {
		r := []rune(strings.TrimSpace(entry.ErrorMessage))
		if len(r) > 400 {
			r = r[:400]
		}
		errMsg = string(r)
	}
	var ttft any
	if entry.TTFTMs != nil && *entry.TTFTMs >= 0 {
		ttft = *entry.TTFTMs
	}
	var costVal any
	costNum := 0.0
	if entry.CostUSD != nil && *entry.CostUSD >= 0 {
		costVal = *entry.CostUSD
		costNum = *entry.CostUSD
	}

	now := m.srv.now().UTC()
	nowStr := ts(now)
	id := newID()

	_, _ = m.srv.db.Exec(`
		INSERT INTO generation_metrics (
			id, job_id, user_id, job_kind, use_name, stage, provider, model,
			is_fallback, fallback_from_model, fallback_reason, status, finish_reason,
			attempts, duration_ms, ttft_ms, input_tokens, output_tokens,
			cached_input_tokens, cache_write_tokens, reasoning_tokens,
			cost_usd, cost_estimated, degradation_events, error_code, error_message, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, jobID, entry.UserID, entry.JobKind, entry.UseName, entry.Stage, entry.Provider, entry.Model,
		isFallback, fbFrom, fbReason, entry.Status, finishReason,
		entry.Attempts, entry.DurationMs, ttft, max(entry.InputTokens, 0), max(entry.OutputTokens, 0),
		max(entry.CachedInputTokens, 0), max(entry.CacheWriteTokens, 0), max(entry.ReasoningTokens, 0),
		costVal, costEstimated, degradJSON, errCode, errMsg, nowStr,
	)

	// Always reflect real server calls/tokens/cache/cost in daily ai_usage summary for Admin › Contas
	day := now.Format("2006-01-02")
	_, _ = m.srv.db.Exec(`
		INSERT INTO ai_usage (user_id, day, calls, input_tokens, output_tokens, cached_input_tokens, cost_usd)
		VALUES (?, ?, 1, ?, ?, ?, ?)
		ON CONFLICT (user_id, day) DO UPDATE SET
			calls = calls + 1,
			input_tokens = input_tokens + excluded.input_tokens,
			output_tokens = output_tokens + excluded.output_tokens,
			cached_input_tokens = cached_input_tokens + excluded.cached_input_tokens,
			cost_usd = cost_usd + excluded.cost_usd`,
		entry.UserID, day, max(entry.InputTokens, 0), max(entry.OutputTokens, 0), max(entry.CachedInputTokens, 0), costNum,
	)
}

// RecordUsage converts a transcribe.Usage + context scope into a persisted MetricEntry.
func (m *MetricsRecorder) RecordUsage(ctx context.Context, u transcribe.Usage, fb fallbackInfo, extraEvents []string, callErr error) {
	if m == nil {
		return
	}
	scope := metricScopeFrom(ctx)
	if scope.UserID == "" {
		return
	}
	events := append([]string{}, u.Degradation...)
	events = append(events, extraEvents...)
	if fb.used {
		events = append(events, "fallback_used")
	}
	status := "ok"
	var errCode, errMsg string
	if callErr != nil {
		status = "failed"
		errCode = classifyFailureReason(callErr)
		errMsg = callErr.Error()
	} else if len(events) > 0 {
		status = "degraded"
	}
	var costPtr *float64
	if u.Cost > 0 || u.CostEstimated {
		c := u.Cost
		costPtr = &c
	}
	m.Record(MetricEntry{
		JobID:             scope.JobID,
		UserID:            scope.UserID,
		JobKind:           scope.JobKind,
		UseName:           scope.UseName,
		Stage:             scope.Stage,
		Provider:          u.Provider,
		Model:             u.Model,
		IsFallback:        fb.used,
		FallbackFromModel: fb.fromModel,
		FallbackReason:    fb.reason,
		Status:            status,
		FinishReason:      u.Finish,
		Attempts:          max(u.Attempts, 1),
		DurationMs:        u.DurationMs,
		TTFTMs:            u.TTFTMs,
		InputTokens:       u.Input,
		OutputTokens:      u.Output,
		CachedInputTokens: u.CachedInput,
		CacheWriteTokens:  u.CacheWrite,
		ReasoningTokens:   u.ReasoningTokens,
		CostUSD:           costPtr,
		CostEstimated:     u.CostEstimated,
		DegradationEvents: dedupStrings(events),
		ErrorCode:         errCode,
		ErrorMessage:      errMsg,
	})
}

// CleanupOldMetrics deletes generation_metrics rows older than 90 days in bounded batches.
func (m *MetricsRecorder) CleanupOldMetrics() {
	if m == nil || m.srv == nil || m.srv.db == nil {
		return
	}
	cutoff := ts(m.srv.now().UTC().Add(-metricsRetentionDays * 24 * time.Hour))
	_, _ = m.srv.db.Exec(`DELETE FROM generation_metrics WHERE id IN (SELECT id FROM generation_metrics WHERE created_at < ? LIMIT 5000)`, cutoff)
}

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func percentile95(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	cp := append([]int64(nil), values...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	idx := int(float64(len(cp)-1) * 0.95)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

// GET /v1/admin/metrics
func (srv *Server) adminMetrics(w http.ResponseWriter, r *http.Request, _ *Session) {
	q := r.URL.Query()
	window := q.Get("window")
	var span time.Duration
	switch window {
	case "24h":
		span = 24 * time.Hour
	case "30d":
		span = 30 * 24 * time.Hour
	default:
		window = "7d"
		span = 7 * 24 * time.Hour
	}
	now := srv.now().UTC()
	from := now.Add(-span)
	fromStr := ts(from)

	limit := 40
	if rawLim := q.Get("limit"); rawLim != "" {
		if n, err := strconv.Atoi(rawLim); err == nil && n >= 1 && n <= 100 {
			limit = n
		}
	}

	where := []string{"m.created_at >= ?"}
	args := []any{fromStr}
	if v := strings.TrimSpace(q.Get("kind")); v != "" {
		where = append(where, "m.job_kind = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(q.Get("stage")); v != "" {
		where = append(where, "m.stage = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(q.Get("provider")); v != "" {
		where = append(where, "m.provider = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(q.Get("model")); v != "" {
		where = append(where, "m.model = ?")
		args = append(args, v)
	}
	if q.Get("onlyFallback") == "1" {
		where = append(where, "m.is_fallback = 1")
	}
	if q.Get("onlyDegraded") == "1" {
		where = append(where, "(m.status != 'ok' OR (m.degradation_events IS NOT NULL AND m.degradation_events != '[]'))")
	}

	query := `
		SELECT m.id, m.job_id, m.user_id, COALESCE(u.email, ''), m.job_kind, m.use_name, m.stage,
		       m.provider, m.model, m.is_fallback, m.status, COALESCE(m.finish_reason, ''),
		       m.attempts, m.duration_ms, m.ttft_ms, m.input_tokens, m.output_tokens,
		       m.cached_input_tokens, m.cost_usd, COALESCE(m.degradation_events, ''), m.created_at
		FROM generation_metrics m
		LEFT JOIN user u ON u.id = m.user_id
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY m.created_at DESC
		LIMIT 5000`

	rows, err := srv.read.Query(query, args...)
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	defer rows.Close()

	type rawMetric struct {
		id, jobID, userID, email, kind, useName, stage, provider, model, status, finish, degrad, createdAt string
		isFallback                                                                                         bool
		attempts                                                                                           int
		durationMs                                                                                         int64
		ttftMs                                                                                             *int64
		inTok, outTok, cacheTok                                                                            int64
		cost                                                                                               float64
	}
	var all []rawMetric
	for rows.Next() {
		var rm rawMetric
		var jobID sql.NullString
		var fb int
		var ttft sql.NullInt64
		var cost sql.NullFloat64
		if err := rows.Scan(&rm.id, &jobID, &rm.userID, &rm.email, &rm.kind, &rm.useName, &rm.stage,
			&rm.provider, &rm.model, &fb, &rm.status, &rm.finish,
			&rm.attempts, &rm.durationMs, &ttft, &rm.inTok, &rm.outTok,
			&rm.cacheTok, &cost, &rm.degrad, &rm.createdAt); err != nil {
			continue
		}
		if jobID.Valid {
			rm.jobID = jobID.String
		}
		rm.isFallback = fb == 1
		if ttft.Valid {
			v := ttft.Int64
			rm.ttftMs = &v
		}
		if cost.Valid {
			rm.cost = cost.Float64
		}
		all = append(all, rm)
	}

	// Aggregates
	type agg struct {
		jobs       map[string]bool
		calls      int
		okCount    int
		fbCount    int
		truncCount int
		degCount   int
		failCount  int
		attempts   int
		durations  []int64
		durSum     int64
		ttftSum    int64
		ttftCount  int
		inTok      int64
		outTok     int64
		cacheTok   int64
		cost       float64
	}
	newAgg := func() *agg { return &agg{jobs: map[string]bool{}} }
	addTo := func(a *agg, rm rawMetric) {
		a.calls++
		if rm.jobID != "" {
			a.jobs[rm.jobID] = true
		} else {
			a.jobs["solo:"+rm.id] = true
		}
		if rm.status != "failed" {
			a.okCount++
		} else {
			a.failCount++
		}
		if rm.status == "degraded" || (rm.degrad != "" && rm.degrad != "[]") {
			a.degCount++
		}
		if rm.isFallback {
			a.fbCount++
		}
		if rm.finish == "length" || strings.Contains(rm.degrad, "truncated") {
			a.truncCount++
		}
		a.attempts += rm.attempts
		a.durations = append(a.durations, rm.durationMs)
		a.durSum += rm.durationMs
		if rm.ttftMs != nil {
			a.ttftSum += *rm.ttftMs
			a.ttftCount++
		}
		a.inTok += rm.inTok
		a.outTok += rm.outTok
		a.cacheTok += rm.cacheTok
		a.cost += rm.cost
	}

	total := newAgg()
	byKindMap := map[string]*agg{}
	byStageMap := map[string]*agg{}
	byModelMap := map[string]*agg{}

	type jobAgg struct {
		jobID        string
		kind         string
		email        string
		status       string
		stages       int
		durationMs   int64
		ttftMs       *int64
		attempts     int
		usedFallback bool
		events       map[string]bool
		inTok        int64
		outTok       int64
		cacheTok     int64
		cost         float64
		models       map[string]bool
		createdAt    string
	}
	jobOrder := []string{}
	jobMap := map[string]*jobAgg{}

	for _, rm := range all {
		addTo(total, rm)

		ka := byKindMap[rm.kind]
		if ka == nil {
			ka = newAgg()
			byKindMap[rm.kind] = ka
		}
		addTo(ka, rm)

		sKey := rm.kind + "\x00" + rm.stage
		sa := byStageMap[sKey]
		if sa == nil {
			sa = newAgg()
			byStageMap[sKey] = sa
		}
		addTo(sa, rm)

		mKey := rm.provider + "\x00" + rm.model
		ma := byModelMap[mKey]
		if ma == nil {
			ma = newAgg()
			byModelMap[mKey] = ma
		}
		addTo(ma, rm)

		jKey := rm.jobID
		if jKey == "" {
			jKey = rm.id
		}
		ja := jobMap[jKey]
		if ja == nil {
			ja = &jobAgg{
				jobID:     jKey,
				kind:      rm.kind,
				email:     rm.email,
				status:    "ok",
				events:    map[string]bool{},
				models:    map[string]bool{},
				createdAt: rm.createdAt,
			}
			jobMap[jKey] = ja
			jobOrder = append(jobOrder, jKey)
		}
		ja.stages++
		ja.durationMs += rm.durationMs
		if rm.ttftMs != nil && (ja.ttftMs == nil || *rm.ttftMs < *ja.ttftMs) {
			v := *rm.ttftMs
			ja.ttftMs = &v
		}
		ja.attempts += rm.attempts
		if rm.isFallback {
			ja.usedFallback = true
		}
		if rm.status == "failed" {
			ja.status = "failed"
		} else if rm.status == "degraded" && ja.status == "ok" {
			ja.status = "degraded"
		}
		if rm.degrad != "" {
			var evs []string
			if json.Unmarshal([]byte(rm.degrad), &evs) == nil {
				for _, e := range evs {
					ja.events[e] = true
				}
			}
		}
		ja.inTok += rm.inTok
		ja.outTok += rm.outTok
		ja.cacheTok += rm.cacheTok
		ja.cost += rm.cost
		ja.models[rm.model] = true
	}

	ratio := func(num, den int) float64 {
		if den == 0 {
			return 0
		}
		return float64(num) / float64(den)
	}
	cacheRate := func(cached, in int64) float64 {
		if in == 0 {
			return 0
		}
		return float64(cached) / float64(in)
	}
	avgInt64 := func(sum int64, count int) int64 {
		if count == 0 {
			return 0
		}
		return sum / int64(count)
	}
	avgTTFT := func(sum int64, count int) any {
		if count == 0 {
			return nil
		}
		return sum / int64(count)
	}

	summary := map[string]any{
		"totalCalls":             total.calls,
		"totalJobs":              len(total.jobs),
		"successRate":            ratio(total.okCount, total.calls),
		"avgDurationMs":          avgInt64(total.durSum, total.calls),
		"p95DurationMs":          percentile95(total.durations),
		"avgTtftMs":              avgTTFT(total.ttftSum, total.ttftCount),
		"fallbackCount":          total.fbCount,
		"fallbackRate":           ratio(total.fbCount, total.calls),
		"truncationCount":        total.truncCount,
		"degradedCount":          total.degCount,
		"failedCount":            total.failCount,
		"totalInputTokens":       total.inTok,
		"totalOutputTokens":      total.outTok,
		"totalCachedInputTokens": total.cacheTok,
		"cacheReuseRate":         cacheRate(total.cacheTok, total.inTok),
		"totalCostUsd":           total.cost,
	}

	byKind := make([]map[string]any, 0, len(byKindMap))
	for k, a := range byKindMap {
		byKind = append(byKind, map[string]any{
			"jobKind":        k,
			"jobs":           len(a.jobs),
			"calls":          a.calls,
			"successRate":    ratio(a.okCount, a.calls),
			"avgDurationMs":  avgInt64(a.durSum, a.calls),
			"p95DurationMs":  percentile95(a.durations),
			"avgTtftMs":      avgTTFT(a.ttftSum, a.ttftCount),
			"fallbackCount":  a.fbCount,
			"degradedCount":  a.degCount,
			"cacheReuseRate": cacheRate(a.cacheTok, a.inTok),
			"costUsd":        a.cost,
		})
	}
	sort.Slice(byKind, func(i, j int) bool { return byKind[i]["calls"].(int) > byKind[j]["calls"].(int) })

	byStage := make([]map[string]any, 0, len(byStageMap))
	for k, a := range byStageMap {
		parts := strings.SplitN(k, "\x00", 2)
		byStage = append(byStage, map[string]any{
			"jobKind":         parts[0],
			"stage":           parts[1],
			"calls":           a.calls,
			"successRate":     ratio(a.okCount, a.calls),
			"avgDurationMs":   avgInt64(a.durSum, a.calls),
			"p95DurationMs":   percentile95(a.durations),
			"avgAttempts":     ratio(a.attempts, a.calls),
			"fallbackCount":   a.fbCount,
			"truncationCount": a.truncCount,
			"cacheReuseRate":  cacheRate(a.cacheTok, a.inTok),
			"costUsd":         a.cost,
		})
	}
	sort.Slice(byStage, func(i, j int) bool { return byStage[i]["calls"].(int) > byStage[j]["calls"].(int) })

	byModel := make([]map[string]any, 0, len(byModelMap))
	for k, a := range byModelMap {
		parts := strings.SplitN(k, "\x00", 2)
		byModel = append(byModel, map[string]any{
			"provider":       parts[0],
			"model":          parts[1],
			"calls":          a.calls,
			"successRate":    ratio(a.okCount, a.calls),
			"avgDurationMs":  avgInt64(a.durSum, a.calls),
			"p95DurationMs":  percentile95(a.durations),
			"avgTtftMs":      avgTTFT(a.ttftSum, a.ttftCount),
			"fallbackCount":  a.fbCount,
			"cacheReuseRate": cacheRate(a.cacheTok, a.inTok),
			"costUsd":        a.cost,
		})
	}
	sort.Slice(byModel, func(i, j int) bool { return byModel[i]["calls"].(int) > byModel[j]["calls"].(int) })

	recentJobs := make([]map[string]any, 0, min(limit, len(jobOrder)))
	for i, jKey := range jobOrder {
		if i >= limit {
			break
		}
		ja := jobMap[jKey]
		evs := make([]string, 0, len(ja.events))
		for e := range ja.events {
			evs = append(evs, e)
		}
		sort.Strings(evs)
		mods := make([]string, 0, len(ja.models))
		for m := range ja.models {
			mods = append(mods, m)
		}
		sort.Strings(mods)
		var ttft any
		if ja.ttftMs != nil {
			ttft = *ja.ttftMs
		}
		recentJobs = append(recentJobs, map[string]any{
			"jobId":             ja.jobID,
			"jobKind":           ja.kind,
			"userEmail":         ja.email,
			"status":            ja.status,
			"stagesCount":       ja.stages,
			"totalDurationMs":   ja.durationMs,
			"ttftMs":            ttft,
			"totalAttempts":     ja.attempts,
			"usedFallback":      ja.usedFallback,
			"degradedEvents":    evs,
			"inputTokens":       ja.inTok,
			"outputTokens":      ja.outTok,
			"cachedInputTokens": ja.cacheTok,
			"costUsd":           ja.cost,
			"models":            mods,
			"createdAt":         ja.createdAt,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"window":     window,
		"from":       fromStr,
		"to":         ts(now),
		"summary":    summary,
		"byKind":     byKind,
		"byStage":    byStage,
		"byModel":    byModel,
		"recentJobs": recentJobs,
	})
}

// GET /v1/admin/metrics/jobs/{jobId}
func (srv *Server) adminJobMetrics(w http.ResponseWriter, r *http.Request, _ *Session) {
	jobID := r.PathValue("jobId")
	rows, err := srv.read.Query(`
		SELECT id, stage, use_name, provider, model, is_fallback, fallback_from_model, fallback_reason,
		       status, finish_reason, attempts, duration_ms, ttft_ms, input_tokens, output_tokens,
		       cached_input_tokens, reasoning_tokens, cost_usd, cost_estimated, degradation_events,
		       error_code, error_message, created_at
		FROM generation_metrics
		WHERE job_id = ? OR id = ?
		ORDER BY created_at ASC`, jobID, jobID)
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	defer rows.Close()

	steps := []map[string]any{}
	for rows.Next() {
		var id, stage, useName, provider, model, status, createdAt string
		var fb, attempts, inTok, outTok, cacheTok, reasonTok, costEst int
		var durMs int64
		var fbFrom, fbReason, finish, degrad, errCode, errMsg sql.NullString
		var ttft sql.NullInt64
		var cost sql.NullFloat64
		if err := rows.Scan(&id, &stage, &useName, &provider, &model, &fb, &fbFrom, &fbReason,
			&status, &finish, &attempts, &durMs, &ttft, &inTok, &outTok,
			&cacheTok, &reasonTok, &cost, &costEst, &degrad, &errCode, &errMsg, &createdAt); err != nil {
			continue
		}
		events := []string{}
		if degrad.Valid && degrad.String != "" {
			_ = json.Unmarshal([]byte(degrad.String), &events)
		}
		var ttftOut, costOut any
		if ttft.Valid {
			ttftOut = ttft.Int64
		}
		if cost.Valid {
			costOut = cost.Float64
		}
		steps = append(steps, map[string]any{
			"id":                id,
			"stage":             stage,
			"useName":           useName,
			"provider":          provider,
			"model":             model,
			"isFallback":        fb == 1,
			"fallbackFromModel": nullable(fbFrom.String, fbFrom.Valid),
			"fallbackReason":    nullable(fbReason.String, fbReason.Valid),
			"status":            status,
			"finishReason":      nullable(finish.String, finish.Valid),
			"attempts":          attempts,
			"durationMs":        durMs,
			"ttftMs":            ttftOut,
			"inputTokens":       inTok,
			"outputTokens":      outTok,
			"cachedInputTokens": cacheTok,
			"reasoningTokens":   reasonTok,
			"costUsd":           costOut,
			"costEstimated":     costEst == 1,
			"degradationEvents": events,
			"errorCode":         nullable(errCode.String, errCode.Valid),
			"errorMessage":      nullable(errMsg.String, errMsg.Valid),
			"createdAt":         createdAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobID, "steps": steps})
}
