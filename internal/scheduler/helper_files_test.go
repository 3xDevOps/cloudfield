package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const coAuthorsFile = "co-authors"

// filedCoordinator keeps the co-author list as a file of the run's
// directory, as the coordination service does.
type filedCoordinator struct{ *fakeCoordinator }

func (f filedCoordinator) WriteCoAuthors(run domain.RunID, trailers []string) error {
	return f.WriteFiles(run, map[string][]byte{coAuthorsFile: []byte(strings.Join(trailers, "\n") + "\n")})
}

// newHelperFilesEnv starts a session and a subsession beside it on a
// scheduler that writes session directories through c.
func newHelperFilesEnv(t *testing.T, c Coordinator, enabled bool) (e *testEnv, vms *fakeHelperVMs, parent, child *domain.Run) {
	t.Helper()
	e, _, vms = newHelperEnv(t, withServerBinary(fakeServerBinary(t, "helper files")))
	e.sched.UseCoordination(c, filepath.Join(t.TempDir(), "bin"), enabled)
	parent = e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
	return e, vms, parent, child
}

func newFiledCoordinator(t *testing.T) filedCoordinator {
	t.Helper()
	return filedCoordinator{&fakeCoordinator{root: filepath.Join(t.TempDir(), "coord")}}
}

// coAuthorsIn is the co-author list among files, and whether it is there.
func coAuthorsIn(files []guest.HelperFile) (string, bool) {
	for _, f := range files {
		if f.Path == coordtransport.MountDir+"/"+coAuthorsFile {
			return string(f.Data), true
		}
	}
	return "", false
}

// took is the co-author list of the last set the guest took.
func (f *fakeHelperGuest) took() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sets) == 0 {
		return ""
	}
	list, _ := coAuthorsIn(f.sets[len(f.sets)-1])
	return list
}

// askedForBob counts the sets the guest was asked to take whose co-author
// list names bob@example.com.
func (f *fakeHelperGuest) askedForBob() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, files := range f.setsAsked {
		if list, _ := coAuthorsIn(files); strings.Contains(list, "bob@example.com") {
			n++
		}
	}
	return n
}

// refuseBobSets has answer decide each set whose co-author list names
// bob@example.com, by how many such sets came before it and itself.
func (f *fakeHelperGuest) refuseBobSets(answer func(n int) error) {
	var n atomic.Int32
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failSet = func(_ context.Context, files []guest.HelperFile) error {
		if list, _ := coAuthorsIn(files); strings.Contains(list, "bob@example.com") {
			return answer(int(n.Add(1)))
		}
		return nil
	}
}

func filesSending(e *testEnv, run domain.RunID) bool {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	entry := e.sched.runs[run]
	return entry != nil && entry.helper != nil && entry.helper.filesSending
}

// A file the server writes into the session directory of a subsession that
// runs beside its session reaches the guest, which holds the helper's copy
// of that directory.
func TestHelperSessionFilesFollowAWrite(t *testing.T) {
	t.Parallel()
	e, vms, _, child := newHelperFilesEnv(t, newFiledCoordinator(t), false)
	bob := newSteerer(t, e, "Bob", "Bob Steer", "bob@example.com")
	e.sched.RecordSteer(t.Context(), child.ID, bob.ID)
	waitFor(t, "the guest to take the co-author list that names the steerer", func() bool {
		return strings.Contains(vms.guest.took(), "bob@example.com")
	})
}

// A session in a VM of its own reads its session directory itself: a write
// to it asks no guest for anything.
func TestSessionFilesOfASessionMakeNoGuestCall(t *testing.T) {
	t.Parallel()
	e, _, vms := newHelperEnv(t, withServerBinary(fakeServerBinary(t, "helper files")))
	e.sched.UseCoordination(newFiledCoordinator(t), filepath.Join(t.TempDir(), "bin"), false)
	parent := e.launchACP(t, "lead the work")
	bob := newSteerer(t, e, "Bob", "Bob Steer", "bob@example.com")
	e.sched.RecordSteer(t.Context(), parent.ID, bob.ID)
	vms.guest.mu.Lock()
	asked := len(vms.guest.setsAsked)
	vms.guest.mu.Unlock()
	if asked != 0 {
		t.Fatalf("the guest was asked to take %d sets of files for a session that is no helper", asked)
	}
}

