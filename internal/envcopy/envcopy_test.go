package envcopy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

func openStore(t *testing.T, ledger *disk.Ledger) (*vmimage.Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := vmimage.Open(filepath.Join(dir, "images"), "/nonexistent/vmlinux", nil, ledger)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func unchecked() *disk.Ledger { return disk.NewLedger(nil, -1, 0) }

// site is a main server with saved environments and the machines "a" and
// "b", each connection "a"'s.
type site struct {
	*Server
	// packs is each PackBase asked for; before is called as one begins.
	packs    []string
	before   func(ref string) error
	images   *vmimage.Store
	dir      string
	wanted   []string
	machines []string
	// lock guards wanted where a test changes it beside a pass.
	lock sync.Mutex
	// caller is the machine every connection is from.
	caller string
	http   *httptest.Server
	disks  map[string][]byte
}

// countedImages is a site's store, which notes and may refuse a PackBase.
type countedImages struct{ *site }

func (c countedImages) LookupBase(ref string) (vmimage.Base, error) { return c.images.LookupBase(ref) }

func (c countedImages) PackBase(ctx context.Context, ref, dst string) (vmimage.PackedBase, error) {
	c.packs = append(c.packs, ref)
	if c.before != nil {
		if err := c.before(ref); err != nil {
			return vmimage.PackedBase{}, err
		}
	}
	return c.images.PackBase(ctx, ref, dst)
}

// reports has machine report that it holds nothing.
func (s *site) reports(machine string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held[machine] = report{map[string]bool{}, time.Now()}
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{machines: []string{"a"}, caller: "a", disks: map[string][]byte{}}
	s.images, s.dir = openStore(t, unchecked())
	var err error
	s.Server, err = NewServer(s.config())
	if err != nil {
		t.Fatal(err)
	}
	s.reports("a")
	s.http = httptest.NewUnstartedServer(s.Handler())
	// The service's connections bound a request and its answer.
	s.http.Config.ReadTimeout, s.http.Config.WriteTimeout = 300*time.Millisecond, 300*time.Millisecond
	s.http.Start()
	t.Cleanup(s.http.Close)
	return s
}

func (s *site) config() Config {
	return Config{
		Dir: filepath.Join(s.dir, "packed"), Images: countedImages{s},
		Wanted: func(context.Context) ([]Wanted, error) {
			s.lock.Lock()
			defer s.lock.Unlock()
			var wanted []Wanted
			for _, ref := range s.wanted {
				wanted = append(wanted, Wanted{ref, s.machines})
			}
			return wanted, nil
		},
		Caller: func(context.Context) (string, bool) { return s.caller, s.caller != "" },
	}
}

// save makes ref a saved environment of size bytes that do not compress.
func (s *site) save(t *testing.T, ref string, size int) {
	t.Helper()
	raw := make([]byte, size)
	random := rand.NewChaCha8([32]byte([]byte(strings.Repeat(ref, 32)[:32])))
	_, _ = random.Read(raw)
	path := filepath.Join(s.dir, "root")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.images.SaveBase(t.Context(), vmimage.Disk{Path: path, Format: vmimage.FormatRaw}, vmimage.Base{}, ref, nil); err != nil {
		t.Fatal(err)
	}
	s.disks[ref] = raw
	s.wanted = append(s.wanted, ref)
}

func (s *site) pack(t *testing.T) {
	t.Helper()
	if err := s.Pack(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (s *site) packedFiles(t *testing.T) int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(s.dir, "packed", "*"+packedExt))
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}

func (s *site) holding(t *testing.T, ref string, want ...string) string {
	t.Helper()
	if got := s.Holding(ref, []string{"a", "b"}); !slices.Equal(got, want) {
		t.Errorf("machines that hold %s = %v, want %v", ref, got, want)
	}
	return s.Digest(ref)
}

func TestAMachineCopiesTheListedEnvironmentsAndDropsTheRest(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 200<<10)
	s.save(t, "cloudfield/member-two:1", 100<<10)
	s.pack(t)
	s.holding(t, "cloudfield/member-one:1")
	store, _ := openStore(t, unchecked())
	p := NewPuller(s.http.Client(), s.http.URL, store)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	for ref, raw := range s.disks {
		base, err := store.LookupBase(Ref(s.holding(t, ref, "a")))
		if err != nil {
			t.Fatal(err)
		}
		if got, readErr := os.ReadFile(base.Path); readErr != nil || !bytes.Equal(got, raw) {
			t.Errorf("the copy of %s differs from it (%v)", ref, readErr)
		}
	}
	if held, wanted := s.Copied("a"); held != 2 || wanted != 2 {
		t.Errorf("Copied = %d of %d, want 2 of 2", held, wanted)
	}
	// Every machine holds both: the packed copies go, and come back for a
	// machine that joins.
	s.pack(t)
	if n := s.packedFiles(t); n != 0 {
		t.Errorf("%d packed copies are left that every machine holds", n)
	}
	s.machines = []string{"a", "b"}
	s.reports("b")
	s.pack(t)
	if n := s.packedFiles(t); n != 2 {
		t.Errorf("%d packed copies for a machine that joined, want 2", n)
	}
	// A newer save replaces an older one.
	old := s.holding(t, "cloudfield/member-two:1", "a")
	s.save(t, "cloudfield/member-two:2", 100<<10)
	s.wanted = slices.DeleteFunc(s.wanted, func(ref string) bool { return ref == "cloudfield/member-two:1" })
	s.pack(t)
	s.holding(t, "cloudfield/member-two:2")
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.holding(t, "cloudfield/member-two:2", "a")
	if _, err := store.LookupBase(Ref(old)); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("the replaced environment = %v, want it gone", err)
	}
}

