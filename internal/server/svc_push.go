package server

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/push"
)

// Web Push notifications: a bus consumer that tells a run's owner on the devices they subscribed, that the run
// started needing them, and admins that a workspace's budget rose.
// Subscriptions are tied to the key, so it lives with the server's other
// durable state. It reads budgets from the cost service, whose builder runs
// first because Go runs svc_cost.go's init before this file's.
func init() {
	registerService("push", func(d Deps) (Service, error) {
		if d.DataDir == "" || d.Runs == nil {
			return nil, nil
		}
		st, ok := d.Store.(push.Store)
		if !ok {
			return nil, errors.New("push: the store does not keep push subscriptions")
		}
		holds, ok := d.Store.(carry.HoldStore)
		if !ok {
			return nil, errors.New("push: the store does not keep held pushes")
		}
		holder := &carry.Holder{Store: holds}
		cfg := push.Config{
			Holds:     pushHolds(holder),
			Store:     st,
			Bus:       d.Bus,
			Runs:      d.Runs,
			Budgets:   d.SSH.Services.Costs,
			KeyPath:   filepath.Join(d.DataDir, "push", "vapid_key.pem"),
			Recovered: d.Runs.RecoveryReady(),
		}
		// A nil *control.Service in the interface would read as one that is set.
		if d.Control != nil {
			cfg.Control = d.Control
		}
		if d.SSH.Carry != nil {
			cfg.Reader = d.SSH.Carry
		}
		svc, err := push.New(cfg)
		if err != nil {
			return nil, err
		}
		if err = releaseHoldsAtStart(context.Background(), holder, svc); err != nil {
			return nil, err
		}
		if d.Assistant != nil {
			svc.UseCards(d.Assistant)
		}
		d.SSH.Services.Push = svc
		d.SSH.ReleaseHeldTree = releaseOnCarryChange(holder)
		return svc, nil
	})
}