// The service the scheduler hands out is the one it was given, with a
// subsession placed beside its session: its callers ask it for more than
// the scheduler's own calls.
func TestTheCoordinatorHandedOutKeepsItsOwnCalls(t *testing.T) {
	t.Parallel()
	given := &noticeCoordinator{fakeCoordinator: &fakeCoordinator{root: filepath.Join(t.TempDir(), "coord")}, notices: map[domain.RunID][]string{}}
	e, _, _, child := newHelperFilesEnv(t, given, true)
	got, err := e.sched.RequireCoordination()
	if err != nil {
		t.Fatal(err)
	}
	notifier, ok := got.(interface {
		NotifyRun(ctx context.Context, from, to, source domain.RunID, body, correlation, key string) (bool, error)
	})
	if !ok {
		t.Fatalf("the coordinator handed out is a %T, which takes no notice for a session", got)
	}
	if _, err = notifier.NotifyRun(t.Context(), child.ID, child.ID, "", "a notice", "", "key"); err != nil {
		t.Fatal(err)
	}
	given.mu.Lock()
	notices := given.notices[child.ID]
	given.mu.Unlock()
	if len(notices) != 1 {
		t.Fatalf("the coordinator the scheduler was given got the notices %v, want the one sent", notices)
	}
}

// A set the guest does not take, as while its VM does not answer, is sent
// again until it does.
func TestHelperSessionFilesAreSentAgainAfterAFailedCall(t *testing.T) {
	t.Parallel()
	e, vms, _, child := newHelperFilesEnv(t, newFiledCoordinator(t), false)
	vms.guest.refuseBobSets(func(n int) error {
		if n == 1 {
			return status.Error(codes.Unavailable, "the guest does not answer")
		}
		return nil
	})
	bob := newSteerer(t, e, "Bob", "Bob Steer", "bob@example.com")
	e.sched.RecordSteer(t.Context(), child.ID, bob.ID)
	waitFor(t, "the guest to take the co-author list at the second try", func() bool {
		return strings.Contains(vms.guest.took(), "bob@example.com")
	})
	if asked := vms.guest.askedForBob(); asked != 2 {
		t.Fatalf("the guest was asked %d times, want a try that failed and one that did not", asked)
	}
}

// Two writes while a call is under way end with the directory as the
// second left it, in one more call.
func TestHelperSessionFilesEndOnTheLastWrite(t *testing.T) {
	t.Parallel()
	e, vms, _, child := newHelperFilesEnv(t, newFiledCoordinator(t), false)
	entered, release := make(chan struct{}), make(chan struct{})
	vms.guest.refuseBobSets(func(n int) error {
		if n == 1 {
			close(entered)
			<-release
		}
		return nil
	})
	bob := newSteerer(t, e, "Bob", "Bob Steer", "bob@example.com")
	carol := newSteerer(t, e, "Carol", "Carol Steer", "carol@example.com")
	e.sched.RecordSteer(t.Context(), child.ID, bob.ID)
	select {
	case <-entered:
	case <-time.After(waitTimeout):
		t.Fatal("the guest was not asked to take the first write")
	}
	e.sched.RecordSteer(t.Context(), child.ID, carol.ID)
	close(release)
	waitFor(t, "the guest to take the list that names both steerers, and the sending to end", func() bool {
		list := vms.guest.took()
		return strings.Contains(list, "bob@example.com") && strings.Contains(list, "carol@example.com") && !filesSending(e, child.ID)
	})
	if asked := vms.guest.askedForBob(); asked != 2 {
		t.Fatalf("the guest was asked %d times, want the call under way and one after it", asked)
	}
}

