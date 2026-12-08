package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// FileReader is the SSH server's files seam. The engine resolves identifiers
// to server-owned repository and checkout paths; those paths never enter
// protocol results. Write authorization remains in this package because the
// authenticated actor is not part of the repository engine.
type FileReader interface {
	FilesTree(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, ref, dir string) ([]gitengine.TreeEntry, error)
	FilesRead(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, ref, path string, maxBytes int) (gitengine.FileRead, error)
	FilesWrite(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, ref, path string, content []byte, revision string, author domain.GitIdentity, signingKey []byte) (gitengine.FileRead, error)
	FilesRename(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, from, to string) error
	FilesRemove(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, path string) error
	FileDiff(ctx context.Context, run domain.RunID, path string) (gitengine.Patch, error)
}

func init() {
	registerGuarded(protocol.MethodFilesTree, permissions.View, filesTarget, (*Server).filesTree)
	registerGuarded(protocol.MethodFilesRead, permissions.View, filesTarget, (*Server).filesRead)
	registerGuarded(protocol.MethodFilesDownload, permissions.View, filesTarget, (*Server).filesDownload)
	registerGuarded(protocol.MethodFilesDiff, permissions.View, runTarget, (*Server).filesDiff)
	registerMethod(protocol.MethodFilesWrite, (*Server).filesWrite)
	registerMethod(protocol.MethodFilesUpload, (*Server).filesUpload)
	registerMethod(protocol.MethodFilesRename, (*Server).filesRename)
	registerMethod(protocol.MethodFilesRemove, (*Server).filesRemove)
}

// filesTarget chooses the run permission target when a request names a run,
// and otherwise verifies the workspace in the request.
func filesTarget(s *Server, ctx context.Context, params json.RawMessage) (permissions.Target, *protocol.Error) {
	var p struct {
		RunID string `json:"run_id"`
	}
	if len(params) != 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return permissions.Target{}, invalidParams("invalid params: " + err.Error())
		}
	}
	if p.RunID != "" {
		return runTarget(s, ctx, params)
	}
	return workspaceTarget(s, ctx, params)
}

func (s *Server) filesTree(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.FilesTreeParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" {
		return nil, invalidParams("workspace_id is required")
	}
	if err := gitengine.ValidatePath(p.Path); err != nil {
		return nil, invalidParams(err.Error())
	}
	reader := s.cfg.Services.Files
	if reader == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "files.tree: file browsing is not enabled"}
	}
	run, workspace, perr := s.resolveRepo(ctx, member, p.RunID, p.WorkspaceID, p.Repo)
	if perr != nil {
		return nil, perr
	}
	ref := ""
	if run == "" {
		ws, err := s.cfg.Store.GetWorkspace(ctx, workspace)
		if err != nil {
			return nil, rpcError(err)
		}
		ref = ws.BaseBranch
	}
	entries, err := reader.FilesTree(ctx, workspace, run, ref, p.Path)
	if err != nil {
		return nil, filesReadError(protocol.MethodFilesTree, p.RunID, err)
	}
	out := protocol.FilesTreeResult{Entries: make([]protocol.FilesTreeEntry, 0, len(entries))}
	for _, entry := range entries {
		out.Entries = append(out.Entries, protocol.FilesTreeEntry{
			Name: entry.Name,
			Kind: entry.Kind,
			Size: entry.Size,
		})
	}
	return out, nil
}
func (s *Server) filesRead(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.FilesReadParams](params)
	if perr != nil {
		return nil, perr
	}
	result, workspace, perr := s.readRepoFile(ctx, member, protocol.MethodFilesRead, p)
	if perr != nil {
		return nil, perr
	}
	result.Writable = result.Writable && s.filesWritable(ctx, member, workspace, domain.RunID(p.RunID))
	return protocol.FilesReadResult{
		Content:   string(result.Content),
		Truncated: result.Truncated,
		Binary:    result.Binary,
		Size:      result.Size,
		Revision:  result.Revision,
		Writable:  result.Writable,
	}, nil
}

