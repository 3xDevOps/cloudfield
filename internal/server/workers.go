package server

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/workeradmission"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
)

// WorkerSessions is what a controller creates its team's sessions on
// workers with. Nothing sets one yet: a server made without it runs every
// session as it always has, and opens nothing to a worker.
type WorkerSessions struct {
	// Anchor is the operator's root key, pinned apart from anything a
	// connection brings.
	Anchor ed25519.PublicKey
	// Operator, Cell, Team and Epoch are the scope of this controller's
	// team certificate. Its key is the server's SSH host key.
	Operator, Cell, Team string
	Epoch                int64
	// Reader is the service that reads this controller's snapshot of its
	// workers, and the key it is pinned by.
	Reader fleetlink.Endpoint
	// Source overrides the client of Reader, primarily for tests.
	Source func(workeradmission.Reports) (workeradmission.Source, error)
	// Service and Path are the selection service, as
	// workerplacement.Parts has them. Certificate is what this controller
	// shows both services.
	Service     fleetlink.Endpoint
	Path        string
	Certificate tls.Certificate
	// Mark says when what the controller stored of a session is on every
	// copy this deployment requires before a worker removes it. There is
	// no default: workerrelease.LocalDisk is for a controller whose one
	// required copy is its own disk.
	Mark workerrelease.Mark
}

// workerLinks is a server's running WorkerSessions: admit is
// sshd.Config.WorkerAdmit, and run keeps the team's view current until ctx
// ends.
type workerLinks interface {
	admit(ctx context.Context, conn *sshd.HostConn, p workeradmission.Presented) (teamCertificate string, ended func(), err error)
	run(ctx context.Context)
}
