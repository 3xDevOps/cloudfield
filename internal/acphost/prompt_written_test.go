package acphost

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
)

// promptGate holds each session/prompt write until open is closed, then
// fails it with err when set.
type promptGate struct {
	io.WriteCloser
	open chan struct{}
	err  error
}

func (g *promptGate) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(`"session/prompt"`)) {
		<-g.open
		if g.err != nil {
			return 0, g.err
		}
	}
	return g.WriteCloser.Write(p)
}

type writtenPrompt struct {
	turn int64
	err  error
}

func TestPromptWrittenIsReportedOnceTheWriteReturns(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{{"written", nil}, {"failed", errors.New("broken pipe")}} {
		t.Run(tc.name, func(t *testing.T) {
			agentIn, hostOut := io.Pipe()
			hostIn, agentOut := io.Pipe()
			agent := acpmock.New(loadFixture(t, "claude"))
			go func() {
				agent.Serve(agentIn, agentOut)
				_ = agentOut.Close()
			}()
			gate := &promptGate{WriteCloser: hostOut, open: make(chan struct{}), err: tc.err}
			var mu sync.Mutex
			var got []writtenPrompt
			cfg := Config{LogPath: filepath.Join(t.TempDir(), "run.items.jsonl"), Cwd: "/workspace", Logger: discard,
				OnPromptWritten: func(turn int64, err error) {
					mu.Lock()
					got = append(got, writtenPrompt{turn, err})
					mu.Unlock()
				}}
			s, err := Start(t.Context(), hostIn, gate, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close(); <-s.Done() })
			if r, err := s.Prompt(t.Context(), textPrompt("hello"), false, nil); err != nil || !r.Grace {
				t.Fatalf("Prompt with its write held = %+v, %v; want sent after the grace", r, err)
			}
			mu.Lock()
			early := len(got)
			mu.Unlock()
			if early != 0 {
				t.Fatalf("OnPromptWritten ran %d times before the write returned", early)
			}
			close(gate.open)
			deadline := time.Now().Add(5 * time.Second)
			for {
				mu.Lock()
				n := len(got)
				mu.Unlock()
				if n > 0 || time.Now().After(deadline) {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			time.Sleep(50 * time.Millisecond)
			mu.Lock()
			defer mu.Unlock()
			if len(got) != 1 || got[0].turn != 1 || !errors.Is(got[0].err, tc.err) {
				t.Fatalf("OnPromptWritten got %+v, want turn 1 once with %v", got, tc.err)
			}
		})
	}
}
