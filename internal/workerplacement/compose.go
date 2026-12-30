package workerplacement

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
)

// ErrOff is a Compose of Parts that are not switched on.
var ErrOff = errors.New("worker placement: creating on workers is off")

// Parts are what Compose puts a Placer together from: a selection service
// reached on a pinned connection, reservations kept in a directory, and
// the admitted links of the controller's workers.
type Parts[C workeradmission.Calls] struct {
	// On is false unless the caller sets it, and Compose then makes
	// nothing: no connection is prepared and no directory read.
	On    bool
	Scope Scope
	// Key is the private key of the team certificate Scope names.
	Key ed25519.PrivateKey
	// Service is the selection service, Certificate what the controller
	// shows it and Path where it takes selections, as At reads them.
	Service     fleetlink.Endpoint
	Certificate tls.Certificate
	Path        string
	// GetClientCertificate overrides Certificate for every selection,
	// hold, finalization and release. Calls may overlap.
	GetClientCertificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
	// HoldPath and FinalizePath are where the service takes holds and
	// their finalizations. Both are empty unless the caller sets them,
	// and every create's window then opens at its selection.
	HoldPath, FinalizePath string
	// ReleaseHoldPath optionally lets the same service release editor
	// holds. It requires both HoldPath and FinalizePath.
	ReleaseHoldPath string
	// Selector and Holder, set together, take the place of the service
	// reached over the network: a server that keeps its own machines
	// reserves on them itself. Every check of a selection stays.
	Selector Selector
	Holder   Holder
	// Reservations is the directory the controller's reservations and
	// the calls numbered with them are kept in.
	Reservations Dir
	Links        *workeradmission.Links[C]
	// Check, when set, revalidates a launch on every outgoing call.
	Check func(context.Context, Reservation) error
	// Limits, Unused, Called and Now are those of Config.
	Limits func(ctx context.Context, scope Scope, r Request) error
	Unused func(ctx context.Context, scope Scope, session string, generation int64) error
	Called func(ctx context.Context, scope Scope, session string, generation int64) (int64, error)
	Now    func() time.Time
}

// Compose returns the Placer of parts, whose creates and first boots go
// out only on links that parts.Links admitted, as Admitted has them. It
// sends nothing and nothing calls it: a Placer asks the service and a
// worker only when its Create or FirstBoot is called.
func Compose[C workeradmission.Calls](parts Parts[C]) (*Placer, error) {
	if !parts.On {
		return nil, ErrOff
	}
	if parts.Links == nil || parts.Reservations == "" {
		return nil, errors.New("worker placement: creating on workers needs the controller's admitted links and a directory for its reservations")
	}
	cfg := Config{
		Scope: parts.Scope, Key: parts.Key, Reservations: parts.Reservations, check: parts.Check,
		Limits: parts.Limits, Unused: parts.Unused, Called: parts.Called, Now: parts.Now,
	}
	if parts.ReleaseHoldPath != "" && (parts.Selector != nil || parts.Holder != nil) {
		return nil, errors.New("worker placement: ReleaseHoldPath cannot be combined with a direct Selector or Holder")
	}
	if parts.Selector != nil {
		cfg.Selector, cfg.Holder = parts.Selector, parts.Holder
		return New(Admitted(cfg, parts.Links))
	}
	service, err := at(parts.Service, parts.Certificate, parts.Path, parts.GetClientCertificate)
	if err != nil {
		return nil, err
	}
	cfg.Selector = service
	if parts.HoldPath != "" || parts.FinalizePath != "" || parts.ReleaseHoldPath != "" {
		if service, err = service.Holding(parts.HoldPath, parts.FinalizePath); err != nil {
			return nil, err
		}
		cfg.Holder = service
	}
	if parts.ReleaseHoldPath != "" {
		if err = servicePath(parts.ReleaseHoldPath); err != nil {
			return nil, err
		}
		switch parts.ReleaseHoldPath {
		case parts.Path, parts.HoldPath, parts.FinalizePath:
			return nil, errors.New("worker placement: releasing an editor hold needs a separate path")
		}
		cfg.Holder = editorHoldService{Service: service, release: service.base + parts.ReleaseHoldPath}
	}
	return New(Admitted(cfg, parts.Links))
}
