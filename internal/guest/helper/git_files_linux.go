package helper

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/mutagen-io/mutagen/pkg/encoding"
	"github.com/mutagen-io/mutagen/pkg/logging"
	"github.com/mutagen-io/mutagen/pkg/synchronization"
	"github.com/mutagen-io/mutagen/pkg/synchronization/endpoint/remote"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

// target is where the session sees key's checkout, which its owner can
// reach.
func (s *gitService) target(key string) string {
	if t, ok := s.targets[key]; ok {
		return t
	}
	return filepath.Join(s.dir, key)
}

// ownerGit runs git in dir as the user who owns dir, so every file it
// writes stays the session's. That user could run git there anyway; hooks
// and fsmonitor are still turned off, as everywhere the server runs git.
func ownerGit(ctx context.Context, dir string, stdin io.Reader, args ...string) error {
	_, err := ownerGitOutput(ctx, dir, stdin, args...)
	return err
}

// gitEndGrace is how long git has to end once its call did, before it is
// killed.
const gitEndGrace = 5 * time.Second

// ownerGitOutput is ownerGit that returns what git printed.
func ownerGitOutput(ctx context.Context, dir string, stdin io.Reader, args ...string) (string, error) {
	return ownerGitEnv(ctx, dir, nil, stdin, args...)
}

// ownerGitEnv is ownerGitOutput with env added to git's environment.
func ownerGitEnv(ctx context.Context, dir string, env []string, stdin io.Reader, args ...string) (string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	st := info.Sys().(*syscall.Stat_t)
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Env = append([]string{"PATH=" + defaultPath, "HOME=/", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}, gitengine.ConfigEnv(gitLimits)...)
	cmd.Env = append(cmd.Env, env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: st.Uid, Gid: st.Gid, NoSetGroups: true}}
	cmd.Stdin = stdin
	// Git that is told to end removes the lock files it holds; killed, it
	// leaves them, and the next write of the same ref is refused.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = gitEndGrace
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)+stderr.String()))
	}
	return string(out), nil
}

func (s *gitService) Stage(ctx context.Context, req *guestpb.StageRequest) (*guestpb.StageReply, error) {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return nil, err
	}
	if req.GetPurpose() == guestpb.StageRequest_PURPOSE_EVIDENCE {
		tree, head, err := s.engine.StageCheckout(fromOldServer(ctx), domain.RunID(req.GetKey()), true)
		if err != nil {
			return nil, gitStatus(err)
		}
		return &guestpb.StageReply{Tree: tree, Head: head}, nil
	}
	tree, head, before, err := s.engine.StageCommit(fromOldServer(ctx), domain.RunID(req.GetKey()))
	if err != nil {
		return nil, gitStatus(err)
	}
	return &guestpb.StageReply{Tree: tree, Head: head, Staged: before.Tree, StagedError: before.Problem}, nil
}

// unpackLimit is git's own transfer.unpackLimit.
const unpackLimit = 100

