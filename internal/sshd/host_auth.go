package sshd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// hostIDExtension carries the id of the host a connection authenticated
// as; hostJoinExtension marks a join whose code is spent once the
// signature is verified. hostKeyExtension carries, in authorized_keys
// form, the key whose signature the handshake verified.
const (
	hostIDExtension   = "cloudfield-host-id"
	hostJoinExtension = "cloudfield-host-join"
	hostKeyExtension  = "cloudfield-host-key"
	// workerExtension marks the connection of a certified worker.
	workerExtension = "cloudfield-worker"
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
			"not a join code: a join code looks like <server id>-<secret>, as `"+selfupdate.ServerCommand()+" host join-code` printed it")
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
		var r *ssh.BannerError
		if errors.As(err, &r) {
			s.hosts.refused(id, strings.TrimSuffix(r.Message, "\n"), now)
		}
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
// resolver does not know is not on the tailnet, unless it is a tailnet
// address: then the refusal fails closed. A server with no resolver
// checks nothing, unless tailscaled started after it: then a connection
// from a tailnet address may be a tailnet node it cannot see.
func (s *Server) checkHostTailnet(ctx context.Context, cm ssh.ConnMetadata) error {
	if s.cfg.WhoIs == nil {
		if _, err := os.Stat(s.tailscaledSocket); err == nil && tailnetAddress(cm.RemoteAddr()) {
			return hostRefusal(fmt.Errorf("sshd: host connection from tailnet address %s; tailscaled started after this server", cm.RemoteAddr()), BannerHostUntagged+": tailscaled started after this server, so it cannot tell; restart the server")
		}
		return nil
	}
	id, err := s.cfg.WhoIs.WhoIs(ctx, cm.RemoteAddr().String())
	if err != nil && tailnetAddress(cm.RemoteAddr()) {
		return hostRefusal(fmt.Errorf("sshd: whois of host connection from tailnet address %s: %w", cm.RemoteAddr(), err), BannerHostUntagged+": tailscaled could not say whether this node is tagged")
	}
	if err != nil || id.Tagged {
		return nil
	}
	return hostRefusal(fmt.Errorf("sshd: host connection from untagged tailnet node %s", id.NodeID), BannerHostUntagged)
}

// verifiedKey runs once the client signed with key: it admits a host,
// spends a join's code, which therefore only the holder of the key can use
// up, and refuses an edge device that is revoked or past its lease, which
// therefore only the holder of the key learns about.
func (s *Server) verifiedKey(cm ssh.ConnMetadata, key ssh.PublicKey, perms *ssh.Permissions, _ string) (*ssh.Permissions, error) {
	if perms == nil {
		return perms, nil
	}
	ctx, cancel := context.WithTimeout(s.authCtx(), authTimeout)
	defer cancel()
	if id := perms.Extensions[deviceIDExtension]; id != "" {
		if err := s.checkDirectDevice(ctx, domain.DeviceID(id)); err != nil {
			return nil, err
		}
		return perms, nil
	}
	if id := perms.Extensions[hostIDExtension]; id != "" {
		if err := s.admitHost(ctx, cm, domain.HostID(id)); err != nil {
			return nil, err
		}
		perms.Extensions[hostKeyExtension] = string(ssh.MarshalAuthorizedKey(key))
		return perms, nil
	}
	if perms.Extensions[workerExtension] != "" {
		perms.Extensions[hostKeyExtension] = string(ssh.MarshalAuthorizedKey(key))
		return perms, nil
	}
	if perms.Extensions[hostJoinExtension] == "" {
		return perms, nil
	}
	_, code := hostproto.ParseUser(cm.User())
	h := &domain.Host{PublicKey: string(ssh.MarshalAuthorizedKey(key)), JoinedAddr: cm.RemoteAddr().String()}
	err := s.cfg.Store.JoinHost(ctx, hostproto.HashJoinCode(code), h, time.Now())
	if message := joinRefusal(err); message != "" {
		return nil, hostRefusal(fmt.Errorf("sshd: host join: %w", err), message)
	}
	if err != nil {
		return nil, fmt.Errorf("sshd: host join: %w", err)
	}
	slog.Info("sshd: a host joined", "host", h.ID, "name", h.Name, "key", ssh.FingerprintSHA256(key), "addr", h.JoinedAddr)
	return &ssh.Permissions{Extensions: map[string]string{hostIDExtension: string(h.ID), hostJoinExtension: "1", hostKeyExtension: h.PublicKey}}, nil
}

func newJoinCode() string {
	return "run `sudo " + selfupdate.ServerCommand() + " host join-code` on the server for a new one"
}

func joinRefusal(err error) string {
	switch {
	case errors.Is(err, store.ErrNoJoinCode):
		return "this server has no join code waiting: " + newJoinCode()
	case errors.Is(err, store.ErrJoinCodeExpired):
		return "this join code expired: " + newJoinCode()
	case errors.Is(err, store.ErrJoinCodeExhausted):
		return "this join code has no attempts left: " + newJoinCode()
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

// Tailscale gives its nodes addresses from these ranges.
var tailnetRanges = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

func tailnetAddress(addr net.Addr) bool {
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return false
	}
	for _, r := range tailnetRanges {
		if r.Contains(ap.Addr().Unmap()) {
			return true
		}
	}
	return false
}