// After a restart the main server does not know what each machine holds
// until it reports, and packs nothing for it before.
func TestARestartPacksNothingBeforeAMachineReported(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.save(t, "cloudfield/member-two:1", 100<<10)
	s.pack(t)
	store, _ := openStore(t, unchecked())
	p := NewPuller(s.http.Client(), s.http.URL, store)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.pack(t)
	restart := func() {
		var err error
		if s.Server, err = NewServer(s.config()); err != nil {
			t.Fatal(err)
		}
		s.http.Config.Handler, s.packs = s.Handler(), nil
	}
	restart()
	s.pack(t)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.pack(t)
	if len(s.packs) != 0 {
		t.Errorf("packed %v that the machine holds", s.packs)
	}
	s.holding(t, "cloudfield/member-one:1", "a")
	// A copy that waits for a machine is kept over a restart.
	s.machines = []string{"a", "b"}
	s.reports("b")
	s.pack(t)
	restart()
	s.pack(t)
	if n := s.packedFiles(t); n != 2 || len(s.packs) != 0 {
		t.Errorf("a restart left %d packed copies and packed %v, want 2 and none", n, s.packs)
	}
}

// A machine that may not have an environment any more is not listed it,
// whatever the pass under way began with.
func TestARefusalCountsWhileEnvironmentsArePacked(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.save(t, "cloudfield/member-two:1", 100<<10)
	s.before = func(string) error {
		s.machines = nil
		return nil
	}
	s.pack(t)
	if !slices.Equal(s.packs, []string{"cloudfield/member-one:1"}) {
		t.Errorf("packed %v after the refusal, want only the one under way", s.packs)
	}
	store, _ := openStore(t, unchecked())
	p := NewPuller(s.http.Client(), s.http.URL, store)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	if tags, err := store.Tags(repo); err != nil || len(tags) != 0 {
		t.Errorf("the machine holds %v (%v), want nothing", tags, err)
	}
	// Allowed again, copied, and refused with no pass after it.
	s.machines, s.before = []string{"a"}, nil
	s.pack(t)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	digest := s.holding(t, "cloudfield/member-one:1", "a")
	s.machines = nil
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	if tags, err := store.Tags(repo); err != nil || len(tags) != 0 {
		t.Errorf("the machine holds %v (%v), want nothing", tags, err)
	}
	s.machines = []string{"a"}
	s.pack(t)
	s.machines = nil
	resp, err := s.http.Client().Get(s.http.URL + ListPath + "/" + digest)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("a download after the refusal = %s, want 404", resp.Status)
	}
}

// A download under way ends when its machine may not have it any more.
func TestARefusalEndsADownload(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 2<<20)
	s.pack(t)
	digest := s.Digest("cloudfield/member-one:1")
	s.send, s.recheck = rate.NewLimiter(1<<20, sendChunk), time.Millisecond
	var asked atomic.Int32
	wanted := s.cfg.Wanted
	s.cfg.Wanted = func(ctx context.Context) ([]Wanted, error) {
		if asked.Add(1) > 3 {
			return nil, nil
		}
		return wanted(ctx)
	}
	resp, err := s.http.Client().Get(s.http.URL + ListPath + "/" + digest)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if n, readErr := io.Copy(io.Discard, resp.Body); readErr == nil || n >= resp.ContentLength {
		t.Errorf("read %d of %d bytes, %v; want the download cut", n, resp.ContentLength, readErr)
	}
}