// Install adds the objects of the pack the server streams to the checkout,
// applies the ref updates in one transaction and installs the commit index.
// A mounted checkout Setup has not reached takes the objects alone: those of
// the head its setup moves it to.
func (s *gitService) Install(stream grpc.ClientStreamingServer[guestpb.InstallChunk, guestpb.InstallReply]) error {
	ctx := stream.Context()
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	key := first.GetKey()
	if _, err = s.workspace(key); err != nil {
		if _, mounted := s.targets[key]; !mounted || len(first.GetUpdates()) > 0 || first.GetIndex() != "" {
			return err
		}
	}
	dir := s.target(key)
	// A commit's tree was staged into the service's own store; the
	// checkout takes its objects from there, the commit from the server.
	if tree := first.GetIndex(); tree != "" {
		var haves []string
		for _, u := range first.GetUpdates() {
			if u.GetOld() != "" {
				haves = append(haves, u.GetOld())
			}
		}
		staged, stagedWriter := io.Pipe()
		go func() {
			_ = stagedWriter.CloseWithError(s.engine.PackObjects(ctx, domain.RunID(key), []string{tree}, haves, stagedWriter))
		}()
		err = ownerGit(ctx, dir, staged, "index-pack", "--stdin", "--strict")
		_ = staged.CloseWithError(io.ErrClosedPipe)
		if err != nil {
			return gitStatus(fmt.Errorf("index the staged objects: %w", err))
		}
	}
	pack, writer := io.Pipe()
	go func() {
		data := first.GetData()
		for {
			if len(data) > 0 {
				if _, writeErr := writer.Write(data); writeErr != nil {
					return
				}
			}
			chunk, recvErr := stream.Recv()
			if errors.Is(recvErr, io.EOF) {
				_ = writer.Close()
				return
			}
			if recvErr != nil {
				_ = writer.CloseWithError(recvErr)
				return
			}
			data = chunk.GetData()
		}
	}()
	// The server's pack is trusted, so it is checked but not bounded. git
	// syncs a pack to disk and not a loose object, and the sync is most of
	// what a small pack costs: a spare's switch, which syncs the checkout's
	// whole filesystem once it is done, has one of few objects unpacked, as
	// a git fetch does (transfer.unpackLimit).
	store := []string{"index-pack", "--stdin", "--strict"}
	if header := first.GetData(); first.GetUnsynced() && len(header) >= 12 && binary.BigEndian.Uint32(header[8:12]) < unpackLimit {
		store = []string{"unpack-objects", "-q", "--strict"}
	}
	err = ownerGit(ctx, dir, pack, store...)
	_ = pack.CloseWithError(io.ErrClosedPipe)
	if err != nil {
		return gitStatus(fmt.Errorf("index the server's objects: %w", err))
	}
	if updates := first.GetUpdates(); len(updates) > 0 {
		var tx strings.Builder
		tx.WriteString("start\n")
		for _, u := range updates {
			// A fetch replaces its tracking ref. An empty third field
			// would require it to be absent, and a symref must not redirect it.
			if u.GetOld() == "" && strings.HasPrefix(u.GetRef(), "refs/remotes/children/") {
				fmt.Fprintf(&tx, "option no-deref\nupdate %s %s\n", u.GetRef(), u.GetNew())
				continue
			}
			fmt.Fprintf(&tx, "update %s %s %s\n", u.GetRef(), u.GetNew(), u.GetOld())
		}
		tx.WriteString("prepare\ncommit\n")
		if err := ownerGit(ctx, dir, strings.NewReader(tx.String()), "update-ref", "--stdin", "-m", first.GetReflogMessage()); err != nil {
			return gitStatus(err)
		}
	}
	for _, stash := range first.GetStashes() {
		if err := ownerGit(ctx, dir, nil, "stash", "store", "--quiet", "--message", stash.GetMessage(), stash.GetCommit()); err != nil {
			return gitStatus(fmt.Errorf("store stash %s: %w", stash.GetCommit(), err))
		}
	}
	if tree := first.GetIndex(); tree != "" {
		if err := s.installIndex(ctx, key, dir, tree); err != nil {
			return gitStatus(err)
		}
	}
	return stream.SendAndClose(&guestpb.InstallReply{})
}

// installIndex replaces the checkout's index by the one a commit was staged
// in. It writes beneath the checkout, so a .git the session made a symlink
// cannot send the write elsewhere.
func (s *gitService) installIndex(ctx context.Context, key, dir, tree string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Stat(".git")
	if err != nil {
		return err
	}
	st := info.Sys().(*syscall.Stat_t)
	tmp := ".git/index.cloudfield"
	_ = root.Remove(tmp)
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	err = s.engine.CommitIndex(ctx, domain.RunID(key), tree, f)
	if err == nil {
		err = f.Chown(int(st.Uid), int(st.Gid))
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return root.Rename(tmp, ".git/index")
}

func (s *gitService) Tree(ctx context.Context, req *guestpb.TreeRequest) (*guestpb.TreeReply, error) {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return nil, err
	}
	entries, err := s.engine.ListTree(ctx, filepath.Join(s.dir, req.GetKey()), "", req.GetDir())
	if err != nil {
		return nil, gitStatus(err)
	}
	out := &guestpb.TreeReply{Entries: make([]*guestpb.TreeEntry, len(entries))}
	for i, e := range entries {
		out.Entries[i] = &guestpb.TreeEntry{Name: e.Name, Kind: e.Kind, Size: e.Size}
	}
	return out, nil
}

func (s *gitService) ReadFile(req *guestpb.ReadFileRequest, stream grpc.ServerStreamingServer[guestpb.FileChunk]) error {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return err
	}
	file, info, err := s.engine.OpenCheckoutFile(filepath.Join(s.dir, req.GetKey()), req.GetPath())
	if err != nil {
		return gitStatus(err)
	}
	defer func() { _ = file.Close() }()
	limit := io.LimitReader(file, int64(min(max(req.GetMaxBytes(), 1), guest.MaxFileBytes)))
	buf := make([]byte, guest.ObjectsChunk)
	chunk := &guestpb.FileChunk{Size: info.Size()}
	for {
		n, readErr := io.ReadFull(limit, buf)
		chunk.Data = buf[:n]
		if err := stream.Send(chunk); err != nil {
			return err
		}
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
		chunk = &guestpb.FileChunk{}
	}
}

