//go:build integration

package server

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/sshd"
)

// A tailnet identity that first connects after the upgrade, with no edge
// configured, is refused with the way in and registers nothing: a tailnet
// login alone admits nobody, so no workspace, session, template or note is
// within its reach.
func TestIntegrationWorkspaceAccessTailnetNewcomer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dataDir := filepath.Join(shortTempDir(t), "data")
	_, key := writeClientKey(t)
	seedPreAccess(t, dataDir, []*preAccessMember{{id: "m-ada", role: "admin", key: key}}, []string{"ws-one", "ws-two"})

	whois := &stubWhoIs{}
	whois.set(sshd.WhoIsIdentity{}, errors.New("not a tailnet address"))
	srv, err := New(ctx, Config{DataDir: dataDir, Addr: "127.0.0.1:0", Runtime: newE2ERuntime(), StandardImage: "e2e/fake", WhoIs: whois})
	if err != nil {
		t.Fatalf("server.New on the v%d database: %v", preAccessSchemaVersion, err)
	}
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		stop()
		if doneErr := <-done; doneErr != nil {
			t.Errorf("server run: %v", doneErr)
		}
	})
	addr := waitSSHAddr(t, srv)

	whois.set(sshd.WhoIsIdentity{Login: "tia@example.com", NodeID: "node-tia"}, nil)
	var banner strings.Builder
	if client, dialNoAuthErr := dialNoAuth(addr, "tia", &banner); dialNoAuthErr == nil {
		_ = client.Close()
		t.Fatal("the newcomer's tailnet login signed in")
	}
	if !strings.Contains(banner.String(), "the tailnet login tia@example.com is not a member of this server, and a tailnet login alone admits nobody: sign in with GitHub") {
		t.Fatalf("refusal = %q, want the way in", banner.String())
	}
	members, err := srv.Store().ListMembers(ctx)
	if err != nil || len(members) != 1 || members[0].ID != "m-ada" {
		t.Fatalf("members after the newcomer's dial = %+v, %v; want only m-ada", members, err)
	}
}
