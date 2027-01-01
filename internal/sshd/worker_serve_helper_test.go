//go:build linux

package sshd

import (
	"context"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
)

// NewWorkerEnv is a server with this package's test fixtures that admits
// certified workers with admit, for the tests in package sshd_test that
// run a worker's real end against it. It returns the server's address and
// the key it proves on every connection.
func NewWorkerEnv(t *testing.T, copies *linkwire.CopyConfig, admit func(ctx context.Context, conn *HostConn, p workeradmission.Presented) (string, func(), error)) (addr string, hostKey ssh.PublicKey) {
	t.Helper()
	return NewWorkerEnvAt(t, "", copies, admit)
}

func NewWorkerEnvAt(t *testing.T, keyPath string, copies *linkwire.CopyConfig, admit func(ctx context.Context, conn *HostConn, p workeradmission.Presented) (string, func(), error)) (addr string, hostKey ssh.PublicKey) {
	t.Helper()
	env := newTestEnv(t, func(c *Config) {
		c.WorkerAdmit, c.WorkerCopies = admit, copies
		if keyPath != "" {
			c.HostKeyPath = keyPath
		}
	})
	return env.addr, env.srv.hostKey.PublicKey()
}
