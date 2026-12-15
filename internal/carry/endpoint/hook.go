package endpoint

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	envSocket = "CLOUDFIELD_CARRY_SOCKET"
	envNonce  = "CLOUDFIELD_CARRY_NONCE"
	// hookTimeout bounds one push's checks and forward.
	hookTimeout   = forwardTimeout + 2*time.Minute
	sweepInterval = time.Hour
)

type command struct {
	Old, New, Ref string
}

// hookRequest is what the pre-receive hook sends the server: the push's
// commands, its push option count and where git quarantined its objects.
type hookRequest struct {
	Nonce       string
	Commands    []command
	PushOptions int
	ObjectDir   string
	Alternates  string
}

type hookResult struct {
	Lines []string
	OK    bool
}

// RunHook is the pre-receive hook: it hands the push to the server over the
// socket git's environment names and prints the server's lines. It holds no
// credential. It returns the hook's exit status.
func RunHook(stdin io.Reader, stderr io.Writer, getenv func(string) string) int {
	req := hookRequest{
		Nonce:      getenv(envNonce),
		ObjectDir:  getenv("GIT_OBJECT_DIRECTORY"),
		Alternates: getenv("GIT_ALTERNATE_OBJECT_DIRECTORIES"),
	}
	req.PushOptions, _ = strconv.Atoi(getenv("GIT_PUSH_OPTION_COUNT"))
	scanner := bufio.NewScanner(stdin)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 3 {
			_, _ = fmt.Fprintf(stderr, "cloudfield: unreadable push command %q\n", scanner.Text())
			return 1
		}
		req.Commands = append(req.Commands, command{Old: fields[0], New: fields[1], Ref: fields[2]})
	}
	if err := scanner.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "cloudfield: read the push: %v\n", err)
		return 1
	}
	res, err := callServer(getenv(envSocket), req)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "cloudfield: hand the push to the server: %v\n", err)
		return 1
	}
	for _, line := range res.Lines {
		_, _ = fmt.Fprintln(stderr, line)
	}
	if !res.OK {
		return 1
	}
	return 0
}

func callServer(socket string, req hookRequest) (hookResult, error) {
	conn, err := net.DialTimeout("unix", socket, 10*time.Second)
	if err != nil {
		return hookResult{}, err
	}
	defer func() { _ = conn.Close() }()
	if err = conn.SetDeadline(time.Now().Add(hookTimeout)); err != nil {
		return hookResult{}, err
	}
	if err = json.NewEncoder(conn).Encode(req); err != nil {
		return hookResult{}, err
	}
	var res hookResult
	if err = json.NewDecoder(conn).Decode(&res); err != nil {
		return hookResult{}, err
	}
	return res, nil
}

// Start lets the endpoint serve until ctx ends. It creates nothing: the
// directories and the hook socket are made when a carried session first
// reaches the endpoint. Session repositories an earlier server left are
// swept from now on.
func (h *Handler) Start(ctx context.Context) {
	h.startMu.Lock()
	defer h.startMu.Unlock()
	h.base = ctx
	if _, err := os.Stat(h.repos); err == nil {
		h.sweepLocked(ctx)
	}
}

// sweepLocked starts, once, the removal of ended sessions' repositories:
// one sweep now and one each sweepInterval until ctx ends. The caller
// holds startMu.
func (h *Handler) sweepLocked(ctx context.Context) {
	if h.sweeping {
		return
	}
	h.sweeping = true
	go func() {
		ticker := time.NewTicker(sweepInterval)
		defer ticker.Stop()
		for {
			if err := h.Sweep(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("endpoint: remove ended sessions' repositories", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// ready prepares the endpoint once and returns the hook socket. The socket
// is in a new directory under the system's temporary directory that only
// the server can enter, so its path stays within a unix socket's limit.
func (h *Handler) ready() (string, error) {
	h.startMu.Lock()
	defer h.startMu.Unlock()
	if h.socket != "" {
		return h.socket, nil
	}
	ctx := h.base
	if ctx == nil {
		return "", errors.New("endpoint: not started")
	}
	for _, dir := range []string{h.dir, h.home, h.repos} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fmt.Errorf("endpoint: create %s: %w", dir, err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", fmt.Errorf("endpoint: %w", err)
		}
	}
	sockDir, err := os.MkdirTemp("", "cf-carry-")
	if err != nil {
		return "", fmt.Errorf("endpoint: create the hook socket's directory: %w", err)
	}
	socket := filepath.Join(sockDir, "hook.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		_ = os.RemoveAll(sockDir)
		return "", fmt.Errorf("endpoint: listen on %s: %w", socket, err)
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
		_ = os.RemoveAll(sockDir)
	}()
	h.sweepLocked(ctx)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("endpoint: hook socket stopped", "error", err)
				}
				return
			}
			go h.serveHook(ctx, conn)
		}
	}()
	h.socket = socket
	return socket, nil
}

func (h *Handler) serveHook(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	if conn.SetDeadline(time.Now().Add(hookTimeout)) != nil {
		return
	}
	var req hookRequest
	res := hookResult{Lines: []string{msgNotCurrent}}
	if err := json.NewDecoder(conn).Decode(&req); err == nil {
		if p := h.takePush(req.Nonce); p != nil {
			pctx, cancel := context.WithTimeout(ctx, hookTimeout)
			res = h.check(pctx, p, req)
			cancel()
		}
	}
	_ = json.NewEncoder(conn).Encode(res)
}

// push is one receive-pack the server started; its nonce is used once.
type push struct {
	run  string
	ws   string
	repo string
}

func (h *Handler) addPush(nonce string, p *push) {
	h.mu.Lock()
	h.pushes[nonce] = p
	h.mu.Unlock()
}

func (h *Handler) dropPush(nonce string) {
	h.mu.Lock()
	delete(h.pushes, nonce)
	h.mu.Unlock()
}

func (h *Handler) takePush(nonce string) *push {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.pushes[nonce]
	delete(h.pushes, nonce)
	return p
}

// quarantineEnv makes the objects of a push being received visible to a
// git child. The object directory must be the repository's own quarantine.
func quarantineEnv(repo string, req hookRequest) ([]string, error) {
	// A push that sends no objects, such as a delete, has no quarantine.
	if req.ObjectDir == "" {
		return nil, nil
	}
	// git names the quarantine from its working directory, symlinks resolved.
	objects, err := filepath.EvalSymlinks(filepath.Join(repo, "objects"))
	if err != nil {
		return nil, fmt.Errorf("read the session repository: %w", err)
	}
	dir, err := filepath.EvalSymlinks(req.ObjectDir)
	if err != nil {
		return nil, errors.New("the push's object directory is not its repository's quarantine")
	}
	if !strings.HasPrefix(dir, objects+string(filepath.Separator)) || !strings.HasPrefix(filepath.Base(dir), "tmp_objdir-incoming-") {
		return nil, errors.New("the push's object directory is not its repository's quarantine")
	}
	return []string{"GIT_OBJECT_DIRECTORY=" + dir, "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + req.Alternates}, nil
}
