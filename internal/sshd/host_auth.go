package sshd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// hostIDExtension carries the id of the host a connection authenticated
// as; hostJoinExtension marks a join whose code is spent once the
// signature is verified.
const (
	hostIDExtension   = "aether-host-id"
	hostJoinExtension = "aether-host-join"
)

// The banners a host connection is refused with. A host shows them as
// they are in `host status` and its journal.
const (
	BannerNotAHost       = "this machine is not a host of this server"
	BannerHostUntagged   = "a host on a tailnet must be a tagged node"
	BannerSecondHostCopy = "another machine is connected with this host's key"
)

func hostRefusal(err error, message string) *ssh.BannerError {
	return &ssh.BannerError{Err: err, Message: message + "\n"}
}

// hostJoinVersion starts the SSH version line of a join; the joining
// machine's name follows it, as the name the host is listed under.
const hostJoinVersion = "SSH-2.0-CloudfieldHost"

// HostJoinClientVersion is the SSH version line a machine named hostname
// joins with.
func HostJoinClientVersion(hostname string) string {
	return hostJoinVersion + " " + hostname
}

var hostNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// joinName is the name a joining host is listed under: the machine name
// its version line carries, or its address.
func joinName(cm ssh.ConnMetadata) string {
	if rest, ok := strings.CutPrefix(string(cm.ClientVersion()), hostJoinVersion+" "); ok && hostNamePattern.MatchString(rest) {
		return rest
	}
	return "host at " + addressHost(cm.RemoteAddr().String())
}

func addressHost(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

// authenticateHost is the public key callback for the two host user
// names. It also runs for unsigned probes, so it writes nothing: a join's
// code is spent, and a refusal kept, in verifiedKey.
func (s *Server) authenticateHost(ctx context.Context, cm ssh.ConnMetadata, key ssh.PublicKey, kind hostproto.UserKind) (*ssh.Permissions, error) {
	if kind == hostproto.UserHostInvalid {
		return nil, hostRefusal(errors.New("sshd: host join without a well-formed code"),
			"not a join code: a join code looks like <server id>-<secret>, as `cloudfield-server host join-code` printed it")
	}
	if kind == hostproto.UserHostJoin {
		if err := s.checkHostTailnet(ctx, cm); err != nil {
			return nil, err
		}
		return &ssh.Permissions{Extensions: map[string]string{hostJoinExtension: "1"}}, nil
	}
	h, err := s.cfg.Store.GetHostByPublicKey(ctx, string(ssh.MarshalAuthorizedKey(key)))
	if errors.Is(err, store.ErrNotFound) || err == nil && h.RemovedAt != nil {
		return nil, hostRefusal(errors.New("sshd: unknown or removed host key"), BannerNotAHost)
	}
	if err != nil {
		return nil, fmt.Errorf("sshd: resolve host key: %w", err)
	}
	return &ssh.Permissions{Extensions: map[string]string{hostIDExtension: string(h.ID)}}, nil
}

// admitHost refuses a host that proved its key from an untagged tailnet
// node or while its connections leave no room, and keeps why for the host
// list. It runs after the signature verified, so only the key's holder
// leaves a refusal there.
func (s *Server) admitHost(ctx context.Context, cm ssh.ConnMetadata, id domain.HostID) error {
	now := time.Now()
	if err := s.checkHostTailnet(ctx, cm); err != nil {
		s.hosts.refused(id, BannerHostUntagged, now)
		return err
	}
	if s.hosts.full(id, now) {
		s.hosts.refused(id, BannerSecondHostCopy, now)
		return hostRefusal(fmt.Errorf("sshd: host %s already has its connections", id), BannerSecondHostCopy)
	}
	return nil
}

// checkHostTailnet refuses a host connection from a tailnet node that is
// not tagged, at the join and at every connection. An address the
// resolver does not know is not on the tailnet; with no resolver nothing
// is checked.
func (s *Server) checkHostTailnet(ctx context.Context, cm ssh.ConnMetadata) error {
	if s.cfg.WhoIs == nil {
		return nil
	}
	id, err := s.cfg.WhoIs.WhoIs(ctx, cm.RemoteAddr().String())
	if err != nil || id.Tagged {
		return nil
	}
	return hostRefusal(fmt.Errorf("sshd: host connection from untagged tailnet node %s", id.NodeID), BannerHostUntagged)
}

// verifiedKey runs once the client signed with key: it admits a host and
// spends a join's code, which therefore only the holder of the key can use
// up.
func (s *Server) verifiedKey(cm ssh.ConnMetadata, key ssh.PublicKey, perms *ssh.Permissions, _ string) (*ssh.Permissions, error) {
	if perms == nil {
		return perms, nil
	}
	ctx, cancel := context.WithTimeout(s.authCtx(), authTimeout)
	defer cancel()
	if id := perms.Extensions[hostIDExtension]; id != "" {
		if err := s.admitHost(ctx, cm, domain.HostID(id)); err != nil {
			return nil, err
		}
		return perms, nil
	}
	if perms.Extensions[hostJoinExtension] == "" {
		return perms, nil
	}
	_, code := hostproto.ParseUser(cm.User())
	h := &domain.Host{Name: joinName(cm), PublicKey: string(ssh.MarshalAuthorizedKey(key)), JoinedAddr: cm.RemoteAddr().String()}
	err := s.cfg.Store.JoinHost(ctx, hostproto.HashJoinCode(code), h, time.Now())
	if message := joinRefusal(err); message != "" {
		return nil, hostRefusal(fmt.Errorf("sshd: host join: %w", err), message)
	}
	if err != nil {
		return nil, fmt.Errorf("sshd: host join: %w", err)
	}
	slog.Info("sshd: a host joined", "host", h.ID, "name", h.Name, "key", ssh.FingerprintSHA256(key), "addr", h.JoinedAddr)
	return &ssh.Permissions{Extensions: map[string]string{hostIDExtension: string(h.ID)}}, nil
}

const newJoinCode = "run `sudo cloudfield-server host join-code` on the server for a new one"

func joinRefusal(err error) string {
	switch {
	case errors.Is(err, store.ErrNoJoinCode):
		return "this server has no join code waiting: " + newJoinCode
	case errors.Is(err, store.ErrJoinCodeExpired):
		return "this join code expired: " + newJoinCode
	case errors.Is(err, store.ErrJoinCodeExhausted):
		return "this join code has no attempts left: " + newJoinCode
	case errors.Is(err, store.ErrJoinCodeWrong):
		return "wrong join code"
	case errors.Is(err, store.ErrKeyHeld):
		return "this machine's key already signs in a member, a device or a host of this server"
	}
	return ""
}

// refuseHostKey refuses a host's key offered under a member's user name.
func (s *Server) refuseHostKey(ctx context.Context, keyLine string) error {
	_, err := s.cfg.Store.GetHostByPublicKey(ctx, keyLine)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sshd: resolve public key: %w", err)
	}
	return hostRefusal(errors.New("sshd: a host key under a member's user name"),
		"this key is a host's: it signs in no member")
}

// hostAtAddress reports whether remoteAddr is the last address of a host
// that is not removed, which gets no tailnet identity.
func (s *Server) hostAtAddress(ctx context.Context, remoteAddr string) (bool, error) {
	hosts, err := s.cfg.Store.ListHosts(ctx)
	if err != nil {
		return false, fmt.Errorf("sshd: list hosts: %w", err)
	}
	ip := addressHost(remoteAddr)
	for _, h := range hosts {
		if h.LastAddr != "" && addressHost(h.LastAddr) == ip {
			return true, nil
		}
	}
	return false, nil
}
