package teamlimit

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type protectionFixture struct {
	run       domain.Run
	questions []*store.Question
	err       error
}

func (f *protectionFixture) GetRun(context.Context, domain.RunID) (*domain.Run, error) {
	return &f.run, nil
}
func (f *protectionFixture) RunQuestions(context.Context, []domain.RunID, time.Time) ([]*store.Question, error) {
	return f.questions, f.err
}

func TestControllerProtectionIsReadAgain(t *testing.T) {
	f := &protectionFixture{run: domain.Run{ID: "session", Machine: "worker", VMGeneration: 1}}
	check := func(want, pending bool) {
		t.Helper()
		keep, err := KeepPaused(context.Background(), f, "session", "worker", 1)
		if keep != want || errors.Is(err, ErrPending) != pending {
			t.Fatalf("keep %v, error %v", keep, err)
		}
	}
	check(false, false)
	f.questions = []*store.Question{{RunID: "session", State: protocol.QuestionOpen}}
	check(true, false)
	f.questions = nil
	f.run.HeldForOwnerAt = &t0
	check(true, false)
	f.run.HeldForOwnerAt = nil
	f.run.UnansweredQuestions = 1
	check(true, false)
	f.run.UnansweredQuestions = 0
	check(false, false)
	f.err = errors.New("unavailable")
	check(true, true)
	f.err = nil
	f.run.VMGeneration++
	check(true, true)
}
