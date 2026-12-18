// Package workercheck holds what a worker checks before it answers a
// controller: who the controller is, which team it speaks for, whether a
// create was granted, and which sessions a call may reach. It also holds
// the fence that freezes one team when its controller goes silent, and the
// per-team rate limits. Nothing here starts a VM or opens a connection.
//
// Signed documents travel in the envelope of the wire module's signed
// package. The placement grant is that module's. The payloads below are
// the kinds it names and does not yet define.
package workercheck

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/wire/signed"
)

// Version is the format of every payload below.
const Version = 1

// Longest lives of the documents that have one.
const (
	CertificateLife = 24 * time.Hour
	LeaseLife       = 12 * time.Hour
)

// TeamCertificate says the controller named Controller, showing HostKey,
// speaks for Team in Cell at Epoch.
type TeamCertificate struct {
	Version    int         `json:"v"`
	Cell       string      `json:"cell"`
	Team       string      `json:"team"`
	Controller string      `json:"controller"`
	HostKey    []byte      `json:"host_key"`
	Epoch      int64       `json:"epoch"`
	IssuedAt   signed.Time `json:"issued_at"`
	NotAfter   signed.Time `json:"not_after"`
}

// ServeOrder tells Worker to serve Team from Epoch on. The order with the
// highest Seq for a team replaces the others.
type ServeOrder struct {
	Version int    `json:"v"`
	Cell    string `json:"cell"`
	Worker  string `json:"worker"`
	Team    string `json:"team"`
	Address string `json:"address"`
	Epoch   int64  `json:"epoch"`
	Seq     int64  `json:"seq"`
}

// DenyList names what is no longer trusted. The list with the highest
// Serial replaces the others.
type DenyList struct {
	Version     int      `json:"v"`
	Cell        string   `json:"cell"`
	Serial      int64    `json:"serial"`
	Controllers []string `json:"controllers"`
	Machines    []string `json:"machines"`
	Teams       []string `json:"teams"`
}

// The orders a machine takes.
const (
	OrderDrain      = "drain"
	OrderPatch      = "patch"
	OrderRemoveTeam = "remove-team"
)

// MachineOrder is one order to Worker. Team is set for OrderRemoveTeam.
type MachineOrder struct {
	Version  int         `json:"v"`
	ID       string      `json:"id"`
	Cell     string      `json:"cell"`
	Worker   string      `json:"worker"`
	Order    string      `json:"order"`
	Team     string      `json:"team,omitempty"`
	IssuedAt signed.Time `json:"issued_at"`
	NotAfter signed.Time `json:"not_after"`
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

// CreateStatement is a controller's own signed word, under the host key of
// its team certificate, that it creates one thing on Worker under the
// lease or the serve order numbered Seq. Its other fields mean what a
// placement grant's do.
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

// open checks doc's signature under key as kind, then reads its payload
// into dst and refuses a format this package does not read.
func open[T any](doc string, kind signed.Kind, key ed25519.PublicKey, dst *T, version func(*T) int) error {
	payload, err := signed.Open(doc, kind, key)
	if err == nil {
		err = signed.Decode(payload, dst)
	}
	if err == nil && version(dst) != Version {
		err = fmt.Errorf("version %d, this machine reads %d", version(dst), Version)
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrDocument, kind, err)
	}
	return nil
}

// Refusals. Each is wrapped with detail; test with errors.Is.
var (
	ErrDocument      = errors.New("the signed document does not verify")
	ErrScope         = errors.New("the document is for another cell or machine")
	ErrHostKey       = errors.New("the certificate is for another host key")
	ErrNotYetValid   = errors.New("the document is not yet valid")
	ErrExpired       = errors.New("the document expired")
	ErrDenied        = errors.New("denied by the operator")
	ErrStaleEpoch    = errors.New("the epoch is not the team's current one")
	ErrNotServed     = errors.New("this machine has no order to serve the team")
	ErrNotFleetLink  = errors.New("taken only on the fleet link")
	ErrStale         = errors.New("a newer document is already held")
	ErrLinkClosed    = errors.New("the link is closed")
	ErrGrant         = errors.New("the create is not what was granted")
	ErrOverLimits    = errors.New("the shape is over the team's limits")
	ErrGrantUsed     = errors.New("the grant was already used")
	ErrLeaseFull     = errors.New("the lease's residents are all in use")
	ErrNoSuchSession = errors.New("no such session")
	ErrNoStatements  = errors.New("this machine takes a create only with a placement grant")
)
