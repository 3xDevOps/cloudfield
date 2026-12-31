package guest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// Protocol is the API version this build speaks. A helper reporting another
// one, such as an older helper in a VM restored from a save, is refused with
// ErrIncompatible: the session then needs a cold start.
const Protocol = 2

const (
	// maxReply bounds every message the helper sends but a list of free
	// frames (Sync). Read replies, the largest, carry at most readChunk
	// bytes.
	maxReply = 1 << 20
	// readChunk and writeChunk bound one Read and one Write call.
	readChunk  = 64 << 10
	writeChunk = 256 << 10
	// infoLimit bounds each string the helper sends that the server shows.
	infoLimit = 4 << 10
)

var (
	// ErrIncompatible reports a helper that speaks another Protocol.
	ErrIncompatible = errors.New("guest: helper speaks an incompatible protocol")
	// ErrNotFound reports a process the helper has no record of: it is not
	// running.
	ErrNotFound = errors.New("guest: no such process")
	// ErrNoSocket reports a Unix socket in the VM that nobody listens on.
	ErrNoSocket = errors.New("guest: nobody listens on the socket")
	// ErrNotFrozen reports a freeze of the session the helper answered
	// with a failure. It thaws back a freeze that does not complete, so the
	// session runs on; a freeze nobody answered may have taken hold.
	ErrNotFrozen = errors.New("the session runs on")
)

// SetupError reports a setup script that exited nonzero; the main process
// never started. Output is the raw end of what the script printed, so the
// caller masks secrets before showing it. Cut reports that Output lost its
// beginning.
type SetupError struct {
	ExitCode int
	Output   string
	Cut      bool
}

func (e *SetupError) Error() string {
	return fmt.Sprintf("guest: setup script exited %d", e.ExitCode)
}

// StartError reports a program that could not be executed: Code is 127 when
// it was not found and 126 when it could not run. TimedOut reports that the
// helper gave up waiting for the program to start and killed it before it
// ran, as in a guest short of CPU or still loading its memory: nothing of
// it runs, and the same spawn may work a moment later.
type StartError struct {
	Code     int
	Err      error
	TimedOut bool
}

// slowStartWords is how a helper from before StartError.TimedOut reports a
// start it gave up on: by its message alone, with the code of any other
// failed start.
const slowStartWords = "the program did not start within"

func (e *StartError) Error() string { return e.Err.Error() }
func (e *StartError) Unwrap() error { return e.Err }

// Info describes the helper of one boot.
type Info struct {
	Protocol int
	Version  string
	// BootID changes on every boot and survives a save and restore.
	BootID string
	// BootError is the first PID 1 duty that failed, empty when none did.
	BootError string
	// Helpers reports a guest that answers the Helper calls, and
	// HelperLacks what a helper does not get from it (HelperLacksDocker and
	// the constants beside it).
	Helpers     bool
	HelperLacks []string
	// HelperKeepers reports a guest that gives a helper root directories
	// and connects to a socket in one, so it can run an agent keeper.
	HelperKeepers bool
	// HelperShown reports a guest that reads HelperSpec.Shown.
	HelperShown bool
}

// Size is a terminal's geometry.
type Size struct {
	Cols, Rows uint16
}

// ProcessSpec describes one process. Env is the complete environment; the
// helper adds HOME from the user's passwd entry and Docker's default PATH
// when it lacks them. User is "uid:gid", "uid" or empty for root.
type ProcessSpec struct {
	// ID is chosen by the caller and used once per boot, so a spawn lost
	// with its reply is found again under the same ID.
	ID   string
	Argv []string
	Env  []string
	User string
	Dir  string
	// TTY, when set, runs the process on a new terminal of this size.
	TTY *Size
	// Lossless blocks the process while its unread output fills the
	// helper's window, instead of dropping the oldest bytes.
	Lossless bool
	// NoNewPrivileges is Docker's no-new-privileges for this process and
	// its descendants: no set-user-ID program or file capability raises
	// them.
	NoNewPrivileges bool
	// Helper, when its Run is set, is the life of a helper StartHelper
	// made: the process runs in that helper's cgroup, namespaces and
	// mounts.
	Helper HelperRef
	// OwnGroup starts the process in a cgroup of its own,
	// which StopHelperProcess ends as a whole.
	OwnGroup bool
}

