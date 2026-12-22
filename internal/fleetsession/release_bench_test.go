package fleetsession

import (
	"context"
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// What a test outside the package needs of the release tests' machine: the
// stopped VM of ReleaseRun, generation 2, that team ReleaseTeam's
// controller made on ReleaseWorker under ReleaseCreate.
const (
	ReleaseTeam   = teamA
	ReleaseWorker = testWorker
	ReleaseRun    = releaseRun
	ReleaseCreate = "create0000000001"
)

// ReleaseBench is the release tests' machine for a test outside the
// package, which can import what imports this package.
type ReleaseBench struct{ r *releasing }

func NewReleaseBench(t *testing.T) *ReleaseBench { return &ReleaseBench{newReleasing(t)} }

func (b *ReleaseBench) Residents() *Residents { return b.r.service }

// Sessions is the session path the machine's Residents answer on.
func (b *ReleaseBench) Sessions() *Sessions { return b.r.s }

// TakeNew has the machine take a new VM for ReleaseTeam: its limits are
// put in force and its self-test passes.
func (b *ReleaseBench) TakeNew(t *testing.T) {
	t.Helper()
	if err := b.r.limit(b.r.s, teamA, 1); err != nil {
		t.Fatal(err)
	}
	b.r.s.LocalReady(true)
}

// Link is the context of a call on the controller's link, and the link's
// epoch.
func (b *ReleaseBench) Link() (context.Context, int64) { return b.r.ctx, b.r.link.Epoch }

// Handle is the link itself, for what binds a connection to it.
func (b *ReleaseBench) Handle() *workercheck.Link { return b.r.link }

func (b *ReleaseBench) Dir() string { return b.r.dir }

func (b *ReleaseBench) Now() time.Time { return b.r.now }

// Controller is the key of the controller that made the VM.
func (b *ReleaseBench) Controller() ed25519.PrivateKey { return firstOfA }

// Admission is what the checks recorded of the VM's create.
func (b *ReleaseBench) Admission() workercheck.Admission { return admitted(b.r.now) }

// State is the bytes of the VM's state disk.
func (b *ReleaseBench) State() []byte { return releaseState }

// Wake is the wake the machine holds for the VM now, and zero once the VM
// is gone.
func (b *ReleaseBench) Wake() uint64 {
	b.r.machine.mu.Lock()
	defer b.r.machine.mu.Unlock()
	return b.r.machine.vms[teamA+"-"+releaseRun].Wake
}

// Left is whether the machine still holds the VM, and the checks its
// generation.
func (b *ReleaseBench) Left() (held, recorded bool) {
	return b.r.holds(teamA), b.r.records(teamA, 2)
}

// Asked is every call made on the machine's engine for a release or an
// export.
func (b *ReleaseBench) Asked() []string { return b.r.machine.called() }
