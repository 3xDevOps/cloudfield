package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestFirstOwnerHistory(t *testing.T) {
	ctx := t.Context()
	for _, change := range []string{"time", "team", "account", "statement", "file", "server", "member", "revision"} {
		t.Run(change, func(t *testing.T) {
			db := openTestDB(t)
			m := &domain.Member{DisplayName: "first", Role: domain.RoleSuperAdmin}
			i := &domain.Identity{Provider: "github", Subject: "1001"}
			now := time.Now()
			c := FirstOwnerClaim{ServerID: strings.Repeat("s", 26), Team: "tabcdefghijkl", StatementID: strings.Repeat("a", 26),
				ProvisioningSHA256: strings.Repeat("b", 64), IssuedAt: now.Add(-time.Minute), NotAfter: now.Add(time.Minute)}
			if err := db.ClaimFirstOwner(ctx, m, i, c); err != nil {
				t.Fatal(err)
			}
			at, err := db.FirstOwnerAcceptance(ctx, c.ServerID, c.Team, c.StatementID, c.ProvisioningSHA256, i.Provider, i.Subject)
			if err != nil {
				t.Fatal(err)
			}
			o := AcceptedOwner{c.ServerID, c.Team, c.StatementID, c.ProvisioningSHA256, i.Provider, i.Subject, at}
			switch change {
			case "time":
				o.ClaimedAt = at.Add(time.Second)
			case "team":
				o.Team = "tzzzzzzzzzzzz"
			case "account":
				o.Subject = "1002"
			case "statement":
				o.StatementID = strings.Repeat("c", 26)
			case "file":
				o.ProvisioningSHA256 = strings.Repeat("d", 64)
			case "server":
				o.ServerID = strings.Repeat("e", 26)
			case "member":
				mustMember(t, db, "second", domain.RoleCollaborator)
			case "revision":
				if _, _, err = db.RemoveIdentity(ctx, i.Provider, i.Subject); err != nil {
					t.Fatal(err)
				}
				mustBind(t, db, m.ID, i.Subject)
			}
			if _, err = db.StartFirstOwnerHistory(ctx, o); err == nil {
				t.Fatal("unexpected initial checkpoint")
			}
			if _, err = db.MembershipPosition(ctx); err == nil {
				t.Fatal("unexpected stream")
			}
		})
	}
}

func TestFirstOwnerAcceptance(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	c := FirstOwnerClaim{ServerID: strings.Repeat("s", 26), Team: "tabcdefghijkl", StatementID: strings.Repeat("a", 26),
		ProvisioningSHA256: strings.Repeat("b", 64), IssuedAt: now.Add(-time.Minute), NotAfter: now.Add(time.Minute)}
	for _, test := range []string{"ordinary", "revision", "rebind", "expired", "early", "rollback"} {
		t.Run(test, func(t *testing.T) {
			db := openTestDB(t)
			m := &domain.Member{DisplayName: "first", Role: domain.RoleSuperAdmin}
			i := &domain.Identity{Provider: "github", Subject: "1001"}
			claim := c
			switch test {
			case "expired":
				claim.NotAfter = now
			case "early":
				claim.IssuedAt = now.Add(time.Minute)
			case "rollback":
				if _, err := db.db.ExecContext(ctx, `CREATE TRIGGER stop_record AFTER INSERT ON first_owner_claim
					BEGIN SELECT RAISE(ABORT, 'stop record'); END`); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			if test == "ordinary" {
				err = db.ClaimMember(ctx, m, i)
			} else {
				err = db.ClaimFirstOwner(ctx, m, i, claim)
			}
			read := func() (time.Time, error) {
				return db.FirstOwnerAcceptance(ctx, c.ServerID, c.Team, c.StatementID, c.ProvisioningSHA256, i.Provider, i.Subject)
			}
			switch test {
			case "expired", "early", "rollback":
				if err == nil {
					t.Fatal("claim succeeded")
				}
				if members, listErr := db.ListMembers(ctx); listErr != nil || len(members) != 0 || mustMembership(t, db, i.Subject) != nil {
					t.Fatalf("claim left a member or identity: %v, %v", members, listErr)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				if got := mustMembership(t, db, i.Subject); got == nil || got.Role != domain.RoleSuperAdmin {
					t.Fatalf("first membership = %+v", got)
				}
			}
			if test == "revision" || test == "rebind" {
				if at, readErr := read(); readErr != nil || at.Before(now.Truncate(time.Second)) || at.After(time.Now()) {
					t.Fatalf("claim = %v, %v", at, readErr)
				}
				if test == "revision" {
					boss := mustMember(t, db, "second", domain.RoleSuperAdmin)
					for _, role := range []domain.Role{domain.RoleAdmin, domain.RoleSuperAdmin} {
						if _, err = db.SetMemberRole(ctx, m.ID, role, boss.ID); err != nil {
							t.Fatal(err)
						}
					}
				} else {
					if _, _, err = db.RemoveIdentity(ctx, i.Provider, i.Subject); err != nil {
						t.Fatal(err)
					}
					mustBind(t, db, m.ID, i.Subject)
				}
			}
			if at, readErr := read(); !at.IsZero() || !errors.Is(readErr, ErrNotFound) {
				t.Fatalf("unexpected first owner answer: %v, %v", at, readErr)
			}
		})
	}
}
