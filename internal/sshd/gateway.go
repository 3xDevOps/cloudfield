package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunPatch, permissions.View, runTarget, (*Server).runPatch)
	registerMethod(protocol.MethodServerDisk, (*Server).serverDisk)
}

// RunPatcher renders a run checkout's diff: against its effective base
// commit, from a diff-snapshot tree to the current state, or between two
// diff-snapshot trees. The git engine implements it.
type RunPatcher interface {
	RunPatch(ctx context.Context, run domain.RunID, req gitengine.PatchRequest) (gitengine.Patch, error)
}

// DiskReader reads the data directory's disk usage. It must not make the
// caller wait on a walk of the data directory.
type DiskReader interface {
	Usage(ctx context.Context) (disk.Usage, error)
}

func (s *Server) runPatch(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	patcher := s.cfg.Services.Patch
	if patcher == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.patch: diff rendering is not enabled"}
	}
	req, perr := decodeParams[protocol.RunPatchParams](params)
	if perr != nil {
		return nil, perr
	}
	if req.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	id := domain.RunID(req.RunID)
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	checkout, _, perr := s.readRepo(ctx, member, req.RunID, "", req.Repo)
	if perr != nil {
		return nil, perr
	}
	p, err := patcher.RunPatch(ctx, checkout, gitengine.PatchRequest{
		From:     req.From,
		To:       req.To,
		MaxBytes: gitengine.MaxPatchBytes,
	})
	switch {
	case errors.Is(err, gitengine.ErrInvalidObjectID):
		return nil, invalidParams("run.patch: from, or from and to, must be tree ids taken from a run.diff event (full lowercase hex, naming a tree and not a commit); to alone is not allowed")
	case errors.Is(err, gitengine.ErrSnapshotTreeMissing):
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.patch: retained snapshot history has expired or is unavailable"}
	case errors.Is(err, gitengine.ErrSnapshotStorageLimit):
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.patch: current diff input exceeds 128 MiB or available disk headroom"}
	case errors.Is(err, gitengine.ErrCheckoutNotFound), errors.Is(err, gitengine.ErrRunMetadataNotFound):
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.patch: this session has no checkout to diff"}
	case errors.Is(err, context.DeadlineExceeded):
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.patch: rendering the diff took longer than 30s: " + err.Error()}
	case err != nil:
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.patch: " + err.Error()}
	}
	result := protocol.RunPatchResult{
		RunID:     string(id),
		Repo:      req.Repo,
		Base:      p.Base,
		Patch:     p.Text,
		Truncated: p.Truncated,
		Recorded:  p.Recorded,
		ForkTree:  p.ForkTree,
	}
	if req.To == "" {
		repo := domain.WorkspaceID(req.Repo)
		if repo == run.WorkspaceID {
			repo = ""
		}
		var leftOut json.RawMessage
		if leftOut, err = s.cfg.Store.LeftOut(ctx, run.WorkspaceID, id, repo); err == nil && leftOut != nil {
			err = json.Unmarshal(leftOut, &result.LeftOut)
		}
		if err != nil {
			return nil, rpcError(fmt.Errorf("run.patch: read what the latest snapshot left out: %w", err))
		}
	}
	return result, nil
}

func (s *Server) serverDisk(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	reader := s.cfg.Services.Disk
	if reader == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "server.disk: the server was not told where the data directory is"}
	}
	usage, err := reader.Usage(ctx)
	if errors.Is(err, disk.ErrMeasuring) {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "server.disk: " + err.Error()}
	}
	if err != nil {
		// The wrapped error names the data-directory path, so it is not
		// echoed to the client.
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "server.disk: the data directory's filesystem could not be read"}
	}
	result := protocol.ServerDiskResult{
		UsedBytes:       usage.UsedBytes,
		TotalBytes:      usage.TotalBytes,
		FreeBytes:       usage.FreeBytes,
		WorktreeBytes:   usage.WorktreeBytes,
		TranscriptBytes: usage.TranscriptBytes,
		DatabaseBytes:   usage.DatabaseBytes,
		RepoBytes:       usage.RepoBytes,
		HomeBytes:       usage.HomeBytes,
		CacheBytes:      usage.CacheBytes,
		EvidenceBytes:   usage.EvidenceBytes,
		ScratchBytes:    usage.ScratchBytes,
		OtherBytes:      usage.OtherBytes,
		SnapshotBytes:   usage.SnapshotBytes,
		VMBytes:         usage.VMBytes,
		VMStateBytes:    usage.VMStateBytes,
		Warnings:        usage.Warnings,
		Docker:          (*protocol.ServerDockerDisk)(usage.Docker),
		ContainersError: usage.ContainersError,
	}
	if usage.ContainersAt != nil {
		result.ContainersMeasuredAt = usage.ContainersAt.UTC().Format(time.RFC3339Nano)
	}
	admin := s.superAdmin(ctx, member)
	for _, c := range usage.Containers {
		if admin || c.MemberID == string(member) {
			result.Containers = append(result.Containers, protocol.ServerDiskContainer{OwnerKind: c.OwnerKind, OwnerID: c.OwnerID, Bytes: c.Bytes})
		}
	}
	for _, r := range usage.Sessions {
		if admin || r.MemberID == string(member) {
			result.Sessions = append(result.Sessions, protocol.ServerDiskSession{RunID: r.RunID, Bytes: r.Bytes, LimitBytes: r.LimitBytes, Kept: r.Kept})
		}
	}
	if admin {
		result.Truncated = usage.Truncated || len(usage.Entries) > 50
		for _, entry := range usage.Entries[:min(len(usage.Entries), 50)] {
			wire := protocol.ServerDiskEntry{
				Kind: entry.Kind, OwnerKind: entry.OwnerKind, OwnerID: entry.OwnerID, Pool: entry.Pool,
				Bytes: entry.Bytes, Reason: entry.Reason, Error: entry.Error,
			}
			if entry.RetainedUntil != nil {
				wire.RetainedUntil = entry.RetainedUntil.UTC().Format(time.RFC3339Nano)
			}
			result.Entries = append(result.Entries, wire)
		}
	}
	return result, nil
}
