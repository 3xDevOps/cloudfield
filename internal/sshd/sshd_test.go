package sshd

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/hostproc"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

const testAdvertisedSHA = "1111222233334444555566667777888899990000"

// fakeGit speaks just enough upload-pack v0 for a client ls-remote.
type fakeGit struct {
	mu    sync.Mutex
	calls []string
	// landed holds the commits a base branch holds, as "branch commit".
	landed map[string]bool
	// held holds the commits another commit holds, as "holder commit".
	held map[string]bool
}

func (g *fakeGit) Holds(ctx context.Context, _ domain.WorkspaceID, holder, tip, _ string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if tip == "unheld" {
		return false, errors.New("gitengine: git merge-base: exit status 128")
	}
	return ctx.Err() == nil && g.held[holder+" "+tip], nil
}

// hold has commit holder hold tip.
func (g *fakeGit) hold(holder, tip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.held == nil {
		g.held = map[string]bool{}
	}
	g.held[holder+" "+tip] = true
}

func (g *fakeGit) Landed(_ context.Context, _ domain.WorkspaceID, base, tip, _ string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if tip == "unreadable" {
		return false, errors.New("gitengine: git merge-base: exit status 128")
	}
	return g.landed[base+" "+tip], nil
}

// land has main hold tip.
func (g *fakeGit) land(tip string) { g.landOn("main", tip) }

func (g *fakeGit) landOn(branch, tip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.landed == nil {
		g.landed = map[string]bool{}
	}
	g.landed[branch+" "+tip] = true
}

func pktLine(payload string) string {
	return fmt.Sprintf("%04x%s", len(payload)+4, payload)
}

func (g *fakeGit) record(op string, ws domain.WorkspaceID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, op+":"+string(ws))
}

func (g *fakeGit) Calls() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.calls...)
}

func (g *fakeGit) UploadPack(_ context.Context, ws domain.WorkspaceID, stdin io.Reader, stdout, _ io.Writer) (int, error) {
	g.record("upload-pack", ws)
	adv := pktLine(testAdvertisedSHA+" HEAD\x00multi_ack\n") +
		pktLine(testAdvertisedSHA+" refs/heads/main\n") +
		"0000"
	if _, err := io.WriteString(stdout, adv); err != nil {
		return 128, err
	}
	buf := make([]byte, 256)
	var got []byte
	for !bytes.Contains(got, []byte("0000")) {
		n, err := stdin.Read(buf)
		got = append(got, buf[:n]...)
		if err != nil {
			break
		}
	}
	return 0, nil
}

func (g *fakeGit) ReceivePack(_ context.Context, ws domain.WorkspaceID, stdin io.Reader, stdout, _ io.Writer) (int, error) {
	g.record("receive-pack", ws)
	if _, err := io.WriteString(stdout, pktLine(testAdvertisedSHA+" refs/heads/main\x00report-status\n")+"0000"); err != nil {
		return 128, err
	}
	_, _ = io.Copy(io.Discard, stdin)
	return 0, nil
}

func (g *fakeGit) CheckBranchPrefix(context.Context, domain.WorkspaceID, string) error { return nil }

type fakeRecentReplay struct {
	data            []byte
	cols            uint
	rows            uint
	position        ptyhost.TerminalPosition
	complete        bool
	truncatedBefore bool
}

// fakePTY echoes keystrokes prefixed with "echo:". A run with a
// transcripts entry replays it; anything else reports os.ErrNotExist.
type fakePTY struct {
	mu              sync.Mutex
	err             error
	errDelay        time.Duration
	gate            ptyhost.WriteGate
	replay          []byte
	resumeID        string
	transcripts     map[domain.RunID][]byte
	truncatedBefore bool
	snapshots       map[domain.RunID]ptyhost.ScreenSnapshot
	cols            uint
	snapshotErr     error
	recent          map[domain.RunID]fakeRecentReplay
	recentLimit     int
	rows            uint
	readOnly        bool
	follow          bool
	input           bytes.Buffer
	resizes         [][2]uint
	// session, when set, is the size reported to the attach, as the real host
	// reports the PTY's actual size rather than the one the header asked for.
	session [2]uint
	// tell carries a later geometry, as when someone else resizes the session.
	tell chan [2]uint
}

func (p *fakePTY) Replay(run domain.RunID) (ptyhost.ReplayWindow, error) {
	p.mu.Lock()
	data, ok := p.transcripts[run]
	truncatedBefore := p.truncatedBefore
	p.mu.Unlock()
	if !ok {
		return ptyhost.ReplayWindow{}, fmt.Errorf("ptyhost: open transcript: %w", os.ErrNotExist)
	}
	return ptyhost.ReplayWindow{Reader: io.NopCloser(bytes.NewReader(data)), Bytes: len(data), TruncatedBefore: truncatedBefore}, nil
}

func (p *fakePTY) RecentReplay(run domain.RunID, maxBytes int) (ptyhost.ReplayWindow, error) {
	p.mu.Lock()
	p.recentLimit = maxBytes
	recent, ok := p.recent[run]
	p.mu.Unlock()
	if !ok {
		return ptyhost.ReplayWindow{}, fmt.Errorf("ptyhost: open recent transcript: %w", os.ErrNotExist)
	}
	data := append([]byte(nil), recent.data...)
	if len(data) > maxBytes {
		data = data[len(data)-maxBytes:]
	}
	return ptyhost.ReplayWindow{
		Reader:          io.NopCloser(bytes.NewReader(data)),
		Bytes:           len(data),
		Cols:            recent.cols,
		Rows:            recent.rows,
		Position:        recent.position,
		Complete:        recent.complete,
		TruncatedBefore: recent.truncatedBefore,
	}, nil
}

func (p *fakePTY) Snapshot(run domain.RunID) (ptyhost.ScreenSnapshot, error) {
	p.mu.Lock()
	if p.snapshotErr != nil {
		err := p.snapshotErr
		p.mu.Unlock()
		return ptyhost.ScreenSnapshot{}, err
	}
	if snap, ok := p.snapshots[run]; ok {
		snap.Data = append([]byte(nil), snap.Data...)
		p.mu.Unlock()
		return snap, nil
	}
	snap := ptyhost.ScreenSnapshot{Cols: p.session[0], Rows: p.session[1], Data: append([]byte(nil), p.replay...)}
	p.mu.Unlock()
	if len(snap.Data) == 0 && snap.Cols == 0 && snap.Rows == 0 {
		return ptyhost.ScreenSnapshot{}, fmt.Errorf("ptyhost: snapshot unavailable")
	}
	return snap, nil
}

func (p *fakePTY) setTranscript(run domain.RunID, data []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.transcripts == nil {
		p.transcripts = map[domain.RunID][]byte{}
	}
	p.transcripts[run] = data
}