// BootSpec starts a session: dockerd when NestedDocker is set and the image
// has it, SetupScript under Main's user, environment and directory, then
// Main. PidsLimit caps the tasks of every process the helper starts; 0 is
// unlimited.
type BootSpec struct {
	Main         ProcessSpec
	SetupScript  string
	NestedDocker bool
	PidsLimit    int64
}

// Step is one thing the helper did and how long it took.
type Step struct {
	Name string
	Took time.Duration
}

// stepLimit bounds the steps of one reply, and stepName what a step may be
// called: the server logs each under its name.
const stepLimit = 32

var stepName = regexp.MustCompile(`^[a-z][a-z_]{0,31}$`)

func steps(reply []*guestpb.Step) []Step {
	var out []Step
	for _, s := range reply {
		if len(out) < stepLimit && stepName.MatchString(s.GetName()) && s.GetMicros() <= uint64(time.Hour.Microseconds()) {
			out = append(out, Step{Name: s.GetName(), Took: time.Duration(s.GetMicros()) * time.Microsecond})
		}
	}
	return out
}

// State is a process's lifecycle.
type State struct {
	Exited bool
	// ExitCode is 128 plus the signal number for a process a signal killed.
	ExitCode int
}

// Stats are the VM's counters; Pids counts the tasks PidsLimit applies to.
type Stats struct {
	CPUUsageNanos    uint64
	MemoryBytes      uint64
	MemoryLimitBytes uint64
	Pids             uint64
	PidsLimit        uint64
	OOMKills         uint64
}

// SessionMemory reports the session's memory.max and Linux's MemTotal.
type SessionMemory struct {
	LimitBytes, OnlineBytes uint64
}

// Client talks to the helper of one VM. Calls wait for the helper while the
// VM boots or is restored; bound them with a context.
type Client struct {
	conn *grpc.ClientConn
	api  guestpb.GuestClient
}

// Dial returns a client of the helper behind vsockPath, the host side of a
// Cloud Hypervisor vsock device. It does not connect yet: the first call
// does, and the client reconnects by itself after the VM is restored.
func Dial(vsockPath string) (*Client, error) {
	return NewClient(vsockDialer(vsockPath, APIPort))
}

// Dialer opens one connection to a port of a VM's guest.
type Dialer func(ctx context.Context) (net.Conn, error)

// NewClient returns a client of the helper over the connections dial
// opens, as a host's tunnel does for a VM on another machine; it connects
// and reconnects as Dial's does.
func NewClient(dial Dialer) (*Client, error) {
	conn, err := dialWith(dial)
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn, api: guestpb.NewGuestClient(conn)}, nil
}

// Redial ends the reconnect backoff of a client whose last connection
// failed. ResetConnectBackoff reads gRPC's connection set unlocked, so it
// is called only in the state in which gRPC does not change that set.
func (c *Client) Redial() {
	if c.conn.GetState() == connectivity.TransientFailure {
		c.conn.ResetConnectBackoff()
	}
}

func vsockDialer(vsockPath string, port uint32) Dialer {
	return func(ctx context.Context) (net.Conn, error) { return DialVsock(ctx, vsockPath, port) }
}

func dialWith(dial Dialer) (*grpc.ClientConn, error) {
	conn, err := grpc.NewClient("passthrough:///guest",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return dial(ctx) }),
		grpc.WithConnectParams(grpc.ConnectParams{
			Backoff:           backoff.Config{BaseDelay: 50 * time.Millisecond, Multiplier: 1.6, Jitter: 0.2, MaxDelay: time.Second},
			MinConnectTimeout: 5 * time.Second,
		}),
		grpc.WithDefaultCallOptions(grpc.WaitForReady(true), grpc.MaxCallRecvMsgSize(maxReply)),
	)
	if err != nil {
		return nil, fmt.Errorf("guest: %w", err)
	}
	return conn, nil
}

