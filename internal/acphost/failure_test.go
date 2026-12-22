package acphost

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/contain"
)

type syncLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func captureLog(t *testing.T) *syncLog {
	t.Helper()
	out := &syncLog{}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(out, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return out
}

func waitDone(t *testing.T, s *Session) {
	t.Helper()
	select {
	case <-s.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the session did not end")
	}
}

func imageChunk() any {
	return map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "image", "data": "aW1hZ2U=", "mimeType": "image/png"},
	}
}

func TestAFailureToHandleAnUpdateEndsOneConversation(t *testing.T) {
	log := captureLog(t)
	failing := newMockAgent(t, loadFixture(t, "claude"))
	failing.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		m.update(imageChunk())
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, _ := startMock(t, failing, Config{ID: "run-failing", SaveImage: func(string) (Content, error) { panic("image not handled") }})
	other, otherStates := startMock(t, newMockAgent(t, loadFixture(t, "claude")), Config{ID: "run-other"})

	_, _ = s.Prompt(context.Background(), textPrompt("draw"), false, nil)
	waitDone(t, s)
	if err := s.Failure(); err == nil || err.Error() != "image not handled" {
		t.Errorf("Failure = %v, want image not handled", err)
	}
	if !s.State().Closed {
		t.Error("the session takes more input")
	}
	if _, err := other.Prompt(context.Background(), textPrompt("go on"), false, nil); err != nil {
		t.Errorf("the other session's Prompt: %v", err)
	}
	if got := otherStates.waitIdle(t); got != "end_turn" {
		t.Errorf("the other session's turn ended with %q, want end_turn", got)
	}
	if other.Failure() != nil {
		t.Errorf("the other session's Failure = %v, want nil", other.Failure())
	}
	for _, want := range []string{"id=run-failing", "image not handled", "goroutine "} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
}

func TestAFailureToHandleAReportEndsItsConversation(t *testing.T) {
	log := captureLog(t)
	m := newMockAgent(t, loadFixture(t, "claude"))
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		m.update(map[string]any{"sessionUpdate": "session_info_update", "title": "Fix the login"})
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, _ := startMock(t, m, Config{ID: "run-failing", OnTitle: func(string) { panic("title not handled") }})
	_, _ = s.Prompt(context.Background(), textPrompt("go on"), false, nil)
	waitDone(t, s)
	if err := s.Failure(); err == nil || err.Error() != "title not handled" {
		t.Errorf("Failure = %v, want title not handled", err)
	}
	if !strings.Contains(log.String(), "goroutine ") {
		t.Errorf("log lacks a stack:\n%s", log)
	}
}

func TestASessionAnswersAfterAFailedPrompt(t *testing.T) {
	captureLog(t)
	take := func(string) error { panic("message not recorded") }
	s, _ := startMock(t, newMockAgent(t, loadFixture(t, "claude")), Config{ID: "run-failing", Take: func(tag string) error { return take(tag) }})
	err := contain.Call("send a prompt", "run-failing", func() error {
		_, err := s.Prompt(WithTag(context.Background(), "msg-1"), textPrompt("first"), false, nil)
		return err
	})
	if err == nil || err.Error() != "message not recorded" {
		t.Fatalf("Prompt = %v, want message not recorded", err)
	}
	if st := s.State(); st.TurnInFlight {
		t.Error("a turn runs")
	}
	take = func(string) error { return errors.New("refused") }
	if _, err := s.Prompt(WithTag(context.Background(), "msg-1"), textPrompt("again"), false, nil); err == nil || err.Error() != "refused" {
		t.Errorf("Prompt = %v, want refused", err)
	}
}
