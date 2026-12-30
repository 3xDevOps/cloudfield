package fleetsession

import (
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// unstartedVM is the session of newReleasing as its create made it: never
// booted.
func unstartedVM(t *testing.T) (*releasing, hostvm.Binding, func(hostvm.Binding) error) {
	t.Helper()
	r := newReleasing(t)
	key := teamA + "-" + releaseRun
	held := r.machine.vms[key]
	held.Booted, held.Stopped, held.Wake = false, false, 0
	r.machine.vms[key] = held
	b := hostvm.Binding{Team: teamkey.Key(teamA), Run: releaseRun, Generation: 2, Create: "create0000000001"}
	return r, b, func(b hostvm.Binding) error {
		return r.service.Staged(t.Context(), r.link, b, DiscardStep, func() error {
			t.Error("the discard of a VM's disks ran as one of staged disks")
			return nil
		})
	}
}

func (r *releasing) has(team string) bool {
	r.machine.mu.Lock()
	defer r.machine.mu.Unlock()
	_, ok := r.machine.vms[team+"-"+releaseRun]
	return ok
}

// A discard for exactly the create that made a VM which never started
// removes the VM and retires its record, also when it is asked again and
// when it was cut short, and touches nothing of another team.
func TestADiscardRemovesAVMThatNeverStarted(t *testing.T) {
	for name, cut := range map[string]func(*removing, error){
		"at once":                      func(*removing, error) {},
		"cut once it was marked":       func(m *removing, err error) { m.cut, m.finishErr = err, err },
		"cut once the VM was gone":     func(m *removing, err error) { m.unended, m.finishErr = err, err },
		"cut before the VM was marked": func(m *removing, err error) { m.stop = err },
	} {
		t.Run(name, func(t *testing.T) {
			r, b, discard := unstartedVM(t)
			r.service.DiscardUnstarted()
			cut(r.machine, errors.New("cut short"))
			if err := discard(b); (err != nil) != (name != "at once") {
				t.Fatalf("the discard = %v", err)
			}
			r.machine.cut, r.machine.unended, r.machine.stop, r.machine.finishErr = nil, nil, nil, nil
			for range 2 {
				if err := discard(b); err != nil {
					t.Fatalf("the same discard again = %v", err)
				}
			}
			if r.has(teamA) || !r.has(teamB) {
				t.Errorf("team A's VM is here: %v, team B's: %v; want only team B's", r.has(teamA), r.has(teamB))
			}
			for _, record := range r.checks().VMs {
				if record.Team == teamA && record.Session == releaseRun {
					t.Errorf("the checks still record %+v", record)
				}
			}
		})
	}
}

// A VM that started, or may have, one of another create, and any VM on a
// machine that does not discard them stays, whatever the request says.
func TestADiscardKeepsAnyOtherVM(t *testing.T) {
	for name, edit := range map[string]func(r *releasing, held *vm.Held, b *hostvm.Binding){
		"it booted and stopped": func(_ *releasing, held *vm.Held, _ *hostvm.Binding) {
			held.Booted, held.Stopped, held.Wake = true, true, 1
		},
		"its boot has no known end":     func(_ *releasing, held *vm.Held, _ *hostvm.Binding) { held.Booted, held.Wake = true, 1 },
		"another create":                func(_ *releasing, _ *vm.Held, b *hostvm.Binding) { b.Create = "create0000000002" },
		"another generation":            func(_ *releasing, _ *vm.Held, b *hostvm.Binding) { b.Generation = 3 },
		"a machine of more than a team": func(r *releasing, _ *vm.Held, _ *hostvm.Binding) { r.service.unstarted = false },
	} {
		t.Run(name, func(t *testing.T) {
			r, b, discard := unstartedVM(t)
			r.service.DiscardUnstarted()
			held := r.machine.vms[teamA+"-"+releaseRun]
			edit(r, &held, &b)
			r.machine.vms[teamA+"-"+releaseRun] = held
			if err := discard(b); !errors.Is(err, ErrStageHeld) || !r.has(teamA) {
				t.Errorf("the discard = %v, and the VM is here: %v; want it held", err, r.has(teamA))
			}
		})
	}
}

func TestDiscardAcrossTeamOrders(t *testing.T) {
	for _, name := range []string{"withdraw", "withdraw and reassign"} {
		t.Run(name, func(t *testing.T) {
			r, b, discard := unstartedVM(t)
			r.service.DiscardUnstarted()
			r.machine.stop = errors.New("cut short")
			if err := discard(b); err == nil || !r.has(teamA) || !r.records(teamA, 2) {
				t.Fatalf("interrupted discard = %v, want the VM held", err)
			}
			r.machine.stop = nil
			if err := r.order(r.s, teamA, workercheck.ActionWithdraw, 3, 2); err != nil {
				t.Fatal(err)
			}
			if name == "withdraw" {
				for range 2 {
					if err := discard(b); err != nil {
						t.Fatal(err)
					}
				}
				if r.has(teamA) || r.records(teamA, 2) {
					t.Error("the VM or its record remains after discard")
				}
			} else {
				if err := r.assign(r.s, teamA, 4, 3); err != nil {
					t.Fatal(err)
				}
				link, _, err := r.connect(r.s, teamA, 4, testKey(14))
				if err != nil {
					t.Fatal(err)
				}
				if err := discard(b); status.Code(err) != codes.PermissionDenied {
					t.Fatalf("discard at the earlier epoch = %v", err)
				}
				r.link = link
				for range 2 {
					if err := discard(b); !errors.Is(err, ErrStageHeld) {
						t.Fatalf("discard on the new link = %v", err)
					}
				}
				if !r.has(teamA) || !r.records(teamA, 2) {
					t.Error("the VM and its record must remain after reassignment")
				}
			}
			if !r.has(teamB) || !r.records(teamB, 2) {
				t.Error("the other team's VM and record must remain")
			}
		})
	}
}
