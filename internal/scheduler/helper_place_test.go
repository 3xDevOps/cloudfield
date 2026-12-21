package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/secretstore"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// sharedPlacing is a subsession that runs beside its parent: every case of
// TestPlaceHelper changes one thing of it.
func sharedPlacing() helperPlacing {
	return helperPlacing{
		Enabled: true,
		Parent: &domain.Run{
			ID: "run-parent", MemberID: "mem-owner", AccountMemberID: "mem-account", AccountLogin: "work", HomeMemberID: "mem-owner",
			Harness: "claude", Mode: domain.LaunchACP, Permission: domain.PermissionIsolated,
		},
		Owner: "mem-owner", Account: domain.Account{Member: "mem-account", Login: "work"}, Harness: "claude", Mode: domain.LaunchACP, Permission: domain.PermissionIsolated,
		Guest:  guestSays(guest.Info{Helpers: true, HelperKeepers: true, HelperLacks: []string{guest.HelperLacksDocker, guest.HelperLacksLiveDiff}}, nil),
		Placed: 1, Room: 4, MaxLive: 8,
	}
}

func guestSays(info guest.Info, err error) func() (guest.Info, error) {
	return func() (guest.Info, error) { return info, err }
}

func TestPlaceHelper(t *testing.T) {
	t.Parallel()
	if reason := placeHelper(sharedPlacing()); reason != "" {
		t.Fatalf("a helper of its parent's owner, login and agent got a VM of its own: %s", reason)
	}
	shown := sharedPlacing()
	shown.Shown, shown.Guest = true, guestSays(guest.Info{Helpers: true, HelperKeepers: true, HelperShown: true}, nil)
	if reason := placeHelper(shown); reason != "" {
		t.Fatalf("a helper whose agent the guest shows its layer got a VM of its own: %s", reason)
	}
	for _, tc := range []struct {
		name   string
		change func(*helperPlacing)
		want   string
	}{
		{"the switch is off", func(p *helperPlacing) { p.Enabled = false }, "off on this server"},
		{"the parent's VM is elsewhere", func(p *helperPlacing) { p.Parent.Machine = "host-2" }, "another machine"},
		{"a handed-off parent", func(p *helperPlacing) { p.Parent.HomeMemberID = "mem-before" }, "handed to its owner"},
		{"another owner", func(p *helperPlacing) { p.Owner = "mem-other" }, "another owner"},
		{"another account", func(p *helperPlacing) { p.Account.Member = "mem-other" }, "another account"},
		{"another login, as after a fallback", func(p *helperPlacing) { p.Account.Login = "spare" }, "another login"},
		{"the default login beside an added one", func(p *helperPlacing) { p.Account.Login = "" }, "another login"},
		{"another agent", func(p *helperPlacing) { p.Harness = "codex" }, "another agent"},
		{"a Standard subsession", func(p *helperPlacing) { p.Mode = domain.LaunchTUI }, "only an Enhanced subsession"},
		{"a Standard parent", func(p *helperPlacing) { p.Parent.Mode = domain.LaunchTUI }, "only an Enhanced subsession"},
		{"another permission", func(p *helperPlacing) { p.Permission = domain.PermissionDefault }, "another permission"},
		{"a carried parent", func(p *helperPlacing) { p.Carried = true }, "carried session"},
		{"a parent whose VM cannot keep the subsession's secret variables", func(p *helperPlacing) {
			p.ValuesErr, p.Guest = errors.New("the VM keeps no value of the variable ADDED"), func() (guest.Info, error) { panic("the guest was asked") }
		}, "the variable ADDED"},
		{"a parent with extra repositories", func(p *helperPlacing) { p.Parent.Extras = []domain.RunRepo{{}} }, "extra repositories"},
		{"an agent not for a shared VM", func(p *helperPlacing) { p.AgentErr = errors.New("not for a shared VM: its login") }, "not for a shared VM"},
		{"a guest that cannot be asked", func(p *helperPlacing) { p.Guest = guestSays(guest.Info{}, errors.New("the VM is asleep")) }, "the VM is asleep"},
		{"a guest without the capability", func(p *helperPlacing) { p.Guest = guestSays(guest.Info{}, nil) }, "runs no helpers"},
		{"a guest without a directory for the keeper", func(p *helperPlacing) { p.Guest = guestSays(guest.Info{Helpers: true}, nil) }, "no directory that only root writes"},
		{"a guest that shows a helper nothing of its layer, for an agent that needs it", func(p *helperPlacing) { p.Shown = true }, "shows a helper no directory of its layer"},
		{"a guest that gives a helper no Docker, under a parent with Docker", func(p *helperPlacing) {
			p.Permission, p.Parent.Permission = domain.PermissionDefault, domain.PermissionDefault
		}, "gives a helper no docker"},
		{"no room", func(p *helperPlacing) { p.Placed = 4 }, "no room"},
		{"the live-helper limit", func(p *helperPlacing) { p.Room, p.Placed = 64, 8 }, "may have live"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := sharedPlacing()
			tc.change(&p)
			if reason := placeHelper(p); !strings.Contains(reason, tc.want) {
				t.Fatalf("placeHelper = %q, want a reason with %q", reason, tc.want)
			}
		})
	}
}

