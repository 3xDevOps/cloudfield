package ptyhost

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// requireReturn fails t unless call returns while a session's lock is held.
func requireReturn(t *testing.T, what string, call func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		call()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not return", what)
	}
}

func TestHistoryOfOneSessionLeavesOthersTheirSlots(t *testing.T) {
	h, _ := newTestHost(t)
	busy, other := domain.RunID("busy"), domain.RunID("other")
	for _, run := range []domain.RunID{busy, other} {
		if err := h.StartSession(t.Context(), RunSession(run), newFakeAtt()); err != nil {
			t.Fatal(err)
		}
		h.lookup(RunSession(run)).deliver([]byte("line of " + string(run) + "\r\n"))
	}
	s := h.lookup(RunSession(busy))
	requests := cap(historyReadSlots) + 1
	answers := make(chan error, requests)
	answer := func() error {
		t.Helper()
		select {
		case err := <-answers:
			return err
		case <-time.After(10 * time.Second):
			t.Fatal("a request for the busy session's history did not return")
			return nil
		}
	}
	// ask starts the requests and returns once each waits.
	ask := func(ctx context.Context) {
		t.Helper()
		waiting := make(chan struct{}, requests)
		for range requests {
			go func() {
				_, err := h.History(&historyAdmissionContext{Context: ctx, entered: waiting}, busy, "", "", 1)
				answers <- err
			}()
		}
		for range requests {
			select {
			case <-waiting:
			case <-time.After(10 * time.Second):
				t.Fatal("a request for the busy session's history does not wait with its context")
			}
		}
	}
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		before := runtime.NumGoroutine()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ask(ctx)
		requireReturn(t, "the other session's history", func() {
			page, err := h.History(t.Context(), other, "", "", 1)
			if err != nil || strings.Join(historyTexts(page.Lines), ",") != "line of other" {
				t.Errorf("other session's history = %+v, %v", page, err)
			}
		})
		cancel()
		for range requests {
			if err := answer(); !errors.Is(err, context.Canceled) {
				t.Fatalf("busy session's history = %v, want context.Canceled", err)
			}
		}
		waitFor(t, "the requests to leave no goroutine", func() bool { return runtime.NumGoroutine() <= before })
		ask(t.Context())
	}()
	for range requests {
		if err := answer(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTheSweepReadsABusyTerminalsTimes(t *testing.T) {
	h, _ := newTestHost(t)
	key := RunSession("busy")
	if err := h.StartSession(t.Context(), key, newFakeAtt()); err != nil {
		t.Fatal(err)
	}
	s := h.lookup(key)
	s.deliver([]byte("output"))
	s.noteTyped([]byte("draft"))
	s.mu.Lock()
	defer s.mu.Unlock()
	requireReturn(t, "a read of the terminal's times", func() {
		if out, ok := h.LastOutput(key); !ok || out.IsZero() {
			t.Errorf("LastOutput = %v, %t, want the time of the output", out, ok)
		}
		if _, ok := h.LastInput(key); !ok {
			t.Error("LastInput = false, want true")
		}
		if h.Drafting(key).IsZero() {
			t.Error("Drafting = zero, want the time of the draft")
		}
		if got := h.ActiveSessions(string(key)); len(got) != 1 {
			t.Errorf("ActiveSessions = %v, want the terminal", got)
		}
	})
}

// A line counts as submitted once a person presses Enter: a draft, or
// Alt+Enter's newline in one, does not.
func TestSubmittedIsWhenAPersonPressedEnter(t *testing.T) {
	h, _ := newTestHost(t)
	key := RunSession("submit")
	if err := h.StartSession(t.Context(), key, newFakeAtt()); err != nil {
		t.Fatal(err)
	}
	s := h.lookup(key)
	for _, typed := range []string{"draft", "\x1b\r"} {
		s.noteTyped([]byte(typed))
		if at := h.Submitted(key); !at.IsZero() {
			t.Fatalf("Submitted after %q = %v, want never", typed, at)
		}
	}
	for _, typed := range []string{"\r", "yes\rand more"} {
		before := time.Now()
		s.noteTyped([]byte(typed))
		if at := h.Submitted(key); at.Before(before) {
			t.Fatalf("Submitted after %q = %v, want now", typed, at)
		}
	}
}

// The carriage returns of a bracketed paste are lines of a draft, however
// the paste is split across writes. Enter after it submits them.
func TestAPasteIsNoSubmittedLine(t *testing.T) {
	for name, writes := range map[string][]string{
		"whole":          {"\x1b[200~one\rtwo\r\x1b[201~"},
		"split in text":  {"\x1b[200~one\r", "two\r", "\x1b[201~"},
		"split in marks": {"\x1b[2", "00~one\rtwo\r\x1b[20", "1~"},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newTestHost(t)
			key := RunSession("paste")
			if err := h.StartSession(t.Context(), key, newFakeAtt()); err != nil {
				t.Fatal(err)
			}
			s := h.lookup(key)
			for _, w := range writes {
				s.noteTyped([]byte(w))
			}
			if at := h.Submitted(key); !at.IsZero() {
				t.Fatalf("Submitted after a paste = %v, want never", at)
			}
			s.noteTyped([]byte("\r"))
			if h.Submitted(key).IsZero() {
				t.Fatal("Enter after the paste submitted nothing")
			}
		})
	}
}
