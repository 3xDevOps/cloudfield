package workeradmission

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/provision"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Evidence is the four signed documents a controller checks a worker's
// certificate and its own with, each exactly as it arrived: the operator's
// certificate of the cell's identity key, the floor for identity keys, this
// controller's team certificate and the cell's whole deny list.
type Evidence struct {
	KeyCertificate  string
	Floor           string
	TeamCertificate string
	DenyList        string
}

// TrustState is what a Trust must find again after a restart. A deny list
// and a floor that were taken are never forgotten.
type TrustState struct {
	Version         int               `json:"version"`
	FloorSeq        uint64            `json:"floor_seq"`
	KeyCertificate  string            `json:"key_certificate"`
	TeamCertificate string            `json:"team_certificate"`
	DenyList        *fleetv1.DenyList `json:"deny_list"`
	// DenyListEnvelope is DenyList as it was signed.
	DenyListEnvelope string `json:"deny_list_envelope"`
	// Restrictions is set once a controller snapshot was taken.
	Restrictions *Restrictions `json:"restrictions,omitempty"`
}

// TrustStore keeps one TrustState. Save is atomic and durable before it
// returns.
type TrustStore interface {
	Load() (st TrustState, found bool, err error)
	Save(TrustState) error
}

// TrustFile is a TrustStore in one file.
type TrustFile struct{ Path string }

func (f TrustFile) Load() (TrustState, bool, error) {
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return TrustState{}, false, nil
	}
	if err != nil {
		return TrustState{}, false, fmt.Errorf("trust state: %w", err)
	}
	var st TrustState
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&st); err != nil {
		return TrustState{}, false, fmt.Errorf("trust state %s: %w", f.Path, err)
	}
	if st.Version != stateVersion {
		return TrustState{}, false, fmt.Errorf("trust state %s: version %d, this controller reads %d", f.Path, st.Version, stateVersion)
	}
	return st, true, nil
}

func (f TrustFile) Save(st TrustState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("trust state: %w", err)
	}
	if err = writeDurable(f.Path, b); err != nil {
		return fmt.Errorf("trust state: %w", err)
	}
	return nil
}

type TrustConfig struct {
	// Anchor is the operator's root key, pinned apart from any evidence.
	Anchor ed25519.PublicKey
	// Scope is this controller's own, and HostKey the key it proves on
	// every connection. A team certificate for anything else is refused.
	Scope   Scope
	HostKey ed25519.PublicKey
	Store   TrustStore
}

// Trust holds the evidence a controller verified and answers from it what
// Links and the Reader ask: LinksConfig.Identity and Controller, and
// Config.Denied. With nothing verified, and after a write that failed, it
// names no key and denies every worker.
type Trust struct {
	cfg TrustConfig

	mu sync.Mutex
	st TrustState
	// key is the certificate in st.KeyCertificate as it verified.
	key fleetv1.KeyCertificate
	// unsaved is set while what is held is not what the store holds.
	unsaved bool
}

// NewTrust loads what an earlier run verified. The identity key it held is
// checked against the anchor again; a deny list and a floor are in force
// from the start.
func NewTrust(cfg TrustConfig) (*Trust, error) {
	if len(cfg.Anchor) != ed25519.PublicKeySize || len(cfg.HostKey) != ed25519.PublicKeySize || cfg.Store == nil ||
		cfg.Scope.Operator == "" || cfg.Scope.Cell == "" || cfg.Scope.Team == "" || cfg.Scope.ControllerKey == "" || cfg.Scope.Epoch == 0 {
		return nil, errors.New("workeradmission: incomplete trust config")
	}
	st, found, err := cfg.Store.Load()
	if err != nil {
		return nil, fmt.Errorf("load trust state: %w", err)
	}
	t := &Trust{cfg: cfg, st: st}
	t.st.Version = stateVersion
	if found && st.KeyCertificate != "" {
		if t.key, err = t.keyCertificate(st.KeyCertificate); err != nil {
			return nil, fmt.Errorf("stored trust state: %w", err)
		}
	}
	return t, nil
}

func (t *Trust) here(what, operator, cell string) error {
	if operator != t.cfg.Scope.Operator || cell != t.cfg.Scope.Cell {
		return fmt.Errorf("%w: %s of operator %q for cell %q", ErrScope, what, operator, cell)
	}
	return nil
}