func TestOneThatCannotBePackedDoesNotHoldUpTheNext(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.save(t, "cloudfield/member-two:1", 100<<10)
	broken := errors.New("a read error")
	s.before = func(ref string) error {
		if ref == "cloudfield/member-one:1" {
			return broken
		}
		return nil
	}
	if err := s.Pack(t.Context()); !errors.Is(err, broken) {
		t.Errorf("Pack = %v, want what was wrong with the first", err)
	}
	if s.Digest("cloudfield/member-one:1") != "" || s.Digest("cloudfield/member-two:1") == "" || len(s.packs) != 2 {
		t.Errorf("packed %v; want each tried once and the second packed", s.packs)
	}
}

func TestNothingIsPackedWithoutAMachine(t *testing.T) {
	s := newSite(t)
	s.machines = nil
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.pack(t)
	if n := s.packedFiles(t); n != 0 {
		t.Errorf("%d environments were packed for no machine", n)
	}
}

// cutting is a listener whose connections end after some bytes were sent,
// as long as cuts are left.
type cutting struct {
	net.Listener
	cuts atomic.Int32
}

type cutConn struct {
	net.Conn
	l    *cutting
	left int
}

func (l *cutting) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	return &cutConn{Conn: c, l: l, left: 600 << 10}, err
}

func (c *cutConn) Write(b []byte) (int, error) {
	if c.left -= len(b); c.left < 0 && c.l.cuts.Add(-1) >= 0 {
		_ = c.Close()
		return 0, net.ErrClosed
	}
	return c.Conn.Write(b)
}

func TestASlowDownloadThatIsCutGoesOnWhereItWas(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 2<<20)
	s.pack(t)
	// About a second in all, over connections that bound an answer to 0.3 s.
	s.send = rate.NewLimiter(2<<20, sendChunk)
	l := &cutting{}
	l.cuts.Store(2)
	var ranged atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			ranged.Add(1)
		}
		s.Handler().ServeHTTP(w, r)
	}))
	l.Listener, srv.Listener = srv.Listener, l
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 300*time.Millisecond, 300*time.Millisecond
	srv.Start()
	defer srv.Close()
	store, _ := openStore(t, unchecked())
	p := NewPuller(srv.Client(), srv.URL, store)
	p.retry = time.Millisecond
	began := time.Now()
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took < 600*time.Millisecond {
		t.Errorf("2 MiB at 2 MiB/s took %s", took)
	}
	if n := ranged.Load(); n != 2 {
		t.Errorf("the rest was asked for %d times after 2 cuts", n)
	}
	s.holding(t, "cloudfield/member-one:1", "a")
}

func TestAMachineStopsWhereSessionsNeedTheRoom(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.pack(t)
	full := disk.NewLedger(func() (disk.Usage, error) {
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 19 << 30}, nil
	}, 0, 32<<30)
	store, _ := openStore(t, full)
	var short *disk.Shortage
	if err := NewPuller(s.http.Client(), s.http.URL, store).Pull(t.Context()); !errors.As(err, &short) {
		t.Errorf("Pull without room = %v, want the ledger's refusal", err)
	}
	s.holding(t, "cloudfield/member-one:1")
}

func TestAnEnvironmentThatIsNotTheListedOneIsLeftForAWhile(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.save(t, "cloudfield/member-two:1", 100<<10)
	s.pack(t)
	one := s.Digest("cloudfield/member-one:1")
	two := s.Digest("cloudfield/member-two:1")
	body, err := os.ReadFile(s.file(two))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(s.file(one), body, 0o600); err != nil {
		t.Fatal(err)
	}
	store, _ := openStore(t, unchecked())
	p := NewPuller(s.http.Client(), s.http.URL, store)
	if err = p.Pull(t.Context()); err == nil || !strings.Contains(err.Error(), one) {
		t.Errorf("Pull = %v, want what is wrong with %s", err, one)
	}
	s.holding(t, "cloudfield/member-one:1")
	s.holding(t, "cloudfield/member-two:1", "a")
	if err = p.Pull(t.Context()); err != nil {
		t.Errorf("the next pass = %v, want the broken one left", err)
	}
}

func TestOnlyAJoinedMachineIsServed(t *testing.T) {
	s := newSite(t)
	s.caller = ""
	for _, path := range []string{ListPath, ListPath + "/" + strings.Repeat("ab", 32)} {
		resp, err := s.http.Client().Get(s.http.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s = %s, want 403", path, resp.Status)
		}
	}
}

