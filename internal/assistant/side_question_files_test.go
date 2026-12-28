package assistant

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

func TestSideQuestionAtTheFilesLimitSaysItsSize(t *testing.T) {
	h := &questionHost{}
	s, id := questionAssistant(t, h)
	refusal := &scheduler.AssistantFilesError{Text: "scheduler: your Assistant's files take 2.1 GB, over their 2.0 GB limit"}
	h.prepare = func(context.Context, domain.MemberID) (runtime.ExecIdentity, error) {
		return runtime.ExecIdentity{}, refusal
	}
	if got, err := s.AnswerSideQuestion(t.Context(), id, []byte("ask")); got != "" || !errors.Is(err, refusal) {
		t.Fatalf("answer = %q, %v; want the measured refusal %q", got, err, refusal.Text)
	}
}
