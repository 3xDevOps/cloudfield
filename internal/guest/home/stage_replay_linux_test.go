package home

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// replayCase is a sequence of requests a guest sent for one program's
// syscalls, as recorded on a session VM, one line per request in the order
// the service received them: method, handle or NONE, then the open flags,
// the path and what it set, as the capture's tables print them. A line may
// end with "= ERRNO" for the answer the request must now get, else 0.
// "restore" stands for a save and restore of the VM, which brings a new
// service; "reserve low" and "reserve high" move the data filesystem's free
// space below and above its reserve. The k-th Write writes len bytes of the
// k-th letter.
type replayCase struct {
	name, record string
	steps        []string
	// want is the file's content at the end; inPlace, that the file keeps
	// its inode and may read cut between the steps, as main writes it.
	want    func(old string) string
	inPlace bool
	mode    uint32
}

var replayErrnos = map[string]syscall.Errno{"EBUSY": unix.EBUSY, "ESTALE": unix.ESTALE}

var openWithTruncate = []string{
	"Open h3 0o100001 1",
	"Setattr NONE 1 size=0",
	"Write h3 1 len=33",
	"Release h3",
}

var replayCases = []replayCase{{
	name: "open(O_WRONLY|O_TRUNC), write, close", record: "b-trunc-pinned-r1, o-trunc-pinned-r1",
	steps: openWithTruncate,
	want:  func(string) string { return strings.Repeat("a", 33) },
}, {
	name: "open(O_WRONLY|O_TRUNC), killed before its write", record: "b-trunc-pinned-r1, to the Setattr",
	steps: []string{"Open h3 0o100001 1", "Setattr NONE 1 size=0", "Release h3"},
	want:  func(old string) string { return old },
}, {
	// The VM saved and restored between the open and its truncate: the new
	// service holds no writer, so the truncate by path is refused and the
	// program's open fails; the handle the old service staged is stale.
	name: "open(O_WRONLY|O_TRUNC) with a restore before the truncate", record: "b-trunc-pinned-r1, restored after the Open",
	steps: []string{"Open h3 0o100001 1", "restore", "Setattr NONE 1 size=0 = EBUSY", "Write h3 1 len=33 = ESTALE", "Release h3"},
	want:  func(old string) string { return old },
}, {
	name: "open(O_WRONLY), restore, ftruncate, write, close", record: "b-pause-pinned-1",
	steps: []string{"Getattr NONE 1", "Open h71 0o100001 1", "restore", "Setattr h71 1 size=0 = ESTALE", "Write h71 1 len=32 = ESTALE", "Release h71"},
	want:  func(old string) string { return old },
}, {
	// Below the reserve at the open the handle writes in place, and the
	// truncate by path follows it there however the reserve reads by then.
	name: "open(O_WRONLY|O_TRUNC) below the reserve, truncate above it", record: "b-trunc-pinned-r1, reserve moved",
	steps:   []string{"reserve low", "Open h3 0o100001 1", "reserve high", "Setattr NONE 1 size=0", "Write h3 1 len=33", "Release h3"},
	want:    func(string) string { return strings.Repeat("a", 33) },
	inPlace: true,
}, {
	name: "open(O_WRONLY), ftruncate, write, close", record: "b-ftrunc-pinned-r1",
	steps: []string{"Getattr NONE 1", "Open h9 0o100001 1", "Setattr h9 1 size=0", "Write h9 1 len=34", "Release h9"},
	want:  func(string) string { return strings.Repeat("a", 34) },
}, {
	name: "truncate(path, 0)", record: "b-pathtrunc-pinned-r1",
	steps: []string{"Getattr NONE 1", "Setattr NONE 1 size=0 = EBUSY"},
	want:  func(old string) string { return old },
}, {
	name: "open(O_WRONLY|O_APPEND), write, close", record: "b-append-pinned-r1",
	steps: []string{"Getattr NONE 1", "Open h19 0o102001 1", "Write h19 1 len=34", "Release h19"},
	want:  func(old string) string { return old + strings.Repeat("a", 34) },
}, {
	name: "open(O_WRONLY), write, fsync, close", record: "b-fsync-pinned-r1",
	steps: []string{"Getattr NONE 1", "Open h31 0o100001 1", "Write h31 1 len=33", "Fsync h31 1", "Release h31"},
	want:  func(old string) string { return strings.Repeat("a", 33) + old[33:] },
}, {
	name: "open(O_WRONLY), fchmod, close", record: "b-fchmod-pinned-r1",
	steps: []string{"Open h3 0o100001 1", "Setattr NONE 1 mode=384", "Release h3"},
	want:  func(old string) string { return old },
	mode:  0o600,
}, {
	name: "open(O_WRONLY|O_TRUNC), write, fchmod, close", record: "b-trunc-pinned-r1 with b-fchmod-pinned-r1's Setattr",
	steps: []string{"Open h3 0o100001 1", "Setattr NONE 1 size=0", "Write h3 1 len=33", "Setattr NONE 1 mode=384", "Release h3"},
	want:  func(string) string { return strings.Repeat("a", 33) },
	mode:  0o600,
}}