func (s *Server) filesDownload(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.FilesReadParams](params)
	if perr != nil {
		return nil, perr
	}
	result, _, perr := s.readRepoFile(ctx, member, protocol.MethodFilesDownload, p)
	if perr != nil {
		return nil, perr
	}
	if result.Truncated {
		return nil, invalidParams(fmt.Sprintf("%s: %s is %d bytes, over the 64 MiB limit", protocol.MethodFilesDownload, p.Path, result.Size))
	}
	return protocol.FilesDownloadResult{Content: result.Content, Size: result.Size}, nil
}

func (s *Server) readRepoFile(ctx context.Context, member domain.MemberID, method string, p protocol.FilesReadParams) (gitengine.FileRead, domain.WorkspaceID, *protocol.Error) {
	if p.WorkspaceID == "" {
		return gitengine.FileRead{}, "", invalidParams("workspace_id is required")
	}
	if err := gitengine.ValidatePath(p.Path); err != nil {
		return gitengine.FileRead{}, "", invalidParams(err.Error())
	}
	if p.Path == "" {
		return gitengine.FileRead{}, "", invalidParams("file path is required")
	}
	reader := s.cfg.Services.Files
	if reader == nil {
		return gitengine.FileRead{}, "", &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": file browsing is not enabled"}
	}
	run, workspace, perr := s.resolveRepo(ctx, member, p.RunID, p.WorkspaceID, p.Repo)
	if perr != nil {
		return gitengine.FileRead{}, "", perr
	}
	ref := ""
	if run == "" {
		ws, err := s.cfg.Store.GetWorkspace(ctx, workspace)
		if err != nil {
			return gitengine.FileRead{}, "", rpcError(err)
		}
		ref = ws.BaseBranch
	}
	result, err := reader.FilesRead(ctx, workspace, run, ref, p.Path, gitengine.MaxFileBytes)
	if err != nil {
		return gitengine.FileRead{}, "", filesReadError(method, p.RunID, err)
	}
	return result, workspace, nil
}

func (s *Server) filesWritable(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, run domain.RunID) bool {
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return false
	}
	if run != "" {
		target, err := resolveRunTarget(ctx, s.cfg.Store, run)
		if err != nil {
			return false
		}
		return permissions.Check(permissions.Steer, actor, target) == nil
	}
	return permissions.Check(permissions.Push, actor, permissions.Target{Workspace: workspace}) == nil
}

func (s *Server) filesWrite(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.FilesWriteParams](params)
	if perr != nil {
		return nil, perr
	}
	if strings.IndexByte(p.Content, 0) >= 0 {
		return nil, invalidParams("content must be text without NUL bytes; upload other files with files.upload")
	}
	result, perr := s.writeRepoFile(ctx, member, protocol.MethodFilesWrite, p, []byte(p.Content), false)
	if perr != nil {
		return nil, perr
	}
	return protocol.FilesReadResult{
		Content:   string(result.Content),
		Truncated: result.Truncated,
		Binary:    result.Binary,
		Size:      result.Size,
		Revision:  result.Revision,
		Writable:  true,
	}, nil
}

func (s *Server) filesUpload(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.FilesUploadParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	write := protocol.FilesWriteParams{Repo: p.Repo, WorkspaceID: p.WorkspaceID, RunID: p.RunID, Path: p.Path}
	if _, perr = s.writeRepoFile(ctx, member, protocol.MethodFilesUpload, write, p.Content, p.Overwrite); perr != nil {
		return nil, perr
	}
	return struct{}{}, nil
}

func (s *Server) filesRename(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.FilesRenameParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	perr = s.changeFiles(ctx, member, protocol.MethodFilesRename, p.Repo, p.WorkspaceID, p.RunID, []string{p.From, p.To}, func(c fileChange) *protocol.Error {
		if err := c.files.FilesRename(ctx, c.workspace, c.checkout, p.From, p.To); err != nil {
			return filesWriteError(protocol.MethodFilesRename, p.RunID, err)
		}
		return nil
	})
	if perr != nil {
		return nil, perr
	}
	return struct{}{}, nil
}

