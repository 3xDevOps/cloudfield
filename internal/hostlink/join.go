package hostlink

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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
	// HelloErr is why the first Hello failed after the primary had already
	// joined this machine; `host serve` says Hello again.
	HelloErr error
}

// Join joins the primary at addr with code, as a person typed it, creating
// this machine's key under dataDir, and writes the link `host serve`
// keeps. The primary joins the key when the SSH connection authenticates,
// so from then on the link is written even if Hello fails: the code is
// spent and the key is held, and only `host serve` can finish.
func Join(ctx context.Context, dataDir, addr, code string) (*Joined, error) {
	if err := RefuseServerDataDir(dataDir); err != nil {
		return nil, err
	}
	user, serverID, err := hostproto.JoinUser(code)
	if err != nil {
		return nil, err
	}
	_, statErr := os.Stat(KeyPath(dataDir))
	signer, err := sshd.LoadOrCreateHostKey(KeyPath(dataDir))
	if err != nil {
		return nil, err
	}
	hostname := machineName()
	client, err := dial(ctx, addr, serverID, user, signer)
	if err != nil {
		// A key made for a join the primary refused is no host's: leave the
		// machine as it was.
		if errors.Is(statErr, fs.ErrNotExist) {
			_ = os.Remove(KeyPath(dataDir))
		}
		return nil, fmt.Errorf("join %s: %w", addr, err)
	}
	defer client.Close() //nolint:errcheck // the join is over either way
	j := &Joined{
		Link:        Link{Primary: addr, ServerID: serverID},
		Fingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
	}
	// A status left by an earlier join would describe that join's host.
	if err = os.Remove(statusPath(dataDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the primary joined this machine, but %w", err)
	}
	if err = writeJSON(linkPath(dataDir), j.Link); err != nil {
		return nil, fmt.Errorf("the primary joined this machine, but %w", err)
	}
	pc, closePC, err := primaryClient(client)
	if err != nil {
		j.HelloErr = err
		return j, nil
	}
	defer closePC()
	reply, err := hello(ctx, pc, version.String(), hostname, bootID())
	if err != nil {
		j.HelloErr = err
		return j, nil
	}
	j.HostID, j.Mode, j.PrimaryRelease = reply.GetHostId(), reply.GetMode(), reply.GetRelease()
	if err = writeJSON(linkPath(dataDir), j.Link); err != nil {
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
