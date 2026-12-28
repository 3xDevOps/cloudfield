package coord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// ErrPicturesNotYet refuses a request for new pictures while the server
// takes no picture questions, so the session could not replace them.
var ErrPicturesNotYet = errors.New("asking for new pictures is not available yet")

// RequestQuestionPictures asks the session that asked question id for new
// pictures for version, by mail it reads like any other, written with the
// request; the server writes the mail from the question id alone. It
// reports false when another request for that version came first. It
// never answers or closes the question.
func (s *Service) RequestQuestionPictures(ctx context.Context, id string, version int, by domain.MemberID, byName, key string) (bool, *store.Question, error) {
	if !s.cfg.PictureQuestions {
		return false, nil, ErrPicturesNotYet
	}
	q, err := s.Question(ctx, id)
	if err != nil {
		return false, nil, err
	}
	mail := &store.RunMessage{IdempotencyKey: fmt.Sprintf("%s%s:%d:pictures", questionMailPrefix, q.ID, version), CorrelationID: q.ID,
		Body: fmt.Sprintf("Your owner asks for new pictures for your question %s. Take them again and replace that question's pictures; the question stays open. "+
			"Replace them with `cloudfield-internal ask --owner --question-file <path> --replaces %s`, or cloudfield_ask with replaces.", q.ID, q.ID)}
	requested, wrote, after, err := s.cfg.Questions.RequestQuestionPictures(ctx, id,
		store.PicturesRequest{Version: version, At: s.now(), By: by, ByName: byName, Key: key}, mail)
	if err != nil {
		return false, after, err
	}
	if wrote != nil {
		s.wakeInbox(wrote.ToRun)
		if _, perr := s.cfg.Bus.Publish(context.WithoutCancel(ctx), events.Event{WorkspaceID: after.WorkspaceID, RunID: after.RunID,
			Payload: events.RunQuestionPayload{QuestionID: after.ID, State: after.State}}); perr != nil {
			slog.Warn("coord: publish run.question", "question", after.ID, "error", perr)
		}
	}
	return requested, after, nil
}