func (s *Server) filesRemove(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.FilesRemoveParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	perr = s.changeFiles(ctx, member, protocol.MethodFilesRemove, p.Repo, p.WorkspaceID, p.RunID, []string{p.Path}, func(c fileChange) *protocol.Error {
		if err := c.files.FilesRemove(ctx, c.workspace, c.checkout, p.Path); err != nil {
			return filesWriteError(protocol.MethodFilesRemove, p.RunID, err)
		}
		return nil
	})
	if perr != nil {
		return nil, perr
	}
	return struct{}{}, nil
}

// writeRepoFile writes content to p.Path. With overwrite, an existing file
// is replaced at the revision it has.
func (s *Server) writeRepoFile(ctx context.Context, member domain.MemberID, method string, p protocol.FilesWriteParams, content []byte, overwrite bool) (gitengine.FileRead, *protocol.Error) {
	var result gitengine.FileRead
	perr := s.changeFiles(ctx, member, method, p.Repo, p.WorkspaceID, p.RunID, []string{p.Path}, func(c fileChange) *protocol.Error {
		m, err := s.cfg.Store.GetMember(ctx, member)
		if err != nil {
			return rpcError(err)
		}
		var signingKey []byte
		if s.cfg.Signing != nil {
			if signingKey, err = s.cfg.Signing.Key(member); err != nil {
				return rpcError(err)
			}
		}
		if overwrite {
			current, readErr := c.files.FilesRead(ctx, c.workspace, c.checkout, c.ref, p.Path, gitengine.MaxFileBytes)
			switch {
			case readErr == nil && current.Truncated:
				return invalidParams(fmt.Sprintf("%s: %s is over the 64 MiB limit and cannot be replaced", method, p.Path))
			case readErr == nil:
				p.Revision = fmt.Sprintf("%x", sha256.Sum256(current.Content))
			case !errors.Is(readErr, fs.ErrNotExist):
				return filesWriteError(method, p.RunID, readErr)
			}
		}
		if result, err = c.files.FilesWrite(ctx, c.workspace, c.checkout, c.ref, p.Path, content, p.Revision, m.GitIdentity(), signingKey); err != nil {
			return filesWriteError(method, p.RunID, err)
		}
		return nil
	})
	return result, perr
}

// fileChange is what changeFiles authorized: the workspace base, at ref, or
// the checkout of a session's repository.
type fileChange struct {
	files     FileReader
	checkout  domain.RunID
	workspace domain.WorkspaceID
	ref       string
}

// changeFiles authorizes a change to paths in the workspace base, or with
// runID in that session's checkout, and makes it under the workspace lock,
// with a session whose checkout is in a VM held awake.
func (s *Server) changeFiles(ctx context.Context, member domain.MemberID, method, repo, workspaceID, runID string, paths []string, change func(fileChange) *protocol.Error) *protocol.Error {
	if workspaceID == "" {
		return invalidParams("workspace_id is required")
	}
	for _, name := range paths {
		if err := gitengine.ValidatePath(name); err != nil {
			return invalidParams(err.Error())
		}
		if name == "" {
			return invalidParams("file path is required")
		}
	}
	files := s.cfg.Services.Files
	if files == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": file editing is not enabled"}
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return rpcError(err)
	}
	checkout, workspace, perr := s.resolveRepo(ctx, member, runID, workspaceID, repo)
	if perr != nil {
		return perr
	}
	lock := s.workspaceLock(workspace)
	lock.RLock()
	defer lock.RUnlock()
	c := fileChange{files: files, checkout: checkout, workspace: workspace}
	var target permissions.Target
	cap := permissions.Push
	if runID != "" {
		cap = permissions.Steer
		target, err = resolveRunTarget(ctx, s.cfg.Store, domain.RunID(runID))
		if err != nil {
			return rpcError(err)
		}
	} else {
		ws, workspaceErr := s.cfg.Store.GetWorkspace(ctx, workspace)
		if workspaceErr != nil {
			return rpcError(workspaceErr)
		}
		c.ref = ws.BaseBranch
		target = permissions.Target{Workspace: workspace}
	}
	if err = permissions.Check(cap, actor, target); err != nil {
		return checkError(method, err)
	}
	// A checkout in a VM is written by the VM, which a sleeping session
	// has to run again for it.
	if vm, ok := files.(interface{ IsVMCheckout(domain.RunID) bool }); ok && runID != "" && s.cfg.Runs != nil && vm.IsVMCheckout(checkout) {
		release, holdErr := s.cfg.Runs.HoldRunAwake(ctx, domain.RunID(runID))
		if holdErr != nil {
			return rpcError(holdErr)
		}
		defer release()
	}
	return change(c)
}