func (s *gitService) WriteFile(stream grpc.ClientStreamingServer[guestpb.WriteFileChunk, guestpb.WriteFileReply]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	ws, err := s.workspace(first.GetKey())
	if err != nil {
		return err
	}
	content := &chunkReader{data: first.GetData(), next: func() ([]byte, error) {
		chunk, recvErr := stream.Recv()
		return chunk.GetData(), recvErr
	}}
	if _, err = s.engine.WriteCheckoutFile(ws, domain.RunID(first.GetKey()), first.GetPath(), content, first.GetRevision()); err != nil {
		return gitStatus(err)
	}
	return stream.SendAndClose(&guestpb.WriteFileReply{})
}

func (s *gitService) RenamePath(ctx context.Context, req *guestpb.RenamePathRequest) (*guestpb.PathReply, error) {
	ws, err := s.workspace(req.GetKey())
	if err != nil {
		return nil, err
	}
	if err = s.engine.FilesRename(ctx, ws, domain.RunID(req.GetKey()), req.GetFrom(), req.GetTo()); err != nil {
		return nil, gitStatus(err)
	}
	return &guestpb.PathReply{}, nil
}

func (s *gitService) RemovePath(ctx context.Context, req *guestpb.RemovePathRequest) (*guestpb.PathReply, error) {
	ws, err := s.workspace(req.GetKey())
	if err != nil {
		return nil, err
	}
	if err = s.engine.FilesRemove(ctx, ws, domain.RunID(req.GetKey()), req.GetPath()); err != nil {
		return nil, gitStatus(err)
	}
	return &guestpb.PathReply{}, nil
}

// RestoreTree syncs the checkout's filesystem before it answers a write, as
// ApplyTree does.
func (s *gitService) RestoreTree(ctx context.Context, req *guestpb.RestoreTreeRequest) (*guestpb.RestoreTreeReply, error) {
	key := req.GetKey()
	if _, err := s.workspace(key); err != nil {
		return nil, err
	}
	reply := &guestpb.RestoreTreeReply{}
	var err error
	if req.GetPlan() {
		reply.Before, reply.After, err = s.engine.PlanRestore(ctx, domain.RunID(key), req.GetFrom(), req.GetTo())
	} else {
		err = s.engine.RestoreFiles(ctx, domain.RunID(key), req.GetFrom(), req.GetTo())
	}
	if refused := (*gitengine.RestoreRefused)(nil); errors.As(err, &refused) {
		return nil, guest.GitStatus(&guest.GitError{Reason: guest.ReasonRestoreRefused, Message: refused.Reason})
	}
	if err == nil && !req.GetPlan() {
		err = s.syncFS(s.target(key))
	}
	if err != nil {
		return nil, gitStatus(err)
	}
	return reply, nil
}

func (s *gitService) Find(ctx context.Context, req *guestpb.FindRequest) (*guestpb.FindReply, error) {
	ws, err := s.workspace(req.GetKey())
	if err != nil {
		return nil, err
	}
	paths, truncated, err := s.engine.FilesFind(ctx, ws, domain.RunID(req.GetKey()), "")
	if err != nil {
		return nil, gitStatus(err)
	}
	return &guestpb.FindReply{Paths: paths, Truncated: truncated}, nil
}

func (s *gitService) Search(ctx context.Context, req *guestpb.SearchRequest) (*guestpb.SearchReply, error) {
	ws, err := s.workspace(req.GetKey())
	if err != nil {
		return nil, err
	}
	q := gitengine.SearchQuery{Text: req.GetQuery(), Regex: req.GetRegex(), CaseSensitive: req.GetCaseSensitive()}
	matches, truncated, err := s.engine.FilesSearch(ctx, ws, domain.RunID(req.GetKey()), "", q)
	if err != nil {
		return nil, gitStatus(err)
	}
	out := &guestpb.SearchReply{Matches: make([]*guestpb.SearchMatch, len(matches)), Truncated: truncated}
	for i, m := range matches {
		out.Matches[i] = &guestpb.SearchMatch{Path: m.Path, Line: int64(m.Line), Text: m.Text, MatchStart: int64(m.MatchStart), MatchEnd: int64(m.MatchEnd)}
	}
	return out, nil
}

