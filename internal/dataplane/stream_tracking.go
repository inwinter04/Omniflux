package dataplane

import (
	"context"
	"sync"
)

// StreamTracker 跟踪流式请求从入口到用量、预算与 HalfOpen 清理完成的完整生命周期。
type StreamTracker struct {
	mu     sync.Mutex
	active int
	done   chan struct{}
}

func NewStreamTracker() *StreamTracker {
	return &StreamTracker{}
}

// Begin 登记一个流式请求，返回幂等的完成函数。
func (t *StreamTracker) Begin() func() {
	if t == nil {
		return func() {}
	}
	t.mu.Lock()
	if t.active == 0 {
		t.done = make(chan struct{})
	}
	t.active++
	t.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			t.active--
			if t.active == 0 {
				close(t.done)
			}
			t.mu.Unlock()
		})
	}
}

func (t *StreamTracker) Wait(ctx context.Context) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	if t.active == 0 {
		t.mu.Unlock()
		return nil
	}
	done := t.done
	t.mu.Unlock()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d Deps) beginStreamLifecycle() func() {
	return d.Streams.Begin()
}

func (d Deps) beginStream() func() {
	metricActiveStreams.Inc()
	var once sync.Once
	return func() {
		once.Do(metricActiveStreams.Dec)
	}
}
