package edgetest

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretstore"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/templates"
)

// lateTemplates is the template service of a server whose store exists
// only once it started.
type lateTemplates struct{ sshd.TemplateService }

// TestAToolsRequestThroughTheEdgeLaunchesATemplate connects Sentry and
// Datadog to a template over relayed SSH, then sends what each sends to
// its address at a real edge: the tool's proof arrives with the body
// unchanged, each request starts one session, and the address answers
// nobody else.
func TestAToolsRequestThroughTheEdgeLaunchesATemplate(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	late := &lateTemplates{}
	s := h.newConnectorServer(newConnectorClient(t), sshd.Services{Templates: late})
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	svc, err := templates.New(templates.Config{Store: s.db, Bus: bus, Runs: launcher{db: s.db}, Keys: secretstore.New(t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	late.TemplateService = svc
	if err = svc.Start(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	al := h.login(alice)[0]
	h.claimServer(al, s)
	ws := &domain.Workspace{Name: "api", BaseBranch: "main"}
	if err = s.db.CreateWorkspace(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
	grantEveryone(t, s.db, ws.ID)
	ctl := h.control(al, s)
	call[protocol.TemplateSaveResult](t, ctl, protocol.MethodTemplateSave, protocol.TemplateSaveParams{WorkspaceID: string(ws.ID), Name: "fix", Task: "Fix it.", Harness: "claude"})
	const secret = "sentry-client-secret"
	sentry := call[protocol.TriggerSaveResult](t, ctl, protocol.MethodTriggerSave, protocol.TriggerSaveParams{WorkspaceID: string(ws.ID), Template: "fix", Provider: "sentry", Secret: secret}).Trigger
	datadog := call[protocol.TriggerSaveResult](t, ctl, protocol.MethodTriggerSave, protocol.TriggerSaveParams{WorkspaceID: string(ws.ID), Template: "fix", Provider: "datadog"})
	if !strings.HasPrefix(sentry.URL, h.relayURL+"/mcp/"+s.id+"/") {
		t.Fatalf("address = %s, want one at the edge %s", sentry.URL, h.relayURL)
	}

	event := `{"action":"triggered","data":{"event":{"issue_id":"7","title":"TypeError: total is undefined"}}}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(event))
	for _, send := range []struct {
		url    string
		header http.Header
		body   string
		want   int
	}{
		{sentry.URL, http.Header{"Sentry-Hook-Resource": {"event_alert"}, "Sentry-Hook-Signature": {hex.EncodeToString(mac.Sum(nil))}}, event, http.StatusAccepted},
		{sentry.URL, http.Header{"Sentry-Hook-Resource": {"event_alert"}, "Sentry-Hook-Signature": {hex.EncodeToString(mac.Sum(nil))}}, event + " ", http.StatusUnauthorized},
		{datadog.Trigger.URL, http.Header{"Authorization": {"Bearer " + datadog.Key}}, `{"title":"Latency on web"}`, http.StatusAccepted},
		{datadog.Trigger.URL, nil, `{"title":"nobody"}`, http.StatusUnauthorized},
		{datadog.Trigger.URL + "x", http.Header{"Authorization": {"Bearer " + datadog.Key}}, `{}`, http.StatusNotFound},
	} {
		if resp, body := mcpRequest(t, http.MethodPost, send.url, send.header, strings.NewReader(send.body)); resp.StatusCode != send.want {
			t.Fatalf("POST %s with %s: %s %s, want %d", send.url, send.body, resp.Status, body, send.want)
		}
	}
	eventually(t, "both sessions", func() error {
		runs, err := s.db.ListRunsByMember(t.Context(), s.memberOf(t, alice).ID)
		if err != nil {
			return err
		}
		var tasks strings.Builder
		for _, r := range runs {
			tasks.WriteString(r.Task)
		}
		if len(runs) != 2 || !strings.Contains(tasks.String(), "TypeError: total is undefined") || !strings.Contains(tasks.String(), "Latency on web") {
			return fmt.Errorf("%d sessions: %s", len(runs), tasks.String())
		}
		return nil
	})
	time.Sleep(50 * time.Millisecond)
	if runs, err := s.db.ListRunsByMember(t.Context(), s.memberOf(t, alice).ID); err != nil || len(runs) != 2 {
		t.Fatalf("%d sessions, %v; want only the two", len(runs), err)
	}
}
