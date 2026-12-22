package coord

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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

func TestARequestTheServerFailsToHandleEndsItsConnection(t *testing.T) {
	log := &syncLog{}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })

	sink := &fakeSink{hold: func() (string, error) { panic("report not handled") }}
	h := newHarness(t, 2, func(c *Config) { c.Reports = sink })
	h.start()
	for _, run := range []domain.RunID{h.run(0), h.run(1)} {
		if _, err := h.svc.Provision(context.Background(), run, nil); err != nil {
			t.Fatalf("Provision: %v", err)
		}
	}
	failing, other := h.dial(t, h.run(0)), h.dial(t, h.run(1))
	stop := protocol.RunReportParams{State: string(agentstatus.Idle), Reason: agentstatus.ReasonIdle, Stop: true}

	var rpcErr *protocol.Error
	err := failing.Call(protocol.MethodRunReport, stop, nil)
	if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.CodeInternal || rpcErr.Message != "Cloudfield could not handle this request: report not handled" {
		t.Fatalf("Call = %v, want an internal error that says why", err)
	}
	if err := failing.Call(protocol.MethodRunReport, stop, nil); err == nil || errors.As(err, &rpcErr) && rpcErr.Code == protocol.CodeInternal && strings.Contains(err.Error(), "not handled") {
		t.Errorf("a second Call on the connection = %v, want it closed", err)
	}
	sink.hold = nil
	if err := other.Call(protocol.MethodRunReport, stop, nil); err != nil {
		t.Errorf("the other session's Call: %v", err)
	}
	if err := h.dial(t, h.run(0)).Call(protocol.MethodRunReport, stop, nil); err != nil {
		t.Errorf("Call on a new connection: %v", err)
	}
	for _, want := range []string{"level=ERROR", "id=" + string(h.run(0)), "report not handled", "goroutine "} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
}
