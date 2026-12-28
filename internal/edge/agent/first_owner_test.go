package edgeagent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

var testUse = FirstOwnerUse{StatementID: "abcdefghijklmnopqrstuvwxyz", Owner: edgeproto.AccountPrincipal(testOwner)}

func firstOwnerOpen(t *testing.T, s *State) (bool, *FirstOwnerUse) {
	t.Helper()
	open, begun, err := s.firstOwnerOpen()
	if err != nil {
		t.Fatal(err)
	}
	return open, begun
}

// A use is taken once: after its owner is recorded the server takes no
// first owner again, also once that owner is removed, as an edge's
// Unenroll removes it.
func TestFirstOwnerUseIsTakenOnce(t *testing.T) {
	s := pinnedState(t)
	if open, begun := firstOwnerOpen(t, s); !open || begun != nil {
		t.Fatalf("a server that began no use: open %v, begun %+v", open, begun)
	}
	if err := s.finishFirstOwner(testOwner); err == nil {
		t.Fatal("an owner was recorded with no use begun")
	}
	if err := s.beginFirstOwner(testUse); err != nil {
		t.Fatal(err)
	}
	if open, begun := firstOwnerOpen(t, s); !open || begun == nil || *begun != testUse {
		t.Fatalf("a use begun and not finished: open %v, begun %+v", open, begun)
	}
	other := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1002"}
	if err := s.finishFirstOwner(other); err == nil {
		t.Fatal("an account the use does not name was recorded as the owner")
	}
	if err := s.finishFirstOwner(testOwner); err != nil {
		t.Fatal(err)
	}
	if owner, err := s.Owner(); err != nil || owner == nil || *owner != testOwner {
		t.Fatalf("owner = %+v, %v", owner, err)
	}
	if use, ok, err := s.FirstOwnerUse(); err != nil || !ok || !use.Taken || use.StatementID != testUse.StatementID {
		t.Fatalf("use after its owner was recorded = %+v, %v, %v", use, ok, err)
	}

	if err := s.ClearOwner(); err != nil {
		t.Fatal(err)
	}
	if open, begun := firstOwnerOpen(t, s); open || begun != nil {
		t.Fatalf("a server whose first owner was removed: open %v, begun %+v", open, begun)
	}
	if err := s.beginFirstOwner(FirstOwnerUse{StatementID: "zyxwvutsrqponmlkjihgfedcba", Owner: edgeproto.AccountPrincipal(other)}); err == nil ||
		!strings.Contains(err.Error(), "a statement is good once") {
		t.Fatalf("a second use begun: %v", err)
	}
	if err := s.finishFirstOwner(testOwner); err == nil {
		t.Fatal("a taken use recorded its owner again")
	}
	if owner, err := s.Owner(); err != nil || owner != nil {
		t.Fatalf("owner = %+v, %v; want none", owner, err)
	}
}

// A stop after the owner was written and before the use was marked taken
// leaves a use the next enrollment marks, so the owner's later removal
// does not open it again.
func TestFirstOwnerUseStoppedBetweenItsWrites(t *testing.T) {
	s := pinnedState(t)
	if err := s.beginFirstOwner(testUse); err != nil {
		t.Fatal(err)
	}
	if err := s.writeOwner(testOwner); err != nil {
		t.Fatal(err)
	}
	if open, begun := firstOwnerOpen(t, s); open || begun != nil {
		t.Fatalf("a server with an owner: open %v, begun %+v", open, begun)
	}
	if err := s.ClearOwner(); err != nil {
		t.Fatal(err)
	}
	if open, begun := firstOwnerOpen(t, s); open || begun != nil {
		t.Fatalf("after the owner's removal: open %v, begun %+v", open, begun)
	}
}