// A server that starts gives each subsession it takes up beside its
// session the session directory as it stands: the last server may have
// stopped between its write and the guest's call.
func TestHelperSessionFilesAreSentWhenAServerStarts(t *testing.T) {
	t.Parallel()
	c := newFiledCoordinator(t)
	e, vms, _, child := newHelperFilesEnv(t, c, false)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	list := "Co-authored-by: Dana Late <dana@example.com>\n"
	if err := os.WriteFile(filepath.Join(c.root, string(child.ID), coAuthorsFile), []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	next := e.startNextACP(t)
	waitFor(t, "the subsession's agent to be reached again", func() bool { return next.acp.session(child.ID) != nil })
	waitFor(t, "the guest to take the directory as the last server left it", func() bool { return vms.guest.took() == list })
}

// A helper whose life is over for the guest is sent nothing more.
func TestHelperSessionFilesStopForAHelperThatIsGone(t *testing.T) {
	t.Parallel()
	e, vms, _, child := newHelperFilesEnv(t, newFiledCoordinator(t), false)
	vms.guest.refuseBobSets(func(int) error {
		return status.Error(codes.FailedPrecondition, "the call names another incarnation of the helper")
	})
	bob := newSteerer(t, e, "Bob", "Bob Steer", "bob@example.com")
	e.sched.RecordSteer(t.Context(), child.ID, bob.ID)
	waitFor(t, "the guest's refusal, and the sending to end", func() bool {
		return vms.guest.askedForBob() > 0 && !filesSending(e, child.ID)
	})
	if asked := vms.guest.askedForBob(); asked != 1 {
		t.Fatalf("the guest was asked %d times for a helper it no longer holds, want once", asked)
	}
}

// A subsession whose place is ending may be placed again, so a write to
// its session directory still reaches the guest.
func TestHelperSessionFilesFollowAWriteWhileThePlaceEnds(t *testing.T) {
	t.Parallel()
	e, vms, _, child := newHelperFilesEnv(t, newFiledCoordinator(t), false)
	slot := e.slot(t, child.ID)
	if err := e.cfg.HelperSlots.MoveHelperSlot(t.Context(), child.ID, slot.Incarnation, store.HelperEnding, time.Now().UTC(), store.HelperPlaced); err != nil {
		t.Fatal(err)
	}
	bob := newSteerer(t, e, "Bob", "Bob Steer", "bob@example.com")
	e.sched.RecordSteer(t.Context(), child.ID, bob.ID)
	waitFor(t, "the guest to take the co-author list that names the steerer", func() bool {
		return strings.Contains(vms.guest.took(), "bob@example.com")
	})
}

// A subsession whose place is removed is sent nothing.
func TestHelperSessionFilesStopWhenThePlaceCloses(t *testing.T) {
	t.Parallel()
	e, vms, _, child := newHelperFilesEnv(t, newFiledCoordinator(t), false)
	waitFor(t, "the sending after the start to end", func() bool { return !filesSending(e, child.ID) })
	slot := e.slot(t, child.ID)
	if err := e.cfg.HelperSlots.MoveHelperSlot(t.Context(), child.ID, slot.Incarnation, store.HelperRemoved, time.Now().UTC(), store.HelperPlaced); err != nil {
		t.Fatal(err)
	}
	bob := newSteerer(t, e, "Bob", "Bob Steer", "bob@example.com")
	e.sched.RecordSteer(t.Context(), child.ID, bob.ID)
	waitFor(t, "the sending to end", func() bool { return !filesSending(e, child.ID) })
	if asked := vms.guest.askedForBob(); asked != 0 {
		t.Fatalf("the guest was asked %d times for a place that is removed, want none", asked)
	}
}

// A scheduler that stops while a set keeps failing does not wait for it.
func TestASchedulerStopsWhileHelperSessionFilesFail(t *testing.T) {
	t.Parallel()
	e, vms, _, child := newHelperFilesEnv(t, newFiledCoordinator(t), false)
	vms.guest.refuseBobSets(func(int) error {
		return status.Error(codes.Unavailable, "the guest does not answer")
	})
	bob := newSteerer(t, e, "Bob", "Bob Steer", "bob@example.com")
	e.sched.RecordSteer(t.Context(), child.ID, bob.ID)
	waitFor(t, "a try that failed", func() bool { return vms.guest.askedForBob() > 0 })
	closed := make(chan error, 1)
	go func() { closed <- e.sched.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the scheduler did not stop while a helper's session directory was still to send")
	}
	if filesSending(e, child.ID) {
		t.Fatal("the sending goes on after the scheduler stopped")
	}
}

// A session directory that cannot be read sends the guest nothing, since
// the guest removes what a set lacks, and is tried again.
func TestAHelperSessionDirectoryThatCannotBeReadSendsNothing(t *testing.T) {
	t.Parallel()
	e, vms, parent, child := newHelperFilesEnv(t, newFiledCoordinator(t), false)
	waitFor(t, "the sending after the start to end", func() bool { return !filesSending(e, child.ID) })
	vms.guest.mu.Lock()
	before := len(vms.guest.setsAsked)
	vms.guest.mu.Unlock()
	e.sched.mu.Lock()
	ref := e.sched.runs[child.ID].helper.ref
	e.sched.mu.Unlock()
	again, err := e.sched.setHelperFiles(child.ID, parent.ID, ref, filepath.Join(t.TempDir(), "gone"))
	vms.guest.mu.Lock()
	after := len(vms.guest.setsAsked)
	vms.guest.mu.Unlock()
	if err == nil || !again || after != before {
		t.Fatalf("a directory that cannot be read: %v, tried again = %v, %d sets sent; want an error to try again after and nothing sent", err, again, after-before)
	}
}

// names are the names of files in a helper's session directory.
func names(files []guest.HelperFile) []string {
	var out []string
	for _, f := range files {
		out = append(out, strings.TrimPrefix(f.Path, coordtransport.MountDir+"/"))
	}
	return out
}

// leaveTemp leaves in dir what a write of the co-author list that stopped
// half way leaves there.
func leaveTemp(t *testing.T, dir string) string {
	t.Helper()
	temp, err := os.CreateTemp(dir, "."+coAuthorsFile+"-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = temp.WriteString("half a li"); err != nil {
		t.Fatal(err)
	}
	if err = temp.Close(); err != nil {
		t.Fatal(err)
	}
	return filepath.Base(temp.Name())
}

// A helper gets the files of its session directory, one whose name starts
// with a dot among them, and not the temporary file of a write.
func TestHelperFilesLeaveOutAWritesTemporaryFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{coAuthorsFile, ".settings"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	leaveTemp(t, dir)
	files, err := helperFiles(dir)
	if got := names(files); err != nil || !slices.Equal(got, []string{".settings", coAuthorsFile}) {
		t.Fatalf("files = %v, %v; want the dot file and the co-author list", got, err)
	}
	if err = os.Remove(filepath.Join(dir, coAuthorsFile)); err != nil {
		t.Fatal(err)
	}
	files, err = helperFiles(dir)
	if got := names(files); err != nil || !slices.Equal(got, []string{".settings"}) {
		t.Fatalf("files = %v, %v after the list was removed; want the dot file", got, err)
	}
}

// A temporary file that a write left in a helper's session directory is
// not among the files the guest is asked to take.
func TestHelperSessionFilesLeaveOutAWritesTemporaryFile(t *testing.T) {
	t.Parallel()
	c := newFiledCoordinator(t)
	e, vms, _, child := newHelperFilesEnv(t, c, false)
	temp := leaveTemp(t, filepath.Join(c.root, string(child.ID)))
	bob := newSteerer(t, e, "Bob", "Bob Steer", "bob@example.com")
	e.sched.RecordSteer(t.Context(), child.ID, bob.ID)
	waitFor(t, "the guest to take the co-author list that names the steerer", func() bool {
		return strings.Contains(vms.guest.took(), "bob@example.com")
	})
	vms.guest.mu.Lock()
	defer vms.guest.mu.Unlock()
	for _, files := range vms.guest.setsAsked {
		if slices.Contains(names(files), temp) {
			t.Fatalf("the guest was asked to take %v, want it without %s", names(files), temp)
		}
	}
}

// A file that is removed between the listing of a session directory and
// its read is passed over.
func TestHelperFilesPassOverAFileThatWent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, coAuthorsFile), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		published := filepath.Join(dir, "context")
		for {
			select {
			case <-done:
				return
			default:
				_ = os.WriteFile(published, []byte("b\n"), 0o644)
				_ = os.Remove(published)
			}
		}
	})
	defer wg.Wait()
	defer close(done)
	for range 5000 {
		files, err := helperFiles(dir)
		if err != nil {
			t.Fatalf("a read beside a removal: %v", err)
		}
		if list, ok := coAuthorsIn(files); !ok || list != "a\n" {
			t.Fatalf("files = %+v, want the co-author list whole", files)
		}
	}
}
