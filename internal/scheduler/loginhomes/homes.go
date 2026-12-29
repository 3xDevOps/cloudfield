// Package loginhomes stages controller-owned revisions in a dedicated Logins
// root outside named-login reconciliation. Retain even unpublished directories
// until recovery, session use and volume release can all be confirmed.
package loginhomes

import (
	"context"

	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	lr "github.com/cloudfield-ai/cloudfield/internal/scheduler/loginrefresh"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type Controller struct {
	DB    *store.DB
	Homes *memberhome.Logins
}

type Fill func(context.Context, string) (memberhome.LoginIdentity, error)

func (c Controller) stage(ctx context.Context, r *store.LoginRevision, s lr.Scope, fill Fill) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	id := r.StageID()
	path, err := c.Homes.Add(s.Member, s.Provider, id)
	if err != nil {
		return "", err
	}
	identity, err := fill(ctx, path)
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil || identity.Kind == "" || !identity.Recordable() {
		return "", lr.ErrUnavailable
	}
	if err = c.Homes.Settle(s.Member, s.Provider, id, identity); err != nil {
		return "", err
	}
	return string(id), ctx.Err()
}

func (c Controller) Enroll(ctx context.Context, s lr.Scope, g lr.Grant, fill Fill) error {
	r, err := c.DB.LoginRevision(s, g)
	if err != nil || g.Revision != 1 {
		return lr.ErrUnavailable
	}
	if _, err = c.stage(ctx, r, s, fill); err != nil {
		return err
	}
	return r.Enroll(ctx)
}

func (c Controller) Refresh(ctx context.Context, s lr.Scope, g lr.Grant, fill Fill) error {
	r, err := c.DB.LoginRevision(s, g)
	if err != nil {
		return err
	}
	gate := lr.Gate{Selected: s, Store: r}
	return gate.Refresh(ctx, g, func(ctx context.Context) (string, error) { return c.stage(ctx, r, s, fill) })
}

// Wake checks the same revision again after local preparation, before
// returning any grant. Preparation must not hand access to a worker.
func (c Controller) Wake(ctx context.Context, s lr.Scope, prepare func(string) error) (lr.Grant, error) {
	g, err := c.DB.CurrentLoginGrant(ctx, s)
	if err != nil {
		return lr.Grant{}, lr.ErrUnavailable
	}
	r, err := c.DB.LoginRevision(s, g)
	if err != nil {
		return lr.Grant{}, err
	}
	id, err := r.Current(ctx)
	if err != nil || !id.Added() {
		return lr.Grant{}, lr.ErrUnavailable
	}
	identity, err := c.Homes.Identity(s.Member, s.Provider, id)
	if err != nil || identity.Kind == "" {
		return lr.Grant{}, lr.ErrUnavailable
	}
	path, err := c.Homes.Path(s.Member, s.Provider, id)
	if err != nil {
		return lr.Grant{}, err
	}
	if err = prepare(path); err != nil {
		return lr.Grant{}, err
	}
	if current, err := r.Current(ctx); err != nil || current != id || ctx.Err() != nil {
		return lr.Grant{}, lr.ErrUnavailable
	}
	return g, nil
}

// Resolve requires a separately confirmed replacement for a pending refresh.
func (c Controller) Resolve(ctx context.Context, s lr.Scope, g lr.Grant, fill Fill) error {
	r, err := c.DB.LoginRevision(s, g)
	if err != nil {
		return err
	}
	home, err := c.stage(ctx, r, s, fill)
	if err != nil {
		return err
	}
	gate := lr.Gate{Selected: s, Store: r}
	return gate.Replace(ctx, g, lr.Pending, home)
}