func (p *fakePTY) Attach(ctx context.Context, key ptyhost.SessionKey, client ptyhost.AttachClient, conn io.ReadWriter, resize <-chan [2]uint) error {
	member, cols, rows, readOnly := client.Member, client.Cols, client.Rows, client.ReadOnly
	p.mu.Lock()
	if p.err != nil {
		err, delay := p.err, p.errDelay
		p.mu.Unlock()
		// A delayed error models a failure after the ack: the replay
		// boundary goes out first, then the attach dies.
		if delay > 0 {
			if rw, ok := conn.(ptyhost.ReplayWriter); ok {
				_ = rw.WriteReplay(bytes.NewReader(nil), 0)
			}
			time.Sleep(delay)
		}
		return err
	}
	gate, resumeID := p.gate, p.resumeID
	p.mu.Unlock()
	// Mirror ptyhost.Host.Attach: the legacy gate can delay while state
	// changes, then explicit authorization makes the final lease decision.
	if !readOnly {
		if gate != nil {
			if gateErr := gate(ctx, member, key); gateErr != nil {
				return fmt.Errorf("%w: %v", errWriteDenied, gateErr)
			}
		}
		if client.Authorize != nil {
			if authErr := client.Authorize(); authErr != nil {
				return authErr
			}
		}
	}
	if client.Commit != nil {
		if err := client.Commit(func() error {
			return nil
		}); err != nil {
			return err
		}
	}
	if client.OnAttached != nil {
		client.OnAttached()
	}
	p.mu.Lock()
	p.cols, p.rows, p.readOnly, p.follow = cols, rows, readOnly, client.Follow
	replay := p.replay
	session, tell := p.session, p.tell
	p.mu.Unlock()

	geo, hasGeo := conn.(ptyhost.GeometryWriter)
	if hasGeo && session != [2]uint{} {
		geo.SetGeometry(session[0], session[1])
	}
	if rw, ok := conn.(ptyhost.ResumeWriter); ok {
		cursor := uint64(len(replay))
		resumed := false
		if client.Resume && client.ResumeID == resumeID && client.Cursor <= cursor {
			cursor = client.Cursor
			resumed = true
		}
		rw.SetResume(cursor, resumed, resumeID)
	}
	if rw, ok := conn.(ptyhost.ReplayWriter); ok {
		if err := rw.WriteReplay(bytes.NewReader(replay), len(replay)); err != nil {
			return nil
		}
	} else if len(replay) > 0 {
		if _, err := conn.Write(replay); err != nil {
			return nil
		}
	}

	readErr := make(chan error, 1)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 1024)
		report := func(err error) {
			if err != nil && !errors.Is(err, io.EOF) {
				readErr <- err
			}
		}
		for {
			if client.InputGuard != nil {
				if guardErr := client.InputGuard(); guardErr != nil {
					report(guardErr)
					return
				}
			}
			n, err := conn.Read(buf)
			if client.InputGuard != nil {
				if guardErr := client.InputGuard(); guardErr != nil {
					report(guardErr)
					return
				}
			}
			if n > 0 {
				accept := func() error {
					p.mu.Lock()
					p.input.Write(buf[:n])
					p.mu.Unlock()
					_, writeErr := conn.Write(append([]byte("echo:"), buf[:n]...))
					return writeErr
				}
				if client.InputAdmission != nil {
					if admissionErr := client.InputAdmission(accept); admissionErr != nil {
						report(admissionErr)
						return
					}
				} else if writeErr := accept(); writeErr != nil {
					report(writeErr)
					return
				}
			}
			if err != nil {
				report(err)
				return
			}
		}
	}()
	for {
		select {
		case sz := <-tell:
			if hasGeo {
				geo.SetGeometry(sz[0], sz[1])
			}
		case sz := <-resize:
			p.mu.Lock()
			p.resizes = append(p.resizes, sz)
			p.mu.Unlock()
		case <-readDone:
			select {
			case readErr := <-readErr:
				return readErr
			default:
				return nil
			}
		case <-ctx.Done():
			// Mirror ptyhost.Host.Attach: a canceled context ends the
			// attach with the context's error.
			return ctx.Err()
		}
	}
}

func (p *fakePTY) state() (cols, rows uint, readOnly bool, input string, resizes [][2]uint) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cols, p.rows, p.readOnly, p.input.String(), append([][2]uint(nil), p.resizes...)
}

func (p *fakePTY) following() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.follow
}

func (p *fakePTY) setErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.err = err
}

