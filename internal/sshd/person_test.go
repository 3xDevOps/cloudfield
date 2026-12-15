package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const serverNode = "nServer"

func newPersonEnv(t *testing.T) (*testEnv, *fakeWhoIs, *fakeRules, *domain.Member) {
	t.Helper()
	who := &fakeWhoIs{}
	rules := &fakeRules{on: true}
	e := newTestEnv(t, func(c *Config) {
		c.WhoIs, c.TailnetNodeID, c.Services.MemberRules = who, serverNode, rules
	})
	return e, who, rules, addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
}

// liftFrom asks to lift a kept restriction as the dashboard request from
// the node WhoIs reports does.
func liftFrom(t *testing.T, e *testEnv) (*protocol.Error, error) {
	t.Helper()
	m, node, err := e.srv.TailnetNode(context.Background(), "100.64.0.7:41000")
	if err != nil {
		return nil, err
	}
	_, perr := e.srv.TailnetLocal(m.ID, node).Call(context.Background(), protocol.MethodMemberRulesLiftHold, json.RawMessage(`{"id":"rul-1"}`))
	return perr, nil
}

func TestPersonPresentAdmitsAnotherUntaggedNode(t *testing.T) {
	t.Parallel()
	e, who, rules, _ := newPersonEnv(t)
	who.set(WhoIsIdentity{Login: "tina@example.com", NodeID: "nLaptop"}, nil)
	perr, err := liftFrom(t, e)
	if err != nil || perr != nil {
		t.Fatalf("lift from tina's laptop = %v, %v", perr, err)
	}
	rules.mu.Lock()
	defer rules.mu.Unlock()
	if len(rules.actors) == 0 || rules.calls[0] != "lift_hold" || rules.actors[0].Device != "nLaptop" {
		t.Fatalf("recorded = %+v, want the laptop's node as the device", rules.actors)
	}
}

func TestPersonPresentRefusesTheServersOwnNode(t *testing.T) {
	t.Parallel()
	e, who, rules, _ := newPersonEnv(t)
	who.set(WhoIsIdentity{Login: "tina@example.com", NodeID: serverNode}, nil)
	perr, err := liftFrom(t, e)
	if err != nil || perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("lift from the server's own node = %v, %v; want denied", perr, err)
	}
	if got := rules.took(); len(got) != 0 {
		t.Fatalf("the server's own node changed a rule: %v", got)
	}
}

func TestPersonPresentRefusesATaggedNode(t *testing.T) {
	t.Parallel()
	e, who, _, _ := newPersonEnv(t)
	who.set(WhoIsIdentity{NodeID: "nCI", Tagged: true}, nil)
	if _, err := liftFrom(t, e); !errors.Is(err, ErrTaggedNode) {
		t.Fatalf("a tagged node = %v; want ErrTaggedNode", err)
	}
	if _, ok := e.srv.PersonPresent(context.WithValue(context.Background(), tailnetNodeKey{}, "")); ok {
		t.Fatal("an empty node is a person")
	}
}

func TestPersonPresentRefusesAFailedLookup(t *testing.T) {
	t.Parallel()
	e, who, _, _ := newPersonEnv(t)
	who.set(WhoIsIdentity{}, errors.New("tailscaled is not running"))
	if _, err := liftFrom(t, e); err == nil {
		t.Fatal("a failed WhoIs admitted the request")
	}
}

func TestPersonPresentRefusesAnUnmarkedInProcessCall(t *testing.T) {
	t.Parallel()
	e, _, rules, m := newPersonEnv(t)
	for name, l := range map[string]*Local{"Local": e.srv.Local(m.ID), "AssistantLocal": e.srv.AssistantLocal(m.ID)} {
		_, perr := l.Call(context.Background(), protocol.MethodMemberRulesLiftHold, json.RawMessage(`{"id":"rul-1"}`))
		if perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("%s = %v, want denied", name, perr)
		}
	}
	if got := rules.took(); len(got) != 0 {
		t.Fatalf("an unmarked call changed a rule: %v", got)
	}
}
