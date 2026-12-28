package assistant

import (
	"context"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// UndoMemoryWrite is a memory chip's Undo, by the member from a signed-in
// device: the entry must still be at the version the chip showed, written
// at most 24 hours ago. A created entry is retired; any other change
// restores the version before it whole. Nothing is purged.
func (s *Service) UndoMemoryWrite(ctx context.Context, member domain.MemberID, id string, version int, device domain.DeviceID) (protocol.AssistantMemoryEntry, error) {
	if !s.cfg.Memory || s.cfg.MemoryStore == nil {
		return protocol.AssistantMemoryEntry{}, refuseSwitchOff(protocol.MethodAssistantMemoryUndo)
	}
	if device == "" {
		return protocol.AssistantMemoryEntry{}, &protocol.Error{Code: protocol.CodeDenied, Message: memstore.ErrNoDevice.Error()}
	}
	ms := s.cfg.MemoryStore
	cur, err := ms.GetMemoryEntry(ctx, member, id, memstore.AudiencePage)
	var missing *memstore.NotFoundError
	if errors.As(err, &missing) {
		return protocol.AssistantMemoryEntry{}, &protocol.Error{Code: protocol.CodeNotFound, Message: missing.Error()}
	}
	if err != nil {
		return protocol.AssistantMemoryEntry{}, err
	}
	if cur.Version != version || time.Since(cur.UpdatedAt) > undoWindow {
		return protocol.AssistantMemoryEntry{}, refuseUndo(cur.Path())
	}
	e, err := ms.UndoMemoryWrite(ctx, member, id, version, string(device))
	var stale *memstore.StaleError
	if errors.As(err, &stale) {
		return protocol.AssistantMemoryEntry{}, refuseUndo(cur.Path())
	}
	if errors.As(err, &missing) {
		return protocol.AssistantMemoryEntry{}, &protocol.Error{Code: protocol.CodeNotFound, Message: missing.Error()}
	}
	if err != nil {
		return protocol.AssistantMemoryEntry{}, err
	}
	return protocol.AssistantMemoryEntryFrom(e), nil
}
