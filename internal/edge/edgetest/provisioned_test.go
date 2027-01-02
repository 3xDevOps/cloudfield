package edgetest

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/provision"
	"github.com/cloudfield-ai/cloudfield/internal/provision/provisiontest"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// provisionedServer is a server a program made, not started yet: its host
// key exists, so its id is known before it first connects, and it reads
// its provisioning file.
func (h *harness) provisionedServer() *serverNode {
	h.t.Helper()
	s := &serverNode{h: h, dir: h.t.TempDir()}
	s.provisioning = filepath.Join(s.dir, "provision.json")
	key, err := sshd.LoadOrCreateHostKey(filepath.Join(s.dir, "ssh", "host_ed25519_key"))
	if err != nil {
		h.t.Fatal(err)
	}
	s.id = edgeproto.ServerID(key.PublicKey())
	h.t.Cleanup(func() {
		if s.stop != nil {
			s.stop()
		}
	})
	return s
}

// record writes the edge's claimed record of s for owner, as `servers
// provision` does once it verified an order.
func (h *harness) record(s *serverNode, owner ghUser) {
	h.t.Helper()
	if err := h.edgeStore().ProvisionServer(context.Background(), s.id, edgeproto.AccountPrincipal(owner.account()), time.Now()); err != nil {
		h.t.Fatal(err)
	}
}

// ownerless checks that s has no member and no owner, and that its
// status says why with want.
func (s *serverNode) ownerless(t *testing.T, want string) {
	t.Helper()
	members, err := s.db.ListMembers(context.Background())
	if err != nil || len(members) != 0 {
		t.Fatalf("server has members %v, %v; want none", members, err)
	}
	if owner, err := s.state().Owner(); err != nil || owner != nil {
		t.Fatalf("server has owner %+v, %v; want none", owner, err)
	}
	if st, _, err := s.state().Status(); err != nil || !strings.Contains(st.FirstOwnerRefusal, want) {
		t.Fatalf("status says %q, %v; want %q", st.FirstOwnerRefusal, err, want)
	}
}

// A server a program made takes its first owner from a signed owner
// statement and the edge's claimed record together, with no claim code:
// the owner then connects through the edge. Either one alone, a
// statement and a record that disagree, or a statement past its life
// makes nobody an owner, and a later start with a good statement does.
func TestProvisionedOwner(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	cs := h.login(alice, bob)
	al, bo := cs[0], cs[1]
	iss := provisiontest.New(t)
	ctx := context.Background()

	s := h.provisionedServer()
	h.record(s, alice)
	provisiontest.Write(t, s.provisioning, iss.File(t, s.id, bob.account(), time.Now()))
	s.start()
	s.ownerless(t, "names github account 1002, but the edge records github account 1001")
	for _, c := range []*client{al, bo} {
		if _, err := h.dial(c, h.link(s)); err == nil {
			t.Fatalf("%s connected to a server whose statement and record disagree", c.user.Login)
		}
	}
	if owner := h.edgeOwner(s.id); owner == nil || owner.Login != alice.Login {
		t.Fatalf("edge owner = %+v, want the record kept for alice", owner)
	}

	provisiontest.Write(t, s.provisioning, iss.File(t, s.id, alice.account(), time.Now()))
	s.restart()
	members, err := s.db.ListMembers(ctx)
	if err != nil || len(members) != 1 || members[0].Role != domain.RoleSuperAdmin || members[0].DisplayName != alice.Login {
		t.Fatalf("members = %+v, %v; want alice alone, a super admin", members, err)
	}
	if owner, oerr := s.state().Owner(); oerr != nil || owner == nil || owner.Subject != alice.account().Subject {
		t.Fatalf("server owner = %+v, %v; want alice", owner, oerr)
	}
	if st, _, serr := s.state().Status(); serr != nil || st.FirstOwnerRefusal != "" {
		t.Fatalf("status still says %q, %v", st.FirstOwnerRefusal, serr)
	}
	if _, issued, cerr := s.state().ClaimCode(); cerr != nil || issued {
		t.Fatalf("a claim code was issued: %v", cerr)
	}
	h.mustDial(al, s)
	if _, err = h.dial(bo, h.link(s)); err == nil {
		t.Fatal("bob connected to alice's server")
	}

	// The statement is used: a start that reads it again changes nothing,
	// and it makes no second account anything.
	s.restart()
	if members, err = s.db.ListMembers(ctx); err != nil || len(members) != 1 {
		t.Fatalf("members after a restart = %+v, %v", members, err)
	}
	provisiontest.Write(t, s.provisioning, iss.File(t, s.id, bob.account(), time.Now()))
	begin := func(edgeagent.FirstOwnerUse) error {
		t.Error("a second owner statement was begun on a server with members")
		return nil
	}
	if _, err = s.ssh.FirstOwner(s.provisioning, false)(ctx, bob.account(), nil, begin); err == nil || !strings.Contains(err.Error(), "an owner statement sets only a first owner") {
		t.Fatalf("a second owner statement on a server with members: %v", err)
	}
}

