package hostlink

import (
	"bytes"
	"cmp"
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
	"github.com/3xDevOps/cloudfield/wire/signed"
	workerv1 "github.com/3xDevOps/cloudfield/wire/worker/v1"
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
// so the link is written right before that: from then on only the primary
// knows whether the code is spent, and a join cut short is finished with
// Resume and the same key. Only a refusal takes the link back. bareVMs is
// whether this machine runs bare VMs for the primary from now on. name is
// what the primary lists this machine as, and empty for its hostname.
func Join(ctx context.Context, dataDir, addr, code, name string, bareVMs bool) (*Joined, error) {
	if err := RefuseServerDataDir(dataDir); err != nil {
		return nil, err
	}
	user, serverID, err := hostproto.JoinUser(code)
	if err != nil {
		return nil, err
	}
	// What an earlier join pinned stays: another primary cannot take this
	// machine over, and the same primary cannot change its team or key.
	// Only a machine with no record has pinned nothing.
	pinned, err := ReadLink(dataDir)
	switch {
	case errors.Is(err, ErrNotJoined):
	case err != nil:
		return nil, fmt.Errorf("join %s: what an earlier join of this machine pinned cannot be read: %w", addr, err)
	case pinned.Primary == "" || pinned.ServerID == "":
		return nil, fmt.Errorf("join %s: %s names no Cloudfield server, so what this machine pinned is not known", addr, linkPath(dataDir))
	case (pinned.Team != "") != (len(pinned.PlacementKey) != 0):
		return nil, fmt.Errorf("join %s: %s holds a team or a placement key without the other, so what this machine pinned is not known", addr, linkPath(dataDir))
	case pinned.Pinned() && workerv1.CheckTeam(pinned.Team) != nil:
		return nil, fmt.Errorf("join %s: %s: %w", addr, linkPath(dataDir), workerv1.CheckTeam(pinned.Team))
	case pinned.Pinned() && signed.CheckKey(pinned.PlacementKey) != nil:
		return nil, fmt.Errorf("join %s: %s: placement key: %w", addr, linkPath(dataDir), signed.CheckKey(pinned.PlacementKey))
	case pinned.Pinned() && pinned.ServerID != serverID:
		return nil, fmt.Errorf("join %s: this machine is pinned to the main machine %s and its placement key, in %s; it joins no other", addr, pinned.ServerID, linkPath(dataDir))
	}
	_, statErr := os.Stat(KeyPath(dataDir))
	signer, err := sshd.LoadOrCreateHostKey(KeyPath(dataDir))
	if err != nil {
		return nil, err
	}
	j := &Joined{
		Link:        Link{Primary: addr, ServerID: serverID, Name: name, Team: pinned.Team, PlacementKey: pinned.PlacementKey, BareVMs: bareVMs},
		Fingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
	}
	shown := false
	client, _, err := dialKey(ctx, addr, serverID, user, signer, func() error {
		// A status left by an earlier join would describe that join's host.
		if rmErr := os.Remove(statusPath(dataDir)); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			return rmErr
		}
		// A pinned record is rewritten only once the Hello showed the same
		// team and key.
		if !pinned.Pinned() {
			if writeErr := writeJSON(linkPath(dataDir), j.Link); writeErr != nil {
				return writeErr
			}
		}
		shown = true
		return nil
	})
	if err != nil {
		var r *Refused
		if shown && !errors.As(err, &r) {
			return nil, fmt.Errorf("join %s: the server did not say whether it took this machine: run the same command again, which finds out and goes on if it did: %w", addr, err)
		}
		// A key made for a join the primary refused is no host's: leave the
		// machine as it was.
		if shown && !pinned.Pinned() {
			_ = os.Remove(linkPath(dataDir))
		}
		if errors.Is(statErr, fs.ErrNotExist) {
			_ = os.Remove(KeyPath(dataDir))
		}
		return nil, fmt.Errorf("join %s: %w", addr, err)
	}
	defer client.Close() //nolint:errcheck // the join is over either way
	return j, j.finish(ctx, dataDir, client)
}