// DialVsock connects to port in the VM through Cloud Hypervisor's hybrid
// vsock: a CONNECT line on the device's Unix socket, answered by OK.
func DialVsock(ctx context.Context, socket string, port uint32) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	if _, err = fmt.Fprintf(conn, "CONNECT %d\n", port); err == nil {
		err = readOK(conn)
	}
	if err == nil {
		err = conn.SetDeadline(time.Time{})
	}
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("vsock connect to port %d: %w", port, err)
	}
	return conn, nil
}

// DialServed connects to the socket the helper serves on port (a
// Config.Serves entry) and returns once the socket in the VM accepted.
func DialServed(ctx context.Context, vsockPath string, port uint32) (net.Conn, error) {
	conn, err := DialVsock(ctx, vsockPath, port)
	if err != nil {
		return nil, fmt.Errorf("guest: served socket: %w", err)
	}
	return Served(ctx, conn, port)
}

// Served is conn, a new stream to a port the helper serves, once the socket
// in the VM accepted. It closes conn where it did not.
func Served(ctx context.Context, conn net.Conn, port uint32) (net.Conn, error) {
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	var b [1]byte
	_, err := io.ReadFull(conn, b[:])
	if err == nil && b[0] != 0 {
		err = fmt.Errorf("the helper sent %d before the stream", b[0])
	}
	if err == nil {
		err = conn.SetDeadline(time.Time{})
	}
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("guest: socket served on port %d: %w", port, err)
	}
	return conn, nil
}

// readOK reads the reply line one byte at a time: the helper's first bytes
// may follow it in the same segment.
func readOK(conn net.Conn) error {
	var line []byte
	b := make([]byte, 1)
	for len(line) < 64 {
		if _, err := io.ReadFull(conn, b); err != nil {
			return err
		}
		if b[0] == '\n' {
			if !bytes.HasPrefix(line, []byte("OK ")) {
				return fmt.Errorf("refused: %q", line)
			}
			return nil
		}
		line = append(line, b[0])
	}
	return errors.New("reply line too long")
}

// Close closes the connection; processes in the VM keep running.
func (c *Client) Close() error { return c.conn.Close() }

// Ping waits for the helper and checks that it speaks Protocol.
func (c *Client) Ping(ctx context.Context) (Info, error) {
	reply, err := retry(ctx, func() (*guestpb.InfoReply, error) {
		return c.api.Info(ctx, &guestpb.InfoRequest{})
	})
	if err != nil {
		return Info{}, fmt.Errorf("guest: info: %w", err)
	}
	info := Info{
		Protocol:  int(reply.GetProtocol()),
		Version:   truncate(reply.GetVersion()),
		BootID:    truncate(reply.GetBootId()),
		BootError: truncate(reply.GetBootError()),
		Helpers:   slices.Contains(reply.GetCapabilities(), HelpersCapability),
	}
	info.HelperKeepers = info.Helpers && slices.Contains(reply.GetCapabilities(), HelperKeepersCapability)
	info.HelperShown = info.Helpers && slices.Contains(reply.GetCapabilities(), HelperShownCapability)
	for _, lack := range reply.GetHelperLacks() {
		info.HelperLacks = append(info.HelperLacks, truncate(lack))
	}
	if info.Protocol != Protocol {
		return info, fmt.Errorf("%w: helper %s speaks protocol %d, this server %d", ErrIncompatible, info.Version, info.Protocol, Protocol)
	}
	return info, nil
}

// Boot starts the session and returns once its main process runs, with the
// helper's own steps as PID 1, or with *SetupError when the setup script
// failed. Every later call, including one from a restarted server, returns
// the first call's result. A helper from before it timed its steps returns
// none.
func (c *Client) Boot(ctx context.Context, spec BootSpec) ([]Step, error) {
	req := &guestpb.BootRequest{
		Main: spec.Main.proto(), SetupScript: spec.SetupScript, NestedDocker: spec.NestedDocker, PidsLimit: spec.PidsLimit,
	}
	reply, err := retry(ctx, func() (*guestpb.BootReply, error) { return c.api.Boot(ctx, req) })
	if err != nil {
		return nil, fmt.Errorf("guest: boot: %w", err)
	}
	code := reply.GetSetupExitCode()
	if code < 0 || code > 255 {
		return nil, fmt.Errorf("guest: boot: helper reports setup exit code %d", code)
	}
	if code != 0 {
		output, cut := reply.GetSetupOutput(), reply.GetSetupOutputCut()
		if len(output) > SetupOutputLimit {
			output, cut = output[len(output)-SetupOutputLimit:], true
		}
		return nil, &SetupError{ExitCode: int(code), Output: string(output), Cut: cut}
	}
	return steps(reply.GetBootSteps()), nil
}