type fakeRuns struct {
	handoffOps map[string]bool
	// awake answers AwakeSessions, startOrder reorders StartOrder's
	// answer and applyAwakeErr answers ApplyAwakeSettings.
	awake         []domain.AwakeSession
	startOrder    func([]domain.RunID) []domain.RunID
	startWaits    []string
	startLeft     []string
	applyAwakeErr error
	mu            sync.Mutex
	// onHold, when set, runs as TryHoldOwnership tries a run, and the
	// function it returns as the hold is released.
	onHold func(domain.RunID) (func(), bool)
	// acpReplayed, when set, is what ACPPendingReplayed answers: the
	// requests of a session whose agent has not sent them again yet, which
	// ACPPending does not list.
	acpReplayed map[domain.RunID][]acphost.Request
	// onSettle, when set, runs in SettleSleep.
	onSettle func()
	// openErr, when set, is what OpenConversation answers.
	openErr error
	// onOpen, when set, runs in OpenConversation.
	onOpen func()
	// onMove, when set, answers MoveHelperOut.
	onMove func(domain.RunID) error
	// onRevoke, when set, answers RevokeHandedOffPack.
	onRevoke func(domain.RunID) error
	// cleared lists the workspaces ClearWithdrawnPacks swept.
	cleared  []domain.WorkspaceID
	stalls   map[domain.RunID]domain.Stall
	warnings map[domain.RunID]string
	// conversationErrs are the runs whose agent did not restore their
	// conversation, as Sleep reports them.
	conversationErrs map[domain.RunID]string
	foregroundRun    domain.RunID
	// asleep are the runs Sleep reports asleep, and since when.
	asleep map[domain.RunID]time.Time
	// woken are the runs WakeRun was asked to wake.
	woken  []domain.RunID
	opened map[domain.RunID]map[domain.RunInputRequest]time.Time
	held   []domain.RunID
	// connected are the runs HoldRunConnection held; used are those
	// NoteUse was told a person used.
	connected    []domain.RunID
	used         []domain.RunID
	worked       []domain.RunID
	typed        []domain.RunID
	loginProblem string
	err          error
	// sandboxes are the runs Sandbox reports as other than awake.
	sandboxes map[domain.RunID]scheduler.SandboxState
	// building, when set, holds WakeRun and Resume until it is closed.
	building chan struct{}
	// rows, when set, is where ResumeSession reads the ended row its
	// caller's checks are asked about.
	rows store.Store
	// resumed is what the last ResumeSession was given.
	resumed         scheduler.ResumeOptions
	relaunchStarted chan<- struct{}
	relaunchRelease <-chan struct{}
	terminalStarted chan<- struct{}
	terminalRelease <-chan struct{}
	launchStarted   chan<- struct{}
	launchRelease   <-chan struct{}
	pauseStarted    chan<- struct{}
	pauseRelease    <-chan struct{}
	// reviewFrom, when set, is where Review reads the run it judges.
	reviewFrom store.Store
	// admitInto, when set, is where a launch writes its run row before it
	// reports the run admitted and blocks, as the scheduler does.
	admitInto store.Store
	// failAdmitted, when set with admitInto, fails a launch after its run
	// row is written.
	failAdmitted    error
	containerAddr   string
	terminalAddr    string
	terminalAddrErr error
	terminalStopErr error
	interruptAnswer func() error
	calls           []string
	// revokes lists each RevokeAccount as owner:grantee.
	revokes []string
	// behind is what each message ID queued behind a running turn reports.
	behind      map[string]acphost.Behind
	behindReads int
	// environmentReads lists the workspaces LoginPayer read.
	environmentReads []domain.WorkspaceID
	launchOptions    []domain.LaunchOptions
	// stalled, when set, holds a launch that admission let in before its
	// run row is written, as a server killed there does, until stallEnd
	// closes.
	stalled  chan<- struct{}
	stallEnd <-chan struct{}
	// noRoom, when set, refuses every launch as admission does.
	noRoom error
	paused map[domain.RunID]bool
	// homeLocks and homeLocksUnknown are what HomeLockHolders answers;
	// homeLockAsks lists the member and file name of each call. When
	// homeLockGate is set, a call sends on homeLockEntered and then waits
	// for the gate.
	homeLocks        []scheduler.HomeLock
	homeLocksUnknown []hostproc.Lock
	homeLocksErr     error
	homeLockAsks     []string
	homeLockGate     chan struct{}
	homeLockEntered  chan struct{}
	// exiting holds a run's needs as the scheduler does between its
	// agent's exit and its final status.
	exiting map[domain.RunID]bool
	// beforeInputs runs once, at the next PendingInputs, before it reads.
	beforeInputs atomic.Pointer[func()]
	// owned are the runs Owned reports.
	owned    []domain.RunID
	refusals map[domain.RunID][]protocol.PublishRefusal
	// refusalsErr fails ReadPublishRefusals.
	refusalsErr error
	// reviewFinished, when set, answers ReviewFinished in place of a
	// completed run.
	reviewFinished func(run domain.RunID, awaiting []domain.RunReview, confirmed func(paused bool) error) (*domain.Run, error)
	// republished lists each run RetryPublish tried; republishedTo is
	// what the try leaves of its refusals.
	republished   []domain.RunID
	republishedTo []protocol.PublishRefusal
	// sharedLaunches is what CheckSharedLaunch reports, keyed by
	// "member:account:harness"; absent means launchable. sharedRefusals is
	// the refusal it reports with the same key.
	sharedLaunches map[string]scheduler.SharedLaunch
	sharedRefusals map[string]string
	unswitchable   map[string]bool
	overridden     map[string]bool
	switchErr      error
	acpStream      scheduler.ACPStream
	acpPending     map[domain.RunID][]acphost.Request
	sudo           map[domain.RunID][]domain.RunInputRequest
	readImage      func(context.Context, domain.RunID, string) ([]byte, string, error)
	readACPImage   func(domain.RunID, string) ([]byte, string, error)
	// whileTerminalStopped, when set, runs inside WithStoppedTerminal
	// before its callback.
	whileTerminalStopped func()
	// whileForgettingOMPAccount, when set, runs inside ForgetOMPAccount.
	whileForgettingOMPAccount func(context.Context)
	// startLogins are what StartLogin answers, one per call, then "".
	startLogins []domain.LoginID
	// perUse are the logins LoginUsageUnknown reports billed per use.
	perUse map[domain.LoginID]bool
	// environmentPays is whether LoginPayer names a payer.
	environmentPays bool
	sideAnswer      func(question string, history []scheduler.SideExchange) (string, error)
}

func (f *fakeRuns) Owned() ([]domain.RunID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.owned), nil
}

func (f *fakeRuns) PublishRefusals(_ context.Context, run *domain.Run) []protocol.PublishRefusal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refusals[run.ID]
}

func (f *fakeRuns) ReadPublishRefusals(_ context.Context, run *domain.Run) ([]protocol.PublishRefusal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refusals[run.ID], f.refusalsErr
}

func (f *fakeRuns) RetryPublish(_ context.Context, run *domain.Run) ([]protocol.PublishRefusal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.republished = append(f.republished, run.ID)
	if f.refusals == nil {
		f.refusals = map[domain.RunID][]protocol.PublishRefusal{}
	}
	f.refusals[run.ID] = f.republishedTo
	return f.republishedTo, nil
}

func (f *fakeRuns) blockEnsureTerminal() (<-chan struct{}, chan struct{}) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	f.mu.Lock()
	f.terminalStarted = started
	f.terminalRelease = release
	f.mu.Unlock()
	return started, release
}

func (f *fakeRuns) blockRelaunch() (<-chan struct{}, chan struct{}) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	f.mu.Lock()
	f.relaunchStarted = started
	f.relaunchRelease = release
	f.mu.Unlock()
	return started, release
}

func (f *fakeRuns) blockLaunch() (<-chan struct{}, chan struct{}) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	f.mu.Lock()
	f.launchStarted = started
	f.launchRelease = release
	f.mu.Unlock()
	return started, release
}

func (f *fakeRuns) blockPause() (<-chan struct{}, chan struct{}) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	f.mu.Lock()
	f.pauseStarted = started
	f.pauseRelease = release
	f.mu.Unlock()
	return started, release
}

func (f *fakeRuns) record(call string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	return f.err
}

func (f *fakeRuns) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}
func (f *fakeRuns) setTerminalStopErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.terminalStopErr = err
}

func (f *fakeRuns) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}
func (f *fakeRuns) LaunchOptions() []domain.LaunchOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.LaunchOptions(nil), f.launchOptions...)
}

func (f *fakeRuns) Launch(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode) (*domain.Run, error) {
	return f.LaunchWithOptions(ctx, workspace, member, account, task, harness, mode, domain.LaunchOptions{})
}

func (f *fakeRuns) CheckSharedLaunch(_ context.Context, member, account domain.MemberID, harness string) (scheduler.SharedLaunch, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fmt.Sprintf("%s:%s:%s", member, account, harness)
	return f.sharedLaunches[key], f.sharedRefusals[key], nil
}

func (f *fakeRuns) AgentModels(_ context.Context, member, account domain.MemberID, harness string, refresh bool) (protocol.AgentModelsResult, error) {
	if err := f.record(fmt.Sprintf("models:%s:%s:%s:%t", member, account, harness, refresh)); err != nil {
		return protocol.AgentModelsResult{}, err
	}
	return protocol.AgentModelsResult{Source: protocol.ModelSourceAgent, Models: []protocol.AgentModel{{ID: harness}}}, nil
}

func (f *fakeRuns) CachedAgentModels(_ domain.MemberID, harness string) (protocol.AgentModelsResult, bool) {
	if harness != "claude" && harness != "codex" {
		return protocol.AgentModelsResult{}, false
	}
	return protocol.AgentModelsResult{Source: protocol.ModelSourceAgent, Models: []protocol.AgentModel{{ID: harness}, {ID: "opus"}}}, true
}