// keyCertificate reads doc as the anchor's certificate of an identity key
// of this cell. It checks no date.
func (t *Trust) keyCertificate(doc string) (fleetv1.KeyCertificate, error) {
	var c fleetv1.KeyCertificate
	if err := openCertificate(doc, signed.KeyCertificate, []ed25519.PublicKey{t.cfg.Anchor}, &c); err != nil {
		return c, err
	}
	switch {
	case c.Version != fleetv1.Version || c.Purpose != fleetv1.PurposeIdentity || c.Seq == 0:
		return c, fmt.Errorf("%w: key certificate version %d, purpose %q, number %d", ErrEvidence, c.Version, c.Purpose, c.Seq)
	case c.IssuedAt.IsZero() || !c.NotAfter.After(c.IssuedAt.Time) || c.NotAfter.Sub(c.IssuedAt.Time) > provision.KeyCertificateTTL:
		return c, fmt.Errorf("%w: a key certificate lives at most %s", ErrEvidence, provision.KeyCertificateTTL)
	}
	if _, err := provision.ParseKey(c.PublicKey); err != nil {
		return c, fmt.Errorf("%w: key certificate: %w", ErrEvidence, err)
	}
	return c, t.here("key certificate", c.Operator, c.CellID)
}

func (t *Trust) floor(doc string) (uint64, error) {
	var f fleetv1.Floor
	if err := openCertificate(doc, signed.Floor, []ed25519.PublicKey{t.cfg.Anchor}, &f); err != nil {
		return 0, err
	}
	if f.Version != fleetv1.Version || f.Purpose != fleetv1.PurposeIdentity {
		return 0, fmt.Errorf("%w: floor version %d, purpose %q", ErrEvidence, f.Version, f.Purpose)
	}
	return f.MinSeq, t.here("floor", f.Operator, f.CellID)
}

func (t *Trust) denyList(doc string, key ed25519.PublicKey, now time.Time) (*fleetv1.DenyList, error) {
	var d fleetv1.DenyList
	if err := openCertificate(doc, signed.DenyList, []ed25519.PublicKey{key}, &d); err != nil {
		return nil, err
	}
	switch {
	case d.Version != fleetv1.Version || d.Seq == 0 || d.IssuedAt.IsZero():
		return nil, fmt.Errorf("%w: deny list version %d, number %d", ErrEvidence, d.Version, d.Seq)
	case d.IssuedAt.After(now.Add(signed.ClockTolerance)):
		return nil, fmt.Errorf("%w: deny list dated %s, after this controller's clock", ErrEvidence, d.IssuedAt.Format(time.RFC3339))
	}
	return &d, t.here("deny list", d.Operator, d.CellID)
}

// usable is the identity key held, while it is at or above the floor and
// inside its certificate's own dates. mu is held.
func (t *Trust) usable(now time.Time) []ed25519.PublicKey {
	c := t.key
	if t.unsaved || c.Seq == 0 || c.Seq < t.st.FloorSeq || now.Before(c.IssuedAt.Time) || !now.Before(c.NotAfter.Time) {
		return nil
	}
	key, err := provision.ParseKey(c.PublicKey)
	if err != nil {
		return nil
	}
	return []ed25519.PublicKey{key}
}

