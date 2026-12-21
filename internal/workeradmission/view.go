package workeradmission

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	// MaxLife is the longest signed life of a view, measured from issuance.
	MaxLife = 24 * time.Hour
	// RenewAfter is the age at which a view is due for a fresh read.
	RenewAfter = 12 * time.Hour
)

var (
	ErrRequest             = errors.New("no outstanding request matches this answer")
	ErrScope               = errors.New("scope does not match this controller")
	ErrStale               = errors.New("answer is older than what is already known")
	ErrConflict            = errors.New("answer conflicts with what is already known")
	ErrInvalidView         = errors.New("view is not usable")
	ErrNoPayload           = errors.New("current head has no usable view yet")
	ErrNoLiveRead          = errors.New("no current read since start")
	ErrRecoveryUnconfirmed = errors.New("recovery is unconfirmed")
	ErrSuperseded          = errors.New("installed view is superseded")
	ErrExpired             = errors.New("view is outside its signed life")
	ErrCertificate         = errors.New("certificate is not valid now")
	ErrDenied              = errors.New("worker is denied")
	ErrNotAssigned         = errors.New("worker is not assigned")
	ErrOrderMismatch       = errors.New("order does not match the view")
)

// Scope is what a view and every answer are bound to.
type Scope struct {
	Operator      string
	Cell          string
	Team          string
	ControllerKey string
	Epoch         uint64
}

// Head names one issued view. Digest is the SHA-256 of its exact signed
// envelope.
type Head struct {
	Revision uint64
	Issuance uint64
	Digest   [32]byte
}

type Action uint8

const (
	Assign Action = iota + 1
	Withdraw
)

// Entry is one worker's latest order. ResidentOnly is the explicit coverage
// that lets a withdrawn worker open a new link for existing residents.
type Entry struct {
	Worker       string
	Action       Action
	OrderEpoch   uint64
	OrderSeq     uint64
	OrderRef     string
	ResidentOnly bool
}

// View is a complete team view the caller has already verified: signature,
// chain, purpose, key floor, envelope size and Digest are the caller's checks.
// Workers is sorted by Worker with no repeats; an empty list is a valid view
// that grants nothing.
type View struct {
	Scope     Scope
	Head      Head
	IssuedAt  time.Time
	ExpiresAt time.Time
	Complete  bool
	Workers   []Entry
}

func (v *View) check(scope Scope, head Head, now time.Time) error {
	switch {
	case v.Scope != scope:
		return fmt.Errorf("%w: view is for another scope", ErrScope)
	case v.Head != head:
		return fmt.Errorf("%w: revision, issuance or digest differ from the bound head", ErrInvalidView)
	case !v.Complete:
		return fmt.Errorf("%w: incomplete", ErrInvalidView)
	case !v.ExpiresAt.After(v.IssuedAt) || v.ExpiresAt.Sub(v.IssuedAt) > MaxLife:
		return fmt.Errorf("%w: signed life is not within %s", ErrInvalidView, MaxLife)
	case !v.covers(now):
		return fmt.Errorf("%w: issued %s, expires %s", ErrExpired, v.IssuedAt, v.ExpiresAt)
	}
	for i, e := range v.Workers {
		switch {
		case e.Worker == "" || i > 0 && v.Workers[i-1].Worker >= e.Worker:
			return fmt.Errorf("%w: workers are not sorted and distinct at entry %d", ErrInvalidView, i)
		case e.Action != Assign && e.Action != Withdraw:
			return fmt.Errorf("%w: unknown action for worker %s", ErrInvalidView, e.Worker)
		case e.ResidentOnly && e.Action != Withdraw:
			return fmt.Errorf("%w: resident coverage on an assigned worker %s", ErrInvalidView, e.Worker)
		case !validRef(e.OrderRef):
			return fmt.Errorf("%w: order reference for worker %s", ErrInvalidView, e.Worker)
		}
	}
	return nil
}

func (v *View) covers(now time.Time) bool {
	return !now.Before(v.IssuedAt) && now.Before(v.ExpiresAt)
}

func (v *View) entry(worker string) (Entry, bool) {
	i, ok := slices.BinarySearchFunc(v.Workers, worker, func(e Entry, w string) int {
		return strings.Compare(e.Worker, w)
	})
	if !ok {
		return Entry{}, false
	}
	return v.Workers[i], true
}

func (v *View) equal(o *View) bool {
	return v.Scope == o.Scope && v.Head == o.Head && v.Complete == o.Complete &&
		v.IssuedAt.Equal(o.IssuedAt) && v.ExpiresAt.Equal(o.ExpiresAt) &&
		slices.Equal(v.Workers, o.Workers)
}

func validRef(ref string) bool {
	if len(ref) != 64 {
		return false
	}
	for _, c := range ref {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
