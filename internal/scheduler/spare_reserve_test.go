package scheduler

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
)

// A subsession that inherits no login starts on its account's first login in
// its owner's order, which its dispatch chooses. When that is an added
// login no spare stands in for it: it is reserved under none, and the pool
// keeps its spare. The subsession that starts on the default login is
// reserved under that spare, and the launch its dispatch makes claims it.
func TestASubsessionThatStartsOnAnAddedLoginIsReservedUnderNoSpare(t *testing.T) {
	t.Parallel()
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := newSpareEnv(t, func(c *Config) { c.Logins = logins })
	parent, spare := leadWithSpare(t, e)
	const work = domain.LoginID("lgn-work000000")
	dir, err := logins.Add(e.member.ID, "claude", work)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, dir, memberhome.LoginCredentials, workLogin)
	if err = logins.Settle(e.member.ID, "claude", work, memberhome.LoginIdentity{Kind: memberhome.LoginSubscription, Plan: "max"}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.AddAgentLogin(t.Context(), domain.AgentLogin{MemberID: e.member.ID, Agent: "claude", ID: work, Name: "work", Shared: true, CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, home, ".claude/.credentials.json", workLogin)
	// dispatched is the launch the subsession's dispatch makes while the
	// member's logins are in order.
	dispatched := func(order ...domain.LoginID) (*domain.ChildReservation, domain.LaunchOptions) {
		t.Helper()
		if err = e.db.OrderAgentLogins(t.Context(), e.member.ID, "claude", order); err != nil {
			t.Fatal(err)
		}
		c := e.child(parent, "next", "", testBaseCommit)
		login, loginErr := e.sched.ChildLogin(t.Context(), c.WorkspaceID, c.OwnerID, c.AccountID, c.AccountLogin, c.Harness, c.Mode, parent.Permission)
		if loginErr != nil || login != loginOf(order[0]) {
			t.Fatalf("the subsession's dispatch starts it on %q, %v; want the first of %v", login, loginErr, order)
		}
		return c, domain.LaunchOptions{
			Permission: parent.Permission, RequestedAccount: c.AccountID, AccountLogin: login, FromCommit: c.BaseCommit, FromBranch: c.BaseBranch,
		}
	}
	reserve := func(c *domain.ChildReservation, opts domain.LaunchOptions) domain.RunID {
		return e.sched.ReserveSpare(t.Context(), c.WorkspaceID, c.OwnerID, c.Task, c.Harness, c.Mode, func() (domain.MemberID, domain.LaunchOptions, error) {
			return c.AccountID, opts, nil
		})
	}
	c, opts := dispatched(work, domain.DefaultLogin)
	if got := reserve(c, opts); got != "" {
		t.Fatalf("a subsession its dispatch starts on the added login was reserved under the spare %s, which runs on the default login", got)
	}
	c, opts = dispatched(domain.DefaultLogin, work)
	if got := reserve(c, opts); got != spare {
		t.Fatalf("reserved %q for a subsession its dispatch starts on the default login, want the pool's spare %s", got, spare)
	}
	c.RunID = spare
	if _, _, err = e.db.ReserveChild(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	opts.ReservedRunID = spare
	run, err := e.sched.LaunchWithOptions(t.Context(), c.WorkspaceID, c.OwnerID, c.AccountID, c.Task, c.Harness, c.Mode, opts)
	if err != nil || run.ID != spare {
		t.Fatalf("the launch its dispatch makes = %+v, %v; want the spare it was reserved under", run, err)
	}
}
