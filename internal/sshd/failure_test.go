package sshd

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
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

func TestARequestTheServerFailsToHandleIsAnsweredWithTheFailure(t *testing.T) {
	log := &syncLog{}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })

	e := newTestEnv(t, func(*Config) {})
	_, om := addMember(t, e, "Omar", domain.RoleCollaborator, false)
	helper := helperBeside(t, e)
	onMove := func(f func(domain.RunID) error) {
		e.runs.mu.Lock()
		defer e.runs.mu.Unlock()
		e.runs.onMove = f
	}
	onMove(func(domain.RunID) error { panic("move not handled") })
	handoff := protocol.RunHandoffParams{RunID: string(helper.ID), ToMemberID: string(om.ID)}
	client, other := controlAs(t, e, e.signer), controlAs(t, e, e.signer)

	var rpcErr *protocol.Error
	err := client.Call(protocol.MethodRunHandoff, handoff, nil)
	if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.CodeInternal || rpcErr.Message != "Cloudfield could not handle this request: move not handled" {
		t.Fatalf("Call = %v, want an internal error that says why", err)
	}
	if err := other.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: string(e.run.ID)}, nil); err != nil {
		t.Errorf("Call on another connection: %v", err)
	}
	onMove(func(run domain.RunID) error {
		return e.db.MoveHelperSlot(t.Context(), run, "life", store.HelperRemoved, time.Now(), store.HelperStarting)
	})
	if err := client.Call(protocol.MethodRunHandoff, handoff, nil); err != nil {
		t.Errorf("the request made again: %v", err)
	}
	for _, want := range []string{"level=ERROR", `work="answer run.handoff"`, "move not handled", "goroutine "} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
}
