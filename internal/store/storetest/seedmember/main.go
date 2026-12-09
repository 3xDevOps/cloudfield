// Command seedmember adds a member who signs in with GitHub to a server's
// database, for the dashboard end-to-end suite and verify-cloudfield: the
// member, a GitHub identity, and the device key of the client whose config
// AETHER_CONFIG_DIR names, approved; it creates that key as cloudfield
// login would when the client has none. It prints the member id and the
// server id the client links by, with the server's direct address.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/attribution"
	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeclient "github.com/3xDevOps/cloudfield/internal/edge/client"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

func main() {
	dataDir := flag.String("data-dir", "", "the server's data directory")
	name := flag.String("name", "", "the member's display name")
	role := flag.String("role", string(domain.RoleCollaborator), "viewer, collaborator, admin or super_admin")
	flag.Parse()
	if err := run(context.Background(), *dataDir, *name, domain.Role(*role)); err != nil {
		fmt.Fprintln(os.Stderr, "seedmember:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dataDir, name string, role domain.Role) error {
	if dataDir == "" || name == "" || flag.NArg() != 0 {
		return errors.New("usage: AETHER_CONFIG_DIR=<dir> seedmember --data-dir <dir> --name <name> [--role <role>]")
	}
	if !role.Valid() {
		return fmt.Errorf("unknown role %q", role)
	}
	clientDir, err := cli.Dir()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(clientDir, 0o700); err != nil {
		return err
	}
	device, err := edgeclient.EnsureDeviceKey(clientDir)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(server.HostKeyPath(dataDir))
	if err != nil {
		return err
	}
	hostKey, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return fmt.Errorf("host key: %w", err)
	}
	db, err := store.Open(server.StorePath(dataDir))
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck // every change is committed before Close
	members, err := db.ListMembers(ctx)
	if err != nil {
		return err
	}
	colors := make([]string, len(members))
	for i, m := range members {
		colors[i] = m.Color
	}
	m := &domain.Member{DisplayName: name, Color: attribution.NextColor(colors), Role: role}
	if err = storetest.GitHubMember(ctx, db, m, device.PublicKey()); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		MemberID string `json:"member_id"`
		ServerID string `json:"server_id"`
	}{string(m.ID), edgeproto.ServerID(hostKey.PublicKey())})
}
