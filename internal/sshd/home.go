package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproc"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodHomeTree, permissions.Launch, nil, (*Server).homeTree)
	registerGuarded(protocol.MethodHomeRead, permissions.Launch, nil, (*Server).homeRead)
	registerGuarded(protocol.MethodHomeWrite, permissions.Launch, nil, (*Server).homeWrite)
	registerGuarded(protocol.MethodHomeMkdir, permissions.Launch, nil, (*Server).homeMkdir)
	registerGuarded(protocol.MethodHomeRename, permissions.Launch, nil, (*Server).homeRename)
	registerGuarded(protocol.MethodHomeRemove, permissions.Launch, nil, (*Server).homeRemove)
	registerGuarded(protocol.MethodHomeUpload, permissions.Launch, nil, (*Server).homeUpload)
	registerGuarded(protocol.MethodHomeDownload, permissions.Launch, nil, (*Server).homeDownload)
	registerGuarded(protocol.MethodHomeLocks, permissions.Launch, nil, (*Server).homeLocks)
}

// homeCall decodes one home.* request and runs it against the caller's own
// home; no request field selects another member. Messages carry no method
// prefix: the HTTP client adds the method it called.
func homeCall[P, R any](s *Server, params json.RawMessage, op func(*memberhome.Manager, P) (R, error)) (any, *protocol.Error) {
	p, perr := decodeParams[P](params)
	if perr != nil {
		return nil, perr
	}
	if s.cfg.Homes == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "persistent homes are not enabled"}
	}
	result, err := op(s.cfg.Homes, p)
	if err == nil {
		return result, nil
	}
	var refusal *memberhome.HomeError
	if !errors.As(err, &refusal) {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: configFailureDetail(err)}
	}
	return nil, &protocol.Error{Code: configError(refusal.Err).Code, Message: refusal.Reason}
}

func (s *Server) homeTree(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return homeCall(s, params, func(homes *memberhome.Manager, p protocol.HomePathParams) (protocol.HomeTreeResult, error) {
		entries, err := homes.HomeTree(ctx, member, p.Path)
		out := protocol.HomeTreeResult{Entries: make([]protocol.HomeTreeEntry, 0, len(entries))}
		for _, entry := range entries {
			out.Entries = append(out.Entries, protocol.HomeTreeEntry(entry))
		}
		return out, err
	})
}

func (s *Server) homeRead(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return homeCall(s, params, func(homes *memberhome.Manager, p protocol.HomePathParams) (protocol.ConfigFileReadResult, error) {
		read, err := homes.HomeRead(ctx, member, p.Path)
		return configReadResult(read), err
	})
}

func (s *Server) homeWrite(_ context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return homeCall(s, params, func(homes *memberhome.Manager, p protocol.HomeWriteParams) (protocol.ConfigFileReadResult, error) {
		read, err := homes.HomeWrite(member, p.Path, []byte(p.Content), p.Revision)
		return configReadResult(read), err
	})
}

func (s *Server) homeMkdir(_ context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return homeCall(s, params, func(homes *memberhome.Manager, p protocol.HomePathParams) (struct{}, error) {
		return struct{}{}, homes.HomeMkdir(member, p.Path)
	})
}

func (s *Server) homeRename(_ context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return homeCall(s, params, func(homes *memberhome.Manager, p protocol.HomeRenameParams) (struct{}, error) {
		return struct{}{}, homes.HomeRename(member, p.From, p.To)
	})
}

func (s *Server) homeRemove(_ context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return homeCall(s, params, func(homes *memberhome.Manager, p protocol.HomePathParams) (struct{}, error) {
		return struct{}{}, homes.HomeRemove(member, p.Path)
	})
}

func (s *Server) homeUpload(_ context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return homeCall(s, params, func(homes *memberhome.Manager, p protocol.HomeUploadParams) (struct{}, error) {
		return struct{}{}, homes.HomeUpload(member, p.Path, p.Content, p.Overwrite, 0o644)
	})
}

func (s *Server) homeDownload(_ context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return homeCall(s, params, func(homes *memberhome.Manager, p protocol.HomePathParams) (protocol.HomeDownloadResult, error) {
		content, err := homes.HomeDownload(member, p.Path)
		return protocol.HomeDownloadResult{Content: content, Size: int64(len(content))}, err
	})
}

// beforeHomeLockWait runs as a home.locks call starts waiting for its
// member's lookup lock.
var beforeHomeLockWait = func() {}