// chunkReader reads the data of a stream's chunks in order.
type chunkReader struct {
	data []byte
	next func() ([]byte, error)
}

func (r *chunkReader) Read(p []byte) (int, error) {
	for len(r.data) == 0 {
		data, err := r.next()
		if err != nil {
			return 0, err
		}
		r.data = data
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func (s *gitService) FileDiff(ctx context.Context, req *guestpb.FileDiffRequest) (*guestpb.PatchReply, error) {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return nil, err
	}
	p, err := s.engine.FileDiff(fromOldServer(ctx), domain.RunID(req.GetKey()), req.GetPath())
	if err != nil {
		return nil, gitStatus(err)
	}
	return &guestpb.PatchReply{Base: p.Base, Text: p.Text, Truncated: p.Truncated, ForkTree: p.ForkTree}, nil
}

// Sync serves a live overlay's endpoint over the stream. The server pinned
// everything the endpoint touches; the endpoint's root is pinned here again,
// to the checkout, so nothing the stream says reaches past it.
func (s *gitService) Sync(stream grpc.BidiStreamingServer[guestpb.SyncChunk, guestpb.SyncChunk]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if _, err := s.workspace(first.GetKey()); err != nil {
		return err
	}
	conn := &syncConn{stream: stream, pending: first.GetData(), root: s.target(first.GetKey())}
	return remote.ServeEndpoint(logging.NewLogger(logging.LevelError, io.Discard), conn)
}

// maxSyncInitBytes bounds the overlay's initialization frame, as the
// server's does.
const maxSyncInitBytes = 64 << 10

// syncConn is a Sync stream as the byte stream an endpoint serves. The
// compression byte passes on its own, since the client waits for the
// endpoint's answer to it; the initialization request after it gets the
// checkout as its root.
type syncConn struct {
	stream  grpc.BidiStreamingServer[guestpb.SyncChunk, guestpb.SyncChunk]
	pending []byte
	root    string
	phase   int
	ahead   bytes.Buffer
}

func (c *syncConn) Read(p []byte) (int, error) {
	switch {
	case c.phase == 0 && len(p) > 0:
		n, err := c.read(p[:1])
		if n == 1 {
			c.phase = 1
		}
		return n, err
	case c.phase == 1:
		if err := c.pin(); err != nil {
			return 0, err
		}
		c.phase = 2
	}
	if c.ahead.Len() > 0 {
		return c.ahead.Read(p)
	}
	return c.read(p)
}

func (c *syncConn) pin() error {
	length, err := binary.ReadUvarint(byteReader{c})
	if err != nil {
		return err
	}
	if length > maxSyncInitBytes {
		return fmt.Errorf("sync initialization of %d bytes", length)
	}
	frame := make([]byte, length)
	if _, err = io.ReadFull(readerFunc(c.read), frame); err != nil {
		return err
	}
	req := &remote.InitializeSynchronizationRequest{}
	if err = proto.Unmarshal(frame, req); err != nil {
		return err
	}
	info, err := os.Stat(c.root)
	if err != nil {
		return err
	}
	// The endpoint runs as root; what it creates belongs to the session.
	st := info.Sys().(*syscall.Stat_t)
	req.Root = c.root
	if req.Configuration == nil {
		req.Configuration = &synchronization.Configuration{}
	}
	req.Configuration.DefaultOwner = "id:" + strconv.FormatUint(uint64(st.Uid), 10)
	req.Configuration.DefaultGroup = "id:" + strconv.FormatUint(uint64(st.Gid), 10)
	return encoding.EncodeProtobuf(&c.ahead, req)
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

type byteReader struct{ c *syncConn }

func (b byteReader) ReadByte() (byte, error) {
	var one [1]byte
	if _, err := io.ReadFull(readerFunc(b.c.read), one[:]); err != nil {
		return 0, err
	}
	return one[0], nil
}

func (c *syncConn) read(p []byte) (int, error) {
	for len(c.pending) == 0 {
		chunk, err := c.stream.Recv()
		if err != nil {
			return 0, err
		}
		c.pending = chunk.GetData()
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

func (c *syncConn) Write(p []byte) (int, error) {
	for sent := 0; sent < len(p); {
		n := min(len(p)-sent, guest.ObjectsChunk)
		if err := c.stream.Send(&guestpb.SyncChunk{Data: p[sent : sent+n]}); err != nil {
			return sent, err
		}
		sent += n
	}
	return len(p), nil
}

// Close ends nothing: the call ends when Sync returns.
func (c *syncConn) Close() error { return nil }
