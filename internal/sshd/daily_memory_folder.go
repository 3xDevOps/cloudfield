package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	memoryFolderMethod(protocol.MethodMemoryExportFolder, memoryExportFolder)
	memoryFolderMethod(protocol.MethodMemoryPush, memoryPush)
}

// memoryFolderMethod is a memory method that exists only while the
// server's assistant-actions option is on.
func memoryFolderMethod[P any](name string, call func(context.Context, memoryCall, P) (any, error)) {
	h := memoryHandler(name, call)
	registerGuarded(name, permissions.View, nil, func(s *Server, ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
		if !s.cfg.AssistantActions {
			return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + name}
		}
		return h(s, ctx, member, raw)
	})
}

func memoryExportFolder(ctx context.Context, c memoryCall, p protocol.MemoryExportParams) (any, error) {
	entries, err := c.s.cfg.Store.MemoryExportEntries(ctx, c.member, p.Private)
	if err != nil {
		return nil, err
	}
	out := protocol.MemoryExportResult{Files: []protocol.MemoryFile{}, Private: p.Private, At: time.Now().UTC().Format(time.RFC3339)}
	for _, f := range memstore.Export(entries) {
		out.Files = append(out.Files, protocol.MemoryFile{Path: f.Path, Content: f.Content})
	}
	return out, nil
}

func memoryPush(ctx context.Context, c memoryCall, p protocol.MemoryPushParams) (any, error) {
	const method = protocol.MethodMemoryPush
	if err := sameMember(c.member, p.ExpectedMemberID); err != nil {
		return nil, err
	}
	size := 0
	files := make([]memstore.File, 0, len(p.Files))
	for _, f := range p.Files {
		size += len(f.Path) + len(f.Content)
		files = append(files, memstore.File{Path: f.Path, Content: f.Content})
	}
	if len(p.Files) > protocol.MemoryPushMaxFiles || size > protocol.MemoryPushMaxBytes {
		return nil, invalidMemoryParams(method + ": a push takes at most 1,050 files and 4 MiB")
	}
	plan, err := c.s.cfg.Store.PushMemoryFolder(ctx, c.member, files, memstore.Push{DryRun: p.DryRun, Plan: p.Plan, Device: c.device})
	if errors.Is(err, memstore.ErrStalePlan) {
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: method + ": " + err.Error()}
	}
	if err != nil {
		return nil, err
	}
	out := protocol.MemoryPushResult{Items: make([]protocol.MemoryPushItem, 0, len(plan.Items)), Plan: plan.Hash, Written: plan.Written}
	for _, it := range plan.Items {
		out.Items = append(out.Items, protocol.MemoryPushItem{Path: it.Path, Outcome: it.Outcome, ID: it.ID, From: it.From, Patch: it.Patch, Reason: it.Reason})
	}
	return out, nil
}
