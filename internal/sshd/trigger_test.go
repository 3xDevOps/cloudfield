package sshd

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// The whole way from connecting a tool to seeing its request: the key is
// shown once, the address takes a request, and the workspace's members see
// what came of it. Only the trigger's creator or an admin may change it.
func TestATriggerFromSaveToItsRequest(t *testing.T) {
	t.Parallel()
	e := templateEnv(t, &testClock{now: time.Date(2026, 8, 13, 3, 0, 0, 0, time.UTC)})
	ws := string(e.ws.ID)
	adaSigner := e.signer
	bobSigner, _ := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	eveSigner, _ := addMember(t, e, "Eve", domain.RoleCollaborator, false)
	vicSigner, _ := addMember(t, e, "Vic", domain.RoleViewer, false)
	ada, bob, eve, vic := controlAs(t, e, adaSigner), controlAs(t, e, bobSigner), controlAs(t, e, eveSigner), controlAs(t, e, vicSigner)
	if err := ada.Call(protocol.MethodTemplateSave, protocol.TemplateSaveParams{WorkspaceID: ws, Name: "fix", Task: "Fix it.", Harness: "claude"}, nil); err != nil {
		t.Fatalf("template.save: %v", err)
	}
	save := protocol.TriggerSaveParams{WorkspaceID: ws, Template: "fix", Provider: "datadog"}
	var pe *protocol.Error
	if err := bob.Call(protocol.MethodTriggerSave, save, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeUnavailable || !strings.Contains(pe.Message, "has no edge") {
		t.Fatalf("trigger.save without an edge = %v, want CodeUnavailable naming the edge", err)
	}
	e.srv.SetEdgeOwner(&fakeEdgeOwner{})

	if err := vic.Call(protocol.MethodTriggerSave, save, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("a viewer's trigger.save = %v, want CodeDenied", err)
	}
	var saved protocol.TriggerSaveResult
	if err := bob.Call(protocol.MethodTriggerSave, save, &saved); err != nil {
		t.Fatalf("trigger.save: %v", err)
	}
	g := saved.Trigger
	if saved.Key == "" || !strings.HasSuffix(g.URL, triggerPath+g.ID) || g.HourlyLimit != 5 || g.NeedsSecret {
		t.Fatalf("trigger.save = %+v, key set %t", g, saved.Key != "")
	}
	var again protocol.TriggerSaveResult
	if err := eve.Call(protocol.MethodTriggerSave, save, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("another member's trigger.save = %v, want CodeDenied", err)
	}
	if err := eve.Call(protocol.MethodTriggerDelete, protocol.TriggerDeleteParams{WorkspaceID: ws, ID: g.ID}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("another member's trigger.delete = %v, want CodeDenied", err)
	}
	if err := bob.Call(protocol.MethodTriggerSave, save, &again); err != nil || again.Key != "" || again.Trigger.ID != g.ID {
		t.Fatalf("saving again = %+v, %v; want the same trigger and no key", again.Trigger, err)
	}

	req := httptest.NewRequest(http.MethodPost, g.URL, strings.NewReader(`{"title":"Latency on web","group":"1"}`))
	req.Header.Set("Authorization", "Bearer "+saved.Key)
	rec := httptest.NewRecorder()
	e.srv.EdgeHTTP(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("request = %d %s", rec.Code, rec.Body)
	}
	var got protocol.TriggerRequestsResult
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := vic.Call(protocol.MethodTriggerRequests, protocol.TriggerRequestsParams{WorkspaceID: ws, Template: "fix"}, &got); err != nil {
			t.Fatalf("trigger.requests: %v", err)
		}
		if len(got.Requests) == 1 && got.Requests[0].State != "queued" || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(got.Requests) != 1 || got.Requests[0].State != "launched" || got.Requests[0].Title != "Latency on web" || got.Requests[0].Provider != "datadog" {
		t.Fatalf("trigger.requests = %+v, want the request launched", got.Requests)
	}
	var list protocol.TriggerListResult
	if err := vic.Call(protocol.MethodTriggerList, protocol.TriggerListParams{WorkspaceID: ws}, &list); err != nil || len(list.Triggers) != 1 || list.Triggers[0].LastRequestAt == "" || list.Unavailable != "" {
		t.Fatalf("trigger.list = %+v, %v", list, err)
	}
	if err := ada.Call(protocol.MethodTriggerSave, save, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied || !strings.Contains(pe.Message, "take it over") {
		t.Fatalf("an admin's plain trigger.save of Bob's trigger = %v, want CodeDenied naming the takeover", err)
	}
	mine := save
	mine.TakeOver = true
	if err := eve.Call(protocol.MethodTriggerSave, mine, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("a collaborator's takeover = %v, want CodeDenied", err)
	}
	var taken protocol.TriggerSaveResult
	if err := ada.Call(protocol.MethodTriggerSave, mine, &taken); err != nil || taken.Trigger.ID != g.ID || taken.Trigger.MemberID == g.MemberID || taken.Key == "" || taken.Key == saved.Key {
		t.Fatalf("an admin's takeover = %+v, a new key %t, %v", taken.Trigger, taken.Key != saved.Key, err)
	}
	if err := ada.Call(protocol.MethodTriggerDelete, protocol.TriggerDeleteParams{WorkspaceID: ws, ID: g.ID}, nil); err != nil {
		t.Fatalf("an admin's trigger.delete: %v", err)
	}
	var audit protocol.AuditListResult
	if err := ada.Call(protocol.MethodAuditList, protocol.AuditListParams{Security: true}, &audit); err != nil {
		t.Fatalf("audit.list: %v", err)
	}
	var changes []string
	for _, a := range audit.Entries {
		if a.Target == g.ID {
			changes = append(changes, a.Method)
		}
	}
	if want := []string{protocol.MethodTriggerDelete, protocol.MethodTriggerSave, protocol.MethodTriggerSave, protocol.MethodTriggerSave}; !slices.Equal(changes, want) {
		t.Fatalf("the security audit names the trigger in %q, want %q", changes, want)
	}
}
