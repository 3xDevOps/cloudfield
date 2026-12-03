package hostlink

import (
	"context"
	"fmt"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// Joined is what a join made of this machine.
type Joined struct {
	Link
	// Fingerprint is the SHA256 fingerprint of this machine's key, which
	// the primary lists the host under.
	Fingerprint    string
	Mode           string
	PrimaryRelease string
}

// Join joins the primary at addr with code, as a person typed it, creating
// this machine's key under dataDir, and writes the link `host serve`
// keeps.
func Join(ctx context.Context, dataDir, addr, code string) (*Joined, error) {
	if err := RefuseServerDataDir(dataDir); err != nil {
		return nil, err
	}
	user, serverID, err := hostproto.JoinUser(code)
	if err != nil {
		return nil, err
	}
	signer, err := sshd.LoadOrCreateHostKey(KeyPath(dataDir))
	if err != nil {
		return nil, err
	}
	hostname := machineName()
	client, err := dial(ctx, addr, serverID, user, signer)
	if err != nil {
		return nil, fmt.Errorf("join %s: %w", addr, err)
	}
	pc, closePC, err := primaryClient(client)
	defer func() {
		_ = client.Close()
		if closePC != nil {
			closePC()
		}
	}()
	if err != nil {
		return nil, fmt.Errorf("join %s: %w", addr, err)
	}
	reply, err := hello(ctx, pc, version.String(), hostname, bootID())
	if err != nil {
		return nil, fmt.Errorf("join %s: %w", addr, err)
	}
	j := &Joined{
		Link:           Link{Primary: addr, ServerID: serverID, HostID: reply.GetHostId()},
		Fingerprint:    ssh.FingerprintSHA256(signer.PublicKey()),
		Mode:           reply.GetMode(),
		PrimaryRelease: reply.GetRelease(),
	}
	if err := writeJSON(linkPath(dataDir), j.Link); err != nil {
		return nil, fmt.Errorf("the primary lists this machine as %s, but %w", j.HostID, err)
	}
	return j, nil
}

func machineName() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return name
}

func bootID() string {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
