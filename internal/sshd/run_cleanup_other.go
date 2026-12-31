//go:build !linux

package sshd

import "context"

// Clients link sshd without the server's recovery storage.
type cleanupPreviews struct{}

func (*Server) offersCleanup(context.Context) bool { return false }