// replayer sends recorded requests to the services of one VM over home.
type replayer struct {
	t       *testing.T
	home    string
	vm      *measuredVM
	handles map[uint64]*guestpb.HomeHandle
	writes  int
}

// run sends one recorded line, with "1" naming p, and returns its answer.
func (r *replayer) run(line, p string) syscall.Errno {
	t := r.t
	t.Helper()
	switch line {
	case "restore":
		r.vm.close()
		r.vm = newMeasuredVM(t, r.home)
		return 0
	case "reserve low", "reserve high":
		r.vm.free.Store(map[string]uint64{"reserve low": 1 << 30, "reserve high": 50 << 30}[line])
		r.vm.next(nil)
		return 0
	}
	f := strings.Fields(line)
	method, ref, rest := f[0], f[1], f[2:]
	var h *guestpb.HomeHandle
	if ref != "NONE" {
		id, err := strconv.ParseUint(strings.TrimPrefix(ref, "h"), 10, 64)
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		if h = r.handles[id]; h == nil {
			flags, err := strconv.ParseUint(rest[0], 0, 32)
			if err != nil {
				t.Fatalf("%q: %v", line, err)
			}
			h, rest = handle(id, int(flags)), rest[1:]
			r.handles[id] = h
		}
	}
	path := ""
	if len(rest) > 0 && !strings.Contains(rest[0], "=") {
		path, rest = rest[0], rest[1:]
		if path == "1" {
			path = p
		}
	}
	set := map[string]uint64{}
	for _, kv := range rest {
		k, v, _ := strings.Cut(kv, "=")
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		set[k] = n
	}
	ctx := t.Context()
	switch method {
	case "Open":
		a, _ := r.vm.Open(ctx, &guestpb.HomeOpenRequest{Path: path, Handle: h})
		if a.GetErrno() == 0 {
			h.Node, h.Share = a.GetAttr().GetNode(), new(uint32)
			*h.Share = uint32(r.share(path))
		}
		return syscall.Errno(a.GetErrno())
	case "Getattr":
		a, _ := r.vm.Getattr(ctx, &guestpb.HomeNodeRequest{Path: path, Handle: h})
		return syscall.Errno(a.GetErrno())
	case "Setattr":
		req := &guestpb.HomeSetattrRequest{Path: path, Handle: h}
		if size, ok := set["size"]; ok {
			req.Size = &size
		}
		if mode, ok := set["mode"]; ok {
			m := uint32(mode)
			req.Mode = &m
		}
		a, _ := r.vm.Setattr(ctx, req)
		return syscall.Errno(a.GetErrno())
	case "Write":
		data := strings.Repeat(string(rune('a'+r.writes)), int(set["len"]))
		r.writes++
		a, _ := r.vm.Write(ctx, &guestpb.HomeWriteRequest{Path: path, Handle: h, Data: []byte(data)})
		return syscall.Errno(a.GetErrno())
	case "Fsync":
		a, _ := r.vm.Fsync(ctx, &guestpb.HomeHandleRequest{Path: path, Handle: h})
		return syscall.Errno(a.GetErrno())
	case "Release":
		a, _ := r.vm.Release(ctx, &guestpb.HomeHandleRequest{Handle: h})
		return syscall.Errno(a.GetErrno())
	}
	t.Fatalf("%q: no such request", line)
	return 0
}