// Spawn starts a process. A spec whose ID was already used fails, also when
// the earlier spawn's reply was lost; *StartError reports a program that
// could not be executed.
func (c *Client) Spawn(ctx context.Context, spec ProcessSpec) (*Process, error) {
	_, err := c.api.Spawn(ctx, &guestpb.SpawnRequest{Process: spec.proto()})
	if spec.OwnGroup && spec.Helper.Run == "" && status.Code(err) == codes.InvalidArgument && status.Convert(err).Message() == "only a helper's process gets a cgroup of its own" {
		// A VM keeps the guest it booted with. This refusal precedes spawn.
		spec.OwnGroup = false
		_, err = c.api.Spawn(ctx, &guestpb.SpawnRequest{Process: spec.proto()})
	}
	if err != nil {
		st := status.Convert(err)
		for _, detail := range st.Details() {
			if failure, ok := detail.(*guestpb.SpawnFailure); ok && (failure.GetExitCode() == 126 || failure.GetExitCode() == 127) {
				return nil, &StartError{
					Code:     int(failure.GetExitCode()),
					Err:      fmt.Errorf("guest: spawn %s: %s", spec.ID, truncate(st.Message())),
					TimedOut: st.Code() == codes.DeadlineExceeded || strings.Contains(st.Message(), slowStartWords),
				}
			}
		}
		return nil, fmt.Errorf("guest: spawn %s: %w", spec.ID, err)
	}
	return c.Process(spec.ID), nil
}

// Connect connects the helper to the Unix socket path in the VM, without
// starting a process there, and returns the connection as the process id
// names: its output is what the socket sends, closing its input closes the
// connection's write side, and it exits once the socket's peer closed it.
// ErrNoSocket reports a socket nobody listens on, and errors.ErrUnsupported
// a helper from before the call: a VM keeps the helper it booted with.
func (c *Client) Connect(ctx context.Context, id, path string) (*Process, error) {
	return c.connect(ctx, c.api.Connect, &guestpb.ConnectRequest{Id: id, Path: path})
}

// ConnectHelper is Connect to the socket at path as the helper ref names
// sees it, which lies in one of its HelperSpec.RootPrivate directories or
// its /tmp. A guest whose helper has no ConnectHelper call answers it with
// errors.ErrUnsupported; one booted without helpers, which reports no
// HelperKeepersCapability either, with FAILED_PRECONDITION.
func (c *Client) ConnectHelper(ctx context.Context, ref HelperRef, id, path string) (*Process, error) {
	return c.connect(ctx, c.api.ConnectHelper, &guestpb.ConnectRequest{Id: id, Path: path, Helper: ref.proto()})
}

// StopHelperProcess ends every process of the process id that was spawned
// with OwnGroup in the helper ref names, and returns once the guest found
// none left. An ID no spawn reached the guest with yet starts nothing
// later. A guest from before the call fails with errors.ErrUnsupported.
func (c *Client) StopHelperProcess(ctx context.Context, ref HelperRef, id string) error {
	_, err := c.api.StopHelperProcess(ctx, &guestpb.StopHelperProcessRequest{Helper: ref.proto(), Id: id})
	// Earlier guests interpret the empty session ref as an unknown helper
	// or refuse the call because the VM booted without shared helpers.
	if ref.Run == "" && (status.Code(err) == codes.NotFound || status.Code(err) == codes.FailedPrecondition && strings.Contains(status.Convert(err).Message(), "this guest was booted without helpers")) {
		return fmt.Errorf("guest: stop session command %s: %w: %v", id, errors.ErrUnsupported, err)
	}
	switch status.Code(err) {
	case codes.OK:
		return nil
	case codes.Unimplemented:
		return fmt.Errorf("guest: stop %s: the VM's helper predates it: %w", id, errors.ErrUnsupported)
	}
	return fmt.Errorf("guest: stop %s: %w", id, err)
}