// A guest that hides nothing from a helper still gets none beside a session
// whose processes can become root: Root has sudo, Default the sudo gate, and
// both run nested Docker.
func TestNoHelperBesideASessionThatCanBecomeRoot(t *testing.T) {
	t.Parallel()
	for _, permission := range []domain.Permission{domain.PermissionRoot, domain.PermissionDefault} {
		p := sharedPlacing()
		p.Guest = guestSays(guest.Info{Helpers: true, HelperKeepers: true}, nil)
		p.Permission, p.Parent.Permission = permission, permission
		if reason := placeHelper(p); !strings.Contains(reason, "can become root") {
			t.Fatalf("placeHelper beside a %s session = %q, want a VM of its own for root", permission, reason)
		}
	}
	p := sharedPlacing()
	p.Guest = guestSays(guest.Info{Helpers: true, HelperKeepers: true}, nil)
	if reason := placeHelper(p); reason != "" {
		t.Fatalf("placeHelper beside an Isolated session = %q, want it shared", reason)
	}
}

// A subsession's main process starts with the names of its workspace's
// secret variables, and the placement asks the runtime about the same
// variables: a subsession whose values the record of its parent's VM
// can keep runs beside its parent once the session's guest answered, and
// one whose values it cannot keep takes a VM of its own, for a reason that
// names the variable and no value, and the session's guest is not asked.
func TestASubsessionsSecretVariablesDecideItsPlace(t *testing.T) {
	t.Parallel()
	vms := &fakeHelperVMs{guest: &fakeHelperGuest{}, mains: map[runtime.ID]runtime.ExecSpec{}}
	e, rt := newACPEnv(t, func(cfg *Config) {
		cfg.Helpers, cfg.PlaceHelpers, cfg.HelperRoom = vms, true, 4
		cfg.HelperSlots = cfg.Store.(storetest.Unscoped).DB
		cfg.Egress = fakeEgress{}
	})
	vms.rt = rt.fakeRuntime
	e.sched.cfg.Secrets = secretstore.New(t.TempDir())
	if err := e.sched.cfg.Secrets.Put(e.ws.ID, map[string]string{"TOKEN": "0ther-v4lue"}); err != nil {
		t.Fatal(err)
	}
	// Only a session under the Isolated permission has a subsession beside
	// it.
	isolated := domain.LaunchOptions{Permission: domain.PermissionIsolated}
	parent, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "lead the work", "fake", domain.LaunchACP, isolated)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, parent.ID)
	isolated.HelperHost = parent.ID
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, isolated)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	id := vms.HelperID(parent.ID, guest.HelperRef{Run: string(child.ID)})
	vms.mu.Lock()
	main, secret := vms.mains[id], vms.secret[id]
	vms.mu.Unlock()
	if !slices.Contains(main.Env, "TOKEN=0ther-v4lue") || !slices.Equal(secret, []string{"TOKEN"}) {
		t.Fatalf("the helper's main process started with secret names %v, want TOKEN with its value in the environment", secret)
	}
	place := func() (reason string, lookups int32) {
		before := vms.lookups.Load()
		reason = e.sched.HelperPlacement(t.Context(), parent, e.member.ID, parent.Account(), parent.Harness, domain.LaunchACP, parent.Permission, 4)
		return reason, vms.lookups.Load() - before
	}
	// A variable the VM may keep under the same name is asked about too,
	// secret to the workspace or not.
	if e.ws.Environment.Variables == nil {
		e.ws.Environment.Variables = map[string]string{}
	}
	e.ws.Environment.Variables["ONCE_SECRET"] = "pla1n-v4lue"
	if err = e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatal(err)
	}
	if reason, lookups := place(); reason != "" || lookups != 1 {
		t.Fatalf("placement where the VM keeps the values = %q after %d lookups of the guest, want beside the parent after one", reason, lookups)
	}
	vms.mu.Lock()
	asked := vms.asked
	vms.valuesErr = errors.New("the helper's value of the variable TOKEN is not the one the VM keeps")
	vms.mu.Unlock()
	if !slices.Contains(asked[0], "TOKEN=0ther-v4lue") || !slices.Contains(asked[0], "ONCE_SECRET=pla1n-v4lue") || !slices.Equal(asked[1], []string{"TOKEN"}) {
		t.Fatalf("the runtime was asked with secret names %v, want TOKEN, and with the workspace's variables, secret and plain", asked[1])
	}
	reason, lookups := place()
	if !strings.Contains(reason, "the variable TOKEN") || strings.Contains(reason, "0ther") || strings.Contains(reason, "pla1n") {
		t.Fatalf("placement where the VM does not keep the value = %q, want a VM of its own for a reason that names TOKEN and no value", reason)
	}
	if lookups != 0 {
		t.Fatalf("the refused placement looked the guest up %d times, want none", lookups)
	}
}
