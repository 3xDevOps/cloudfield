package scheduler

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// On a server that runs sessions as VMs, an added login is mounted as on
// Docker, by subpaths the guest checks before the session runs: the
// owner's own, a teammate's on a shared one, and the sign-in's. The
// Console rule for Isolated sessions still holds.
func TestAddedLoginsRunOnSessionVMs(t *testing.T) {
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	shared := newShareEnv(t, func(c *Config) {
		c.Logins = logins
		c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)}
	})
	writeHomeFile(t, shared.adaHome, ".claude.json", `{"numStartups":2}`)
	e := &loginShareEnv{shareEnv: shared, logins: logins}
	if !e.sched.sessionVMs() {
		t.Fatal("the scheduler does not run sessions as VMs")
	}
	if _, err = e.db.ShareAccount(t.Context(), e.owner.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	own := e.addLogin(t, e.member.ID, "lgn-work000000", "work", workLogin)
	team := e.addLogin(t, e.owner.ID, "lgn-team000000", "team", workLogin)
	for _, account := range []domain.Account{own, team} {
		run, launchErr := e.launchOn(t, account, "")
		if launchErr != nil {
			t.Fatalf("a launch on %s: %v", account.Login, launchErr)
		}
		waitFor(t, "the session's VM", func() bool { return e.rt.byName(string(run.ID)) != nil })
		dir, _ := e.logins.Path(account.Member, "claude", account.Login)
		mounted := map[string]bool{}
		for _, m := range e.rt.byName(string(run.ID)).spec.Mounts {
			if m.HostPath == dir {
				mounted[m.Subpath+map[bool]string{true: " ro", false: " rw"}[m.ReadOnly]] = true
			}
		}
		if !mounted[memberhome.LoginCredentials+" rw"] || !mounted[memberhome.LoginAnthropic+" ro"] || len(mounted) != 2 {
			t.Fatalf("a session on %s mounts %v from its directory", account.Login, mounted)
		}
	}

	console := e.addLogin(t, e.member.ID, "lgn-cons000000", "console", "")
	if _, err = e.launchOn(t, console, domain.PermissionIsolated); err == nil || !strings.Contains(err.Error(), "Isolated session cannot use a Console login") {
		t.Fatalf("an Isolated launch on a Console login: %v", err)
	}

	out := e.addLogin(t, e.member.ID, "lgn-gone000000", "gone", `{"claudeAiOauth":{"accessToken":"test-access-old","expiresAt":1}}`)
	if _, err = e.launchOn(t, out, ""); !errors.Is(err, ErrSignedOut) || !strings.Contains(err.Error(), "its owner uses Sign in again on the Agents page, or removes it and adds it again, with cloudfield agent logins remove gone") {
		t.Fatalf("a launch on a signed-out login on a VM server: %v; want Sign in again, or remove and add, as the remedy", err)
	}

	sign := domain.LoginID("lgn-sign000000")
	if _, err = e.logins.Add(e.member.ID, "claude", sign); err != nil {
		t.Fatal(err)
	}
	profile, _ := harness.Lookup("claude")
	run := &domain.Run{MemberID: e.member.ID, AccountMemberID: e.member.ID, AccountLogin: sign, Harness: "claude"}
	mounts, err := e.sched.addedLoginMounts(run, e.member.ID, profile, "/root", map[string]string{}, EnvironmentPurposeLogin, false)
	if err != nil || len(mounts) == 0 {
		t.Fatalf("the sign-in's mounts: %v, %v", mounts, err)
	}
}

// The mark a cold start gives an older VM's mounts is the one a plan made
// now gives them: on the own and a shared default login, an Isolated
// session's, the pins over the member's own files, and an added login of
// the member's and of a teammate's, whose account config copy stays
// unmarked.
func TestTheColdStartMarkIsThePlansMark(t *testing.T) {
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	shared := newShareEnv(t, func(c *Config) {
		c.Logins = logins
		c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)}
	})
	e := &loginShareEnv{shareEnv: shared, logins: logins}
	writeHomeFile(t, e.adaHome, ".claude.json", `{"numStartups":2}`)
	writeHomeFile(t, e.adaHome, ".claude/.credentials.json", workLogin)
	writeHomeFile(t, e.ownerHome, ".claude/.credentials.json", workLogin)
	if _, err = e.db.ShareAccount(t.Context(), e.owner.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	work := e.addLogin(t, e.member.ID, "lgn-work000000", "work", workLogin)
	team := e.addLogin(t, e.owner.ID, "lgn-team000000", "team", workLogin)
	plans := []struct {
		run     *domain.Run
		purpose EnvironmentPurpose
	}{
		{&domain.Run{ID: "run-own", AccountMemberID: e.member.ID}, EnvironmentPurposeRun},
		{&domain.Run{ID: "run-isolated", AccountMemberID: e.member.ID, Permission: domain.PermissionIsolated}, EnvironmentPurposeRun},
		{&domain.Run{ID: "run-shared", AccountMemberID: e.owner.ID}, EnvironmentPurposeRun},
		{&domain.Run{ID: "run-work", AccountMemberID: work.Member, AccountLogin: work.Login}, EnvironmentPurposeRun},
		{&domain.Run{ID: "run-team", AccountMemberID: team.Member, AccountLogin: team.Login}, EnvironmentPurposeRun},
		{&domain.Run{ID: "run-sign", AccountMemberID: work.Member, AccountLogin: work.Login}, EnvironmentPurposeLogin},
		{nil, EnvironmentPurposeTerminal},
	}
	profile, _ := harness.Lookup("claude")
	pinned := PinnedLogin(e.cfg.Homes.Root(), logins.Root())
	var marked, unmarked []string
	for _, p := range plans {
		run := p.run
		if run != nil {
			run.MemberID, run.Harness = e.member.ID, "claude"
		}
		plan, planErr := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, profile, p.purpose)
		if planErr != nil {
			t.Fatalf("the plan of %+v: %v", run, planErr)
		}
		for _, m := range plan.Mounts {
			if m.Kind != "" && m.Kind != runtime.MountPinned {
				continue
			}
			want := m.Kind == runtime.MountPinned
			m.Kind = ""
			if pinned(m) != want {
				t.Errorf("the plan of %+v marks %+v: %v, a cold start: %v", run, m, want, !want)
			}
			if want {
				marked = append(marked, m.Subpath)
			} else if m.Subpath != "" {
				unmarked = append(unmarked, m.Subpath)
			}
		}
	}
	if !slices.Contains(marked, ".claude/.credentials.json") || !slices.Contains(marked, memberhome.LoginCredentials) || !slices.Contains(unmarked, ".claude.json") {
		t.Errorf("the plans marked %q and left %q unmarked; want both kinds of login marked and the config copy not", marked, unmarked)
	}
	// A login that is a whole directory is mounted unmarked.
	if pinned(runtime.Mount{HostPath: e.ownerHome, Subpath: ".claude", ContainerPath: "/root/.claude"}) {
		t.Error("a cold start marks a directory of a member's home")
	}
}
