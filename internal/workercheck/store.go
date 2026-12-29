package workercheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	limitsv1 "github.com/cloudfield-ai/cloudfield/wire/limits/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// State is everything a worker must still know after a restart.
type State struct {
	// Epochs is the highest epoch seen for each team.
	Epochs map[string]int64 `json:"epochs,omitempty"`
	// Serve is the last serve order taken for each team, an assignment
	// or a withdrawal. It stays when the team is removed, so its number
	// and epoch still refuse what is older.
	Serve map[string]ServeOrder `json:"serve,omitempty"`
	// ServeRefs is the reference of each order in Serve: Reference of
	// the signed order as it was verified. A team whose order was stored
	// before references were has none, and none is made up for it.
	ServeRefs map[string]string `json:"serve_refs,omitempty"`
	// Removed is each team whose removal is complete, with the id of
	// the machine order that removed it, until it is assigned again.
	Removed map[string]string `json:"removed,omitempty"`
	// Routes is, for each team withdrawn at the epoch it was assigned
	// at, where its controller was. assign writes an entry with the
	// withdrawal and whatever ends the withdrawal or raises the team's
	// epoch drops it.
	Routes map[string]WithdrawnRoute `json:"withdrawn_routes,omitempty"`
	Deny   DenyList                  `json:"deny"`
	// Grants is the journal of used grants and create statements, by
	// team and id.
	Grants map[string]UsedGrant `json:"grants,omitempty"`
	// Orders is every machine order carried out here: id to the digest
	// of the signed order.
	Orders map[string][32]byte `json:"orders,omitempty"`
	VMs    []VMRecord          `json:"vms,omitempty"`
	// Leases is the lease with the highest seq seen for each team, of
	// whatever class.
	Leases map[string]HeldLease `json:"placement_leases,omitempty"`
	// Ended is each VM generation that was replaced or destroyed, with
	// what it was admitted under, until Settle drops it.
	Ended []VMRecord `json:"ended,omitempty"`
	// Generations is the highest generation ever admitted for each
	// session, as team/session. Nothing takes an entry out: a generation
	// that ended does not come back.
	Generations map[string]int64 `json:"generations,omitempty"`
	// SpentSignIns is when each sign-in was removed that this machine had
	// no record of, as team/name: none is made under that name while it
	// is kept (SpendSignIn).
	SpentSignIns map[string]time.Time `json:"spent_sign_ins,omitempty"`
	// Limits is the limits document with the highest seq taken for each
	// team, and Settings the cell's.
	Limits   map[string]limitsv1.Document `json:"limits,omitempty"`
	Settings *SettingsDocument            `json:"settings,omitempty"`
	// Inventory is nil on a worker that never kept the journal.
	Inventory *InventoryJournal `json:"inventory,omitempty"`
	// Retiring is, for each team, the one order to retire a held VM that
	// began to put the VM aside, until the VM's record is ended. No link
	// of the team opens while it has an entry (RetireHeldVM).
	Retiring map[string]HeldRetirement `json:"retiring,omitempty"`
}

// HeldRetirement is the order that began to put a held VM aside, by its
// id and the digest of the signed order, and the record it is of.
type HeldRetirement struct {
	OrderID    string   `json:"order_id"`
	Digest     [32]byte `json:"digest"`
	Session    string   `json:"session"`
	Generation int64    `json:"generation"`
	CreateID   string   `json:"create_id"`
	Controller string   `json:"controller"`
	// Envelope is the signed order exactly as it was verified, kept from
	// before anything moved so that FinishHeldVM can verify it again. An
	// order bound before it was kept has none.
	Envelope string `json:"envelope,omitempty"`
	// BoundAt is this machine's clock, in UTC, when it took the order and
	// bound it, which was before the order's end.
	BoundAt time.Time `json:"bound_at,omitzero"`
}

// WithdrawnRoute is the address of the last assignment a team had before
// the withdrawal numbered Seq, whose reference is Ref, at the same epoch.
// It says where to dial and gives nothing: it counts only while that
// withdrawal is the order held.
type WithdrawnRoute struct {
	Address string `json:"address"`
	Seq     int64  `json:"seq"`
	Ref     string `json:"ref"`
}

