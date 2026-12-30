package assistant

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestEnvironmentInstallInterrupt(t *testing.T) {
	for _, reason := range []string{"lost editor", "new authority", "revoked"} {
		t.Run(reason, func(t *testing.T) {
			ctx := t.Context()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "draft.db"))
			must(err)
			defer func() { _ = db.Close() }()
			op := environmentOperation{InstallAuthority: InstallAuthority{"cluster", "team", "editor", "member", 4, 3, 2},
				Draft: "draft", ID: InstallCardPrefix + "first", Action: "install", Package: "example", Version: "1",
				Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
			op.ArgumentDigest = op.argumentDigest()
			records, live := installFixture(t, db, op)
			installs, err := NewEnvironmentInstalls(ctx, db, records.current)
			must(err)
			_, err = installs.Decide(ctx, op.Member, op.ID, true)
			must(err)
			switch reason {
			case "new authority":
				live.ControllerRevision++
				live.MembershipRevision++
				live.PermissionRevision++
			case "revoked":
				_, err = db.Exec("UPDATE install_cards SET revoked=1 WHERE id=?", op.ID)
				must(err)
				live.Granted = false
			}

			stop := op.edit()
			stop.Action, stop.Operation, stop.ArgumentDigest, stop.Expected = "interrupt", "stop", strings.Repeat("c", 64), 1
			stop.ControllerRevision, stop.MembershipRevision, stop.AuthorizationRevision = live.ControllerRevision, live.MembershipRevision, live.PermissionRevision
			grant := InterruptGrant{Request: stop, WriterGeneration: stop.ControllerRevision}
			var calls int
			authorize := func(_ context.Context, tx *sql.Tx, original, request draft.Request) (InterruptGrant, error) {
				if tx == nil || original != op.edit() || request != stop {
					return InterruptGrant{}, ErrInstallDenied
				}
				calls++
				return grant, nil
			}
			deny := func(request draft.Request, auth AuthorizeInterrupt) {
				t.Helper()
				if out, interruptErr := installs.Interrupt(ctx, op.reservation(), request, auth); interruptErr == nil || out != (draft.Result{}) {
					t.Fatal("unauthorized interrupt")
				}
			}
			deny(stop, nil)
			deny(stop, authorize)
			grant.EditorReleased = true
			grant.WriterGeneration++
			deny(stop, authorize)
			grant.WriterGeneration--
			grant.Request.AuthorizationRevision++
			deny(stop, authorize)
			grant.Request = stop
			for _, change := range []func(*draft.Request){
				func(r *draft.Request) { r.Action = "finish" },
				func(r *draft.Request) { r.Session = "other" },
				func(r *draft.Request) { r.Member = "other" },
				func(r *draft.Request) { r.Expected++ },
				func(r *draft.Request) { r.Operation = op.ID },
				func(r *draft.Request) { r.Expires = time.Now().Unix() },
			} {
				changed := stop
				change(&changed)
				deny(changed, func(context.Context, *sql.Tx, draft.Request, draft.Request) (InterruptGrant, error) {
					return InterruptGrant{Request: changed, WriterGeneration: changed.ControllerRevision, EditorReleased: true}, nil
				})
			}
			_, err = db.Exec("UPDATE drafts SET editor='other'")
			must(err)
			deny(stop, authorize)
			_, err = db.Exec("UPDATE drafts SET editor=?", op.Session)
			must(err)
			calls = 0
			deny(stop, func(ctx context.Context, tx *sql.Tx, original, request draft.Request) (InterruptGrant, error) {
				got, grantErr := authorize(ctx, tx, original, request)
				if calls > 1 {
					got.EditorReleased = false
				}
				return got, grantErr
			})
			if calls != 2 {
				t.Fatal("missing final authority check")
			}
			_, err = db.Exec("CREATE TRIGGER unavailable BEFORE UPDATE OF result ON install_jobs BEGIN SELECT RAISE(ABORT,'busy'); END")
			must(err)
			deny(stop, authorize)
			var active int
			must(db.QueryRow(`SELECT count(*) FROM drafts d JOIN install_jobs j ON j.generation=d.generation
 WHERE d.editor=? AND j.id=? AND j.result IS NULL AND NOT EXISTS(SELECT 1 FROM draft_operations WHERE operation=?)`,
				op.Session, op.ID, stop.Operation).Scan(&active))
			if active != 1 {
				t.Fatal("refused interrupt changed editor or receipt")
			}
			_, err = db.Exec("DROP TRIGGER unavailable")
			must(err)

			out, err := installs.Interrupt(ctx, op.reservation(), stop, authorize)
			must(err)
			if out.Status != "failed" || out.Failure != "interrupted" || out.Replayed || out.Total != 0 || out.Digest != "" {
				t.Fatal("unexpected interrupt outcome")
			}
			grant.EditorReleased = false
			deny(stop, authorize)
			grant.EditorReleased = true
			replay, err := installs.Interrupt(ctx, op.reservation(), stop, authorize)
			must(err)
			out.Replayed = true
			if replay != out {
				t.Fatal("changed receipt on replay")
			}
			card, err := installs.Card(ctx, op.Member, op.ID)
			if reason == "revoked" {
				if !errors.Is(err, sql.ErrNoRows) || card != nil {
					t.Fatal("revoked card revealed", err)
				}
				live.Granted = true
			} else {
				must(err)
				if card.State != protocol.AssistantCardFailed || card.EnvironmentResult == nil || card.EnvironmentResult.Failure != "interrupted" {
					t.Fatal("missing interrupted card")
				}
				live.PermissionRevision++
				if _, err = installs.Card(ctx, op.Member, op.ID); !errors.Is(err, ErrInstallDenied) {
					t.Fatal("stale grant read an interrupted receipt", err)
				}
				live.PermissionRevision--
			}
			next := op
			next.ID, next.Generation, next.InstallAuthority = InstallCardPrefix+"next", 1, live.InstallAuthority
			installFixture(t, db, next)
			edit, err := installs.Decide(ctx, next.Member, next.ID, true)
			must(err)
			if edit.Status != "editing" || edit.Generation != 2 {
				t.Fatal("new reservation blocked")
			}
			deny(stop, authorize)
		})
	}
}