func (c *Client) connect(ctx context.Context, call func(context.Context, *guestpb.ConnectRequest, ...grpc.CallOption) (*guestpb.ConnectReply, error), req *guestpb.ConnectRequest) (*Process, error) {
	id, path := req.GetId(), req.GetPath()
	_, err := call(ctx, req)
	switch status.Code(err) {
	case codes.OK:
		return c.Process(id), nil
	case codes.Unimplemented:
		return nil, fmt.Errorf("guest: connect to %s: the VM's helper predates it: %w", path, errors.ErrUnsupported)
	case codes.NotFound:
		return nil, fmt.Errorf("%w: %s", ErrNoSocket, truncate(status.Convert(err).Message()))
	}
	return nil, fmt.Errorf("guest: connect to %s: %w", path, err)
}

// Process returns a handle on the process named id, such as one a previous
// server spawned. It does not check that the process exists.
func (c *Client) Process(id string) *Process {
	return &Process{c: c, id: id}
}

// Stats samples the VM's counters.
func (c *Client) Stats(ctx context.Context) (Stats, error) {
	r, err := retry(ctx, func() (*guestpb.StatsReply, error) { return c.api.Stats(ctx, &guestpb.StatsRequest{}) })
	if err != nil {
		return Stats{}, fmt.Errorf("guest: stats: %w", err)
	}
	return Stats{
		CPUUsageNanos: r.GetCpuUsageNanos(), MemoryBytes: r.GetMemoryBytes(), MemoryLimitBytes: r.GetMemoryLimitBytes(),
		Pids: r.GetPids(), PidsLimit: r.GetPidsLimit(), OOMKills: r.GetOomKills(),
	}, nil
}

// SessionMemory reads the current limit with two zeroes or raises a matching
// limit to target bytes. The host must reserve and add the RAM first.
func (c *Client) SessionMemory(ctx context.Context, from, target uint64) (SessionMemory, error) {
	req := &guestpb.SessionMemoryRequest{FromBytes: from, TargetBytes: target}
	r, err := retry(ctx, func() (*guestpb.SessionMemoryReply, error) { return c.api.SessionMemory(ctx, req) })
	if err != nil {
		return SessionMemory{}, fmt.Errorf("guest: session memory: %w", err)
	}
	if r.GetLimitBytes() == 0 || r.GetOnlineBytes() < r.GetLimitBytes() || target != 0 && r.GetLimitBytes() != target {
		return SessionMemory{}, fmt.Errorf("guest: session memory: unexpected limit %d bytes with %d bytes online", r.GetLimitBytes(), r.GetOnlineBytes())
	}
	return SessionMemory{LimitBytes: r.GetLimitBytes(), OnlineBytes: r.GetOnlineBytes()}, nil
}

// SyncClock sets the VM's clock to now, which a restored VM needs: its clock
// stopped while it was saved.
func (c *Client) SyncClock(ctx context.Context, now time.Time) error {
	_, err := retry(ctx, func() (*guestpb.SetClockReply, error) {
		return c.api.SetClock(ctx, &guestpb.SetClockRequest{UnixNanos: now.UnixNano()})
	})
	if err != nil {
		return fmt.Errorf("guest: set clock: %w", err)
	}
	return nil
}

// FreeFrames is the guest's list of the page frames its kernel holds free:
// one bit per frame, from frame 0 to the end of the last range of RAM,
// lowest bit first. Error is why the guest made no list. Both are empty
// from a helper older than the list, and when none was asked for.
type FreeFrames struct {
	Bits  []byte
	Error string
}

// Flush writes the guest's dirty data to the VM's disks and keeps its page
// cache, before the guest's vCPUs stop for a wake that carries on warm. A
// helper older than the request's field drops the cache as Sync does.
func (c *Client) Flush(ctx context.Context) error {
	_, err := retry(ctx, func() (*guestpb.SyncReply, error) {
		return c.api.Sync(ctx, &guestpb.SyncRequest{KeepCache: true})
	})
	if err != nil {
		return fmt.Errorf("guest: flush: %w", err)
	}
	return nil
}

