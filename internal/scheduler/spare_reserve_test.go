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
// keeps its spare for the subsessions that start on the default login.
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
	if err = e.db.OrderAgentLogins(t.Context(), e.member.ID, "claude", []domain.LoginID{work, domain.DefaultLogin}); err != nil {
		t.Fatal(err)
	}
	c := e.child(parent, "", "", testBaseCommit)
	login, err := e.sched.ChildLogin(t.Context(), c.WorkspaceID, c.OwnerID, c.AccountID, c.AccountLogin, c.Harness, c.Mode, parent.Permission)
	if err != nil || login != work {
		t.Fatalf("the subsession's dispatch starts it on %q, %v; want the added login", login, err)
	}
	if got := e.sched.ReserveSpare(t.Context(), parent, c); got != "" {
		t.Fatalf("a subsession its dispatch starts on the added login was reserved under the spare %s, which runs on the default login", got)
	}
	c.AccountLogin = domain.DefaultLogin
	if err = e.db.OrderAgentLogins(t.Context(), e.member.ID, "claude", []domain.LoginID{domain.DefaultLogin, work}); err != nil {
		t.Fatal(err)
	}
	e.reserve(t, parent, spare)
}