// A use that stopped after it made the first member is finished at the
// next enrollment, for the account it made and no other, and needs no
// statement then: the first use checked it.
func TestProvisionedOwnerFinishesItsOwnStoppedUse(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	cs := h.login(alice, bob)
	al, bo := cs[0], cs[1]
	iss := provisiontest.New(t)
	ctx := context.Background()

	s := h.provisionedServer()
	h.record(s, alice)
	provisiontest.Write(t, s.provisioning, iss.File(t, s.id, alice.account(), time.Now()))
	s.firstOwnerLost = errors.New("stopped after the first member was made")
	s.start()
	if m := s.memberOf(t, alice); m.Role != domain.RoleSuperAdmin {
		t.Fatalf("alice is %s, want the super admin the stopped use made", m.Role)
	}
	if owner, err := s.state().Owner(); err != nil || owner != nil {
		t.Fatalf("server owner = %+v, %v; want none yet", owner, err)
	}

	// The edge's record and the statement now name bob.
	if err := h.edgeStore().DeleteServer(ctx, s.id); err != nil {
		t.Fatal(err)
	}
	h.record(s, bob)
	provisiontest.Write(t, s.provisioning, iss.File(t, s.id, bob.account(), time.Now()))
	s.restart()
	if st, _, err := s.state().Status(); err != nil || !strings.Contains(st.FirstOwnerRefusal,
		"made github account 1001 this server's first member, but the edge now records github account 1002 as its owner") {
		t.Fatalf("status says %q, %v", st.FirstOwnerRefusal, err)
	}
	if owner, err := s.state().Owner(); err != nil || owner != nil {
		t.Fatalf("server owner = %+v, %v; want none", owner, err)
	}
	if members, err := s.db.ListMembers(ctx); err != nil || len(members) != 1 {
		t.Fatalf("members = %+v, %v; want alice alone", members, err)
	}
	if _, err := h.dial(bo, h.link(s)); err == nil {
		t.Fatal("bob connected on a statement that came after the one the server used")
	}

	// The edge's record names alice again; the file still names bob.
	if err := h.edgeStore().DeleteServer(ctx, s.id); err != nil {
		t.Fatal(err)
	}
	h.record(s, alice)
	s.restart()
	s.ownedBy(t, alice, 1)
	if st, _, err := s.state().Status(); err != nil || st.FirstOwnerRefusal != "" {
		t.Fatalf("status still says %q, %v", st.FirstOwnerRefusal, err)
	}
	h.mustDial(al, s)
}

func TestProvisionedOwnerNeedsStatementAndRecord(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	al := h.login(alice)[0]
	iss := provisiontest.New(t)

	// A statement without the edge's record: the edge holds the server as
	// unclaimed, and a claim code, were one issued, claims nothing.
	unrecorded := h.provisionedServer()
	provisiontest.Write(t, unrecorded.provisioning, iss.File(t, unrecorded.id, alice.account(), time.Now()))
	unrecorded.start()
	unrecorded.ownerless(t, "has no claimed record of server "+unrecorded.id)
	_, err := h.claim(al, unrecorded.claimCode(t, time.Now()))
	if err == nil || !strings.Contains(err.Error(), "takes its owner from its provisioning file, not from a claim code") {
		t.Fatalf("claim code on a provisioned server: %v", err)
	}
	if _, _, err = unrecorded.agent.IssueClaimCode("", ""); err == nil {
		t.Fatal("a provisioned server issued a claim code")
	}
	unrecorded.ownerless(t, "has no claimed record")

	// The edge's record without a statement in its life.
	expired := h.provisionedServer()
	h.record(expired, alice)
	provisiontest.Write(t, expired.provisioning, iss.File(t, expired.id, alice.account(), time.Now().Add(-provision.OwnerStatementTTL-time.Minute)))
	expired.start()
	expired.ownerless(t, "expired at")
	if _, err = h.dial(al, h.link(expired)); err == nil {
		t.Fatal("alice connected on the edge's record alone")
	}

	// A statement another operator's keys signed.
	forged := h.provisionedServer()
	h.record(forged, alice)
	file := provisiontest.New(t).File(t, forged.id, alice.account(), time.Now())
	file.Anchor = provisiontest.Key(iss.Root)
	provisiontest.Write(t, forged.provisioning, file)
	forged.start()
	forged.ownerless(t, provision.ErrSignature.Error())

	// No provisioning file at all.
	missing := h.provisionedServer()
	h.record(missing, alice)
	missing.start()
	missing.ownerless(t, "no such file or directory")
}

