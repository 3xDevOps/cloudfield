package acphost

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
)

func TestTurnStateCarriesTheTurnsFailedRecord(t *testing.T) {
	agentIn, hostOut := io.Pipe()
	hostIn, agentOut := io.Pipe()
	agent := acpmock.New(loadFixture(t, "claude"))
	go func() {
		agent.Serve(agentIn, agentOut)
		_ = agentOut.Close()
	}()
	idle := make(chan TurnState, 16)
	path := filepath.Join(t.TempDir(), "run.items.jsonl")
	cfg := Config{LogPath: path, Cwd: "/workspace", Logger: discard,
		OnState: func(st TurnState) {
			if !st.Working {
				select {
				case idle <- st:
				default:
				}
			}
		}}
	s, err := Start(t.Context(), hostIn, hostOut, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(); <-s.Done() })
	turnEnd := func(turn int64) TurnState {
		t.Helper()
		for {
			select {
			case st := <-idle:
				if st.Turn == turn {
					return st
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the turn did not end")
			}
		}
	}
	if _, err = s.Prompt(t.Context(), textPrompt("hello"), false, nil); err != nil {
		t.Fatal(err)
	}
	if st := turnEnd(1); st.Unrecorded != nil {
		t.Fatalf("a recorded turn ended with Unrecorded %v", st.Unrecorded)
	}
	// A descriptor that cannot write stands in for a full disk.
	readOnly, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.log.mu.Lock()
	writable := s.log.f
	s.log.f = readOnly
	s.log.mu.Unlock()
	_ = writable.Close()
	if _, err = s.Prompt(t.Context(), textPrompt("hello"), false, nil); err != nil {
		t.Fatal(err)
	}
	if st := turnEnd(2); st.Unrecorded == nil {
		t.Fatal("a turn whose items were not recorded ended with no Unrecorded")
	}
}