func (f *fakeRuns) FallbackLaunchable(context.Context, domain.MemberID, domain.MemberID, domain.Account, string, domain.LaunchMode, domain.Permission) (bool, error) {
	return true, nil
}

func (f *fakeRuns) LoginUsageUnknown(_ context.Context, _ domain.MemberID, login domain.Account, _ string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.perUse[login.Login], nil
}

func (f *fakeRuns) StartLogin(context.Context, domain.WorkspaceID, domain.MemberID, domain.MemberID, string, domain.LaunchMode, domain.Permission) (domain.LoginID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.startLogins) == 0 {
		return "", nil
	}
	login := f.startLogins[0]
	f.startLogins = f.startLogins[1:]
	return login, nil
}

func (f *fakeRuns) LoginPayer(_ context.Context, workspace domain.WorkspaceID, _ domain.MemberID, _ string, _ domain.LaunchMode) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.environmentReads = append(f.environmentReads, workspace)
	if f.environmentPays {
		return "a workspace or server variable signs the agent in", nil
	}
	return "", nil
}

func (f *fakeRuns) DefaultMode(context.Context, domain.MemberID, domain.MemberID, string) (domain.LaunchMode, error) {
	return domain.LaunchACP, nil
}

func (f *fakeRuns) LoginProblem(domain.MemberID, domain.MemberID, string, harness.Profile) (string, bool, error) {
	return f.loginProblem, f.loginProblem != "", nil
}

func (f *fakeRuns) WakeRefusal(agent string, mode domain.LaunchMode) error {
	return harness.WakeRefusal(agent, mode)
}

func (f *fakeRuns) AgentOverridden(name string) bool { return f.overridden[name] }

func (f *fakeRuns) AgentSwitchable(_ context.Context, _, _ domain.MemberID, harness string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.unswitchable[harness], f.switchErr
}

func (f *fakeRuns) LaunchWithOptions(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error) {
	f.mu.Lock()
	f.launchOptions = append(f.launchOptions, opts)
	started, release, admitInto, failAdmitted, noRoom, stalled, stallEnd := f.launchStarted, f.launchRelease, f.admitInto, f.failAdmitted, f.noRoom, f.stalled, f.stallEnd
	f.mu.Unlock()
	if err := f.record(fmt.Sprintf("launch:%s:%s:%s:%s:%s", workspace, member, task, harness, mode)); err != nil {
		return nil, err
	}
	if noRoom != nil {
		return nil, noRoom
	}
	if stalled != nil {
		stalled <- struct{}{}
		<-stallEnd
		return nil, errors.New("the server was killed")
	}
	run := &domain.Run{
		ID: "run_new", WorkspaceID: workspace, MemberID: member, AccountMemberID: account,
		Task: task, Harness: harness, Mode: mode, Status: domain.RunQueued,
		CreatedAt: time.Now().UTC(), Fallback: opts.Fallback, Limits: opts.Limits, InPerson: domain.InPersonFrom(ctx),
	}
	if opts.RequestedAccount != account {
		run.RequestedAccountMemberID = opts.RequestedAccount
	}
	if opts.Base != nil {
		run.BaseCommit, run.BaseSource = opts.Base.Commit, opts.Base.Source
	}
	if admitInto != nil {
		create := admitInto.CreateRun
		if opts.Intent {
			run.ID, create = opts.ReservedRunID, admitInto.CreateRunForIntent
		}
		if err := create(ctx, run); err != nil {
			return nil, err
		}
		if opts.Created != nil {
			opts.Created(run.ID)
		}
		opts.Admitted()
		if failAdmitted != nil {
			return nil, failAdmitted
		}
	}
	if release != nil {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return run, nil
}

func (f *fakeRuns) ContainerAddr(_ context.Context, run domain.RunID) (string, error) {
	if err := f.record(fmt.Sprintf("container-addr:%s", run)); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.containerAddr, nil
}

func (f *fakeRuns) TerminalContainerAddr(_ context.Context, member domain.MemberID) (string, error) {
	if err := f.record(fmt.Sprintf("terminal-container-addr:%s", member)); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.terminalAddrErr != nil {
		return "", f.terminalAddrErr
	}
	return f.terminalAddr, nil
}

func (f *fakeRuns) setTerminalAddr(addr string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.terminalAddr = addr
}

func (f *fakeRuns) Kill(_ context.Context, run domain.RunID, actor domain.MemberID) error {
	return f.record(fmt.Sprintf("kill:%s:%s", run, actor))
}

func (f *fakeRuns) TryHoldOwnership(run domain.RunID) (func(), bool) {
	f.mu.Lock()
	onHold := f.onHold
	f.mu.Unlock()
	if onHold == nil {
		return func() {}, true
	}
	return onHold(run)
}

func (f *fakeRuns) MoveHelperOut(_ context.Context, run domain.RunID) error {
	f.mu.Lock()
	onMove := f.onMove
	f.mu.Unlock()
	if onMove == nil {
		return nil
	}
	return onMove(run)
}

func (f *fakeRuns) RevokeHandedOffPack(_ context.Context, run domain.RunID) error {
	f.mu.Lock()
	onRevoke := f.onRevoke
	f.mu.Unlock()
	if onRevoke == nil {
		return nil
	}
	return onRevoke(run)
}

func (f *fakeRuns) ClearWithdrawnPacks(_ context.Context, workspace domain.WorkspaceID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleared = append(f.cleared, workspace)
}

func (f *fakeRuns) RevokeAccount(owner, grantee domain.MemberID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revokes = append(f.revokes, string(owner)+":"+string(grantee))
}

func (f *fakeRuns) Revokes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.revokes)
}

func (f *fakeRuns) Release(_ context.Context, run domain.RunID, actor domain.MemberID) error {
	return f.record(fmt.Sprintf("release:%s:%s", run, actor))
}

func (f *fakeRuns) ReleaseSandbox(_ context.Context, run domain.RunID, actor domain.MemberID, sandbox string) error {
	return f.record(fmt.Sprintf("release:%s:%s:%s", run, actor, sandbox))
}

func (f *fakeRuns) DeleteRun(_ context.Context, run domain.RunID, actor domain.MemberID) error {
	return f.record(fmt.Sprintf("delete:%s:%s", run, actor))
}

// SetArchived returns a canned run; the real behavior is tested in
// internal/scheduler/archive_test.go.
func (f *fakeRuns) SetArchived(_ context.Context, run domain.RunID, actor domain.MemberID, archived bool) (*domain.Run, error) {
	if err := f.record(fmt.Sprintf("archive:%s:%s:%v", run, actor, archived)); err != nil {
		return nil, err
	}
	out := &domain.Run{
		ID: run, WorkspaceID: "ws", MemberID: actor,
		Task: "t", Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunMerged, CreatedAt: time.Now().UTC(),
	}
	if archived {
		now := time.Now().UTC()
		out.ArchivedAt = &now
	}
	return out, nil
}

