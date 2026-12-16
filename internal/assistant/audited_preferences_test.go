package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type recordingCaller struct{ calls []string }

func (c *recordingCaller) Call(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	c.calls = append(c.calls, method)
	return json.RawMessage(`{}`), nil
}

func TestOnlyRememberAndForgetAreAuditedByTheService(t *testing.T) {
	var audited []string
	s := &Service{cfg: Config{AuditWrite: func(_ context.Context, member domain.MemberID, method string, _ json.RawMessage,
		run func() (json.RawMessage, *protocol.Error)) (json.RawMessage, *protocol.Error) {
		if member != "mem-1" {
			t.Errorf("audited as %q; want mem-1", member)
		}
		audited = append(audited, method)
		return run()
	}}}
	next := &recordingCaller{}
	c := auditedPreferences{Caller: next, s: s, m: &member{id: "mem-1"}}
	methods := []string{protocol.MethodAssistantRemember, protocol.MethodAssistantForget, protocol.MethodAssistantPreferences, protocol.MethodRunPause}
	for _, method := range methods {
		if _, perr := c.Call(t.Context(), method, json.RawMessage(`{}`)); perr != nil {
			t.Fatal(perr)
		}
	}
	if want := methods[:2]; !slices.Equal(audited, want) {
		t.Fatalf("audited = %v; want %v", audited, want)
	}
	if !slices.Equal(next.calls, methods) {
		t.Fatalf("answered = %v; want every call answered once: %v", next.calls, methods)
	}
}

// The writes the service answers itself besides remember and forget,
// my_memory.write, my_memory.retire and present, are each audited as the
// Assistant's writes, refused or not, through the member's tool socket.
func TestTheServicesOwnWritesAreAudited(t *testing.T) {
	for _, method := range []string{protocol.MethodAssistantMyMemoryWrite, protocol.MethodAssistantMyMemoryRetire, protocol.MethodAssistantPresent} {
		t.Run(method, func(t *testing.T) {
			var audited []string
			w := newIdleWorld(t)
			w.configure = func(c *Config) {
				c.AuditWrite = func(_ context.Context, member domain.MemberID, method string, _ json.RawMessage,
					run func() (json.RawMessage, *protocol.Error)) (json.RawMessage, *protocol.Error) {
					if member != w.member {
						t.Errorf("audited as %q; want %q", member, w.member)
					}
					audited = append(audited, method)
					return run()
				}
			}
			w.boot()
			below := w.svc.toolServer(w.svc.member(w.member)).Caller.(grantGate).Caller
			_, _ = below.Call(t.Context(), method, json.RawMessage(`{}`))
			if !slices.Equal(audited, []string{method}) {
				t.Fatalf("audited = %v; want %s once", audited, method)
			}
		})
	}
}
