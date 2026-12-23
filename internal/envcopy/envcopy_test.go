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
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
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
	s.held[machine] = map[string]bool{}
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
	s.save(t, "aether/member-one:1", 200<<10)
	s.save(t, "aether/member-two:1", 100<<10)
	s.pack(t)
	s.holding(t, "aether/member-one:1")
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
	old := s.holding(t, "aether/member-two:1", "a")
	s.save(t, "aether/member-two:2", 100<<10)
	s.wanted = slices.DeleteFunc(s.wanted, func(ref string) bool { return ref == "aether/member-two:1" })
	s.pack(t)
	s.holding(t, "aether/member-two:2")
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.holding(t, "aether/member-two:2", "a")
	if _, err := store.LookupBase(Ref(old)); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("the replaced environment = %v, want it gone", err)
	}
}

// After a restart the main server does not know what each machine holds
// until it reports, and packs nothing for it before.
func TestARestartPacksNothingBeforeAMachineReported(t *testing.T) {
	s := newSite(t)
	s.save(t, "aether/member-one:1", 100<<10)
	s.save(t, "aether/member-two:1", 100<<10)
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
	s.holding(t, "aether/member-one:1", "a")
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
	s.save(t, "aether/member-one:1", 100<<10)
	s.save(t, "aether/member-two:1", 100<<10)
	s.before = func(string) error {
		s.machines = nil
		return nil
	}
	s.pack(t)
	if !slices.Equal(s.packs, []string{"aether/member-one:1"}) {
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
	digest := s.holding(t, "aether/member-one:1", "a")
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
	s.save(t, "aether/member-one:1", 2<<20)
	s.pack(t)
	digest := s.Digest("aether/member-one:1")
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
	s.save(t, "aether/member-one:1", 100<<10)
	s.save(t, "aether/member-two:1", 100<<10)
	broken := errors.New("a read error")
	s.before = func(ref string) error {
		if ref == "aether/member-one:1" {
			return broken
		}
		return nil
	}
	if err := s.Pack(t.Context()); !errors.Is(err, broken) {
		t.Errorf("Pack = %v, want what was wrong with the first", err)
	}
	if s.Digest("aether/member-one:1") != "" || s.Digest("aether/member-two:1") == "" || len(s.packs) != 2 {
		t.Errorf("packed %v; want each tried once and the second packed", s.packs)
	}
}

func TestNothingIsPackedWithoutAMachine(t *testing.T) {
	s := newSite(t)
	s.machines = nil
	s.save(t, "aether/member-one:1", 100<<10)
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
	s.save(t, "aether/member-one:1", 2<<20)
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
	s.holding(t, "aether/member-one:1", "a")
}

func TestAMachineStopsWhereSessionsNeedTheRoom(t *testing.T) {
	s := newSite(t)
	s.save(t, "aether/member-one:1", 100<<10)
	s.pack(t)
	full := disk.NewLedger(func() (disk.Usage, error) {
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 19 << 30}, nil
	}, 0, 32<<30)
	store, _ := openStore(t, full)
	var short *disk.Shortage
	if err := NewPuller(s.http.Client(), s.http.URL, store).Pull(t.Context()); !errors.As(err, &short) {
		t.Errorf("Pull without room = %v, want the ledger's refusal", err)
	}
	s.holding(t, "aether/member-one:1")
}

func TestAnEnvironmentThatIsNotTheListedOneIsLeftForAWhile(t *testing.T) {
	s := newSite(t)
	s.save(t, "aether/member-one:1", 100<<10)
	s.save(t, "aether/member-two:1", 100<<10)
	s.pack(t)
	one := s.Digest("aether/member-one:1")
	two := s.Digest("aether/member-two:1")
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
	s.holding(t, "aether/member-one:1")
	s.holding(t, "aether/member-two:1", "a")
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
	s.save(t, "aether/member-one:1", 100<<10)
	s.pack(t)
	store, _ := openStore(t, unchecked())
	p := NewPuller(s.http.Client(), s.http.URL, store)
	if err := p.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	digest := s.holding(t, "aether/member-one:1", "a")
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
	s.holding(t, "aether/member-one:1")
	if _, err = store.LookupBase(Ref(digest)); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("what the machine may not have any more = %v, want it gone", err)
	}
	if held, wanted := s.Copied("a"); held != 0 || wanted != 0 {
		t.Errorf("Copied = %d of %d, want none of none", held, wanted)
	}
}