// Seen returns a canned run; the real behavior is tested in
// internal/scheduler/reported_test.go.
func (f *fakeRuns) Seen(_ context.Context, run domain.RunID, actor domain.MemberID) (*domain.Run, error) {
	if err := f.record(fmt.Sprintf("seen:%s:%s", run, actor)); err != nil {
		return nil, err
	}
	return &domain.Run{
		ID: run, WorkspaceID: "ws", MemberID: actor,
		Task: "t", Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunCompleted, CreatedAt: time.Now().UTC(),
	}, nil
}

// Review refuses a reportedOnly complete of a live run whose success does
// not await review, reading the run from reviewFrom as the scheduler does.
func (f *fakeRuns) Review(ctx context.Context, run domain.RunID, actor domain.MemberID, action string, reportedOnly bool) (*domain.Run, error) {
	if err := f.record(fmt.Sprintf("review:%s:%s:%s:%t", run, actor, action, reportedOnly)); err != nil {
		return nil, err
	}
	if reportedOnly && action == protocol.RunReviewComplete && f.reviewFrom != nil {
		r, err := f.reviewFrom.GetRun(ctx, run)
		if err != nil {
			return nil, err
		}
		if r.Status.Live() && r.Review != domain.ReviewReady {
			return nil, scheduler.ErrReviewNotReported
		}
	}
	return &domain.Run{
		ID: run, WorkspaceID: "ws", MemberID: actor,
		Task: "t", Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunCompleted, Review: domain.ReviewAccepted, CreatedAt: time.Now().UTC(),
	}, nil
}

func (f *fakeRuns) ReviewFinished(_ context.Context, run domain.RunID, actor domain.MemberID, awaiting []domain.RunReview, confirmed func(paused bool) error) (*domain.Run, error) {
	f.mu.Lock()
	answer, paused := f.reviewFinished, f.paused[run]
	f.mu.Unlock()
	if answer != nil {
		return answer(run, awaiting, confirmed)
	}
	if err := confirmed(paused); err != nil {
		return nil, err
	}
	if err := f.record(fmt.Sprintf("review-finished:%s:%s", run, actor)); err != nil {
		return nil, err
	}
	return &domain.Run{ID: run, MemberID: actor, Status: domain.RunCompleted, Review: domain.ReviewAccepted}, nil
}

func (f *fakeRuns) Pause(_ context.Context, run domain.RunID, actor domain.MemberID) error {
	f.mu.Lock()
	started, release := f.pauseStarted, f.pauseRelease
	f.mu.Unlock()
	if release != nil {
		started <- struct{}{}
		<-release
	}
	return f.record(fmt.Sprintf("pause:%s:%s", run, actor))
}

func (f *fakeRuns) Resume(_ context.Context, run domain.RunID, actor domain.MemberID) error {
	err := f.record(fmt.Sprintf("resume:%s:%s", run, actor))
	f.build()
	return cmp.Or(err, f.releasing(run))
}

// releasing is what the scheduler answers a person's start of run while its
// sandbox is being released, once it recorded that a new one starts after.
func (f *fakeRuns) releasing(run domain.RunID) error {
	if f.Sandbox(run).State == protocol.SandboxReleasing {
		return fmt.Errorf("%w: the session's sandbox is being released", scheduler.ErrInvalidTransition)
	}
	return nil
}

// build waits as a call that builds a sandbox does, while building is set.
func (f *fakeRuns) build() {
	f.mu.Lock()
	building := f.building
	f.mu.Unlock()
	if building != nil {
		<-building
	}
}

func (f *fakeRuns) Liveness(domain.RunID) (domain.RunLiveness, bool) {
	return domain.RunLiveness{}, false
}

func (f *fakeRuns) Machine(context.Context) scheduler.MachineStatus { return scheduler.MachineStatus{} }

func (f *fakeRuns) VMs() domain.VMCounts { return domain.VMCounts{} }

func (f *fakeRuns) AwakeSessions() []domain.AwakeSession { return f.awake }

func (f *fakeRuns) StartWaits(_ context.Context, queue string, ask domain.StartAsk) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startWaits = append(f.startWaits, queue+" "+string(ask.Run))
	return nil
}

func (f *fakeRuns) StartLeft(queue string, run domain.RunID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startLeft = append(f.startLeft, queue+" "+string(run))
}

func (f *fakeRuns) StartOrder(_ context.Context, _ string, asks []domain.StartAsk) ([]domain.RunID, error) {
	ids := make([]domain.RunID, len(asks))
	for i, ask := range asks {
		ids[i] = ask.Run
	}
	if f.startOrder != nil {
		return f.startOrder(ids), nil
	}
	return ids, nil
}

func (f *fakeRuns) ApplyAwakeSettings(context.Context) error { return f.applyAwakeErr }

func (f *fakeRuns) FinalizeBranch(_ context.Context, run domain.RunID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "finalize-branch:"+string(run))
	return nil
}

func (f *fakeRuns) HomeLockHolders(_ context.Context, member domain.MemberID, target *os.File) ([]scheduler.HomeLock, []hostproc.Lock, error) {
	f.mu.Lock()
	f.homeLockAsks = append(f.homeLockAsks, string(member)+":"+filepath.Base(target.Name()))
	gate, entered := f.homeLockGate, f.homeLockEntered
	f.mu.Unlock()
	if gate != nil {
		entered <- struct{}{}
		<-gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.homeLocks, f.homeLocksUnknown, f.homeLocksErr
}

func (f *fakeRuns) CaptureLaunchBase(context.Context, domain.WorkspaceID, string) (domain.LaunchBase, error) {
	return domain.LaunchBase{Commit: "0123456789abcdef0123456789abcdef01234567", Source: "local", CheckedAt: time.Now().UTC()}, nil
}

func (f *fakeRuns) Paused(run domain.RunID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paused[run]
}

func (f *fakeRuns) Sleep(run domain.RunID) scheduler.SleepState {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := scheduler.SleepState{ConversationError: f.conversationErrs[run]}
	if since, ok := f.asleep[run]; ok {
		state.AsleepSince = &since
	}
	return state
}

func (f *fakeRuns) OpenConversation(_ context.Context, run domain.RunID, actor domain.MemberID, anew bool) (bool, error) {
	if f.onOpen != nil {
		f.onOpen()
	}
	if f.openErr != nil {
		return false, f.openErr
	}
	return !anew, f.record(fmt.Sprintf("conversation:%s:%s:%t", run, actor, anew))
}

func (f *fakeRuns) WakeRun(_ context.Context, run domain.RunID, _ domain.MemberID) error {
	f.mu.Lock()
	f.woken = append(f.woken, run)
	f.mu.Unlock()
	f.build()
	return f.releasing(run)
}
func (f *fakeRuns) SettleSleep(context.Context, domain.RunID) error {
	if f.onSettle != nil {
		f.onSettle()
	}
	return nil
}

func (f *fakeRuns) HoldRunAwake(_ context.Context, run domain.RunID) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held = append(f.held, run)
	return func() {}, nil
}

func (f *fakeRuns) HoldRunConnection(_ context.Context, run domain.RunID) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected = append(f.connected, run)
	return func() {}, nil
}

