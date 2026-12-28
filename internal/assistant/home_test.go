package assistant

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// fakeHost records what was discarded and removed, and runs no adapter.
type fakeHost struct {
	discarded, removed []domain.MemberID
	disk               *protocol.AssistantDisk
	// measure, when set, answers MeasureAssistantDisk.
	measure func(domain.MemberID) error
}

func (h *fakeHost) AssistantDisk(domain.MemberID) *protocol.AssistantDisk { return h.disk }

func (h *fakeHost) MeasureAssistantDisk(member domain.MemberID) error {
	if h.measure == nil {
		return nil
	}
	return h.measure(member)
}

func (*fakeHost) AssistantAdapter(string) (scheduler.AssistantLaunch, error) {
	return scheduler.AssistantLaunch{}, errors.New("fakeHost: no adapter")
}

func (*fakeHost) StartAssistantExec(context.Context, domain.MemberID, string, string, runtime.ExecSpec, func()) (runtime.ManagedExec, error) {
	return nil, errors.New("fakeHost: no adapter")
}

func (*fakeHost) StopAssistantExec(context.Context, runtime.ExecIdentity) error { return nil }

func (h *fakeHost) DiscardAssistantState(_ context.Context, member domain.MemberID) error {
	h.discarded = append(h.discarded, member)
	return nil
}

func (*fakeHost) RecordAssistantTitle(domain.MemberID, string, string) error { return nil }

func (h *fakeHost) RemoveAssistant(_ context.Context, member domain.MemberID) error {
	h.removed = append(h.removed, member)
	return nil
}

func (*fakeHost) PrepareAssistantContainer(context.Context, domain.MemberID) error { return nil }
func (*fakeHost) ReleaseReadyAssistantContainers(context.Context) error            { return nil }
func (*fakeHost) StopAssistantContainers(context.Context, domain.MemberID) error {
	return nil
}

func (*fakeHost) AssistantLoginFound(domain.MemberID, string) (bool, error) { return false, nil }
func (*fakeHost) AssistantSignInRecorded(domain.MemberID) (bool, error)     { return false, nil }

func (*fakeHost) AssistantAccount(context.Context, domain.MemberID, string) (protocol.AssistantAccount, error) {
	return protocol.AssistantAccount{}, nil
}

// TestSignInWaitsOutRemoval refuses a sign-in for a member whose removal
// has begun, and runs it otherwise.
func TestSignInWaitsOutRemoval(t *testing.T) {
	s := New(Config{Dir: t.TempDir(), Host: &fakeHost{}, Store: newMemStore()})
	started := 0
	start := func(context.Context) error {
		started++
		return nil
	}
	if err := s.SignIn(t.Context(), "m1", start); err != nil || started != 1 {
		t.Fatalf("SignIn = %v, started %d", err, started)
	}
	if err := s.Fence(t.Context(), "m1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SignIn(t.Context(), "m1", start); !errors.Is(err, ErrRemoving) || started != 1 {
		t.Fatalf("SignIn during removal = %v, started %d; want ErrRemoving", err, started)
	}
}

func (*fakeHost) AssistantContainerRemoved(context.Context, runtime.ID) (bool, error) {
	return false, nil
}
