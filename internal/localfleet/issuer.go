package localfleet

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
)

// Reader is the name the server knows its own issuer by where a controller
// pins the service that reads its snapshot.
const Reader = "this-server"

// renewEvery is how often Run looks for documents that are due.
const renewEvery = time.Minute

// settleRetry is how soon a first Settle that failed is made again.
const settleRetry = time.Second

// removalGrace is how long a withdrawal is left to whoever is removing the
// machine before Settle finishes the removal.
const removalGrace = time.Minute

type Config struct {
	// Dir is where the keys and the state are kept. Only the server's user
	// reads it.
	Dir string
	// HostKey is the server's SSH host key: the key of its team
	// certificate, and of the certificate its fleet endpoints show.
	HostKey ed25519.PrivateKey
	// Build is the SHA-256, in hex, of the binary this server runs, which
	// every machine must run too, and Release the tag it was released
	// under, empty where it was not.
	Build, Release string
	// BrowserImage is the headless browser's image on every machine, empty
	// for the one the machine's own build names.
	BrowserImage string
	// SessionImage is the image a session starts from, which a machine
	// holds before it says that it is ready.
	SessionImage string
	Machines     Machines
	Now          func() time.Time
}

// Issuer is the fleet service of one server. Its methods are safe for
// concurrent use.
type Issuer struct {
	cfg  Config
	path string
	keys keys
	tls  tls.Certificate

	// picking is held for a whole Pick, so that each sees every session
	// picked before it.
	picking sync.Mutex

	// settled is closed once this process compared what it assigns with the
	// server's own record. Until then no controller is told of it.
	settled chan struct{}
	first   sync.Once

	mu sync.Mutex
	// st is what the file holds: it is replaced whole, once the file was.
	st *state
	// live, claims and uploads are of this process only.
	live    map[string]live
	claims  []claim
	uploads map[string]*upload
	sources []*source
	renewed func(machine, certificate string)
}

// Open reads the issuer kept in cfg.Dir, and makes it on first use: its
// keys, a team of its own and the first documents.
func Open(cfg Config) (*Issuer, error) {
	m := cfg.Machines
	if cfg.Dir == "" || len(cfg.HostKey) != ed25519.PrivateKeySize || cfg.Build == "" || cfg.Now == nil ||
		m.List == nil || m.Remove == nil || m.Placed == nil || m.Measured == nil || m.Linked == nil || m.Here == nil {
		return nil, errors.New("sessions on joined machines: incomplete config")
	}
	i := &Issuer{cfg: cfg, path: filepath.Join(cfg.Dir, "state.json"), settled: make(chan struct{}), live: map[string]live{}, uploads: map[string]*upload{}}
	var err error
	if i.st, err = readState(i.path); err != nil {
		return nil, fmt.Errorf("sessions on joined machines: %w", err)
	}
	if i.keys, err = openKeys(cfg.Dir, i.st != nil); err != nil {
		return nil, fmt.Errorf("sessions on joined machines: %w", err)
	}
	if i.tls, err = selfSigned(cfg.HostKey); err != nil {
		return nil, fmt.Errorf("sessions on joined machines: %w", err)
	}
	controller := placementv1.ControllerName(cfg.HostKey.Public().(ed25519.PublicKey))
	if i.st == nil {
		team, teamErr := newTeam()
		if teamErr != nil {
			return nil, teamErr
		}
		i.st = &state{Version: stateVersion, Operator: operatorName, Cell: cellName, Team: team, Controller: controller}
	}
	switch {
	case i.st.Controller == controller:
	case len(i.st.Machines) == 0:
		// Nothing was issued to anyone: the server is known by its new key.
		i.st = &state{Version: stateVersion, Operator: i.st.Operator, Cell: i.st.Cell, Team: i.st.Team, Controller: controller}
	default:
		return nil, fmt.Errorf("sessions on joined machines: %s is of a server with another SSH host key", i.path)
	}
	if err = i.commit(func(*state) error { return nil }); err != nil {
		return nil, err
	}
	return i, nil
}

// Scope is what the server's controller is to its machines.
func (i *Issuer) Scope() workeradmission.Scope {
	i.mu.Lock()
	defer i.mu.Unlock()
	return workeradmission.Scope{Operator: i.st.Operator, Cell: i.st.Cell, Team: i.st.Team, ControllerKey: i.st.Controller, Epoch: epoch}
}

// Anchor is the root key the server's controller pins.
func (i *Issuer) Anchor() ed25519.PublicKey { return i.keys.public(rootKey) }

// Certificate is the certificate issued to machine last, empty where none
// is.
func (i *Issuer) Certificate(id string) string {
	i.mu.Lock()
	defer i.mu.Unlock()
	if m := i.st.Machines[id]; m != nil {
		return m.Certificate.Envelope
	}
	return ""
}

// OnRenewed has renewed told each machine certificate once it is stored.
// It is set before any machine is served.
func (i *Issuer) OnRenewed(renewed func(machine, certificate string)) { i.renewed = renewed }

