package workerdisks

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// State is the one directory every state disk of this machine holds, as
// the machine is configured: the name a controller gives it, and where it
// appears in a VM.
func (p *Provider) State() (name, target string) { return p.stateName, p.stateTarget }

// FlattenCheckout writes the checkout disk bound for generation of team's
// session run under exactly create to dst as one raw image, over the base
// recorded when the disk was made. The disk and its base are only read,
// and nothing is removed.
//
// Its caller holds the VM engine's lock of that session's VM with the
// VM's unit down, from before the call until it has returned: only for
// that checkout, and only meanwhile, is the VM taken as not running. A
// session with no disks bound, and one whose disks are of another
// generation or create, are errors.
func (p *Provider) FlattenCheckout(ctx context.Context, team teamkey.Key, run string, generation int64, create, dst string) (gitengine.FlatDisk, error) {
	rec, _, err := p.load(team, run)
	if err != nil {
		return gitengine.FlatDisk{}, err
	}
	if create == "" || rec.Generation != generation || rec.Create != create {
		return gitengine.FlatDisk{}, fmt.Errorf("worker disks: the disks of session %s of team %s are bound to another create", run, team)
	}
	g, _, err := p.git(team)
	if err != nil {
		return gitengine.FlatDisk{}, err
	}
	key := domain.RunID(rec.CheckoutKey)
	var flat gitengine.FlatDisk
	err = p.whileStopped(key, func() error {
		var flatErr error
		flat, flatErr = g.FlattenVMCheckout(ctx, key, dst)
		return flatErr
	})
	if err != nil {
		return gitengine.FlatDisk{}, err
	}
	return flat, nil
}
