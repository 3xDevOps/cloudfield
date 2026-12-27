package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A saved environment goes only to machines its owner has allowed.
func TestASavedEnvironmentGoesWhereItsMembersSessionsMay(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	member := &domain.Member{DisplayName: "One", Role: domain.RoleSuperAdmin}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	const image = "aether/member-one:1"
	if err = db.UpdateMemberImage(ctx, member.ID, image); err != nil {
		t.Fatal(err)
	}
	s := &Server{db: db}
	host := func(name string, mode domain.HostMode) domain.HostID {
		if err = db.SetHostJoinCode(ctx, "hash", time.Now().Add(time.Hour), 1, ""); err != nil {
			t.Fatal(err)
		}
		public, _, keyErr := ed25519.GenerateKey(rand.Reader)
		if keyErr != nil {
			t.Fatal(keyErr)
		}
		key, keyErr := ssh.NewPublicKey(public)
		if keyErr != nil {
			t.Fatal(keyErr)
		}
		h := &domain.Host{Name: name, PublicKey: string(ssh.MarshalAuthorizedKey(key))}
		if err = db.JoinHost(ctx, "hash", h, time.Now()); err != nil {
			t.Fatal(err)
		}
		if mode != domain.HostJoined {
			if _, err = db.UpdateHost(ctx, h.ID, domain.HostChange{Mode: &mode}, "", time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		return h.ID
	}
	on, named := host("on", domain.HostOn), host("named", domain.HostNamed)
	off := host("off", domain.HostOff)
	host("joined", domain.HostJoined)
	used := image
	want := func(machines ...domain.HostID) {
		t.Helper()
		got, readErr := s.wantedEnvironments(ctx, func(context.Context, domain.MemberID) (string, error) { return used, nil })
		if readErr != nil || len(got) != 1 || got[0].Ref != used {
			t.Fatalf("wanted = %+v, %v; want %s alone", got, readErr, image)
		}
		var ids []string
		for _, m := range machines {
			ids = append(ids, string(m))
		}
		slices.Sort(ids)
		slices.Sort(got[0].Machines)
		if !slices.Equal(got[0].Machines, ids) {
			t.Errorf("machines = %v, want %v", got[0].Machines, ids)
		}
	}
	want()
	for _, machine := range []domain.HostID{on, named, off} {
		if err = db.SetHostMember(ctx, machine, member.ID, true, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	want(on, named)
	if err = db.SetHostMember(ctx, on, member.ID, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	want(named)
	// The VM of a session on a machine that is off may be made there again.
	ws := &domain.Workspace{Name: "proj"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "t", Harness: "claude", Branch: "b", Mode: domain.LaunchTUI, Status: domain.RunQueued, ChosenMachine: off}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	want(named, off)
	if err = db.SetHostMember(ctx, off, member.ID, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	want(named)
	// The one sessions start from is copied, not a newer one that does not
	// start.
	used = "aether/member-one:0"
	want(named)
	used = ""
	if got, readErr := s.wantedEnvironments(ctx, func(context.Context, domain.MemberID) (string, error) { return used, nil }); readErr != nil || len(got) != 0 {
		t.Errorf("wanted for a member on the standard image = %+v, %v; want none", got, readErr)
	}

	// A handoff changes the owner, but a replacement VM still uses the launcher's home.
	recipient := &domain.Member{DisplayName: "Two", Role: domain.RoleSuperAdmin, Image: "aether/member-two:1"}
	if err = db.CreateMember(ctx, recipient); err != nil {
		t.Fatal(err)
	}
	shared := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, AccountMemberID: recipient.ID,
		Task: "shared login", Harness: "claude", Branch: "shared", Mode: domain.LaunchTUI, Status: domain.RunRunning, ChosenMachine: named}
	if err = db.CreateRun(ctx, shared); err != nil {
		t.Fatal(err)
	}
	if err = db.TransferRun(ctx, shared.ID, recipient.ID); err != nil {
		t.Fatal(err)
	}
	mode := domain.HostOff
	if _, err = db.UpdateHost(ctx, named, domain.HostChange{Mode: &mode}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := s.wantedEnvironments(ctx, func(ctx context.Context, id domain.MemberID) (string, error) {
		m, readErr := db.GetMember(ctx, id)
		if readErr != nil {
			return "", readErr
		}
		return m.Image, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range got {
		if w.Ref == image && slices.Contains(w.Machines, string(named)) {
			return
		}
	}
	t.Errorf("after handoff wanted = %+v, want %s on %s", got, image, named)
}

func TestOnlyASavedEnvironmentIsNamedByDigest(t *testing.T) {
	s := &Server{}
	if digest, err := s.environmentDigest(t.Context(), "run", "ghcr.io/3xdevops/cloudfield-standard:v1"); digest != "" || err != nil {
		t.Errorf("a registry's image = %q, %v; want nothing", digest, err)
	}
	if _, err := s.environmentDigest(t.Context(), "run", "aether/member-one:1"); err == nil || !strings.Contains(err.Error(), "no copy of this session's saved environment yet") {
		t.Errorf("one that is not packed = %v; want that it has no copy", err)
	}
}