// commit applies change to a copy of the state, brings its documents up to
// date, and holds the copy once it is on disk. An error changes nothing.
// What the server's controller may see is signalled before it returns.
func (i *Issuer) commit(change func(*state) error) error {
	i.mu.Lock()
	sources, err := i.commitLocked(change)
	i.mu.Unlock()
	for _, s := range sources {
		s.reports.Changed()
	}
	return err
}

// commitLocked is commit with mu held. It returns the sources to signal
// once mu is released.
func (i *Issuer) commitLocked(change func(*state) error) ([]*source, error) {
	c, err := i.st.clone()
	if err != nil {
		return nil, err
	}
	if err = change(c); err != nil {
		return nil, err
	}
	if err = c.issue(i.keys, i.cfg.Now()); err != nil {
		return nil, err
	}
	if same(c, i.st) {
		return nil, nil
	}
	if err = c.save(i.path); err != nil {
		return nil, fmt.Errorf("keep what this server issued to its machines: %w", err)
	}
	moved := c.Snapshot.Cursor != i.st.Snapshot.Cursor
	i.st = c
	if !moved {
		return nil, nil
	}
	return i.sources, nil
}

// Withdraw ends machine's assignment for good: nothing is assigned to it
// again, by this process or a later one, and its room is given back. It is
// stored, and the server's own controller refuses the machine and holds no
// link to it, before Withdraw returns nil. at is when a person declared the
// machine gone; the first time is the one kept.
func (i *Issuer) Withdraw(ctx context.Context, machineID string, at time.Time, sessionsStopped bool) error {
	if machineID == "" || at.IsZero() {
		return errors.New("a withdrawal names a machine and a time")
	}
	err := i.commit(func(s *state) error {
		m := s.Machines[machineID]
		if m == nil {
			m = &machine{}
			s.Machines[machineID] = m
		}
		if m.WithdrawnAt != nil {
			return nil
		}
		gone := at.UTC()
		m.WithdrawnAt = &gone
		m.SessionsStopped = sessionsStopped
		for id, r := range s.Reservations {
			if r.Machine == machineID {
				delete(s.Reservations, id)
			}
		}
		if m.Order == "" {
			return nil
		}
		return s.order(i.keys, machineID, i.cfg.Now())
	})
	if err != nil {
		return err
	}
	i.mu.Lock()
	delete(i.live, machineID)
	evidence, sources := i.st.evidence(), i.sources
	i.mu.Unlock()
	for _, s := range sources {
		// What denies is in force once this returns. A newer snapshot that
		// was taken meanwhile denies the machine too.
		if _, err = s.reports.Snapshot(evidence); err != nil && !errors.Is(err, workeradmission.ErrStale) {
			return fmt.Errorf("hold machine %s off this server: %w", machineID, err)
		}
	}
	return ctx.Err()
}

// Withdrawn is when machine was first declared gone, and whether it was,
// as it is stored.
func (i *Issuer) Withdrawn(machineID string) (at time.Time, sessionsStopped, ok bool, err error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	m := i.st.Machines[machineID]
	if m == nil || m.WithdrawnAt == nil {
		return time.Time{}, false, false, nil
	}
	return *m.WithdrawnAt, m.SessionsStopped, true, nil
}

// Settle withdraws every machine this issuer still assigns and the server's
// own record says is gone, or no longer lists, and records the removal of
// one that was withdrawn and is still listed: a removal that was cut short,
// or made by another process, is finished. The first that succeeds lets the
// server's controller read what this issuer assigns.
func (i *Issuer) Settle(ctx context.Context) error {
	gone, withdrawn := map[string]time.Time{}, map[string]time.Time{}
	// Before the list is read: a machine that joins and enrols meanwhile is
	// in neither, and is no machine the list lacks.
	i.mu.Lock()
	for id, m := range i.st.Machines {
		if m.WithdrawnAt == nil {
			gone[id] = i.cfg.Now()
		} else {
			withdrawn[id] = *m.WithdrawnAt
		}
	}
	i.mu.Unlock()
	machines, err := i.cfg.Machines.List(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, m := range machines {
		if m.Gone == nil {
			delete(gone, m.ID)
			if at, ours := withdrawn[m.ID]; ours && i.cfg.Now().Sub(at) >= removalGrace {
				failed = errors.Join(failed, i.cfg.Machines.Remove(ctx, m.ID))
			}
		} else if _, ours := gone[m.ID]; ours {
			gone[m.ID] = *m.Gone
		}
	}
	for id, at := range gone {
		failed = errors.Join(failed, i.Withdraw(ctx, id, at, false))
	}
	if failed != nil {
		return failed
	}
	i.first.Do(func() { close(i.settled) })
	return nil
}

// Run keeps the documents current until ctx ends.
func (i *Issuer) Run(ctx context.Context) {
	tick := time.NewTicker(renewEvery)
	defer tick.Stop()
	for {
		if err := errors.Join(i.Settle(ctx), i.commit(func(*state) error { return nil })); err != nil && ctx.Err() == nil {
			slog.Warn("localfleet: what this server issues to its joined machines is not up to date", "error", err)
		}
		var again <-chan time.Time
		select {
		case <-i.settled:
		default:
			again = time.After(settleRetry)
		}
		select {
		case <-ctx.Done():
			return
		case <-again:
		case <-tick.C:
		}
	}
}
