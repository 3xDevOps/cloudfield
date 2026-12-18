// Package workercheck holds what a worker checks before it answers a
// controller: who the controller is, which team it speaks for, whether a
// create was granted, and which sessions a call may reach. It also reads
// the operator's limits and settings, and holds the fence that freezes one
// team when its controller goes silent and the per-team rate limits.
// Nothing here starts a VM or opens a connection.
//
// Signed documents travel in the envelope of the wire module's signed
// package. The placement grant is that module's and the limits document
// is package operator's. The payloads below are the kinds neither defines.
package workercheck

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/wire/signed"
)

// Version is the format of every payload below, and the newest format of
// a limits or a settings document this package reads.
const Version = 1

// Longest lives of the documents that have one.
const (
	CertificateLife = 24 * time.Hour
	LeaseLife       = 12 * time.Hour
	PolicyLife      = 24 * time.Hour
)

// TeamCertificate says the controller that holds PublicKey, an Ed25519
// key in unpadded base64url, speaks for TeamID in CellID at Epoch. That
// text is the controller's name in a grant and in the deny list.
type TeamCertificate struct {
	Version   int         `json:"version"`
	Operator  string      `json:"operator"`
	CellID    string      `json:"cell_id"`
	TeamID    string      `json:"team_id"`
	Epoch     int64       `json:"epoch"`
	PublicKey string      `json:"public_key"`
	IssuedAt  signed.Time `json:"issued_at"`
	NotAfter  signed.Time `json:"not_after"`
}

// What a serve order does.
const (
	ActionAssign   = "assign"
	ActionWithdraw = "withdraw"
)

// ServeOrder assigns TeamID to WorkerID from Epoch on, or withdraws it:
// a withdrawn team gets nothing new here and keeps what it has. Seq rises
// across both actions, and the order with the highest replaces the others.
// Address is the controller's on an assignment and empty on a withdrawal.
type ServeOrder struct {
	Version  int         `json:"version"`
	Operator string      `json:"operator"`
	CellID   string      `json:"cell_id"`
	WorkerID string      `json:"worker_id"`
	TeamID   string      `json:"team_id"`
	Epoch    int64       `json:"epoch"`
	Action   string      `json:"action"`
	Address  string      `json:"address"`
	Seq      int64       `json:"seq"`
	IssuedAt signed.Time `json:"issued_at"`
}

// DenyList names what is no longer trusted. The list with the highest Seq
// replaces the others.
type DenyList struct {
	Version     int         `json:"version"`
	Operator    string      `json:"operator"`
	CellID      string      `json:"cell_id"`
	Seq         int64       `json:"seq"`
	IssuedAt    signed.Time `json:"issued_at"`
	Controllers []string    `json:"controllers"`
	Workers     []string    `json:"workers"`
	Teams       []string    `json:"teams"`
}

// ActionRemoveTeam is the action of a RemoveTeamOrder.
const ActionRemoveTeam = "remove-team"

// RemoveTeamOrder is the machine order that ends what WorkerID holds of
// TeamID, once the serve order numbered WithdrawalSeq at Epoch withdrew
// the team and nothing of it runs here.
type RemoveTeamOrder struct {
	Version       int         `json:"version"`
	Operator      string      `json:"operator"`
	CellID        string      `json:"cell_id"`
	WorkerID      string      `json:"worker_id"`
	OrderID       string      `json:"order_id"`
	Action        string      `json:"action"`
	TeamID        string      `json:"team_id"`
	Epoch         int64       `json:"epoch"`
	WithdrawalSeq int64       `json:"withdrawal_seq"`
	IssuedAt      signed.Time `json:"issued_at"`
	NotAfter      signed.Time `json:"not_after"`
}

// Settings are the operator's values for a cell. A nil member was not
// sent: zero and false are values of their own.
type Settings struct {
	CPUFloorMillicores *int64 `json:"cpu_floor_millicores,omitempty"`
	VMUnloadSeconds    *int64 `json:"vm_unload_seconds,omitempty"`
	// WakeAllowanceMilli is in thousandths, 0 to 1000.
	WakeAllowanceMilli *int64 `json:"wake_allowance_milli,omitempty"`
	ControllerSleep    *bool  `json:"controller_sleep,omitempty"`
}