func (f *fakeRuns) NoteUse(run domain.RunID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.used = append(f.used, run)
}

func (f *fakeRuns) NoteWork(run domain.RunID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.worked = append(f.worked, run)
}

func (f *fakeRuns) uses() []domain.RunID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.used)
}

func (f *fakeRuns) NoteTyping(run domain.RunID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.typed = append(f.typed, run)
}

func (f *fakeRuns) Cause(domain.RunID, domain.RunActivity) events.RunStatusCause { return "" }
func (f *fakeRuns) InputOpened(run domain.RunID) map[domain.RunInputRequest]time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opened[run]
}

func (f *fakeRuns) Stalled(run domain.RunID, _ domain.RunActivity) domain.Stall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stalls[run]
}
func (f *fakeRuns) UsageLimited(domain.RunID) bool { return false }

func (f *fakeRuns) Warning(run domain.RunID, _ domain.RunActivity) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.warnings[run]
}

func (f *fakeRuns) Wait(domain.RunID, domain.RunActivity) *domain.RunWait { return nil }

func (f *fakeRuns) PendingInputs(run domain.RunID) []domain.RunInputRequest {
	if hook := f.beforeInputs.Swap(nil); hook != nil {
		(*hook)()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	inputs := slices.Clone(f.sudo[run])
	for _, r := range f.acpPending[run] {
		in := domain.RunInputRequest{ID: r.ID, SessionID: "s1", Kind: "question"}
		if r.Kind == acphost.RequestPermission {
			in.Kind = "permission"
		}
		inputs = append(inputs, in)
	}
	return inputs
}

func (f *fakeRuns) DecideSudo(_ context.Context, run domain.RunID, request string, allow bool, member domain.MemberID) error {
	f.mu.Lock()
	i := slices.IndexFunc(f.sudo[run], func(r domain.RunInputRequest) bool { return r.ID == request })
	if i >= 0 {
		f.sudo[run] = slices.Delete(f.sudo[run], i, i+1)
	}
	f.mu.Unlock()
	if i < 0 {
		return scheduler.ErrSudoNotPending
	}
	return f.record(fmt.Sprintf("sudo:%s:%s:%v:%s", run, request, allow, member))
}

func (f *fakeRuns) InputState(run domain.RunID) ([]domain.RunInputRequest, bool) {
	inputs := f.PendingInputs(run)
	f.mu.Lock()
	defer f.mu.Unlock()
	return inputs, f.paused[run] || f.exiting[run]
}

func (f *fakeRuns) setPaused(run domain.RunID, paused bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.paused == nil {
		f.paused = map[domain.RunID]bool{}
	}
	f.paused[run] = paused
}

func (f *fakeRuns) Inject(_ context.Context, run domain.RunID, actor domain.MemberID, prompt domain.AgentPrompt, _ bool, _ func(error)) (string, error) {
	return "", f.record(fmt.Sprintf("inject:%s:%s:%s", run, actor, prompt.TextWithAttachments()))
}

func (f *fakeRuns) ReadACPImage(run domain.RunID, id string) ([]byte, string, error) {
	return f.readACPImage(run, id)
}

func (f *fakeRuns) ReadImage(ctx context.Context, run domain.RunID, reference string) ([]byte, string, error) {
	f.mu.Lock()
	readImage := f.readImage
	f.mu.Unlock()
	if readImage == nil {
		return nil, "", errors.New("sshd test: image data is not configured")
	}
	return readImage(ctx, run, reference)
}

func (f *fakeRuns) RecordHandoffOperation(_ context.Context, run domain.RunID, from domain.MemberID, operationID string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.handoffOps == nil {
		f.handoffOps = map[string]bool{}
	}
	if !f.handoffOps[operationID] {
		f.handoffOps[operationID] = true
		f.calls = append(f.calls, fmt.Sprintf("handoff-operation:%s:%s", run, from))
	}
	return nil
}

func (*fakeRuns) ValidateLaunch(context.Context, domain.MemberID, domain.MemberID, string, domain.LaunchMode, string, string) error {
	return nil
}

func (f *fakeRuns) RefreshMemberCoAuthors(_ context.Context, member domain.MemberID) {
	_ = f.record(fmt.Sprintf("refresh-coauthors:%s", member))
}

func (f *fakeRuns) CloseRun(_ context.Context, run domain.RunID, actor domain.MemberID, outcome domain.RunStatus) error {
	return f.record(fmt.Sprintf("close:%s:%s:%s", run, actor, outcome))
}

func (f *fakeRuns) DiscardKept(_ context.Context, run domain.RunID, actor domain.MemberID) error {
	return f.record(fmt.Sprintf("discard:%s:%s", run, actor))
}

func (f *fakeRuns) Sandbox(run domain.RunID) scheduler.SandboxState {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sandbox, ok := f.sandboxes[run]; ok {
		return sandbox
	}
	return scheduler.SandboxState{State: protocol.SandboxAwake}
}

// noSandbox makes run a session the scheduler holds open with no sandbox.
func (f *fakeRuns) noSandbox(run domain.RunID, sandbox scheduler.SandboxState) {
	released := time.Now().UTC().Format(time.RFC3339Nano)
	sandbox.ReleasedAt = &released
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sandboxes == nil {
		f.sandboxes = map[domain.RunID]scheduler.SandboxState{}
	}
	f.sandboxes[run] = sandbox
}

func (f *fakeRuns) ResumeSession(ctx context.Context, run domain.RunID, actor domain.MemberID, opts scheduler.ResumeOptions) (*domain.Run, error) {
	if opts.Allowed != nil && f.rows != nil {
		ended, err := f.rows.GetRun(ctx, run)
		if err != nil {
			return nil, err
		}
		if err = opts.Allowed(ended); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	f.resumed = opts
	f.mu.Unlock()
	if err := f.record(fmt.Sprintf("relaunch:%s:%s", run, actor)); err != nil {
		return nil, err
	}
	f.mu.Lock()
	started, release := f.relaunchStarted, f.relaunchRelease
	f.mu.Unlock()
	if release != nil {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &domain.Run{
		ID: run, WorkspaceID: "ws", MemberID: actor,
		Task: "t", Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunRunning, CreatedAt: time.Now().UTC(),
	}, nil
}

func (f *fakeRuns) StopRunShellTab(_ context.Context, run domain.RunID, tab string) error {
	return f.record(fmt.Sprintf("run-shell-stop:%s:%s", run, tab))
}
func (f *fakeRuns) EnsureTerminal(ctx context.Context, member domain.MemberID) (*domain.Terminal, error) {
	if err := f.record(fmt.Sprintf("terminal:%s", member)); err != nil {
		return nil, err
	}
	f.mu.Lock()
	started, release := f.terminalStarted, f.terminalRelease
	f.mu.Unlock()
	if release != nil {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &domain.Terminal{Member: member, ContainerID: "terminal-container", Image: "standard", StartedAt: time.Now().UTC()}, nil
}

func (f *fakeRuns) EnsureTerminalTab(_ context.Context, member domain.MemberID, tab string, cols, rows uint) error {
	return f.record(fmt.Sprintf("terminal-tab:%s:%s:%d:%d", member, tab, cols, rows))
}

func (f *fakeRuns) StartAssistantLogin(_ context.Context, member domain.MemberID, agent string, cols, rows uint) (ptyhost.SessionKey, error) {
	return ptyhost.AssistantLoginSession(member, agent), f.record(fmt.Sprintf("assistant-login:%s:%s:%d:%d", member, agent, cols, rows))
}

func (f *fakeRuns) EndAssistantLogin(_ context.Context, member domain.MemberID, agent string) error {
	return f.record(fmt.Sprintf("assistant-login-end:%s:%s", member, agent))
}

func (f *fakeRuns) StopTerminal(_ context.Context, member domain.MemberID) error {
	if err := f.record(fmt.Sprintf("terminal-stop:%s", member)); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.terminalStopErr
}

func (f *fakeRuns) ForgetOMPAccount(ctx context.Context, _ domain.MemberID) {
	if f.whileForgettingOMPAccount != nil {
		f.whileForgettingOMPAccount(ctx)
	}
}

func (f *fakeRuns) SpareAhead(domain.MemberID, domain.WorkspaceID) {}

func (f *fakeRuns) DropSpares(_ context.Context, member domain.MemberID, wait bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("drop-spares:%s:%t", member, wait))
}

func (f *fakeRuns) WithStoppedTerminal(ctx context.Context, member domain.MemberID, afterStop func() error) error {
	if err := f.StopTerminal(ctx, member); err != nil {
		return err
	}
	if f.whileTerminalStopped != nil {
		f.whileTerminalStopped()
	}
	return afterStop()
}

func (f *fakeRuns) TerminalStatus(_ context.Context, member domain.MemberID) (domain.TerminalStatus, error) {
	if err := f.record(fmt.Sprintf("terminal-status:%s", member)); err != nil {
		return domain.TerminalStatus{}, err
	}
	return domain.TerminalStatus{}, nil
}

func (f *fakeRuns) ExecTerminal(_ context.Context, member domain.MemberID, command string) (int, string, string, error) {
	if err := f.record(fmt.Sprintf("terminal-exec:%s:%s", member, command)); err != nil {
		return 0, "", "", err
	}
	return 3, "out\n", "err\n", nil
}

func (f *fakeRuns) SaveEnvironment(_ context.Context, member domain.MemberID) (string, error) {
	if err := f.record(fmt.Sprintf("env-save:%s", member)); err != nil {
		return "", err
	}
	return "aether/member-" + string(member) + ":1", nil
}

func (f *fakeRuns) ResetEnvironment(_ context.Context, member domain.MemberID) error {
	return f.record(fmt.Sprintf("env-reset:%s", member))
}

func (f *fakeRuns) DraftEnvironment(_ context.Context, member domain.MemberID) (string, error) {
	if err := f.record(fmt.Sprintf("env-draft:%s", member)); err != nil {
		return "", err
	}
	return "#!/bin/sh\nset -e\n# drafted for " + string(member) + "\n", nil
}

func (f *fakeRuns) InstallAgent(_ context.Context, member domain.MemberID, command string) (string, int, error) {
	if err := f.record(fmt.Sprintf("agent-install:%s:%s", member, command)); err != nil {
		return "", 0, err
	}
	return "installed", 0, nil
}
func (f *fakeRuns) DefineAgent(_ context.Context, member domain.MemberID, name string, credentialPaths []string, store func() error) error {
	if err := f.record(fmt.Sprintf("agent-define:%s:%s:%s", member, name, strings.Join(credentialPaths, ","))); err != nil {
		return err
	}
	return store()
}
func (f *fakeRuns) RemoveAgent(_ context.Context, member domain.MemberID, executables []string) ([]string, error) {
	if err := f.record(fmt.Sprintf("agent-remove:%s:%s", member, strings.Join(executables, ","))); err != nil {
		return nil, err
	}
	return nil, nil
}

func (f *fakeRuns) SaveTerminalImage(_ context.Context, actor domain.MemberID, run domain.RunID, extension string, data []byte) (string, error) {
	if err := f.record(fmt.Sprintf("terminal-image:%s:%s:%s:%d", actor, run, extension, len(data))); err != nil {
		return "", err
	}
	return "/root/.aether/terminal-images/image-test" + extension, nil
}

func (f *fakeRuns) SaveTerminalFile(_ context.Context, actor domain.MemberID, run domain.RunID, name string, data []byte) (string, error) {
	if err := f.record(fmt.Sprintf("terminal-file:%s:%s:%s:%d", actor, run, name, len(data))); err != nil {
		return "", err
	}
	return "/root/.aether/terminal-files/" + strings.Repeat("0", 32) + "/" + name, nil
}

func (f *fakeRuns) ConnectGitHub(_ context.Context, member domain.MemberID) (domain.GitHubConnection, error) {
	if err := f.record(fmt.Sprintf("github-connect:%s", member)); err != nil {
		return domain.GitHubConnection{}, err
	}
	return domain.GitHubConnection{
		Login:       "octocat",
		SigningKey:  "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample cloudfield " + string(member),
		Fingerprint: "SHA256:Zm9vYmFyZm9vYmFyZm9vYmFyZm9vYmFyZm9vYmFyZm8",
	}, nil
}

// The answer is deliberately over-populated - a real one never carries
// both SavedImage and AdminRemedy - so every field of the wire mapping has
// a distinct value to be pinned against.
func (f *fakeRuns) ProbeGitHubCLI(_ context.Context, member domain.MemberID) (domain.GitHubCLI, error) {
	if err := f.record(fmt.Sprintf("github-probe:%s", member)); err != nil {
		return domain.GitHubCLI{}, err
	}
	return domain.GitHubCLI{
		Status:      domain.GitHubCLIOutdated,
		Version:     "2.45.0",
		Minimum:     "2.81.0",
		Detail:      "gh version 2.45.0",
		Image:       "ghcr.io/3xdevops/aether-standard:latest",
		SavedImage:  "aether/member-" + string(member) + ":1",
		Path:        "/root/.local/bin/gh",
		Remedy:      "aether env reset",
		AdminRemedy: "docker pull ghcr.io/3xdevops/aether-standard:latest",
	}, nil
}

func (f *fakeRuns) HoldShell() func() { return func() {} }

// QueuedBehindTurn lists what a test set in behind, and counts the reads.
func (f *fakeRuns) QueuedBehindTurn(domain.RunID) []acphost.Behind {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.behindReads++
	var queue []acphost.Behind
	for tag, b := range f.behind {
		b.Tag = tag
		queue = append(queue, b)
	}
	return queue
}

type testEnv struct {
	srv   *Server
	addr  string
	store store.Store
	// db is the store under the test's view of it: store is
	// storetest.Unscoped unless the env was built by newScopedTestEnv.
	db          *store.DB
	bus         events.Bus
	git         *fakeGit
	pty         *fakePTY
	runs        *fakeRuns
	member      *domain.Member
	signer      ssh.Signer
	ws          *domain.Workspace
	run         *domain.Run
	serveCancel context.CancelFunc
	// joinSecrets maps an invitation id to the join secret of its link.
	joinSecrets *sync.Map
}

// testDBOK is the *store.DB behind a Config's Store, through
// storetest.Unscoped.
func testDBOK(st store.Store) (*store.DB, bool) {
	switch v := st.(type) {
	case *store.DB:
		return v, true
	case storetest.Unscoped:
		return v.DB, true
	}
	return nil, false
}

func testDB(st store.Store) *store.DB {
	db, _ := testDBOK(st)
	return db
}

func newSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	return signer
}

func newTestEnv(t *testing.T, mod func(*Config)) *testEnv {
	t.Helper()
	return newTestEnvWithSigner(t, mod, newSigner(t))
}

// newFreshTestEnv uses an unseeded store, for a server with no member yet.
func newFreshTestEnv(t *testing.T, mod func(*Config)) *testEnv {
	t.Helper()
	return buildTestEnv(t, mod, newSigner(t), false, false)
}

func newTestEnvWithSigner(t *testing.T, mod func(*Config), signer ssh.Signer) *testEnv {
	t.Helper()
	return buildTestEnv(t, mod, signer, true, false)
}

// newScopedTestEnv is newTestEnv with workspace-scoped access enforced:
// members reach only the workspaces they own or were granted. The seeded
// member is a super admin.
func newScopedTestEnv(t *testing.T, mod func(*Config)) *testEnv {
	t.Helper()
	return buildTestEnv(t, mod, newSigner(t), true, true)
}

// buildTestEnv builds a server on a fresh store. Unless scoped, the server
// sees it through storetest.Unscoped, so tests written before workspace
// access existed keep every member reaching every workspace.
// testSealing is the one turn every test server shares to encrypt or open
// a sign-ins file: each takes 256 MiB, which the race detector multiplies,
// so tests in parallel ran out of memory under -race.
var testSealing = make(chan struct{}, 1)

// roomyCloseLimits never run out, so what a test's close check warns of does
// not depend on how busy the machine is.
var roomyCloseLimits = closeLimits{session: 10 * time.Minute, request: 10 * time.Minute, finished: 10 * time.Minute,
	fetch: time.Minute, pullRequests: time.Minute}

func buildTestEnv(t *testing.T, mod func(*Config), signer ssh.Signer, seed, scoped bool) *testEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.Open(filepath.Join(dir, "aether.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		t.Fatalf("bus: %v", err)
	}
	t.Cleanup(func() { _ = bus.Close() })

	var view store.Store = storetest.Unscoped{DB: db}
	if scoped {
		view = db
	}
	e := &testEnv{
		store:       view,
		db:          db,
		bus:         bus,
		git:         &fakeGit{},
		pty:         &fakePTY{resumeID: "fake-pty"},
		runs:        &fakeRuns{rows: view},
		signer:      signer,
		joinSecrets: new(sync.Map),
	}

	if seed {
		e.member = &domain.Member{DisplayName: "Ada", Color: "#e6194b", Role: domain.RoleAdmin}
		if scoped {
			e.member.Role = domain.RoleSuperAdmin
		}
		if cerr := storetest.GitHubMember(ctx, db, e.member, e.signer.PublicKey()); cerr != nil {
			t.Fatalf("create member: %v", cerr)
		}
		e.ws = &domain.Workspace{Name: "proj", BaseBranch: "main", Environment: domain.WorkspaceEnvironment{}}
		if cerr := db.CreateWorkspace(ctx, e.ws); cerr != nil {
			t.Fatalf("create workspace: %v", cerr)
		}
		e.run = &domain.Run{
			WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "do things",
			Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning,
			Branch: "aether/run-x-do-things",
		}
		if cerr := db.CreateRun(ctx, e.run); cerr != nil {
			t.Fatalf("create run: %v", cerr)
		}
	}

	cfg := Config{
		Addr:        "127.0.0.1:0",
		HostKeyPath: filepath.Join(dir, "ssh", "host_ed25519_key"),
		Store:       view,
		Bus:         bus,
		Git:         e.git,
		PTY:         e.pty,
		Runs:        e.runs,
		closeLimits: roomyCloseLimits,
	}
	cfg.Services.Rooms = &persistentRoomService{db: db}
	if mod != nil {
		mod(&cfg)
	}
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv.sealing = testSealing
	e.srv = srv
	serveCtx, cancel := context.WithCancel(context.Background())
	e.serveCancel = cancel
	done := make(chan error, 1)
	go func() { done <- srv.Serve(serveCtx) }()
	t.Cleanup(func() {
		cancel()
		_ = srv.Close()
		<-done
	})
	deadline := time.Now().Add(5 * time.Second)
	for srv.Addr() == nil {
		if time.Now().After(deadline) {
			t.Fatal("server did not start listening")
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.addr = srv.Addr().String()
	return e
}

func (e *testEnv) dialWith(signer ssh.Signer, banner *strings.Builder) (*ssh.Client, error) {
	cfg := &ssh.ClientConfig{
		User:            "aether",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}
	if banner != nil {
		cfg.BannerCallback = func(message string) error {
			banner.WriteString(message)
			return nil
		}
	}
	return ssh.Dial("tcp", e.addr, cfg)
}

func (e *testEnv) dial(t *testing.T) *ssh.Client {
	t.Helper()
	client, err := e.dialWith(e.signer, nil)
	if err != nil {
		t.Fatalf("ssh dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

type subsystemPipe struct {
	io.Reader
	stdin io.WriteCloser
	sess  *ssh.Session
}

func (p *subsystemPipe) Write(b []byte) (int, error) { return p.stdin.Write(b) }
func (p *subsystemPipe) CloseWrite() error           { return p.stdin.Close() }
func (p *subsystemPipe) Close() error {
	_ = p.stdin.Close()
	return p.sess.Close()
}

func openSubsystem(t *testing.T, client *ssh.Client, name string, setup func(*ssh.Session) error) *subsystemPipe {
	t.Helper()
	sess, err := client.NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	if setup != nil {
		if serr := setup(sess); serr != nil {
			t.Fatalf("session setup: %v", serr)
		}
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := sess.RequestSubsystem(name); err != nil {
		t.Fatalf("subsystem %s: %v", name, err)
	}
	p := &subsystemPipe{Reader: stdout, stdin: stdin, sess: sess}
	t.Cleanup(func() { _ = p.Close() })
	return p
}
func TestWriteGateAllowsNonRunSessionKeys(t *testing.T) {
	t.Parallel()
	gate := NewWriteGate(nil)
	if err := gate(t.Context(), "member", ptyhost.TerminalSession("member", "main")); err != nil {
		t.Fatalf("terminal session gate = %v, want nil", err)
	}
	if err := gate(t.Context(), "member", ptyhost.RunShellSession("run", "shell")); err != nil {
		t.Fatalf("run-shell session gate = %v, want nil", err)
	}
}
