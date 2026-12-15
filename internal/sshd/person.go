package sshd

import (
	"context"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

type tailnetNodeKey struct{}

// PersonPresent reports whether the call behind ctx comes from a person at
// a device of theirs, and names that device for the record: a connection
// with a signed-in device, or a tailnet dashboard request from an untagged
// node that is not the server's own. The Assistant, a connector and an
// in-process call with neither mark are not.
func (s *Server) PersonPresent(ctx context.Context) (string, bool) {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if fromAssistant(ctx) || id.connector != "" || domain.ViaFrom(ctx) != "" {
		return "", false
	}
	if id.device != "" {
		return string(id.device), true
	}
	node, _ := ctx.Value(tailnetNodeKey{}).(string)
	if node == "" || s.cfg.TailnetNodeID == "" || node == s.cfg.TailnetNodeID {
		return "", false
	}
	return node, true
}