// UsedGrant is a journal entry. Digest is of the whole signed grant and
// the request, so it tells a repeat from another use of the id and names
// nothing in usage: Admission does.
type UsedGrant struct {
	Digest    [32]byte  `json:"digest"`
	CreateBy  time.Time `json:"create_by"`
	Admission Admission `json:"admission"`
}

// HeldLease is a verified lease and Reference of its signed envelope.
type HeldLease struct {
	Lease placementv1.Lease `json:"lease"`
	Ref   string            `json:"ref"`
}

// Admission is the authority one VM generation was created under, written
// with the generation's journal entry before anything starts and never
// rewritten: a repeat, a later document, a key change and a restart all
// leave it. Usage names the generation by GrantID or LeaseID, never by
// CreateID.
type Admission struct {
	// Under is the kind of the authority: signed.PlacementGrant,
	// UnderLease or UnderOrder.
	Under string `json:"under"`
	// GrantID is a placement grant's own id or, under a serve order,
	// Reference of the order. LeaseID is Reference of the lease. Exactly
	// one is set.
	GrantID string `json:"grant_id,omitempty"`
	LeaseID string `json:"lease_id,omitempty"`
	// Epoch is the controller epoch of the authority, and Seq the number
	// of the lease or the serve order; a grant has none.
	Epoch int64 `json:"epoch"`
	Seq   int64 `json:"seq,omitempty"`
	// CreateID is the id of the create statement: it tells one create
	// from its repeat and is no authority. A grant has none.
	CreateID string `json:"create_id,omitempty"`
	// CreatedAt is this machine's clock, in whole seconds, when it first
	// accepted the create.
	CreatedAt signed.Time `json:"created_at"`
}

// VMRecord is who a VM belongs to.
type VMRecord struct {
	Team       string `json:"team"`
	Session    string `json:"session"`
	Controller string `json:"controller"`
	Kind       string `json:"kind"`
	Class      string `json:"class"`
	Generation int64  `json:"generation"`
	// Grant is the id of the grant or the create statement it was made
	// under.
	Grant     string    `json:"grant"`
	Admission Admission `json:"admission"`
	// EndsAt is the end the create asked for when this generation was
	// first admitted, in UTC. A repeat does not move it, and a record
	// stored before it was kept has none.
	EndsAt time.Time `json:"ends_at,omitzero"`
	// Unmade says the machine refused this generation's create before it
	// made a VM, so none was made under it and none will be (Unmade).
	Unmade bool `json:"unmade,omitempty"`
	// Call is Request.Call of the create that first made this record.
	Call string `json:"call,omitempty"`
	// BehindAt is this machine's clock, in UTC, when the team's epoch
	// first rose above the one this generation was admitted at. A later
	// rise does not move it. A record that was behind before the time was
	// kept has none, and nothing stands in for it.
	BehindAt time.Time `json:"behind_at,omitzero"`
	// OwnEpoch is the latest epoch of the team, above the one this
	// generation was admitted at, at which this record's own controller
	// opened a link. It is written with that link and by nothing else.
	OwnEpoch int64 `json:"own_epoch,omitempty"`
}

// Store keeps a State. Save returns only once the state would survive a
// power cut.
type Store interface {
	Load() (State, error)
	Save(State) error
}

// FileStore keeps the state in one file, replaced whole.
type FileStore struct{ Path string }

func (f FileStore) Load() (State, error) {
	var s State
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("worker state: %w", err)
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("worker state %s: %w", f.Path, err)
	}
	return s, nil
}

func (f FileStore) Save(s State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("worker state: %w", err)
	}
	dir := filepath.Dir(f.Path)
	tmp, err := os.CreateTemp(dir, filepath.Base(f.Path)+".*")
	if err != nil {
		return fmt.Errorf("worker state: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), f.Path)
	}
	if err != nil {
		return fmt.Errorf("worker state: %w", err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("worker state: %w", err)
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("worker state: %w", err)
	}
	return nil
}
