package server

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"path/filepath"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/envcopy"
	"github.com/cloudfield-ai/cloudfield/internal/localfleet"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// openEnvironments opens what copies saved environments to the machines
// joined to this server. inUse is the one sessions of a member start from,
// and "" for none.
func (s *Server) openEnvironments(dataDir string, images *vmimage.Store, inUse func(context.Context, domain.MemberID) (string, error)) (*envcopy.Server, error) {
	return envcopy.NewServer(envcopy.Config{
		Dir: filepath.Join(dataDir, "vm", "images", "environments"), Images: images,
		Wanted: func(ctx context.Context) ([]envcopy.Wanted, error) { return s.wantedEnvironments(ctx, inUse) },
		Caller: func(ctx context.Context) (string, bool) {
			caller, ok := localfleet.CallerFrom(ctx)
			return caller.Machine, ok
		},
	})
}

// serveEnvironments is sshd.Config.HostCopy.
func (s *Server) serveEnvironments(ctx context.Context, host domain.HostID, key ed25519.PublicKey, conn net.Conn) {
	s.issuer.ServeOn(ctx, localfleet.Caller{Machine: string(host), Key: slices.Clone(key)}, conn, s.environments.Handler())
}

// wantedEnvironments is each saved environment with the machines that take
// its member's sessions now, or have some of them: a member who keeps their sessions off a
// machine keeps their saved environment off it too.
func (s *Server) wantedEnvironments(ctx context.Context, inUse func(context.Context, domain.MemberID) (string, error)) ([]envcopy.Wanted, error) {
	hosts, err := s.db.ListHosts(ctx)
	if err != nil {
		return nil, err
	}
	saved, err := s.db.SavedEnvironments(ctx)
	if err != nil {
		return nil, err
	}
	// A machine that is off takes no new session, but the VM of one it has
	// may be made there again.
	onMachine := map[domain.HostID][]domain.MemberID{}
	for _, h := range hosts {
		if h.Mode == domain.HostOff {
			if onMachine[h.ID], err = s.db.MembersOnMachine(ctx, h.ID); err != nil {
				return nil, err
			}
		}
	}
	wanted := make([]envcopy.Wanted, 0, len(saved))
	for _, e := range saved {
		image, useErr := inUse(ctx, e.Member)
		if useErr != nil {
			return nil, useErr
		}
		if image == "" {
			continue
		}
		w := envcopy.Wanted{Ref: image}
		for _, h := range hosts {
			if h.RemovedAt != nil || h.LostAt != nil || h.Mode == domain.HostJoined ||
				h.Mode == domain.HostOff && !slices.Contains(onMachine[h.ID], e.Member) {
				continue
			}
			takes, takesErr := s.db.MachineTakes(ctx, h.ID, "", e.Member)
			if takesErr != nil {
				return nil, takesErr
			}
			if takes {
				w.Machines = append(w.Machines, string(h.ID))
			}
		}
		wanted = append(wanted, w)
	}
	return wanted, nil
}

// environmentDigest is WorkerSessions.Environment.
func (s *Server) environmentDigest(ctx context.Context, run, image string) (string, error) {
	if !scheduler.IsSavedEnvironment(image) {
		return "", nil
	}
	if s.environments != nil {
		machine, err := s.db.PlacedMachine(ctx, domain.RunID(run))
		if err != nil {
			return "", err
		}
		if digest := s.environments.HeldDigest(image, machine); digest != "" {
			return digest, nil
		}
	}
	return "", errors.New("the machine has no copy of this session's saved environment yet. The main machine copies it in the background, so try again in a few minutes")
}