func (s *Server) filesDiff(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.FilesDiffParams](params)
	if perr != nil {
		return nil, perr
	}
	if err := gitengine.ValidatePath(p.Path); err != nil {
		return nil, invalidParams(err.Error())
	}
	if p.Path == "" {
		return nil, invalidParams("file path is required")
	}
	reader := s.cfg.Services.Files
	if reader == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "files.diff: file browsing is not enabled"}
	}
	checkout, _, perr := s.resolveRepo(ctx, member, p.RunID, "", p.Repo)
	if perr != nil {
		return nil, perr
	}
	patch, err := reader.FileDiff(ctx, checkout, p.Path)
	if err != nil {
		return nil, filesReadError(protocol.MethodFilesDiff, p.RunID, err)
	}
	return protocol.FilesDiffResult{Patch: patch.Text, Truncated: patch.Truncated}, nil
}

func filesReadError(method, run string, err error) *protocol.Error {
	switch {
	case errors.Is(err, gitengine.ErrInvalidPath):
		return invalidParams(err.Error())
	case errors.Is(err, gitengine.ErrWorkspaceMismatch):
		return invalidParams("workspace_id does not own run_id")
	case errors.Is(err, gitengine.ErrRevisionConflict):
		return &protocol.Error{Code: protocol.CodeConflict, Message: method + ": file changed; reload before saving"}
	case errors.Is(err, gitengine.ErrSnapshotStorageLimit):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": current diff input exceeds 128 MiB or available disk headroom"}
	}
	if run != "" {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": this session's checkout was removed; pull the branch to see its files"}
	}
	if method == protocol.MethodFilesTree {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": workspace has no repository yet"}
	}
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": file could not be read"}
}

func filesWriteError(method, run string, err error) *protocol.Error {
	switch {
	case errors.Is(err, gitengine.ErrInvalidPath):
		return invalidParams(err.Error())
	case errors.Is(err, gitengine.ErrWorkspaceMismatch):
		return invalidParams("workspace_id does not own run_id")
	case errors.Is(err, gitengine.ErrRevisionConflict):
		return &protocol.Error{Code: protocol.CodeConflict, Message: method + ": file changed; reload before saving"}
	case errors.Is(err, gitengine.ErrMirroredBase):
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": this workspace base is mirrored from upstream; edit it there, not in Cloudfield"}
	case errors.Is(err, gitengine.ErrPathNotFound):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: method + ": the file or folder does not exist"}
	case errors.Is(err, gitengine.ErrPathExists):
		return &protocol.Error{Code: protocol.CodeConflict, Message: method + ": the destination already exists"}
	case errors.Is(err, guest.ErrGuestPathsOutdated):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": " + guest.ErrGuestPathsOutdated.Error()}
	}
	if run == "" {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": workspace repository is unavailable"}
	}
	removed := errors.Is(err, gitengine.ErrCheckoutNotFound) || errors.Is(err, gitengine.ErrRunMetadataNotFound)
	if !removed && (method == protocol.MethodFilesRename || method == protocol.MethodFilesRemove) {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": " + err.Error()}
	}
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": this session's checkout was removed; pull the branch to edit its files"}
}