// A first member whose record as the owner fails is not a refusal of the
// statement: it is an error of the connection, and the next enrollment
// hands the use begun back to FirstOwner and finishes it.
func TestFirstOwnerRecordFailureIsNotARefusal(t *testing.T) {
	var begunSeen []*FirstOwnerUse
	refuse := errors.New("the statement names another account")
	var refused bool
	a := newAgentWith(t, Config{EdgeURL: "https://edge.example", DataDir: t.TempDir(), SSH: newFakeSSH(),
		FirstOwner: func(_ context.Context, edgeOwner edgeproto.Account, begun *FirstOwnerUse, begin func(FirstOwnerUse) error) (edgeproto.Account, error) {
			begunSeen = append(begunSeen, begun)
			if refused {
				return edgeproto.Account{}, refuse
			}
			if begun == nil {
				if err := begin(testUse); err != nil {
					return edgeproto.Account{}, err
				}
			}
			return edgeOwner, nil
		}})
	ready := edgeproto.Ready{State: edgeproto.StateClaimed, Owner: &testOwner}
	ctx := context.Background()

	refused = true
	if _, refusal, err := a.firstOwner(ctx, ready, nil); !errors.Is(refusal, refuse) || err != nil {
		t.Fatalf("a refused statement: refusal %v, error %v", refusal, err)
	}
	refused = false

	// No edge key is pinned, so the owner cannot be written.
	_, refusal, err := a.firstOwner(ctx, ready, nil)
	if refusal != nil || err == nil || !strings.Contains(err.Error(), "is this server's first member, but recording it as the owner failed") {
		t.Fatalf("a first member whose owner record failed: refusal %v, error %v", refusal, err)
	}
	if owner, oerr := a.state.Owner(); oerr != nil || owner != nil {
		t.Fatalf("owner = %+v, %v; want none", owner, oerr)
	}

	key, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = trustKey(a.state, key); err != nil {
		t.Fatal(err)
	}
	open, begun, err := a.firstOwnerOpen()
	if err != nil || !open || begun == nil || *begun != testUse {
		t.Fatalf("after the failure: open %v, begun %+v, %v", open, begun, err)
	}
	owner, refusal, err := a.firstOwner(ctx, ready, begun)
	if refusal != nil || err != nil || owner != testOwner {
		t.Fatalf("the next enrollment: owner %+v, refusal %v, error %v", owner, refusal, err)
	}
	if last := begunSeen[len(begunSeen)-1]; last == nil || *last != testUse {
		t.Fatalf("FirstOwner was handed %+v, want the use begun", last)
	}
	if got, oerr := a.state.Owner(); oerr != nil || got == nil || *got != testOwner {
		t.Fatalf("owner = %+v, %v", got, oerr)
	}
	if open, _, err = a.firstOwnerOpen(); err != nil || open {
		t.Fatalf("after the owner was recorded: open %v, %v", open, err)
	}
}

// edge leave runs with no FirstOwner. A use that stopped after its owner
// was written and before it was marked taken stays spent when the leave
// removes that owner.
func TestLeaveKeepsAStoppedFirstOwnerUseSpent(t *testing.T) {
	edge := newFakeEdge(t)
	dir := t.TempDir()
	state := OpenState(dir)
	if err := state.beginFirstOwner(testUse); err != nil {
		t.Fatal(err)
	}
	setOwner(t, state, edge.pub, testOwner)
	a := newAgent(t, edge.srv.URL, dir, nil)
	if answer, err := a.Leave(context.Background(), waitFor); err != nil || answer != LeaveApplied {
		t.Fatalf("leave = %v, %v; want applied", answer, err)
	}
	if owner, err := state.Owner(); err != nil || owner != nil {
		t.Fatalf("owner = %+v, %v; want none", owner, err)
	}
	if open, begun := firstOwnerOpen(t, state); open || begun != nil {
		t.Fatalf("after the leave: open %v, begun %+v", open, begun)
	}
}

func TestOriginalFirstOwner(t *testing.T) {
	s := pinnedState(t)
	use := testUse
	use.ProvisioningSHA256 = strings.Repeat("a", 64)
	check := func(want bool) {
		t.Helper()
		got, err := s.OriginalFirstOwner(use.StatementID, use.ProvisioningSHA256, use.Owner)
		if err != nil || got != want {
			t.Fatalf("original owner = %v, %v, want %v", got, err, want)
		}
	}
	if err := s.beginFirstOwner(use); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := s.finishFirstOwner(testOwner); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := s.transferOwner("example", testOwner, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	check(true)
	other := testOwner
	other.Subject = "9012345"
	for _, account := range []edgeproto.Account{other, testOwner} {
		if err := s.transferOwner("example", account, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		check(false)
	}
}

func TestOriginalFirstOwnerAfterUnconfirmedTransfer(t *testing.T) {
	s := pinnedState(t)
	use := testUse
	use.ProvisioningSHA256 = strings.Repeat("a", 64)
	if err := s.beginFirstOwner(use); err != nil {
		t.Fatal(err)
	}
	if err := s.finishFirstOwner(testOwner); err != nil {
		t.Fatal(err)
	}
	other := testOwner
	other.Subject = "9012345"
	if err := s.transferOwner("example", other, func() error { return errors.New("no answer") }); err == nil {
		t.Fatal("expected a transfer error")
	}
	if owner, err := s.Owner(); err != nil || owner == nil || *owner != testOwner {
		t.Fatalf("local owner = %+v, %v", owner, err)
	}
	if ok, err := s.OriginalFirstOwner(use.StatementID, use.ProvisioningSHA256, use.Owner); err != nil || ok {
		t.Fatalf("unconfirmed transfer returned %v, %v", ok, err)
	}
}
