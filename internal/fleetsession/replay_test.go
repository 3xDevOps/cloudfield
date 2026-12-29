package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// denyList is the deny list numbered seq, signed by signer, which names
// the controllers that hold hosts.
func (b *bench) denyList(signer ed25519.PrivateKey, seq uint64, hosts ...ed25519.PrivateKey) string {
	controllers := []string{}
	for _, host := range hosts {
		controllers = append(controllers, encodeKey(host.Public().(ed25519.PublicKey)))
	}
	return checktest.Sign(signer, signed.DenyList, workercheck.DenyList{
		Version: 1, Operator: testOperator, CellID: testCell, Seq: seq, IssuedAt: signed.At(b.now),
		Controllers: controllers, Workers: []string{}, Teams: []string{},
	})
}

// handDenyList hands the fleet link's hook list for cell, with the
// identity keys in force being those of trusted.
func (b *bench) handDenyList(s *Sessions, cell, list string, trusted ed25519.PrivateKey) error {
	return s.Options(fleetlink.Options{}).ApplyDenyList(context.Background(), testOperator, cell, string(signed.DenyList), list, keys(trusted)(b.now), b.now)
}

// calls fails the test unless a call on l acts for its team.
func calls(t *testing.T, s *Sessions, when string, l *workercheck.Link) {
	t.Helper()
	if team, err := s.Team(WithLink(t.Context(), l)); err != nil || team != l.Team {
		t.Errorf("%s a call on a link no deny list names acts for %q, %v", when, team, err)
	}
}

// The fleet link hands on the deny list it holds each time it starts to
// serve, with the keys in force then. The list the checks took here is in
// force whatever key signed it, so the same list again holds no link, also
// once its key has retired. That is so only for the very list the checks
// took in this session path: any other is checked as ever, and a restart
// takes nothing from what is stored.
func TestTheDenyListInForceHandedOnAgainHoldsNoLink(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	retired, current := b.identity, testKey(9)
	denied := testKey(11)
	_, named, err := b.connect(s, teamA, 3, denied)
	if err != nil {
		t.Fatal(err)
	}
	live, apart, err := b.connect(s, teamB, 3, testKey(13))
	if err != nil {
		t.Fatal(err)
	}
	list := b.denyList(retired, 1, denied)
	both := []string{teamA, teamB}

	// A list the checks never took is not in force for being handed on:
	// not under a key that did not sign it.
	if err = b.handDenyList(s, testCell, list, current); err == nil {
		t.Fatal("the checks took a deny list no key in force signed")
	}
	shuts(t, "the connection named by a deny list not in force", named, 0)
	if _, err = s.Team(WithLink(t.Context(), live)); err == nil || !strings.Contains(err.Error(), "deny list") {
		t.Errorf("under a deny list the checks could not take, a call: %v", err)
	}

	if err = b.handDenyList(s, testCell, list, retired); err != nil {
		t.Fatal(err)
	}
	shuts(t, "the denied controller's connection", named, 1)
	calls(t, s, "once the deny list is in force", live)

	// The fleet link serves again, and the key that signed the list has
	// retired since.
	s.DenyListPending(true)
	if err = b.handDenyList(s, testCell, list, current); err != nil {
		t.Errorf("the deny list in force, handed on again after its key retired: %v", err)
	}
	s.DenyListPending(false)
	calls(t, s, "after the deny list in force was handed on again", live)
	if got := dialable(s); !slices.Equal(got, both) {
		t.Errorf("after the deny list in force was handed on again this machine may dial %v", got)
	}
	if err = s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "no limits") {
		t.Errorf("after the deny list in force was handed on again a VM for a team held to no limits: %v", err)
	}
	if _, _, err = b.connect(s, teamA, 3, denied); !errors.Is(err, workercheck.ErrDenied) {
		t.Errorf("the denied controller's next link: %v", err)
	}
	shuts(t, "the denied controller's connection", named, 1)
	shuts(t, "another team's connection", apart, 0)
	keeps(t, s, 1)

	// A restart took no list itself, so what is stored proves nothing to
	// it: the same list under the same keys holds its session path.
	again, err := Start(t.Context(), b.dir, b.joined, b.parts())
	if err != nil {
		t.Fatal(err)
	}
	again.LocalReady(true)
	if err = b.handDenyList(again, testCell, list, current); err == nil {
		t.Error("after a restart the checks took the stored deny list under a key that did not sign it")
	}
	again.DenyListPending(false)
	if got := dialable(again); len(got) != 0 {
		t.Errorf("after a restart, under a deny list the checks could not take, this machine may dial %v", got)
	}
	if err = b.handDenyList(again, testCell, list, retired); err != nil {
		t.Fatal(err)
	}
	if got := dialable(again); !slices.Equal(got, both) {
		t.Errorf("after a restart, once the deny list is in force, this machine may dial %v", got)
	}

	// The list in force for this cell says nothing for another.
	if err = b.handDenyList(s, "cell-2", list, current); err == nil {
		t.Error("the deny list in force was taken for another cell")
	}
}

// The deny list in force handed on again takes nothing from a newer one
// the checks could not take: that one still holds the session path, and is
// still the one handed to them again.
func TestAnEarlierDenyListHandedOnAgainLeavesTheOneOwed(t *testing.T) {
	b := newBench(t)
	store := &heldStore{}
	s := b.startOn(store)
	b.twoTeams(s)
	retired, current := b.identity, testKey(9)
	first, second := testKey(11), testKey(12)
	if _, _, err := b.connect(s, teamA, 3, first); err != nil {
		t.Fatal(err)
	}
	_, named, err := b.connect(s, teamA, 3, second)
	if err != nil {
		t.Fatal(err)
	}
	live, apart, err := b.connect(s, teamB, 3, testKey(13))
	if err != nil {
		t.Fatal(err)
	}
	earlier := b.denyList(retired, 1, first)
	if err = b.handDenyList(s, testCell, earlier, retired); err != nil {
		t.Fatal(err)
	}
	calls(t, s, "once the first deny list is in force", live)

	store.fail(errors.New("disk full"))
	if err = b.handDenyList(s, testCell, b.denyList(retired, 2, first, second), retired); err == nil {
		t.Fatal("the checks took a deny list they could not store")
	}
	if err = b.handDenyList(s, testCell, earlier, current); err != nil {
		t.Errorf("the deny list in force, handed on again while a newer one is owed: %v", err)
	}
	if _, err = s.Team(WithLink(t.Context(), live)); err == nil || !strings.Contains(err.Error(), "deny list") {
		t.Errorf("while the newer deny list is owed, a call: %v", err)
	}
	if got := dialable(s); len(got) != 0 {
		t.Errorf("while the newer deny list is owed this machine may dial %v", got)
	}
	shuts(t, "the connection the owed deny list names", named, 0)

	store.fail(nil)
	calls(t, s, "once the newer deny list is in force", live)
	shuts(t, "the connection the newer deny list names", named, 1)
	shuts(t, "another team's connection", apart, 0)
	if _, _, err = b.connect(s, teamA, 3, second); !errors.Is(err, workercheck.ErrDenied) {
		t.Errorf("the link of a controller the newer deny list names: %v", err)
	}

	// The earlier list is no longer the one in force.
	if err = b.handDenyList(s, testCell, earlier, current); err == nil {
		t.Error("a deny list that was replaced was taken under a key that did not sign it")
	}
}