// Resume finishes a join whose code the primary took and whose Hello did
// not come back, on the link and the key the join wrote. name replaces the
// one given to Join, unless it is empty. A join the primary already named a host for is returned as it is,
// and one whose Hello fails again says so in HelloErr.
func Resume(ctx context.Context, dataDir, name string) (*Joined, error) {
	link, err := ReadLink(dataDir)
	if err != nil {
		return nil, err
	}
	if _, err = os.Stat(KeyPath(dataDir)); err != nil {
		return nil, fmt.Errorf("this machine's key: %w", err)
	}
	signer, err := sshd.LoadOrCreateHostKey(KeyPath(dataDir))
	if err != nil {
		return nil, err
	}
	j := &Joined{Link: link, Fingerprint: ssh.FingerprintSHA256(signer.PublicKey())}
	if link.HostID != "" {
		return j, nil
	}
	j.Name = cmp.Or(name, j.Name)
	client, err := dial(ctx, link.Primary, link.ServerID, hostproto.UserLink, signer)
	if err != nil {
		j.HelloErr = err
		return j, nil
	}
	defer client.Close() //nolint:errcheck // the join is over either way
	return j, j.finish(ctx, dataDir, client)
}

// finish says the join's Hello on client and writes what the primary
// answered. A Hello that failed is j.HelloErr.
func (j *Joined) finish(ctx context.Context, dataDir string, client *ssh.Client) error {
	pc, closePC, err := primaryClient(client)
	if err != nil {
		j.HelloErr = err
		return nil
	}
	defer closePC()
	reply, err := hello(ctx, pc, version.String(), cmp.Or(j.Name, MachineName()), bootID())
	if err != nil {
		j.HelloErr = err
		return nil
	}
	j.HostID, j.Mode, j.PrimaryRelease = reply.GetHostId(), reply.GetMode(), reply.GetRelease()
	if err = j.pin(reply.GetTeam(), reply.GetPlacementKey()); err != nil {
		return fmt.Errorf("join %s: %w", j.Primary, err)
	}
	if j.Pinned() {
		if err = sawEpoch(dataDir, reply.GetEpoch()); err != nil {
			return fmt.Errorf("join %s: %w", j.Primary, err)
		}
	}
	if err = writeJSON(linkPath(dataDir), j.Link); err != nil {
		return fmt.Errorf("the main machine lists this machine as %s, but %w", j.HostID, err)
	}
	return nil
}

// Removed says whether the primary this machine joined has removed it: the
// primary itself, known by its key, refuses this machine's key. A primary
// that cannot be asked is an error.
func Removed(ctx context.Context, dataDir string) (bool, error) {
	link, err := ReadLink(dataDir)
	if err != nil {
		return false, err
	}
	// A key made now would be no host's anywhere, whatever this machine is.
	if _, err = os.Stat(KeyPath(dataDir)); err != nil {
		return false, fmt.Errorf("this machine's key: %w", err)
	}
	signer, err := sshd.LoadOrCreateHostKey(KeyPath(dataDir))
	if err != nil {
		return false, err
	}
	client, err := dial(ctx, link.Primary, link.ServerID, hostproto.UserLink, signer)
	var r *Refused
	switch {
	case err == nil:
		return false, client.Close()
	case errors.As(err, &r) && r.Reason == sshd.BannerNotAHost:
		return true, nil
	case errors.As(err, &r) && r.Reason == sshd.BannerSecondHostCopy:
		return false, nil
	}
	return false, err
}

// pin takes the team and placement key the primary showed in the join's
// Hello. A join that shows others than the pinned ones, or none, is
// refused, and the record on disk keeps the pinned ones.
func (j *Joined) pin(team string, key []byte) error {
	if team == "" && len(key) == 0 {
		if j.Pinned() {
			return fmt.Errorf("the main machine showed no team and placement key, and this machine pinned both when it first joined (team %s); the pinned ones stay", j.Team)
		}
		return nil
	}
	if err := workerv1.CheckTeam(team); err != nil {
		return fmt.Errorf("the main machine showed a placement key with %w", err)
	}
	if err := signed.CheckKey(key); err != nil {
		return fmt.Errorf("the main machine's placement key: %w", err)
	}
	if j.Pinned() && (j.Team != team || !bytes.Equal(j.PlacementKey, key)) {
		return fmt.Errorf("the main machine showed team %s and a placement key other than the ones this machine pinned when it first joined (team %s); the pinned ones stay", team, j.Team)
	}
	j.Team, j.PlacementKey = team, key
	return nil
}

// MachineName is this machine's hostname, or "" where it has none.
func MachineName() string {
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
