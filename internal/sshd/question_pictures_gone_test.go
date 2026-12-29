package sshd

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// picturesLookups runs before or after the nth question lookup of a call.
type picturesLookups struct {
	QuestionService
	n, calls      int
	before, after func()
}

func (q *picturesLookups) Question(ctx context.Context, id string) (*store.Question, error) {
	q.calls++
	if q.calls == q.n && q.before != nil {
		q.before()
	}
	got, err := q.QuestionService.Question(ctx, id)
	if q.calls == q.n && q.after != nil {
		q.after()
	}
	return got, err
}

func (q *picturesLookups) RequestQuestionPictures(ctx context.Context, id string, version int, by domain.MemberID, byName, key string) (bool, *store.Question, error) {
	return q.QuestionService.(PicturesRequester).RequestQuestionPictures(ctx, id, version, by, byName, key)
}

// A request for new pictures whose session is deleted, or whose workspace
// the caller loses, while it is under way reads as one for a missing
// question, byte for byte, and records nothing.
func TestPicturesRequestForAQuestionGoneMidCallReadsAsUnknown(t *testing.T) {
	for _, c := range []struct {
		name   string
		before bool
		lose   func(w *picturesAuditWorld, r *domain.Run) error
	}{
		{"deleted before the handler reads it", true, func(w *picturesAuditWorld, r *domain.Run) error { return w.e.db.DeleteRun(context.Background(), r.ID) }},
		{"deleted after the handler reads it", false, func(w *picturesAuditWorld, r *domain.Run) error { return w.e.db.DeleteRun(context.Background(), r.ID) }},
		{"access revoked after the handler reads it", false, func(w *picturesAuditWorld, _ *domain.Run) error {
			return w.e.db.RevokeWorkspaceGrant(context.Background(), w.wsA.ID, w.uma.ID, "")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newPicturesAuditWorld(t)
			svc := questionService(t, w.e)
			r := w.run(t, w.wsA, w.uma.ID)
			id := askPictures(t, w.e, svc, r, "k1", false)
			caller := w.e.srv.Local(w.uma.ID)
			_, missing := requestPictures(t, caller, "q-missing", 2, "m1")
			if missing == nil {
				t.Fatal("a missing question was not refused")
			}

			hook := &picturesLookups{QuestionService: w.e.srv.cfg.Services.Questions, n: 2}
			lose := func() {
				if err := c.lose(w, r); err != nil {
					t.Fatal(err)
				}
			}
			if c.before {
				hook.before = lose
			} else {
				hook.after = lose
			}
			w.e.srv.cfg.Services.Questions = hook
			_, perr := requestPictures(t, caller, id, 2, "m1")
			want := *missing
			want.Message = strings.ReplaceAll(missing.Message, "q-missing", id)
			if hook.calls < 2 || perr == nil || perr.Code != want.Code || perr.Message != want.Message || string(perr.Data) != string(want.Data) {
				t.Fatalf("request after %d lookups = %v, want %v", hook.calls, perr, &want)
			}
			if got, err := w.e.db.QuestionByID(t.Context(), id); err == nil && got.PicturesRequested != nil {
				t.Fatalf("question = %+v, want no request recorded", got)
			}
		})
	}
}
