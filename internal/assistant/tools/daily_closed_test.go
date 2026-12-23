package tools

import (
	"context"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/ops"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// personOnlyMethods are the methods only a person calls: the Assistant reaches
// none of them, by its socket or an approved card, with every option on. A
// release that opens one removes it here in the same change.
var personOnlyMethods = []string{
	"grant.set", "ceiling.set", "delegate.resume", "assistant.settings", "assistant.confirm", "run.adopt", "budget.set",
	"workspace.child_limits", "server.run_limits", "server.live_session_limit",
	"run.auto_allow.set", "member.permission_prompts.set",
	"agent.login.add", "agent.login.result", "agent.login.cancel", "agent.login.check", "agent.login.api_key", "linear.connect",
	"github.connect", "github.oauth.start", "github.oauth.status", "github.oauth.cancel", "connector.code", "member.signins.export",
	"member.signins.import", "home.read", "home.download", "home.write", "home.upload", "home.mkdir", "home.rename", "home.remove",
	"account.share", "account.revoke", "agent.login.share", "agent.login.order", "agent.login.automatic", "agent.login.usage_credits", "agent.login.usage_limit", "agent.login.remove",
	"workspace.access.grant", "workspace.owner.set", "member.invitation.create", "member.role", "member.remove",
	"member.device.revoke", "member.identity.link", "member.identity.remove", "member.reviewer.link", "member.merge.start",
	"member.merge.preview", "member.merge.propose", "member.merge.accept", "member.merge.cancel",
	"server.update", "server.auto_update_set", "server.release_channel_set", "server.sysbox.install", "server.edge.claimcode",
	"server.owner.transfer", "host.set", "host.remove", "host.workspace.set", "host.member.set", "host.join_code",
}

// widening are the person-only methods that would let the Assistant do
// more alone.
var widening = []string{"grant.set", "ceiling.set", "delegate.resume", "assistant.settings", "assistant.confirm"}

// staysClosed checks that, with both options on, method answers as one
// the socket does not serve, raises no card, is refused on an approved
// card's run, and is called by no op the Assistant is offered.
func staysClosed(t *testing.T, method string) {
	t.Helper()
	fc := &fakeCaller{}
	confirmed := false
	s := &Server{Caller: fc, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads,
		Confirm: func(context.Context, protocol.AssistantConfirmation) error { confirmed = true; return nil }}
	err := coordtransport.Call(t.Context(), serveServer(t, s), method, struct{}{}, nil)
	if rpcCode(t, err) != protocol.CodeMethodNotFound || confirmed || len(fc.called()) != 0 {
		t.Errorf("%s from the Assistant = %v, card raised %v, calls %v; want method not found", method, err, confirmed, fc.called())
	}
	if rpcErr := s.Reachable(method, nil); rpcErr == nil || rpcErr.Code != protocol.CodeMethodNotFound {
		t.Errorf("Reachable(%s) = %v, want method not found", method, rpcErr)
	}
	for _, o := range ops.Ops {
		if o.Tier != ops.TierNone && slices.Contains(o.Methods, method) {
			t.Errorf("%s, which the Assistant is offered, calls %s", o.Name, method)
		}
	}
}

func TestPersonOnlyMethodsStayClosed(t *testing.T) {
	for _, method := range personOnlyMethods {
		staysClosed(t, method)
	}
}

func TestGrantSetStaysRefusedFromAssistant(t *testing.T) {
	staysClosed(t, protocol.MethodGrantSet)
}

func TestCeilingSetStaysRefusedFromAssistant(t *testing.T) {
	staysClosed(t, protocol.MethodCeilingSet)
}

func TestDelegateResumeStaysRefusedFromAssistant(t *testing.T) {
	staysClosed(t, protocol.MethodDelegateResume)
}

func TestAssistantSettingsWriteStaysRefusedFromAssistant(t *testing.T) {
	staysClosed(t, protocol.MethodAssistantSettings)
}

func TestAssistantConfirmStaysRefusedFromAssistant(t *testing.T) {
	staysClosed(t, protocol.MethodAssistantConfirm)
}

// TestNarrowingMethodsAreCards: every method of aether_workspace_admin but
// its reads is a card behind assistant-actions, and none is a widening one.
func TestNarrowingMethodsAreCards(t *testing.T) {
	i := slices.IndexFunc(ops.Ops, func(o ops.Op) bool { return o.Name == "aether_workspace_admin" })
	if i < 0 {
		t.Fatal("no aether_workspace_admin")
	}
	on := &Server{Access: true, Actions: true}
	for _, method := range ops.Ops[i].Methods {
		if dailyReads[method] {
			continue
		}
		if tier, ok := on.tier(method); !ok || tier != tierConfirmed || !dailyMethods[method] {
			t.Errorf("%s resolves to %q, %v; want a card behind assistant-actions", method, tier, ok)
		}
		if slices.Contains(widening, method) || slices.Contains(personOnlyMethods, method) {
			t.Errorf("%s is person-only", method)
		}
	}
	for _, method := range []string{protocol.MethodGrantRevoke, protocol.MethodAssistantRuleRevoke} {
		if !slices.Contains(ops.Ops[i].Methods, method) {
			t.Errorf("aether_workspace_admin does not call %s", method)
		}
	}
}
