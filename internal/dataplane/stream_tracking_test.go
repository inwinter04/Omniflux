package dataplane

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestStreamTrackerConcurrentWaitBeginDone(t *testing.T) {
	tracker := NewStreamTracker()
	baselineDone := tracker.Begin()
	const workers = 128

	waitErrors := make(chan error, workers)
	var waiters sync.WaitGroup
	waiters.Add(workers)
	for range workers {
		go func() {
			defer waiters.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			waitErrors <- tracker.Wait(ctx)
		}()
	}

	var modifiers sync.WaitGroup
	modifiers.Add(workers)
	for range workers {
		go func() {
			defer modifiers.Done()
			done := tracker.Begin()
			done()
			done()
		}()
	}
	modifiers.Wait()
	baselineDone()
	waiters.Wait()
	close(waitErrors)
	for err := range waitErrors {
		if err != nil {
			t.Fatalf("Wait returned error: %v", err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := tracker.Wait(ctx); err != nil {
		t.Fatalf("final Wait: %v", err)
	}
}

func TestStreamTrackerWaitTimeoutAndCompletion(t *testing.T) {
	tracker := NewStreamTracker()
	done := tracker.Begin()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := tracker.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait error = %v, want deadline exceeded", err)
	}
	done()

	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := tracker.Wait(ctx); err != nil {
		t.Fatalf("Wait after Done: %v", err)
	}
}

func TestStreamTrackerZeroValueAndNil(t *testing.T) {
	var tracker StreamTracker
	done := tracker.Begin()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := tracker.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("zero-value Wait error = %v", err)
	}
	done()
	if err := tracker.Wait(context.Background()); err != nil {
		t.Fatalf("zero-value Wait after Done: %v", err)
	}

	var nilTracker *StreamTracker
	if err := nilTracker.Wait(context.Background()); err != nil {
		t.Fatalf("nil Wait: %v", err)
	}
	nilTracker.Begin()()
}