// Sync writes the guest's dirty data to the VM's disks and hands its page
// cache back to the host, before a save. With frameBytes above 0 it also
// asks for the guest's free page frames, which no Sync fails for: a list of
// frameBytes fits in the reply, which one bit per frame takes past maxReply
// from 32 GiB of guest addresses on.
func (c *Client) Sync(ctx context.Context, frameBytes int) (FreeFrames, error) {
	r, err := retry(ctx, func() (*guestpb.SyncReply, error) {
		return c.api.Sync(ctx, &guestpb.SyncRequest{ReportFreeFrames: frameBytes > 0}, grpc.MaxCallRecvMsgSize(maxReply+frameBytes))
	})
	if err != nil {
		return FreeFrames{}, fmt.Errorf("guest: sync: %w", err)
	}
	return FreeFrames{Bits: r.GetFreeFrames(), Error: r.GetFreeFramesError()}, nil
}

// CacheUse is what the guest counts free on its cache volume.
type CacheUse struct {
	FreeBlocks uint64
	FreeInodes uint64
}

// CacheUse counts what the cache volume has free. Two equal counts mean the
// session between them added nothing to its caches: mounting the volume
// changes neither number.
func (c *Client) CacheUse(ctx context.Context) (CacheUse, error) {
	r, err := retry(ctx, func() (*guestpb.CacheUseReply, error) { return c.api.CacheUse(ctx, &guestpb.CacheUseRequest{}) })
	if err != nil {
		return CacheUse{}, fmt.Errorf("guest: cache use: %w", err)
	}
	return CacheUse{FreeBlocks: r.GetFreeBlocks(), FreeInodes: r.GetFreeInodes()}, nil
}

// TrimCache deletes the least recently used Go build cache entries of the
// cache volume until it holds keepBytes; an entry used in the last 2 hours
// stays. A helper from before the call fails with errors.ErrUnsupported.
func (c *Client) TrimCache(ctx context.Context, keepBytes uint64) error {
	_, err := retry(ctx, func() (*guestpb.TrimCacheReply, error) {
		return c.api.TrimCache(ctx, &guestpb.TrimCacheRequest{KeepBytes: keepBytes})
	})
	switch status.Code(err) {
	case codes.OK:
		return nil
	case codes.Unimplemented:
		return fmt.Errorf("guest: trim the cache: the VM's helper predates it: %w", errors.ErrUnsupported)
	}
	return fmt.Errorf("guest: trim the cache: %w", err)
}

// DiskBudget gives the helper the session's disk limit and the bytes the
// host measured its disks hold; a limit of 0 lifts it. A helper from
// before the call fails with errors.ErrUnsupported.
func (c *Client) DiskBudget(ctx context.Context, limit, used int64) error {
	_, err := retry(ctx, func() (*guestpb.DiskBudgetReply, error) {
		return c.api.DiskBudget(ctx, &guestpb.DiskBudgetRequest{LimitBytes: limit, UsedBytes: used})
	})
	switch status.Code(err) {
	case codes.OK:
		return nil
	case codes.Unimplemented:
		return fmt.Errorf("guest: set the disk budget: the VM's helper predates it: %w", errors.ErrUnsupported)
	}
	return fmt.Errorf("guest: set the disk budget: %w", status.Error(status.Code(err), truncate(status.Convert(err).Message())))
}

// PowerOff flushes the VM's disks and powers it off. It returns once the
// disks are flushed.
func (c *Client) PowerOff(ctx context.Context) error {
	if _, err := c.api.PowerOff(ctx, &guestpb.PowerOffRequest{}); err != nil {
		return fmt.Errorf("guest: power off: %w", err)
	}
	return nil
}

// PowerOffWithState leaves the state filesystem frozen until the VM stops.
func (c *Client) PowerOffWithState(ctx context.Context) error {
	if _, err := c.api.PowerOffWithState(ctx, &guestpb.PowerOffRequest{}); err != nil {
		return fmt.Errorf("guest: power off with a frozen state disk: %w", err)
	}
	return nil
}