// A member may keep what is theirs off a machine.
func TestAMachineHasOnlyWhatItMayHave(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.pack(t)
	store, _ := openStore(t, unchecked())
	p := NewPuller(s.http.Client(), s.http.URL, store)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	digest := s.holding(t, "cloudfield/member-one:1", "a")
	s.machines = []string{"b"}
	s.pack(t)
	resp, err := s.http.Client().Get(s.http.URL + ListPath + "/" + digest)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("a download by a machine that may not have it = %s, want 404", resp.Status)
	}
	if err = p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.holding(t, "cloudfield/member-one:1")
	if _, err = store.LookupBase(Ref(digest)); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("what the machine may not have any more = %v, want it gone", err)
	}
	if held, wanted := s.Copied("a"); held != 0 || wanted != 0 {
		t.Errorf("Copied = %d of %d, want none of none", held, wanted)
	}
}

// tags is what machine store names.
func tags(t *testing.T, store *vmimage.Store) []string {
	t.Helper()
	got, err := store.Tags(repo)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A machine that never reports, as one of an older release, keeps no other
// from its copy: what is kept for it alone makes room.
func TestCopiesForASilentMachineMakeRoom(t *testing.T) {
	s := newSite(t)
	s.machines = []string{"a", "silent"}
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.pack(t)
	store, _ := openStore(t, unchecked())
	p := NewPuller(s.http.Client(), s.http.URL, store)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.pack(t)
	if n := s.packedFiles(t); n != 1 {
		t.Fatalf("%d copies wait for the silent machine, want 1", n)
	}
	s.save(t, "cloudfield/member-two:1", 100<<10)
	s.before = func(string) error {
		if s.packedFiles(t) > 0 {
			return &disk.Shortage{}
		}
		return nil
	}
	s.pack(t)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.holding(t, "cloudfield/member-two:1", "a")
	// A machine that stopped reporting is as silent.
	s.mu.Lock()
	s.held["a"] = report{map[string]bool{}, time.Now().Add(-2 * presentFor)}
	s.mu.Unlock()
	s.packs = nil
	s.pack(t)
	if len(s.packs) != 0 {
		t.Errorf("packed %v for machines that do not report", s.packs)
	}
}

// fullStore has no room for one environment.
type fullStore struct {
	*vmimage.Store
	digest string
}

func (f fullStore) UnpackBase(ctx context.Context, packed vmimage.PackedBase, ref string, r io.Reader) error {
	if packed.Digest == f.digest {
		return &disk.Shortage{}
	}
	return f.Store.UnpackBase(ctx, packed, ref, r)
}

func TestOneThatDoesNotFitDoesNotHoldUpTheNext(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.save(t, "cloudfield/member-two:1", 100<<10)
	s.pack(t)
	store, _ := openStore(t, unchecked())
	p := NewPuller(s.http.Client(), s.http.URL, fullStore{store, s.Digest("cloudfield/member-one:1")})
	if err := p.Pull(t.Context()); !errors.As(err, new(*disk.Shortage)) {
		t.Errorf("Pull = %v, want the refusal of the first", err)
	}
	s.holding(t, "cloudfield/member-one:1")
	s.holding(t, "cloudfield/member-two:1", "a")
}

// A server that is gone is not asked for the next one.
func TestAPassEndsWithTheConnection(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.save(t, "cloudfield/member-two:1", 100<<10)
	s.pack(t)
	var asked atomic.Int32
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Path, ListPath+"/") && r.Method == http.MethodGet {
			asked.Add(1)
			return nil, errors.New("no route")
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	store, _ := openStore(t, unchecked())
	p := NewPuller(client, s.http.URL, store)
	p.retry = time.Millisecond
	if err := p.Pull(t.Context()); err == nil || !strings.Contains(err.Error(), "no route") {
		t.Errorf("Pull = %v, want why the server was not reached", err)
	}
	if n := asked.Load(); n != pullTries {
		t.Errorf("asked %d times, want the first environment's %d alone", n, pullTries)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// What a machine may not have any more goes while another is downloaded,
// and a download of one it may not have ends.
func TestADeletionDoesNotWaitForADownload(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.pack(t)
	store, _ := openStore(t, unchecked())
	p := NewPuller(s.http.Client(), s.http.URL, store)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.save(t, "cloudfield/member-two:1", 4<<20)
	s.pack(t)
	// About eight seconds, if nothing ends it.
	s.send, p.every, p.retry = rate.NewLimiter(512<<10, sendChunk), 10*time.Millisecond, time.Millisecond
	want := func(refs ...string) {
		s.lock.Lock()
		defer s.lock.Unlock()
		s.wanted = refs
	}
	pulled := make(chan error, 1)
	go func() { pulled <- p.Pull(t.Context()) }()
	time.Sleep(200 * time.Millisecond)
	want("cloudfield/member-two:1")
	for deadline := time.Now().Add(3 * time.Second); len(tags(t, store)) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the refused copy is still there after 3 seconds")
		}
	}
	select {
	case err := <-pulled:
		t.Fatalf("the download ended before the deletion: %v", err)
	default:
	}
	want()
	select {
	case err := <-pulled:
		if err != nil {
			t.Errorf("Pull = %v, want nothing wrong", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a download goes on that the machine may not have")
	}
}

// A packed copy that is not whole is packed again, and one the server
// cannot send does not hold up the next.
func TestABrokenPackedCopyIsPackedAgain(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.save(t, "cloudfield/member-two:1", 100<<10)
	s.pack(t)
	one := s.Digest("cloudfield/member-one:1")
	if err := os.Truncate(s.file(one), 100); err != nil {
		t.Fatal(err)
	}
	store, _ := openStore(t, unchecked())
	p := NewPuller(s.http.Client(), s.http.URL, store)
	p.retry = time.Millisecond
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.holding(t, "cloudfield/member-one:1")
	s.holding(t, "cloudfield/member-two:1", "a")
	// There is only room for a replacement once the truncated copy goes.
	s.reports("a")
	s.before = func(string) error {
		if _, err := os.Stat(s.file(one)); err == nil {
			return &disk.Shortage{}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	s.pack(t)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.holding(t, "cloudfield/member-one:1", "a")
	if _, err := store.LookupBase(Ref(one)); err != nil {
		t.Fatal(err)
	}
	serve := s.http.Config.Handler
	s.http.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, one) {
			http.Error(w, "a read error", http.StatusInternalServerError)
			return
		}
		serve.ServeHTTP(w, r)
	})
	other, _ := openStore(t, unchecked())
	q := NewPuller(s.http.Client(), s.http.URL, other)
	q.retry = time.Millisecond
	if err := q.Pull(t.Context()); err == nil || !strings.Contains(err.Error(), "a read error") {
		t.Errorf("Pull = %v, want what the server said", err)
	}
	if got := tags(t, other); len(got) != 1 {
		t.Errorf("the machine holds %v, want the second alone", got)
	}
	s.http.Config.Handler = serve
}

// On a machine its server removed every copy goes, but for the disk a VM
// uses, which goes after the VM. A server that is not reached says nothing.
func TestARemovedMachineKeepsNoCopy(t *testing.T) {
	s := newSite(t)
	s.save(t, "cloudfield/member-one:1", 100<<10)
	s.save(t, "cloudfield/member-two:1", 100<<10)
	s.pack(t)
	store, dir := openStore(t, unchecked())
	p := NewPuller(s.http.Client(), s.http.URL, store)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	base, err := store.LookupBase(Ref(s.Digest("cloudfield/member-one:1")))
	if err != nil {
		t.Fatal(err)
	}
	inUse := filepath.Join(dir, "vm.base")
	if err = os.Link(base.Path, inUse); err != nil {
		t.Fatal(err)
	}
	left := func(want int) {
		t.Helper()
		if n, countErr := vmimage.SavedBases(filepath.Join(dir, "images")); countErr != nil || n != want {
			t.Errorf("%d disks are left (%v), want %d", n, countErr, want)
		}
	}
	gone := errors.New("not a host of this server")
	run := func(answer error) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		asked := make(chan struct{}, 1)
		q := NewPuller(&http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, answer })}, s.http.URL, store)
		q.Removed = func(pullErr error) bool {
			asked <- struct{}{}
			return errors.Is(pullErr, gone)
		}
		done := make(chan struct{})
		go func() {
			q.Run(ctx)
			close(done)
		}()
		<-asked
		cancel()
		<-done
	}
	run(errors.New("no route"))
	left(2)
	run(gone)
	left(1)
	if err = os.Remove(inUse); err != nil {
		t.Fatal(err)
	}
	run(gone)
	left(0)
}

// A stop between storing a disk and naming it leaves one nothing names.
func TestAStartDeletesADiskNothingNames(t *testing.T) {
	store, dir := openStore(t, unchecked())
	orphan := filepath.Join(dir, "images", "bases", "local-"+strings.Repeat("ab", 32))
	if err := os.MkdirAll(orphan, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "disk.raw"), []byte("disk"), 0o400); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	NewPuller(&http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		cancel()
		return nil, errors.New("no route")
	})}, "http://nowhere.example", store).Run(ctx)
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the disk nothing names: %v, want it gone", err)
	}
}

func TestAServerWithNothingToCopyWritesNothing(t *testing.T) {
	s := newSite(t)
	s.pack(t)
	if _, err := os.Stat(s.cfg.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder of packed copies: %v, want none", err)
	}
}