// SettingsDocument carries the Settings of CellID. The document with the
// highest Seq replaces the others.
type SettingsDocument struct {
	Version   int         `json:"version"`
	MinReader int         `json:"min_reader"`
	Operator  string      `json:"operator"`
	CellID    string      `json:"cell_id"`
	Seq       uint64      `json:"seq"`
	IssuedAt  signed.Time `json:"issued_at"`
	NotAfter  signed.Time `json:"not_after"`
	Settings  Settings    `json:"settings"`
}

// PlacementLease lets Team at Epoch hold up to Residents sandboxes of
// Class on each of Workers while its controller cannot reach whoever
// grants placements. The lease with the highest Seq for a team is the one
// a worker counts against.
type PlacementLease struct {
	Version   int         `json:"v"`
	Cell      string      `json:"cell"`
	Team      string      `json:"team"`
	Epoch     int64       `json:"epoch"`
	Class     string      `json:"class"`
	Workers   []string    `json:"workers"`
	Residents int64       `json:"residents"`
	Seq       int64       `json:"seq"`
	IssuedAt  signed.Time `json:"issued_at"`
	NotAfter  signed.Time `json:"not_after"`
}

// What a create statement is made under.
const (
	UnderLease = "placement-lease"
	UnderOrder = "serve-order"
)

// CreateStatement is a controller's own signed word, under the key of its
// team certificate, that it creates one thing on Worker under the lease or
// the serve order numbered Seq. Its other fields mean what a placement
// grant's do.
type CreateStatement struct {
	Version    int         `json:"v"`
	Cell       string      `json:"cell"`
	Worker     string      `json:"worker"`
	Team       string      `json:"team"`
	Controller string      `json:"controller"`
	Epoch      int64       `json:"epoch"`
	Under      string      `json:"under"`
	Seq        int64       `json:"seq"`
	Session    string      `json:"session"`
	Kind       string      `json:"kind"`
	Class      string      `json:"class"`
	Generation int64       `json:"generation"`
	Shape      Shape       `json:"shape"`
	EndBy      signed.Time `json:"end_by"`
	CreateID   string      `json:"create_id"`
	IssuedAt   signed.Time `json:"issued_at"`
	CreateBy   signed.Time `json:"create_by"`
}

// open checks doc's signature as kind under one of keys, then reads its
// payload into dst and refuses a format this package does not read.
func open[T any](doc string, kind signed.Kind, keys []ed25519.PublicKey, dst *T, version func(*T) int) error {
	err := errors.New("no key in force signed it")
	for _, key := range keys {
		var payload []byte
		if payload, err = signed.Open(doc, kind, key); err != nil {
			continue
		}
		if err = signed.Decode(payload, dst); err == nil && version(dst) != Version {
			err = fmt.Errorf("version %d, this machine reads %d", version(dst), Version)
		}
		break
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrDocument, kind, err)
	}
	return nil
}

// Refusals. Each is wrapped with detail; test with errors.Is.
var (
	ErrDocument      = errors.New("the signed document does not verify")
	ErrScope         = errors.New("the document is for another operator, cell or machine")
	ErrHostKey       = errors.New("the certificate is for another host key")
	ErrNotYetValid   = errors.New("the document is not yet valid")
	ErrExpired       = errors.New("the document expired")
	ErrDenied        = errors.New("denied by the operator")
	ErrStaleEpoch    = errors.New("the epoch is not the team's current one")
	ErrNotServed     = errors.New("this machine has no order to serve the team")
	ErrWithdrawn     = errors.New("the team is withdrawn from this machine: nothing new starts here")
	ErrNotFleetLink  = errors.New("taken only on the fleet link")
	ErrStale         = errors.New("a newer document is already held")
	ErrConflict      = errors.New("another document is held under the same number or id")
	ErrLinkClosed    = errors.New("the link is closed")
	ErrGrant         = errors.New("the create is not what was granted")
	ErrOverLimits    = errors.New("the shape is over the team's limits")
	ErrHeld          = errors.New("the operator holds the team: nothing new starts")
	ErrReader        = errors.New("the operator's document needs a newer reader: nothing new starts")
	ErrLimitsPending = errors.New("the team's limits are not in force on this machine yet: nothing new starts")
	ErrGrantUsed     = errors.New("the grant was already used")
	ErrLeaseFull     = errors.New("the lease's residents are all in use")
	ErrResident      = errors.New("the team still has a sandbox on this machine")
	ErrNoSuchSession = errors.New("no such session")
	ErrNoStatements  = errors.New("this machine takes a create only with a placement grant")
)
