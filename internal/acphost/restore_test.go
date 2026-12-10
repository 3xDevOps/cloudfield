package acphost

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestAnOpenWithARecordedConversationNeverStartsANewOne(t *testing.T) {
	for _, tc := range []struct {
		name         string
		resume, load string
		want         string
	}{
		{"resume and load fail", "resume broke", "load broke", "load broke"},
		{"the agent has no such session", "Session not found", "Session not found", "Session not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMockAgent(t, loadFixture(t, "codex"))
			m.resume = func() *acp.RequestError { return &acp.RequestError{Code: -32603, Message: tc.resume} }
			m.load = func() *acp.RequestError { return &acp.RequestError{Code: -32603, Message: tc.load} }
			path := filepath.Join(t.TempDir(), "run.items.jsonl")
			r, w := m.pipes()
			_, err := Start(context.Background(), r, w, Config{LogPath: path, Cwd: "/workspace", SessionID: "recorded", Logger: discard})
			var lost *RestoreError
			if !errors.As(err, &lost) || lost.SessionID != "recorded" || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Start = %v, want a RestoreError for the recorded conversation with the agent's %q", err, tc.want)
			}
			if !strings.HasPrefix(err.Error(), "restore conversation recorded: ") {
				t.Fatalf("Start = %q, want it to name the conversation first", err)
			}
			if !m.called(acp.AgentMethodSessionResume) || !m.called(acp.AgentMethodSessionLoad) || m.called(acp.AgentMethodSessionNew) {
				t.Fatalf("the agent was asked %v, want session/resume and session/load and never session/new", m.methods)
			}
			log, err := OpenLogReadOnly(path)
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close() //nolint:errcheck // read only
			if n := log.Len(); n != 0 {
				t.Fatalf("the failed restore recorded %d items, want none", n)
			}
		})
	}
}

// neitherRestore is fix as an agent that declares neither session/resume
// nor session/load gives it.
func neitherRestore(fix fixture) fixture {
	fix.Initialize = bytes.Replace(fix.Initialize, []byte(`"loadSession": true`), []byte(`"loadSession": false`), 1)
	fix.Initialize = bytes.Replace(fix.Initialize, []byte(`"resume": {}`), []byte(`"list": {}`), 1)
	return fix
}

func TestTheAutomaticCaseIsDecidedAtInitialize(t *testing.T) {
	m := newMockAgent(t, neitherRestore(loadFixture(t, "claude")))
	// An agent that declared a way to restore and failed would end the open.
	m.resume = func() *acp.RequestError { return &acp.RequestError{Code: -32603, Message: "never asked"} }
	m.load = m.resume
	s, _ := startMock(t, m, Config{SessionID: "recorded"})
	if info := s.Info(); info.Resume || info.LoadSession {
		t.Fatalf("the agent declared %+v, want neither way to restore", info)
	}
	if m.called(acp.AgentMethodSessionResume) || m.called(acp.AgentMethodSessionLoad) || !m.called(acp.AgentMethodSessionNew) {
		t.Fatalf("the agent was asked %v, want session/new alone", m.methods)
	}
	if s.SessionID() == "recorded" || s.SessionID() != m.sessionID() {
		t.Fatalf("the session is %q, want the new one %q", s.SessionID(), m.sessionID())
	}
	its := items(t, s)
	notices := ofKind(its, KindNotice)
	if resets := ofKind(its, KindReset); len(resets) != 1 || len(notices) != 1 || !strings.Contains(notices[0].Notice.Description, "neither session/resume nor session/load") {
		t.Fatalf("%d resets and notices %+v, want one reset and a notice that names why", len(resets), notices)
	}
}

func TestANewSessionAfterAnEarlierOnesTurnStartsANewEpoch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.items.jsonl")
	first := newMockAgent(t, loadFixture(t, "codex"))
	s, rec := startMock(t, first, Config{LogPath: path})
	if resets := ofKind(items(t, s), KindReset); len(resets) != 0 {
		t.Fatalf("a first session recorded %d resets, want none", len(resets))
	}
	if _, err := s.Prompt(context.Background(), textPrompt("ping"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	_ = s.Close()
	_ = first.stdout.Close()
	<-s.Done()

	next, _ := startMock(t, newMockAgent(t, loadFixture(t, "codex")), Config{LogPath: path})
	resets := ofKind(items(t, next), KindReset)
	if len(resets) != 1 || resets[0].Epoch != 1 || Answered(next.Log()) {
		t.Fatalf("resets %+v and an answered turn %t, want one reset that opens epoch 1 with no answered turn", resets, Answered(next.Log()))
	}
}