// Apply takes one set of evidence. What restricts is taken first and
// stays, whatever else fails. The floor is read before anything beside it:
// one the anchor signed for this cell is stored and in force also when the
// key certificate with it is refused, so the keys it retires sign nothing
// more. Then the deny list is stored also when the team certificate is
// refused. The error says what was refused. Nothing goes back: a floor, a
// key or a deny list below the one held is refused, and so is another list
// under the number held. restricted reports a floor or deny list that
// changed: the caller reviews its links then, also when err is not nil.
func (t *Trust) Apply(e Evidence, now time.Time) (restricted bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	floor, err := t.floor(e.Floor)
	switch {
	case err != nil:
		return false, err
	case floor < t.st.FloorSeq:
		return false, fmt.Errorf("%w: floor %d, holding %d", ErrStale, floor, t.st.FloorSeq)
	}
	next, held := t.st, t.key
	next.FloorSeq = floor
	restricted = floor != t.st.FloorSeq

	c, key, keyErr := t.identity(e.KeyCertificate, floor, now)
	var denyErr, teamErr error
	if keyErr == nil {
		next.KeyCertificate, held = e.KeyCertificate, c
		var d *fleetv1.DenyList
		if d, denyErr = t.denyList(e.DenyList, key, now); denyErr == nil {
			switch has := t.st.DenyList; {
			case has != nil && d.Seq < has.Seq:
				denyErr = fmt.Errorf("%w: deny list %d, holding %d", ErrStale, d.Seq, has.Seq)
			case has != nil && d.Seq == has.Seq && e.DenyList != t.st.DenyListEnvelope:
				denyErr = fmt.Errorf("%w: deny list %d is another signed list", ErrConflict, d.Seq)
			case has == nil || d.Seq > has.Seq:
				next.DenyList, next.DenyListEnvelope = d, e.DenyList
				restricted = true
			}
		}
		if _, _, teamErr = t.team(e.TeamCertificate, []ed25519.PublicKey{key}); teamErr == nil {
			next.TeamCertificate = e.TeamCertificate
		}
	}

	t.st, t.key = next, held
	if err = t.cfg.Store.Save(next); err != nil {
		t.unsaved = true
		return true, fmt.Errorf("save trust state: %w", err)
	}
	t.unsaved = false
	return restricted, errors.Join(keyErr, denyErr, teamErr)
}

// identity reads doc as the certificate of the identity key to use from
// now on: at or above floor, not below the key held, inside its own dates.
// mu is held.
func (t *Trust) identity(doc string, floor uint64, now time.Time) (fleetv1.KeyCertificate, ed25519.PublicKey, error) {
	c, err := t.keyCertificate(doc)
	switch {
	case err != nil:
		return c, nil, err
	case c.Seq < floor || c.Seq < t.key.Seq:
		return c, nil, fmt.Errorf("%w: identity key %d, floor %d, holding key %d", ErrStale, c.Seq, floor, t.key.Seq)
	case now.Before(c.IssuedAt.Time) || !now.Before(c.NotAfter.Time):
		return c, nil, fmt.Errorf("%w: identity key certificate", ErrCertificate)
	}
	key, err := provision.ParseKey(c.PublicKey)
	if err != nil {
		return c, nil, fmt.Errorf("%w: key certificate: %w", ErrEvidence, err)
	}
	return c, key, nil
}

// team reads doc as this controller's own team certificate at its exact
// scope.
func (t *Trust) team(doc string, identity []ed25519.PublicKey) (Scope, Validity, error) {
	scope, valid, err := ControllerCertificate(doc, t.cfg.HostKey, identity)
	switch {
	case err != nil:
		return Scope{}, Validity{}, err
	case scope != t.cfg.Scope:
		return Scope{}, Validity{}, fmt.Errorf("%w: team certificate for another team, key or epoch", ErrScope)
	}
	return scope, valid, nil
}

// Identity is LinksConfig.Identity.
func (t *Trust) Identity(now time.Time) []ed25519.PublicKey {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.usable(now)
}

// Controller is LinksConfig.Controller: the team certificate held, checked
// again under the identity key in force at now.
func (t *Trust) Controller(now time.Time) (Scope, Validity, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.team(t.st.TeamCertificate, t.usable(now))
}

// TeamCertificate is the team certificate held, as it was signed, while it
// verifies under the identity key in force at now: what a worker's end of
// a link is shown. Like Controller it checks no date of the certificate.
func (t *Trust) TeamCertificate(now time.Time) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, _, err := t.team(t.st.TeamCertificate, t.usable(now)); err != nil {
		return "", err
	}
	return t.st.TeamCertificate, nil
}

// Denied is Config.Denied. The deny list names workers, and a list that
// names this controller or its team denies it every worker. So do the
// restrictions of the controller snapshots taken. A Trust that holds
// neither denies every worker.
func (t *Trust) Denied(worker string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	d, r := t.st.DenyList, t.st.Restrictions
	switch {
	case t.unsaved || d == nil && r == nil:
		return true
	case d != nil && (slices.Contains(d.Workers, worker) ||
		slices.Contains(d.Controllers, t.cfg.Scope.ControllerKey) || slices.Contains(d.Teams, t.cfg.Scope.Team)):
		return true
	}
	return r != nil && r.denies(worker)
}
