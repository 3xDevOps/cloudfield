package sshd

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
)

// deviceLease is how long after the edge last vouched for a device the
// server admits it on a direct or tailnet connection.
const deviceLease = 24 * time.Hour

func leaseRunOut(dev *domain.Device) bool {
	return time.Since(dev.SignedInAt) > deviceLease
}

func vouchedAt(dev *domain.Device) string {
	return dev.SignedInAt.UTC().Format(time.RFC3339)
}

// checkDirectDevice refuses the device id on a direct or tailnet
// connection once it is revoked or its lease ran out, read again after
// the client proved it holds the key.
func (s *Server) checkDirectDevice(ctx context.Context, cm ssh.ConnMetadata, id domain.DeviceID) error {
	ids, err := s.identityStore()
	if err != nil {
		return err
	}
	dev, err := ids.GetDevice(ctx, id)
	if err != nil {
		return fmt.Errorf("sshd: device %s: %w", id, err)
	}
	if err := deviceRefusal(dev); err != nil {
		return err
	}
	if leaseRunOut(dev) {
		return s.leaseRefusal(cm, dev)
	}
	return nil
}

// leaseRefusal refuses dev on a direct or tailnet connection once its
// lease ran out, with the command that renews it for the client behind cm
// or, on a server with no edge, what still reaches it.
func (s *Server) leaseRefusal(cm ssh.ConnMetadata, dev *domain.Device) error {
	text := fmt.Sprintf("the edge has not vouched for device %q in the last %d hours (last at %s), so this server admits it "+
		"only through the edge until it connects through the edge again; to do that now, run: %s link %s",
		dev.Label, int(deviceLease.Hours()), vouchedAt(dev), clientCommand(cm), edgeproto.ServerID(s.hostKey.PublicKey()))
	if s.currentEdgeOwner() == nil {
		server := "sudo " + selfupdate.ServerCommand()
		text = fmt.Sprintf("this server has no edge, so nothing can renew the lease of device %q, which the edge last vouched for at %s, "+
			"and the server refuses it on direct and tailnet connections; a member with a tailnet login still signs in by it, "+
			"and the server's admin can turn the edge back on with: %s config set edge-url <url> && sudo %s "+
			"(after edge leave, also claim the server again with: %s edge claim-code --admin <member id>)",
			dev.Label, vouchedAt(dev), server, serversetup.RestartCommand(), server)
	}
	return refusal(fmt.Errorf("sshd: device %s: the edge last vouched for it at %s", dev.ID, vouchedAt(dev)),
		&edgeproto.Refused{Kind: edgeproto.RefusedDeviceLease, Device: dev.Label, Refusal: edgeproto.Refusal(text)})
}