func (r *replayer) share(p string) int {
	n, _, _ := strings.Cut(p, "/")
	i, err := strconv.Atoi(n)
	if err != nil {
		r.t.Fatal(err)
	}
	return i
}

// replay sends c's lines naming rel through p, and checks each answer and
// the file at the end; unless c writes in place, another VM and the host
// read a whole version, the old or the last, after every line.
func replay(t *testing.T, c replayCase, rel, p string) {
	t.Helper()
	home := pinnedHome(t)
	host := filepath.Join(home, rel)
	old := madeUp(rel, "old", 300)
	b := pinnedVM(t, home)
	r := &replayer{t: t, home: home, vm: newMeasuredVM(t, home), handles: map[uint64]*guestpb.HomeHandle{}}
	before := inode(t, host)
	for _, line := range c.steps {
		req, answer, _ := strings.Cut(line, " = ")
		want := replayErrnos[answer]
		if got := r.run(req, p); got != want {
			t.Errorf("%s of %s = %v, want %v", req, c.record, got, want)
		}
		if !c.inPlace {
			expectWhole(t, req, home, rel, b, old, c.want(old))
		}
	}
	expectWhole(t, "the last request", home, rel, b, c.want(old))
	if after := inode(t, host); (after == before) != (c.inPlace || c.want(old) == old && c.mode == 0) {
		t.Errorf("the file went from inode %d to %d", before, after)
	}
	if c.mode != 0 {
		if info, err := os.Stat(host); err != nil || uint32(info.Mode().Perm()) != c.mode {
			t.Errorf("the file's mode is %v, %v; want %o", info.Mode().Perm(), err, c.mode)
		}
	}
}

func TestAPinnedFileAnswersTheRecordedGuestSequences(t *testing.T) {
	for _, c := range replayCases {
		t.Run(c.name, func(t *testing.T) {
			for _, rel := range pinnedNames {
				t.Run(rel, func(t *testing.T) { replay(t, c, rel, pinnedShare(rel)) })
			}
		})
	}
}

// Without the pinned mark, the same file served as a plain subpath, and a
// file of the home, are written in place as before: a truncate by path is
// applied.
func TestAFileWithoutThePinnedMarkAnswersTheRecordedSequencesInPlace(t *testing.T) {
	rel := pinnedNames[0]
	unmarked := strconv.Itoa(1 + 2*len(pinnedNames))
	for _, c := range []replayCase{{
		name: "open(O_WRONLY|O_TRUNC), write, close", record: "b-trunc-plain-r1",
		steps: openWithTruncate,
		want:  func(string) string { return strings.Repeat("a", 33) },
	}, {
		name: "truncate(path, 0)", record: "b-pathtrunc-plain-r1",
		steps: []string{"Setattr NONE 1 size=0"},
		want:  func(string) string { return "" },
	}, {
		name: "open(O_WRONLY|O_TRUNC) with a restore before the truncate", record: "b-trunc-plain-r1, restored after the Open",
		steps: []string{"Open h3 0o100001 1", "restore", "Setattr NONE 1 size=0", "Write h3 1 len=33", "Release h3"},
		want:  func(string) string { return strings.Repeat("a", 33) },
	}} {
		c.inPlace = true
		for name, p := range map[string]string{"a plain subpath share": unmarked, "the home share": "0/" + rel} {
			t.Run(c.name+" through "+name, func(t *testing.T) { replay(t, c, rel, p) })
		}
	}
}
