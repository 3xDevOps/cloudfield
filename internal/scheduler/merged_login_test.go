package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type chainedLoginStore struct {
	store.Store
	first, second domain.MemberID
}

func (s chainedLoginStore) LaterMergedMembers(_ context.Context, from, owner domain.MemberID) ([]domain.MemberID, error) {
	if from == s.first {
		return []domain.MemberID{s.second}, nil
	}
	return nil, nil
}

func TestLoginReconcileAfterTwoMerges(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second domain.MemberID
		moved         bool
	}{
		{"already moved", "mem-ada", "mem-bo", true},
		{"older first", "mem-ada", "mem-bo", false},
		{"newer first", "mem-bo", "mem-ada", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPersonalLoginEnv(t)
			ctx := t.Context()
			e.sched.cfg.Store = chainedLoginStore{e.sched.cfg.Store, tc.first, tc.second}
			const work domain.LoginID = "lgn-work000000"
			if _, err := e.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: e.owner.ID, Agent: "claude", ID: work, Name: "work", CreatedAt: time.Now()}, ""); err != nil {
				t.Fatal(err)
			}
			for owner, sign := range map[domain.MemberID]domain.LoginID{tc.first: "lgn-old0000000", tc.second: "lgn-new0000000"} {
				dir, err := e.logins.Add(owner, "claude", sign)
				if err != nil {
					t.Fatal(err)
				}
				writeHomeFile(t, dir, memberhome.LoginCredentials, string(sign))
				if err := e.logins.Renew(owner, "claude", sign, work); err != nil {
					t.Fatal(err)
				}
			}
			if tc.moved {
				if err := e.sched.ReconcileLogins(ctx, tc.second); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.sched.ReconcileLogins(ctx, ""); err != nil {
				t.Error(err)
			}
			if cred, err := e.logins.ReadCredential(e.owner.ID, "claude", work, 1024); err != nil || string(cred) != "lgn-new0000000" {
				t.Fatalf("survivor got %s, %v", cred, err)
			}
			for _, former := range []domain.MemberID{tc.first, tc.second} {
				if left, err := e.logins.List(former); err != nil || len(left) != 0 {
					t.Fatalf("former owner holds %v, %v", left, err)
				}
			}
		})
	}
}
