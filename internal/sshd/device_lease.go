package sshd

import (
	"fmt"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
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

// leaseRefusal refuses dev on a direct or tailnet connection once its
// lease ran out, with the command that renews it for the client behind cm.
func (s *Server) leaseRefusal(cm ssh.ConnMetadata, dev *domain.Device) error {
	text := fmt.Sprintf("the edge has not vouched for device %q in the last %d hours (last at %s), so this server admits it "+
		"only through the edge until it connects through the edge again; to do that now, run: %s link %s",
		dev.Label, int(deviceLease.Hours()), vouchedAt(dev), clientCommand(cm), edgeproto.ServerID(s.hostKey.PublicKey()))
	return refusal(fmt.Errorf("sshd: device %s: the edge last vouched for it at %s", dev.ID, vouchedAt(dev)),
		&edgeproto.Refused{Kind: edgeproto.RefusedDeviceLease, Device: dev.Label, Refusal: edgeproto.Refusal(text)})
}
