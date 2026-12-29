package children

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A session cannot start a subsession that asks less than it does: the
// field a person's launch takes is refused, and the subsession follows
// whatever its parent has, off included.
func TestASubsessionFollowsItsParentAndCannotChooseAutoAllow(t *testing.T) {
	h := newHarness(t)
	root := h.run(h.ada.ID, domain.LaunchACP, "root")
	raw := json.RawMessage(`{"harness":"codex","purpose":"review the change","task":"t","idempotency_key":"k1","permission_prompts":"allow"}`)
	if _, err := h.svc.HandleAgent(h.ctx, root.ID, protocol.MethodChildStart, raw); code(err) != protocol.CodeInvalidParams ||
		!strings.Contains(err.Error(), "permission_prompts is a person's choice") {
		t.Fatalf("a subsession started with permission_prompts = %v, want it refused", err)
	}
	raw = json.RawMessage(`{"harness":"codex","purpose":"review the change","task":"t","idempotency_key":"k1","remember_permission_prompts":true}`)
	if _, err := h.svc.HandleAgent(h.ctx, root.ID, protocol.MethodChildStart, raw); code(err) != protocol.CodeInvalidParams {
		t.Fatalf("a subsession started with remember_permission_prompts = %v, want it refused", err)
	}
	if err := h.db.SetLaunchPrompts(h.ctx, h.ada.ID, domain.PermissionPromptsAllow, time.Now()); err != nil {
		t.Fatal(err)
	}

	child := domain.RunID(h.mustStart(root.ID, protocol.ChildStartParams{Harness: "codex"}).RunID)
	h.settle()
	resolve := func() store.AutoAllow {
		t.Helper()
		a, err := h.db.RunAutoAllow(h.ctx, child)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	if a := resolve(); a.On {
		t.Fatalf("a subsession of a session that asks = %+v", a)
	}
	set := func(on bool) {
		t.Helper()
		if err := h.db.SetRunAutoAllow(h.ctx, store.AutoAllowRow{RunID: root.ID, On: on, SetBy: h.ada.ID, SetAt: time.Now(),
			Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
			t.Fatal(err)
		}
	}
	set(true)
	if a := resolve(); !a.On || a.From != domain.AutoAllowParent || a.RunID != root.ID {
		t.Fatalf("a subsession of a session that is on = %+v", a)
	}
	set(false)
	if a := resolve(); a.On {
		t.Fatalf("a subsession kept it after its parent was turned off: %+v", a)
	}
}
