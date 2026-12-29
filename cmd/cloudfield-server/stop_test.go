package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAStopThatHangsIsCutAtItsBound(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	hung := make(chan struct{})
	defer close(hung)
	run := func(ctx context.Context) error {
		<-ctx.Done()
		<-hung
		return nil
	}
	time.AfterFunc(20*time.Millisecond, stop)
	start := time.Now()
	err := runWithStopBound(ctx, run, 100*time.Millisecond)
	if !errors.Is(err, errStopCut) {
		t.Fatalf("a stop that hangs returned %v, want it cut", err)
	}
	if took := time.Since(start); took < 120*time.Millisecond || took > 5*time.Second {
		t.Fatalf("the stop was cut after %s, want 100ms after it began at 20ms", took)
	}
}

func TestAStopWithinItsBoundReturnsWhatTheServerDid(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	failed := errors.New("close failed")
	run := func(ctx context.Context) error {
		<-ctx.Done()
		return failed
	}
	stop()
	if err := runWithStopBound(ctx, run, time.Minute); !errors.Is(err, failed) || errors.Is(err, errStopCut) {
		t.Fatalf("a stop that ends in time returned %v, want the server's own error", err)
	}
}
