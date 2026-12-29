package assistant

import (
	"context"
	"fmt"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// memoryOffNote replaces today's memory-off note while -assistant-memory
// is on: preferences are rules then, and rules still apply.
func memoryOffNote(why string) string {
	return "memory is off for this message: " + why + ". Your member's rules still apply: those in MEMORY.md and any rule change below. Do not use or mention any other memory entry, earlier conversation or past question you read earlier in this conversation, and do not read or write memory."
}

// offNote is the note for a message sent with memory off.
func (s *Service) offNote(why string) string {
	if s.cfg.Memory {
		return memoryOffNote(why)
	}
	return "memory is off for this message: " + why + "; do not use or mention any preference you read earlier in this conversation"
}

// rewriteAfterForget renders the member's files again once preference id
// is forgotten; err is the Forget's own and is returned unchanged.
func (s *Service) rewriteAfterForget(ctx context.Context, member domain.MemberID, id string, err error) error {
	if err != nil {
		return err
	}
	if rerr := s.RewriteMemoryFiles(context.WithoutCancel(ctx), member); rerr != nil {
		return fmt.Errorf("preference %s was forgotten, but rewriting the instruction files failed: %w", id, rerr)
	}
	return nil
}

// memoryOffWhy is memoryOff for a service that may keep no preferences.
func (s *Service) memoryOffWhy(ctx context.Context, id domain.MemberID) (string, error) {
	if s.cfg.Preferences == nil {
		return "", nil
	}
	why, err := s.memoryOff(ctx, id)
	if err != nil {
		return "", fmt.Errorf("assistant: read whether memory is on: %w", err)
	}
	return why, nil
}

// writeInstructions writes the instruction files a new agent session
// loads, with MEMORY.md when one applies, and returns the session's view
// of it.
func (s *Service) writeInstructions(ctx context.Context, id domain.MemberID) (*memoryContext, error) {
	if s.memory == nil {
		return nil, writePlainInstructions(scheduler.AssistantInstructionsDir(s.cfg.Dir, id))
	}
	why, err := s.memoryOffWhy(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.memory.open(ctx, id, why != "", "open")
}

// RewriteMemoryFiles renders the member's MEMORY.md and the instruction
// files again at once. A Forget calls it after its purge commits, so no
// file still holds the forgotten words; its error fails the Forget, and the
// next open renders again.
func (s *Service) RewriteMemoryFiles(ctx context.Context, id domain.MemberID) error {
	if s.memory == nil {
		return nil
	}
	why, err := s.memoryOffWhy(ctx, id)
	if err != nil {
		return err
	}
	return s.memory.rewrite(ctx, id, why != "")
}

// memoryNotes is the per-prompt block of memory changes for live, and a
// restore for a prompt that was not sent.
func (s *Service) memoryNotes(ctx context.Context, id domain.MemberID, live *session) ([]acp.ContentBlock, func(), error) {
	if s.memory == nil || live.memory == nil {
		return nil, func() {}, nil
	}
	why, err := s.memoryOffWhy(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	text, restore, err := s.memory.delta(ctx, live.memory, id, why != "")
	if err != nil || text == "" {
		return nil, restore, err
	}
	block := acp.TextBlock("\n\n" + text)
	block.Text.Annotations = &acp.Annotations{Audience: []acp.Role{acp.RoleAssistant}}
	return []acp.ContentBlock{block}, restore, nil
}