// Freeze flushes the VM's root filesystem and holds every write to it until
// Thaw of the same id, or until timeout, when the helper thaws it by itself.
func (c *Client) Freeze(ctx context.Context, id string, timeout time.Duration) error {
	_, err := retry(ctx, func() (*guestpb.FreezeReply, error) {
		return c.api.Freeze(ctx, &guestpb.FreezeRequest{Id: id, TimeoutMs: uint32(timeout.Milliseconds())})
	})
	if err != nil {
		return fmt.Errorf("guest: freeze: %w", err)
	}
	return nil
}

// Thaw ends freeze id and reports whether it held until then, the same
// answer for a retry; one that is not frozen is not an error.
func (c *Client) Thaw(ctx context.Context, id string) (bool, error) {
	reply, err := retry(ctx, func() (*guestpb.ThawReply, error) {
		return c.api.Thaw(ctx, &guestpb.ThawRequest{Id: id})
	})
	if err != nil {
		return false, fmt.Errorf("guest: thaw: %w", err)
	}
	return reply.GetFrozen(), nil
}

// FreezeSession freezes or thaws every process of the session; either is
// idempotent. A helper from before the call fails with
// errors.ErrUnsupported: a VM keeps the helper it booted with. A freeze the
// helper answers with a failure fails with ErrNotFrozen.
func (c *Client) FreezeSession(ctx context.Context, frozen bool) error {
	_, err := retry(ctx, func() (*guestpb.FreezeSessionReply, error) {
		return c.api.FreezeSession(ctx, &guestpb.FreezeSessionRequest{Frozen: frozen})
	})
	switch code := status.Code(err); {
	case code == codes.OK:
		return nil
	case code == codes.Unimplemented:
		return fmt.Errorf("guest: freeze the session: the VM's helper predates it; restart the session: %w", errors.ErrUnsupported)
	case frozen && code != codes.DeadlineExceeded && code != codes.Canceled && code != codes.Unavailable:
		return fmt.Errorf("guest: freeze the session: %w: %w", err, ErrNotFrozen)
	}
	return fmt.Errorf("guest: freeze the session: %w", err)
}

// BrowserSpec is the development browser's companion: its process, whose
// program is a path in the browser's root, and its limits.
type BrowserSpec struct {
	Process     ProcessSpec
	MemoryBytes uint64
	// CPUMillis caps CPU in thousandths of a core; 0 is unlimited.
	CPUMillis uint32
	ShmBytes  uint64
}

// StartBrowser starts the companion, from the VM's browser disk.
func (c *Client) StartBrowser(ctx context.Context, spec BrowserSpec) error {
	return c.browser(ctx, &guestpb.BrowserRequest{
		Action: guestpb.BrowserRequest_START, Process: spec.Process.proto(),
		MemoryBytes: spec.MemoryBytes, CpuMillis: spec.CPUMillis, ShmBytes: spec.ShmBytes,
	})
}

// PauseBrowser freezes the companion's processes, or thaws them.
func (c *Client) PauseBrowser(ctx context.Context, paused bool) error {
	action := guestpb.BrowserRequest_RESUME
	if paused {
		action = guestpb.BrowserRequest_PAUSE
	}
	return c.browser(ctx, &guestpb.BrowserRequest{Action: action})
}

// StopBrowser kills every process of the companion.
func (c *Client) StopBrowser(ctx context.Context) error {
	return c.browser(ctx, &guestpb.BrowserRequest{Action: guestpb.BrowserRequest_STOP})
}

func (c *Client) browser(ctx context.Context, req *guestpb.BrowserRequest) error {
	_, err := retry(ctx, func() (*guestpb.BrowserReply, error) { return c.api.Browser(ctx, req) })
	if err != nil {
		return fmt.Errorf("guest: browser %s: %w", strings.ToLower(req.GetAction().String()), err)
	}
	return nil
}

// Process is a handle on one process in the VM.
type Process struct {
	c  *Client
	id string
}

func (p *Process) ID() string { return p.id }