// homeLocks answers only once the scheduler has taken up the sessions a
// restart left: until then a session holding the file may be missing. A
// member's lookups run one at a time, each on the file its caller opened.
func (s *Server) homeLocks(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	if s.cfg.Recovered != nil {
		select {
		case <-s.cfg.Recovered:
		default:
			return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "the server is still taking up the sessions it ran before it restarted; ask again in a moment"}
		}
	}
	lookup, _ := s.homeLockLookups.LoadOrStore(member, &ctxlock.Mutex{})
	mu := lookup.(*ctxlock.Mutex)
	beforeHomeLockWait()
	if err := mu.LockContext(ctx); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
	}
	defer mu.Unlock()
	opened, perr := homeCall(s, params, func(homes *memberhome.Manager, p protocol.HomePathParams) (*os.File, error) {
		return homes.HomeLockTarget(member, p.Path)
	})
	if perr != nil {
		return nil, perr
	}
	target := opened.(*os.File)
	defer func() { _ = target.Close() }()
	locks, unknown, err := s.cfg.Runs.HomeLockHolders(ctx, member, target)
	var old *hostproc.OldKernelError
	if errors.As(err, &old) {
		found := "this host runs Linux " + old.Release
		if old.Release == "" {
			found = "this host's kernel release could not be read"
		}
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "home.locks needs a host kernel of Linux 5.14 or newer; " + found}
	}
	if err != nil {
		slog.Warn("sshd: home.locks: read the host's locks", "member", member, "error", err)
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "could not read the host's locks; the server log has the cause"}
	}
	out := protocol.HomeLocksResult{Locks: make([]protocol.HomeLock, 0, len(locks)), Unknown: make([]protocol.HomeLockRange, 0, len(unknown))}
	for _, l := range unknown {
		out.Unknown = append(out.Unknown, lockRange(l))
	}
	holders := map[domain.RunID]*protocol.HomeLock{}
	for _, l := range locks {
		lock := protocol.HomeLock{HomeLockRange: lockRange(l.Lock), Holder: "terminal", State: l.State}
		if l.Run != "" {
			holder, seen := holders[l.Run]
			if !seen {
				holder = s.lockHolder(ctx, member, l.Run)
				holders[l.Run] = holder
			}
			if holder == nil {
				out.Unknown = append(out.Unknown, lock.HomeLockRange)
				continue
			}
			lock.Holder, lock.RunID, lock.Title, lock.MemberName = holder.Holder, holder.RunID, holder.Title, holder.MemberName
			if lock.State == "" || domain.RunStatus(holder.State).Terminal() {
				lock.State = holder.State
			}
		}
		out.Locks = append(out.Locks, lock)
	}
	return out, nil
}

func lockRange(l hostproc.Lock) protocol.HomeLockRange {
	mode := "read"
	if l.Write {
		mode = "write"
	}
	return protocol.HomeLockRange{Kind: l.Kind, Mode: mode, Start: l.Start, End: l.End}
}

// lockHolder names a session by its current owner, whom a handoff changes
// while the session keeps the home it mounts: the caller's own session by
// its title, another member's by that member's name only. State is the
// session's stored status, which the caller uses for a session that ended
// before or during the lookup. It is nil, and the failure logged, when the
// store cannot say. It is nil too for a session unrelated to the caller:
// neither the caller's own, nor mounting the caller's home, nor running on
// the caller's account: such a session could be attributed a lock on the
// caller's file only through a file identity that is not unique, which
// HomeLockTarget refuses on Btrfs and overlayfs.
func (s *Server) lockHolder(ctx context.Context, member domain.MemberID, id domain.RunID) *protocol.HomeLock {
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		slog.Warn("sshd: home.locks: read a holding session", "run", id, "error", err)
		return nil
	}
	if run.MemberID != member && run.HomeMember() != member && run.AccountMember() != member {
		return nil
	}
	holder := &protocol.HomeLock{Holder: "session", RunID: string(id), State: string(run.Status)}
	if run.MemberID == member {
		holder.Title = run.Title
		return holder
	}
	owner, err := s.cfg.Store.GetMember(ctx, run.MemberID)
	if err != nil {
		slog.Warn("sshd: home.locks: read a holding session's owner", "run", id, "member", run.MemberID, "error", err)
		return nil
	}
	holder.MemberName = owner.DisplayName
	return holder
}
