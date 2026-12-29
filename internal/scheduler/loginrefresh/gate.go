// Package loginrefresh coordinates named login revisions after provider policy
// and member authorization have selected a login.
package loginrefresh

import (
	"context"
	"errors"
	"math"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type Scope struct {
	Team     string
	Member   domain.MemberID
	Provider string
	Login    domain.LoginID
}

type Grant struct {
	Scope
	Version  int
	Revision int64
}

type State string

const (
	Ready        State = "ready"
	Pending      State = "pending"
	Disconnected State = "disconnected"
)

var ErrUnavailable = errors.New("login revision unavailable")

// Store compares every grant field and the prior state in one durable write.
// A transition to Ready publishes the staged private home for the next
// revision. Advancing a revision retires all earlier grants. Revisions must
// never be reused, including after reconnect or session restore.
type Store interface {
	CompareAndSwap(context.Context, Grant, State, State, int64, string) (bool, error)
}

// Gate binds the authenticated selection independently of the session grant.
type Gate struct {
	Selected Scope
	Store    Store
}

func (g Gate) transition(ctx context.Context, grant Grant, from, to State, home string) error {
	s := g.Selected
	if grant.Scope != s || s.Team == "" || s.Member == "" || s.Provider == "" || s.Login == "" || s.Login == domain.DefaultLogin || grant.Version != 1 || grant.Revision < 1 || grant.Revision == math.MaxInt64 {
		return ErrUnavailable
	}
	next := grant.Revision
	if to != Pending {
		next++
	}
	ok, err := g.Store.CompareAndSwap(ctx, grant, from, to, next, home)
	if err != nil || !ok {
		return ErrUnavailable
	}
	return nil
}

// Refresh runs stage once for this revision. Stage must write only to a
// fresh private home and leave publication to Store. An uncertain result
// stays pending until explicit replacement or disconnect.
func (g Gate) Refresh(ctx context.Context, grant Grant, stage func(context.Context) (string, error)) error {
	if err := g.transition(ctx, grant, Ready, Pending, ""); err != nil {
		return err
	}
	home, err := stage(ctx)
	if err != nil || home == "" {
		return ErrUnavailable
	}
	return g.transition(ctx, grant, Pending, Ready, home)
}

// Replace publishes a separately staged home. The caller must use a distinct
// staging location from any in-flight refresh.
func (g Gate) Replace(ctx context.Context, grant Grant, from State, home string) error {
	if home == "" || (from != Ready && from != Pending && from != Disconnected) {
		return ErrUnavailable
	}
	return g.transition(ctx, grant, from, Ready, home)
}

func (g Gate) Disconnect(ctx context.Context, grant Grant, from State) error {
	if from != Ready && from != Pending {
		return ErrUnavailable
	}
	return g.transition(ctx, grant, from, Disconnected, "")
}
