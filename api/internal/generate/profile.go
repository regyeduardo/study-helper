package generate

import (
	"context"
	"sync"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// CallProfile carries Spec 009 per-stage execution hints through context without breaking
// the backward-compatible generate.Chat signature.
type CallProfile struct {
	Stage           string
	Temperature     *float64
	ReasoningEffort string // "" | "none" | "minimal" | "low" | "medium" | "high"
	JSONMode        bool
	JSONSchema      *transcribe.JSONSchemaSpec
	CacheSystem     bool
	SharedPrefix    string
	OnDelta         func(string)
	OnEvent         func(event string)
}

type callProfileKey struct{}
type progressHookKey struct{}

// WithCallProfile attaches a CallProfile to ctx for the server's AI execution wrapper.
func WithCallProfile(ctx context.Context, p CallProfile) context.Context {
	return context.WithValue(ctx, callProfileKey{}, p)
}

// CallProfileFromContext returns the CallProfile attached to ctx, if any.
func CallProfileFromContext(ctx context.Context) (CallProfile, bool) {
	if ctx == nil {
		return CallProfile{}, false
	}
	p, ok := ctx.Value(callProfileKey{}).(CallProfile)
	return p, ok
}

// ProgressFunc reports real part progress (stage message, done, total).
type ProgressFunc func(stage string, done, total int)

// WithProgress attaches an optional progress callback to ctx.
func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressHookKey{}, fn)
}

func reportProgress(ctx context.Context, stage string, done, total int) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(progressHookKey{}).(ProgressFunc); ok && fn != nil {
		fn(stage, done, total)
	}
}

func emitDegradation(ctx context.Context, event string) {
	if p, ok := CallProfileFromContext(ctx); ok && p.OnEvent != nil {
		p.OnEvent(event)
	}
}

func floatPtr(v float64) *float64 { return &v }

// runPool executes fn over items[0..n-1] with bounded concurrency, preserving output order.
// Returns the first error encountered (canceling remaining work via derived context).
func runPool[T any, R any](ctx context.Context, items []T, concurrency int, fn func(ctx context.Context, idx int, item T) (R, error)) ([]R, error) {
	n := len(items)
	if n == 0 {
		return nil, nil
	}
	if concurrency <= 0 {
		concurrency = 1
	}
	if concurrency > n {
		concurrency = n
	}
	out := make([]R, n)
	if concurrency == 1 {
		for i, item := range items {
			res, err := fn(ctx, i, item)
			if err != nil {
				return nil, err
			}
			out[i] = res
		}
		return out, nil
	}

	poolCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan int, n)
	for i := 0; i < n; i++ {
		jobs <- i
	}
	close(jobs)

	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if poolCtx.Err() != nil {
					return
				}
				res, err := fn(poolCtx, idx, items[idx])
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
						cancel()
					}
					mu.Unlock()
					return
				}
				out[idx] = res
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}
