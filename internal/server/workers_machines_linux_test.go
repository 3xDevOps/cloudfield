//go:build linux

package server

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workerlifecycle"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// withdrawals is a server's own fleet as it takes a machine's assignment
// away: before runs just before a withdrawal is kept.
type withdrawals struct {
	stopped string
	at      map[string]time.Time
	before  func()
	// asked, where set, runs at each Withdrawn.
	asked func()
}

func (w *withdrawals) Withdraw(_ context.Context, machine string, at time.Time, sessionsStopped bool) error {
	w.before()
	if _, ok := w.at[machine]; !ok {
		w.at[machine] = at
		if sessionsStopped {
			w.stopped = machine
		}
	}
	return nil
}

func (w *withdrawals) Withdrawn(machine string) (time.Time, bool, bool, error) {
	if w.asked != nil {
		w.asked()
	}
	at, ok := w.at[machine]
	return at, w.stopped == machine, ok, nil
}

// joinWorkers makes the two workers of c machines joined to its server, and
// its session one that was given to w0. No machine joins under a name of
// its own choice, so the rows are written here.
func joinWorkers(t *testing.T, c *parkedCase) *withdrawals {
	t.Helper()
	raw, err := sql.Open("sqlite", StorePath(c.e.dir))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err = raw.Exec(`DROP TRIGGER hosts_not_a_worker;
		INSERT INTO hosts (id, name, public_key, mode, joined_at) VALUES ('w0', 'big-1', 'k0', 'on', 1), ('w1', 'big-2', 'k1', 'on', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`INSERT INTO run_machines (run_id, machine, chosen_at) VALUES (?, 'w0', 1)`, c.id); err != nil {
		t.Fatal(err)
	}
	fleet := &withdrawals{at: map[string]time.Time{}, before: func() {}}
	c.e.s.joined, c.e.s.fleet = true, fleet
	c.lost.set(func(l *linkEnd) {
		l.listed = []*hostpb.VMState{{RunId: c.id, Generation: 1, Booted: true, UnitActive: true}}
	})
	return fleet
}

// sendState answers each export with a running sandbox's state disk of the
// bytes data gives.
func sendState(s *workerSessions, data func() string) func(ssh.NewChannel, linkwire.ExportAsk) {
	return func(nc ssh.NewChannel, ask linkwire.ExportAsk) {
		ch, requests, err := nc.Accept()
		if err != nil {
			return
		}
		defer func() { _ = ch.Close() }()
		go ssh.DiscardRequests(requests)
		state := data()
		raw, err := json.Marshal(linkwire.ExportHeader{
			Kind: ask.Kind, StateName: s.state.Dir, StateTarget: s.state.Target, Instance: "vm", Size: int64(len(state)),
			Inventory: workerrelease.Inventory{Worker: "w0", Booted: true, Wake: 1, Disk: sha256.Sum256([]byte(state))},
		})
		if err != nil || binary.Write(ch, binary.BigEndian, uint32(len(raw))) != nil {
			return
		}
		if _, err = ch.Write(raw); err != nil {
			return
		}
		lines := bufio.NewReader(ch)
		line, err := linkwire.ReadExportLine(lines)
		if err == nil && line.Body {
			if _, err = io.WriteString(ch, state); err != nil {
				return
			}
			line, err = linkwire.ReadExportLine(lines)
		}
		if err == nil && line.OK {
			_, _ = ch.Write([]byte{linkwire.ExportEnded})
		}
	}
}

// removing is a joined machine with one running session, whose disk
// changes at every export and whose checkout files copies.
type removing struct {
	*parkedCase
	t     *testing.T
	s     *workerSessions
	fleet *withdrawals
	files func() (leftOut []string, err error)
}

func newRemoving(t *testing.T) *removing {
	t.Helper()
	c := newRunningLinkCase(t)
	r := &removing{parkedCase: c, t: t, s: c.e.s, fleet: joinWorkers(t, c), files: func() ([]string, error) { return nil, nil }}
	exports := 0
	c.lost.set(func(l *linkEnd) {
		l.export = sendState(r.s, func() string {
			exports++
			return fmt.Sprintf("conversation %d", exports)
		})
	})
	r.s.saveFiles = func(context.Context, *domain.Run, artifact.Capture, artifact.Digest) ([]string, error) {
		return r.files()
	}
	return r
}

func (r *removing) paused() bool {
	r.lost.mu.Lock()
	defer r.lost.mu.Unlock()
	return r.lost.listed[0].GetPaused()
}

// asItWas fails the test unless the machine takes sessions and has its own
// running, with nothing withdrawn and no note left.
func (r *removing) asItWas(when string) {
	r.t.Helper()
	h, err := r.s.db.GetHost(r.ctx, "w0")
	if err != nil || h.RemovedAt != nil || h.Mode != domain.HostOn || len(r.fleet.at) != 0 {
		r.t.Fatalf("%s: the machine is %+v, %v, withdrawn %v", when, h, err, r.fleet.at)
	}
	if r.paused() || r.s.lifecycle.Busy(r.run) || r.s.removing.of("w0") {
		r.t.Fatalf("%s: paused %v, busy %v, being removed %v", when, r.paused(), r.s.lifecycle.Busy(r.run), r.s.removing.of("w0"))
	}
	if _, err = os.Stat(r.s.removalPath("w0")); !errors.Is(err, fs.ErrNotExist) {
		r.t.Fatalf("%s: the note of the removal: %v; want none", when, err)
	}
}

func unsavedNames(err error, run string) bool {
	var refusal *protocol.Error
	return errors.As(err, &refusal) && refusal.Code == protocol.CodeInvalidState &&
		strings.Contains(string(refusal.Data), protocol.ErrorReasonUnsavedSessions) && strings.Contains(refusal.Message, run)
}

// A machine is removed without force once each of its sessions stands still
// and is kept whole, and is put back as it was otherwise.
func TestAMachineIsRemovedOnceItsSessionsAreSavedWhole(t *testing.T) {
	r := newRemoving(t)
	for when, files := range map[string]func() ([]string, error){
		"a checkout that is not copied":     func() ([]string, error) { return nil, errors.New("no copy") },
		"work of a kind that is not copied": func() ([]string, error) { return []string{"changes in a submodule"}, nil },
	} {
		r.files = files
		if err := r.s.machineGone(r.ctx, "", protocol.HostRemoveParams{HostID: "w0"}); !unsavedNames(err, r.id) {
			t.Fatalf("%s: the removal answered %v; want the session named as unsaved", when, err)
		}
		r.asItWas(when)
	}

	at := "copied"
	check := func() {
		h, err := r.s.db.GetHost(r.ctx, "w0")
		if err != nil || h.Mode != domain.HostOff || !r.s.removing.of("w0") || !r.paused() {
			t.Errorf("%s: the machine is %+v, %v, and the session paused %v; want it to take none and hold its own", at, h, err, r.paused())
		}
		if err = r.s.lifecycle.Resume(r.ctx, r.run); !errors.Is(err, workerlifecycle.ErrState) {
			t.Errorf("%s: a resume of the session = %v; want it refused", at, err)
		}
		if err = r.s.eligible(r.ctx, "w0"); err == nil {
			t.Errorf("%s: the machine may make a sandbox", at)
		}
	}
	r.files = func() ([]string, error) {
		check()
		return nil, nil
	}
	r.fleet.before = func() {
		at = "withdrawn"
		check()
	}
	if err := r.s.machineGone(r.ctx, "", protocol.HostRemoveParams{HostID: "w0"}); err != nil {
		t.Fatal(err)
	}
	h, err := r.s.db.GetHost(r.ctx, "w0")
	if err != nil || h.RemovedAt == nil || len(r.fleet.at) != 1 || at != "withdrawn" || !r.paused() {
		t.Fatalf("the machine is %+v, %v, withdrawn %v, its session paused %v", h, err, r.fleet.at, r.paused())
	}
	if _, err = os.Stat(r.s.removalPath("w0")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the note of the removal: %v; want none", err)
	}
}

// Who asks and what is on the machine are read again once the sessions are
// saved.
func TestARemovalReadsItsSubjectsAgainBeforeItWithdraws(t *testing.T) {
	r := newRemoving(t)
	member := &domain.Member{DisplayName: "Grace", TailnetLogin: "grace@example.test", Color: "#3cb44b", Role: domain.RoleAdmin}
	if err := r.s.db.CreateMember(r.ctx, member); err != nil {
		t.Fatal(err)
	}
	if err := r.s.machineGone(r.ctx, member.ID, protocol.HostRemoveParams{HostID: "w0", Force: true}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("for a member who is no super admin: %v", err)
	}
	r.asItWas("a member who is no super admin")

	// A session whose create left for the machine, with no answer kept.
	other := &domain.Run{WorkspaceID: r.workspace(), MemberID: member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchTUI, Status: domain.RunQueued,
		Branch: "other", BaseBranch: "main", BaseCommit: "c1", ChosenMachine: "w0"}
	r.files = func() ([]string, error) {
		if other.ID != "" {
			return nil, nil
		}
		if err := errors.Join(r.s.db.CreateRun(r.ctx, other), r.s.db.AssignRunToWorkers(r.ctx, other.ID, time.Now())); err != nil {
			t.Error(err)
		}
		if _, err := r.s.db.ReserveWorkerGeneration(r.ctx, other.ID, 0, time.Now()); err != nil {
			t.Error(err)
		}
		made, _, err := r.s.placer.Reservation(r.id, 1)
		if err != nil {
			t.Error(err)
		}
		r.keep(t, made, func(n *workerplacement.Reservation) {
			n.Revision, n.Request.Session, n.Request.CreateID, n.Create.State = 1, string(other.ID), "create-other", workerplacement.Sent
		})
		return nil, nil
	}
	if err := r.s.machineGone(r.ctx, "", protocol.HostRemoveParams{HostID: "w0"}); !unsavedNames(err, string(other.ID)) {
		t.Fatalf("with a session that came meanwhile: %v; want it named", err)
	}
	r.asItWas("a session that came meanwhile")
}

// A session whose resume never reached its machine is resumed when it is
// asked again, and a machine that was never turned on is still that after a
// removal that was refused.
func TestARefusedRemovalPutsBackWhatItFound(t *testing.T) {
	r := newRemoving(t)
	r.files = func() ([]string, error) { return nil, errors.New("no copy") }
	r.lost.set(func(l *linkEnd) { l.loseAnswer = "resume" })
	if err := r.s.machineGone(r.ctx, "", protocol.HostRemoveParams{HostID: "w0"}); !unsavedNames(err, r.id) {
		t.Fatalf("the removal answered %v; want the session named as unsaved", err)
	}
	r.asItWas("a resume that did not arrive")

	raw, err := sql.Open("sqlite", StorePath(r.e.dir))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err = raw.Exec(`UPDATE hosts SET mode = 'joined' WHERE id = 'w0'`); err != nil {
		t.Fatal(err)
	}
	if err = r.s.machineGone(r.ctx, "", protocol.HostRemoveParams{HostID: "w0"}); !unsavedNames(err, r.id) {
		t.Fatalf("the removal answered %v; want the session named as unsaved", err)
	}
	h, err := r.s.db.GetHost(r.ctx, "w0")
	if err != nil || h.Mode != domain.HostJoined || h.EnabledAt != nil || r.paused() {
		t.Fatalf("the machine is %+v, %v, its session paused %v; want it never turned on", h, err, r.paused())
	}
	if _, err = os.Stat(r.s.removalPath("w0")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the note of the removal: %v; want none", err)
	}
}

func (r *removing) workspace() domain.WorkspaceID {
	r.t.Helper()
	row, err := r.s.db.GetRun(r.ctx, r.run)
	if err != nil {
		r.t.Fatal(err)
	}
	return row.WorkspaceID
}

// A server that starts after one that stopped during a removal puts the
// machine and its sessions back, each once, or finishes it where the
// machine was withdrawn.
func TestARemovalThatWasCutShortIsSettled(t *testing.T) {
	r := newRemoving(t)
	setMode := func(mode domain.HostMode) {
		t.Helper()
		if _, err := r.s.db.UpdateHost(r.ctx, "w0", domain.HostChange{Mode: &mode}, "", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	mode := func() domain.HostMode {
		t.Helper()
		h, err := r.s.db.GetHost(r.ctx, "w0")
		if err != nil {
			t.Fatal(err)
		}
		return h.Mode
	}
	do := func(op string) {
		t.Helper()
		if err := r.call(op, 1, nil); err != nil {
			t.Fatalf("%s: %v", op, err)
		}
	}
	cut := func() {
		t.Helper()
		do("pause")
		last, err := r.s.db.LastWorkerCall(r.ctx, r.run, 1)
		if err == nil {
			err = r.s.noteRemoval(removalNote{Host: "w0", Mode: domain.HostOn, Paused: map[domain.RunID]workerlifecycle.Pause{r.run: {Generation: 1, Call: last}}})
		}
		if err != nil {
			t.Fatal(err)
		}
		setMode(domain.HostOff)
	}
	cut()
	r.s.settleRemovals(r.ctx, "w0")
	r.asItWas("undone")

	cut()
	r.fleet.asked = func() {
		r.fleet.asked = nil
		r.s.settleRemovals(r.ctx, "w0")
	}
	r.s.settleRemovals(r.ctx, "w1")
	if r.fleet.asked != nil {
		r.fleet.asked = nil
		r.s.settleRemovals(r.ctx, "w0")
	}
	r.asItWas("both machines reconnected")

	// The mode is put back before the machine is linked, and what a person
	// sets afterwards stays.
	cut()
	r.s.settleRemovals(r.ctx, "")
	if mode() != domain.HostOn || !r.paused() {
		t.Fatalf("before the machine is linked it is %s, its session paused %v; want it on and the session as it was", mode(), r.paused())
	}
	setMode(domain.HostOff)
	r.s.settleRemovals(r.ctx, "w0")
	if mode() != domain.HostOff || r.paused() {
		t.Fatalf("once linked it is %s, its session paused %v; want what the person set, and the session resumed", mode(), r.paused())
	}
	setMode(domain.HostOn)
	r.asItWas("undone in two steps")

	// A session paused again since is somebody else's to resume.
	cut()
	do("resume")
	do("pause")
	r.s.settleRemovals(r.ctx, "w0")
	if !r.paused() {
		t.Fatal("a session that was paused again since was resumed")
	}
	do("resume")
	r.asItWas("with a session paused again since")

	// No removal begins while an earlier one is settled.
	cut()
	asked := 0
	r.fleet.asked = func() {
		asked++
		if r.s.removing.begin("w0") {
			t.Error("a removal could begin while an earlier one was settled")
		}
	}
	if err := r.fleet.Withdraw(r.ctx, "w0", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	r.s.settleRemovals(r.ctx, "w0")
	if h, err := r.s.db.GetHost(r.ctx, "w0"); err != nil || h.RemovedAt == nil || !r.paused() || asked == 0 {
		t.Fatalf("a machine that was withdrawn is %+v, %v, its session paused %v, asked %d times; want it removed", h, err, r.paused(), asked)
	}
}

// A session is saved once for each pause: the numbers of the calls start
// again with each sandbox.
func TestASessionIsSavedOnceForEachPause(t *testing.T) {
	var s savedSessions
	first := workerlifecycle.Pause{Generation: 1, Call: 4}
	s.under("run-a", first)
	if !s.keptUnder("run-a", first) || s.keptUnder("run-b", first) {
		t.Fatal("the pause a session was saved under is not told from another session's")
	}
	if s.keptUnder("run-a", workerlifecycle.Pause{Generation: 2, Call: 4}) || s.keptUnder("run-a", workerlifecycle.Pause{Generation: 1, Call: 6}) {
		t.Fatal("a session was taken for saved under a later pause")
	}
	s.under("run-a", workerlifecycle.Pause{})
	if s.keptUnder("run-a", workerlifecycle.Pause{}) || s.keptUnder("run-a", first) {
		t.Fatal("a session that ran since was taken for saved")
	}
}

// What a save makes of a session is what its machine shows of it: a paused
// one is saved once for that pause, and one whose pause was refused goes on
// being saved.
func TestSessionsAreSavedAsTheirMachineShowsThem(t *testing.T) {
	r := newRemoving(t)
	due := func() int {
		t.Helper()
		runs, err := r.s.toSave(r.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(runs)
	}
	r.lost.set(func(l *linkEnd) { l.failPause = true })
	if err := r.call("pause", 1, nil); err == nil || r.paused() || due() != 1 {
		t.Fatalf("after a pause that failed: %v, paused %v, %d to save; want the session", err, r.paused(), due())
	}
	r.lost.set(func(l *linkEnd) { l.failPause = false })
	sleeper := r.s.hosts().(vm.SessionSleeper)
	at := vm.HostRun{Run: r.id, Host: "w0", Generation: 1}
	saved, err := sleeper.SleepSession(r.ctx, at)
	if err != nil || due() != 1 {
		t.Fatalf("asleep and not saved since: %v, %d to save; want the session", err, due())
	}
	if err = r.s.save(r.ctx, r.run); err != nil || due() != 0 {
		t.Fatalf("saved asleep: %v, %d to save; want none", err, due())
	}
	if err = sleeper.WakeSession(r.ctx, at, saved); err != nil || due() != 1 {
		t.Fatalf("awake again: %v, %d to save; want the session", err, due())
	}
	r.files = func() ([]string, error) { return []string{"changes in a submodule"}, nil }
	if err = errors.Join(r.call("pause", 1, nil), r.s.save(r.ctx, r.run)); err != nil {
		t.Fatal(err)
	}
	if got := r.s.saved.of(r.run); !strings.Contains(got, "of a kind a save cannot hold") {
		t.Fatalf("a save that left work out says %q", got)
	}
}

func TestASaveErrorIsOneShortSentence(t *testing.T) {
	for want, err := range map[string]error{
		"Some of the session's work is of a kind a save cannot hold, such as changes inside a submodule.": errLeftOut,
		"The main machine is short of disk space.":                                                        &disk.Shortage{Filesystem: "/var/lib/cloudfield"},
		"The session's changes are over the size limit of a save.":                                        gitengine.ErrSnapshotStorageLimit,
		"The machine does not answer.":                                                                    workeradmission.ErrNoLink,
		"The save took too long.":                                                                         context.DeadlineExceeded,
		"The save failed. The main machine's log says why.":                                               errors.New("open /var/lib/cloudfield/x: no such file"),
	} {
		if got := saveReason(fmt.Errorf("save session run-1 in /var/lib/cloudfield: %w", err)); got != want {
			t.Errorf("%v is told as %q; want %q", err, got, want)
		}
	}
}