// Write writes p to the process's input, or to its terminal, and reports
// how much the process took before ctx ended.
func (p *Process) Write(ctx context.Context, b []byte) (int, error) {
	written := 0
	for len(b) > 0 {
		chunk := b[:min(len(b), writeChunk)]
		reply, err := p.c.api.Write(ctx, &guestpb.WriteRequest{Id: p.id, Data: chunk})
		if err != nil {
			return written, p.err("write", err)
		}
		n := int(reply.GetWritten())
		if n > len(chunk) {
			return written, fmt.Errorf("guest: write %s: helper reports %d bytes written of %d", p.id, n, len(chunk))
		}
		written += n
		if n < len(chunk) {
			return written, fmt.Errorf("guest: write %s: %w", p.id, io.ErrShortWrite)
		}
		b = b[n:]
	}
	return written, nil
}

// CloseStdin closes the process's input; a process on a terminal has none.
func (p *Process) CloseStdin(ctx context.Context) error {
	if _, err := p.c.api.Write(ctx, &guestpb.WriteRequest{Id: p.id, Close: true}); err != nil {
		return p.err("close input", err)
	}
	return nil
}

// Resize sets the geometry of the process's terminal.
func (p *Process) Resize(ctx context.Context, size Size) error {
	if size.Cols == 0 || size.Rows == 0 {
		return errors.New("guest: terminal dimensions must be at least 1")
	}
	_, err := retry(ctx, func() (*guestpb.ResizeReply, error) {
		return p.c.api.Resize(ctx, &guestpb.ResizeRequest{Id: p.id, Size: size.proto()})
	})
	return p.err("resize", err)
}

// Signal sends sig to the process.
func (p *Process) Signal(ctx context.Context, sig syscall.Signal) error {
	_, err := p.c.api.Signal(ctx, &guestpb.SignalRequest{Id: p.id, Signal: int32(sig)})
	return p.err("signal", err)
}

// Status reports whether the process exited, without waiting.
func (p *Process) Status(ctx context.Context) (State, error) {
	return p.status(ctx, false)
}

// Wait blocks until the process exits and returns its exit code.
func (p *Process) Wait(ctx context.Context) (int, error) {
	state, err := p.status(ctx, true)
	return state.ExitCode, err
}

func (p *Process) status(ctx context.Context, wait bool) (State, error) {
	reply, err := retry(ctx, func() (*guestpb.StatusReply, error) {
		return p.c.api.Status(ctx, &guestpb.StatusRequest{Id: p.id, Wait: wait})
	})
	if err != nil {
		return State{}, p.err("status", err)
	}
	code := reply.GetExitCode()
	if code < 0 || code > 255 {
		return State{}, fmt.Errorf("guest: status %s: helper reports exit code %d", p.id, code)
	}
	return State{Exited: reply.GetExited(), ExitCode: int(code)}, nil
}

func (p *Process) err(op string, err error) error {
	if err == nil {
		return nil
	}
	if status.Code(err) == codes.NotFound {
		return fmt.Errorf("guest: %s %s: %w", op, p.id, ErrNotFound)
	}
	return fmt.Errorf("guest: %s %s: %w", op, p.id, err)
}

// retry repeats an idempotent call that a broken connection cut off, such
// as one in flight when the VM was saved. A call that has not started yet
// already waits for the connection.
func retry[T any](ctx context.Context, call func() (T, error)) (T, error) {
	for {
		reply, err := call()
		if status.Code(err) != codes.Unavailable || ctx.Err() != nil {
			return reply, err
		}
	}
}

func (s ProcessSpec) proto() *guestpb.Process {
	p := &guestpb.Process{Id: s.ID, Argv: s.Argv, Env: s.Env, User: s.User, Dir: s.Dir, Lossless: s.Lossless, NoNewPrivileges: s.NoNewPrivileges, OwnGroup: s.OwnGroup}
	if s.Helper.Run != "" {
		p.Helper = s.Helper.proto()
	}
	if s.TTY != nil {
		p.Terminal = s.TTY.proto()
	}
	return p
}

func (s Size) proto() *guestpb.Size {
	return &guestpb.Size{Cols: uint32(s.Cols), Rows: uint32(s.Rows)}
}

// truncate caps a string the helper sent.
func truncate(s string) string {
	if len(s) <= infoLimit {
		return s
	}
	return strings.ToValidUTF8(s[:infoLimit], "") + "...(" + strconv.Itoa(len(s)-infoLimit) + " more bytes)"
}