func TestProvisionedFirstOwnerRecord(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(alice)
	iss := provisiontest.New(t)
	for _, record := range []bool{false, true} {
		s := h.provisionedServer()
		s.recordFirstOwner = record
		h.record(s, alice)
		now := time.Now()
		st := iss.Statement(s.id, alice.account(), now)
		provisiontest.Write(t, s.provisioning, iss.FileOf(t, st, now))
		_, digest, err := provision.ReadOrder(s.provisioning)
		if err != nil {
			t.Fatal(err)
		}
		s.firstOwnerLost = errors.New("stop after first member")
		s.start()
		read := func(want bool) {
			t.Helper()
			got, readErr := s.state().OriginalFirstOwner(st.StatementID, digest, st.Owner)
			if readErr != nil || got != want {
				t.Fatalf("original owner = %v, %v, want %v", got, readErr, want)
			}
		}
		read(false)
		claim := func() time.Time {
			t.Helper()
			at, claimErr := s.db.FirstOwnerAcceptance(t.Context(), s.id, st.TeamID, st.StatementID, digest, st.Owner.Provider, st.Owner.Subject)
			if record && (claimErr != nil || at.Before(st.IssuedAt) || !at.Before(st.NotAfter)) ||
				!record && (!errors.Is(claimErr, store.ErrNotFound) || !at.IsZero()) {
				t.Fatalf("record %v, claim %v, %v", record, at, claimErr)
			}
			return at
		}
		before := claim()
		s.restart()
		s.ownedBy(t, alice, 1)
		read(record)
		if !claim().Equal(before) {
			t.Fatal("restart changed claim time")
		}
		if !record {
			continue
		}
		original := store.AcceptedOwner{
			ServerID: s.id, Team: st.TeamID, StatementID: st.StatementID, ProvisioningSHA256: digest,
			Provider: st.Owner.Provider, Subject: st.Owner.Subject, ClaimedAt: before,
		}
		if err = s.db.StartFirstOwnerHistory(t.Context(), original); err != nil {
			t.Fatal(err)
		}
		position, err := s.db.MembershipPosition(t.Context())
		if err != nil || position.Sequence != 1 {
			t.Fatalf("first checkpoint = %+v, %v", position, err)
		}
		s.restart()
		read(true)
		s.ownedBy(t, alice, 1)
		if edgeproto.ServerID(s.ssh.HostKey().PublicKey()) != original.ServerID || !claim().Equal(before) {
			t.Fatal("identity or claim time changed after restart")
		}
		if err = s.db.StartFirstOwnerHistory(t.Context(), original); err == nil {
			t.Fatal("second start succeeded")
		}
		checkpoint, changes, err := s.db.MembershipHistory(t.Context(), &position)
		if err != nil || checkpoint.MembershipPosition != position || len(changes) != 0 ||
			len(checkpoint.Roster) != 1 || checkpoint.Roster[original.Subject].Role != domain.RoleSuperAdmin {
			t.Fatalf("reopen checkpoint = %+v, %v", checkpoint, err)
		}
	}
}

func TestProvisionedFirstOwnerClockTolerance(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	iss := provisiontest.New(t)
	for _, early := range []bool{true, false} {
		s := h.provisionedServer()
		s.start()
		now := time.Now().UTC().Truncate(time.Second)
		st := iss.Statement(s.id, alice.account(), now.Add(-time.Minute))
		if early {
			st.IssuedAt = now.Add(provision.ClockSkew / 2)
		} else {
			st.NotAfter = now.Add(-time.Second)
		}
		provisiontest.Write(t, s.provisioning, iss.FileOf(t, st, now))
		begin := func(edgeagent.FirstOwnerUse) error { return nil }
		_, err := s.ssh.FirstOwner(s.provisioning, true)(t.Context(), alice.account(), nil, begin)
		if err == nil || !strings.Contains(err.Error(), "first owner claim outside the statement interval") {
			t.Fatalf("recording with early=%v: %v", early, err)
		}
		if _, err = s.ssh.FirstOwner(s.provisioning, false)(t.Context(), alice.account(), nil, begin); err != nil {
			t.Fatalf("ordinary claim with early=%v: %v", early, err)
		}
	}
}
