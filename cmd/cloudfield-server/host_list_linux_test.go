//go:build linux

package main

import (
	"crypto/ed25519"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The console does not remove a host whose sessions may have work on it
// alone: it names what saves them first.
func TestHostRemoveKeepsAHostWithSessions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := store.OpenDurable(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetHostJoinCode(ctx, "hash", time.Now().Add(time.Hour), 5, ""); err != nil {
		t.Fatal(err)
	}
	h := &domain.Host{Name: "studio", PublicKey: string(ssh.MarshalAuthorizedKey(signer.PublicKey()))}
	if err = db.JoinHost(ctx, "hash", h, time.Now()); err != nil {
		t.Fatal(err)
	}
	m := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleAdmin}
	if err = db.CreateMember(ctx, m); err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "proj"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: m.ID, AccountMemberID: m.ID, Task: "task", Harness: "claude", Branch: "b", Mode: domain.LaunchTUI, Status: domain.RunQueued, ChosenMachine: h.ID}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err = db.AssignRunToWorkers(ctx, run.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ReserveWorkerGeneration(ctx, run.ID, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = removeHost(ctx, io.Discard, db, h.ID, time.Now()); err == nil || !strings.Contains(err.Error(), "cfd machine remove "+string(h.ID)) {
		t.Fatalf("host remove of a host with a session = %v", err)
	}
	if kept, getErr := db.GetHost(ctx, h.ID); getErr != nil || kept.RemovedAt != nil {
		t.Fatalf("the host is %+v, %v; want it kept", kept, getErr)
	}
}
