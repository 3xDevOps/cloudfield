package home

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// everyRequest is, for each method of the service, requests naming the
// file at p: one with only its paths set, one with every other field of a
// value kind set, one per such field, and each of those again with h.
func everyRequest(t *testing.T, p string, h *guestpb.HomeHandle) map[string][]proto.Message {
	t.Helper()
	api := reflect.TypeFor[guestpb.HomeServer]()
	out := map[string][]proto.Message{}
	for i := range api.NumMethod() {
		m := api.Method(i)
		if m.Type.NumIn() != 2 {
			continue
		}
		req := m.Type.In(1).Elem()
		fresh := func() protoreflect.Message {
			msg := reflect.New(req).Interface().(proto.Message).ProtoReflect()
			for _, name := range []protoreflect.Name{"path", "new_path"} {
				if fd := msg.Descriptor().Fields().ByName(name); fd != nil {
					msg.Set(fd, protoreflect.ValueOfString(p))
				}
			}
			return msg
		}
		var values []protoreflect.FieldDescriptor
		fields := fresh().Descriptor().Fields()
		for j := range fields.Len() {
			fd := fields.Get(j)
			if fd.Name() != "path" && fd.Name() != "new_path" && fd.Kind() != protoreflect.MessageKind && !fd.IsList() && !fd.IsMap() {
				values = append(values, fd)
			}
		}
		all := fresh()
		reqs := []protoreflect.Message{fresh(), all}
		for _, fd := range values {
			all.Set(fd, valueFor(t, fd))
			one := fresh()
			one.Set(fd, valueFor(t, fd))
			reqs = append(reqs, one)
		}
		for _, r := range reqs {
			out[m.Name] = append(out[m.Name], r.Interface())
			if fd := r.Descriptor().Fields().ByName("handle"); fd != nil && h != nil {
				with := proto.Clone(r.Interface()).ProtoReflect()
				with.Set(fd, protoreflect.ValueOfMessage(proto.Clone(h).ProtoReflect()))
				out[m.Name] = append(out[m.Name], with.Interface())
			}
		}
	}
	if len(out) < 21 || out["WriteCut"] == nil {
		t.Fatalf("found %d methods of the service", len(out))
	}
	return out
}

// valueFor is a value of fd's kind; a size set to 0 is the one that would
// empty the file.
func valueFor(t *testing.T, fd protoreflect.FieldDescriptor) protoreflect.Value {
	t.Helper()
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return protoreflect.ValueOfBool(true)
	case protoreflect.Uint64Kind:
		return protoreflect.ValueOfUint64(0)
	case protoreflect.Uint32Kind:
		return protoreflect.ValueOfUint32(0o600)
	case protoreflect.Int64Kind:
		return protoreflect.ValueOfInt64(0)
	case protoreflect.Int32Kind:
		return protoreflect.ValueOfInt32(0)
	case protoreflect.BytesKind:
		return protoreflect.ValueOfBytes([]byte("x"))
	case protoreflect.StringKind:
		return protoreflect.ValueOfString("x")
	case protoreflect.EnumKind:
		return protoreflect.ValueOfEnum(0)
	}
	t.Fatalf("no value for %s of kind %v", fd.FullName(), fd.Kind())
	return protoreflect.Value{}
}

// No request of any method, by path or through a handle the service holds
// open on the file, gives the pinned file another inode.
func TestNoRequestGivesThePinnedFileAnotherInode(t *testing.T) {
	rel := pinnedNames[0]
	p := pinnedShare(rel)
	states := map[string]func(t *testing.T, s *server) *guestpb.HomeHandle{
		"no handle": func(*testing.T, *server) *guestpb.HomeHandle { return nil },
		"a write handle": func(t *testing.T, s *server) *guestpb.HomeHandle {
			return openOn(t, s, p, unix.O_WRONLY)
		},
		"a write handle after a WriteCut": func(t *testing.T, s *server) *guestpb.HomeHandle {
			h := openOn(t, s, p, unix.O_RDWR)
			if r, _ := s.WriteCut(t.Context(), &guestpb.HomeWriteRequest{Path: p, Handle: h, Data: []byte("new")}); r.GetErrno() != 0 {
				t.Fatalf("WriteCut = %v", syscall.Errno(r.GetErrno()))
			}
			return h
		},
		"an O_APPEND handle": func(t *testing.T, s *server) *guestpb.HomeHandle {
			return openOn(t, s, p, unix.O_WRONLY|unix.O_APPEND)
		},
		"a read handle": func(t *testing.T, s *server) *guestpb.HomeHandle {
			return openOn(t, s, p, unix.O_RDONLY)
		},
	}
	for name, state := range states {
		t.Run(name, func(t *testing.T) {
			home := pinnedHome(t)
			host := filepath.Join(home, rel)
			before := inode(t, host)
			s := pinnedService(t, home)
			for method, reqs := range everyRequest(t, p, state(t, s)) {
				for i, req := range reqs {
					s := pinnedService(t, home)
					if h := state(t, s); h != nil {
						if fd := req.ProtoReflect().Descriptor().Fields().ByName("handle"); fd != nil && req.ProtoReflect().Has(fd) {
							req = proto.Clone(req)
							req.ProtoReflect().Set(fd, protoreflect.ValueOfMessage(h.ProtoReflect()))
						}
					}
					reflect.ValueOf(s).MethodByName(method).Call([]reflect.Value{reflect.ValueOf(t.Context()), reflect.ValueOf(req)})
					if after := inode(t, host); after != before {
						t.Fatalf("%s request %d (%v) gave the file inode %d, was %d", method, i, req, after, before)
					}
				}
			}
		})
	}
}

// pinnedService is one VM's service over home, as guestVM serves it.
func pinnedService(t *testing.T, home string) *server {
	t.Helper()
	shares := []Share{{Source: home}}
	for _, rel := range pinnedNames {
		shares = append(shares, Share{Source: home, Subpath: rel})
	}
	s := newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: shares}, Reserve{MinFree: -1})
	t.Cleanup(s.close)
	return s
}

var openIDs uint64

func openOn(t *testing.T, s *server, p string, flags int) *guestpb.HomeHandle {
	t.Helper()
	openIDs++
	h := handle(openIDs, flags)
	r, _ := s.Open(t.Context(), &guestpb.HomeOpenRequest{Path: p, Handle: h})
	if r.GetErrno() != 0 {
		t.Fatalf("open %s = %v", p, syscall.Errno(r.GetErrno()))
	}
	h.Node = r.GetAttr().GetNode()
	return h
}

// A VM lost while its helper holds a truncate, or a writer killed before
// its write, leaves the old file whole with its inode.
func TestAWriterStoppedAfterItsTruncateLeavesTheOldFile(t *testing.T) {
	for _, lost := range []bool{false, true} {
		home := pinnedHome(t)
		rel := pinnedNames[0]
		host, p := filepath.Join(home, rel), pinnedShare(rel)
		old, before := readHost(t, host), inode(t, host)
		v := newGuestVM(t, home, true)
		f, errno := v.open(1, unix.O_WRONLY, p)
		mustNot(t, "open", errno)
		_, errno = v.setattr(p, f, size(0))
		mustNot(t, "ftruncate", errno)
		if lost {
			v.lose()
		} else {
			mustNot(t, "close", v.release(f))
		}
		if got := readHost(t, host); got != old || inode(t, host) != before {
			t.Errorf("VM lost %v: the file is %d bytes %.40q with inode %d, want the old %d bytes with inode %d", lost, len(got), got, inode(t, host), len(old), before)
		}
	}
}

// The service keeps no state for a held truncate: neither it nor its
// reserve record gained a field, and the helper's hold lives in the VM.
func TestTheServiceKeepsNoNewState(t *testing.T) {
	fields := func(typ reflect.Type) []string {
		var out []string
		for i := range typ.NumField() {
			out = append(out, typ.Field(i).Name)
		}
		return out
	}
	for typ, want := range map[reflect.Type][]string{
		reflect.TypeFor[server](): {"UnimplementedHomeServer", "shares", "uid", "gid", "started", "space", "mu", "handles", "locks", "marker",
			"markerGap", "waitSlice", "waiting", "lockSeq", "lockGen", "silent", "lastTick", "notBefore", "genMu"},
		reflect.TypeFor[space](): {"reserve", "measure", "mu", "read", "short", "held"},
	} {
		if got := fields(typ); !slices.Equal(got, want) {
			t.Errorf("%s has fields %v, want %v", typ, got, want)
		}
	}
}

// A WriteCut that fails to write leaves the file as it was: the data is
// written before the file is cut.
func TestAWriteCutThatCannotWriteLeavesTheFile(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[0]
	host, p := filepath.Join(home, rel), pinnedShare(rel)
	old := readHost(t, host)
	s := pinnedService(t, home)
	h := openOn(t, s, p, unix.O_WRONLY)
	var limit unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	// With no file size allowed, a write at 0 fails with EFBIG and a cut
	// still succeeds.
	if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{Cur: 0, Max: limit.Max}); err != nil {
		t.Fatal(err)
	}
	r, _ := s.WriteCut(t.Context(), &guestpb.HomeWriteRequest{Path: p, Handle: h, Data: []byte("new")})
	if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	if syscall.Errno(r.GetErrno()) != unix.EFBIG {
		t.Errorf("WriteCut over the file size limit = %v, want EFBIG", syscall.Errno(r.GetErrno()))
	}
	if got := readHost(t, host); got != old {
		t.Errorf("the file is %d bytes %.40q, want the old %d bytes", len(got), got, len(old))
	}
}

// WriteCut refuses what the helper never sends.
func TestWriteCutRefusesWhatTheHelperNeverSends(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[0]
	host, p := filepath.Join(home, rel), pinnedShare(rel)
	old := readHost(t, host)
	s := pinnedService(t, home)
	w, appending := openOn(t, s, p, unix.O_WRONLY), openOn(t, s, p, unix.O_WRONLY|unix.O_APPEND)
	for name, req := range map[string]*guestpb.HomeWriteRequest{
		"an offset":     {Path: p, Handle: w, Offset: 1, Data: []byte("new")},
		"no data":       {Path: p, Handle: w},
		"an append":     {Path: p, Handle: appending, Data: []byte("new")},
		"too much data": {Path: p, Handle: w, Data: make([]byte, maxIO+1)},
	} {
		if r, _ := s.WriteCut(t.Context(), req); syscall.Errno(r.GetErrno()) != unix.EINVAL {
			t.Errorf("WriteCut with %s = %v, want EINVAL", name, syscall.Errno(r.GetErrno()))
		}
	}
	if got := readHost(t, host); got != old {
		t.Errorf("the file is %.40q, want the old one", got)
	}
}

// A repeated WriteCut is answered from its first run, and a first attempt
// read after its repeat from the repeat's run: it runs once.
func TestAWriteCutRunsAtMostOnce(t *testing.T) {
	for _, attempts := range [][]int{{1, 2}, {2, 1}} {
		home := pinnedHome(t)
		rel := pinnedNames[0]
		host, p := filepath.Join(home, rel), pinnedShare(rel)
		c := &keptCall{t: t, s: pinnedService(t, home), k: newKept()}
		c.heard = c.k.service
		h := handle(1, unix.O_WRONLY)
		if errno := c.errno("00000000000000b1", 1, 1, 1, &guestpb.HomeOpenRequest{Path: p, Handle: h}); errno != 0 {
			t.Fatalf("open = %v", errno)
		}
		cut := writeCut{&guestpb.HomeWriteRequest{Path: p, Handle: h, Data: []byte("new")}}
		for i, attempt := range attempts {
			if errno := c.errno("00000000000000b1", 2, 2, attempt, cut); errno != 0 {
				t.Fatalf("attempt %d = %v", attempt, errno)
			}
			if i == 0 {
				// The file changes after the run; a second run would cut it.
				if err := os.WriteFile(host, []byte("changed since"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if got := readHost(t, host); got != "changed since" || c.runs != 2 {
			t.Errorf("attempts %v: the file is %q after %d runs, want it unchanged after the open and one WriteCut", attempts, got, c.runs)
		}
	}
}

// Below the reserve, a WriteCut the service refuses records nothing of the
// file for the reserve, as main's refused truncate records nothing.
func TestARefusedWriteCutRecordsNothingForTheReserve(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[0]
	host := filepath.Join(home, rel)
	old := readHost(t, host)
	s := newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: home}, {Source: home, Subpath: rel, ReadOnly: true}}}, Reserve{Dir: "/data"})
	t.Cleanup(s.close)
	s.space.measure = func(string) (disk.Usage, error) { return disk.Usage{TotalBytes: 100 << 30}, nil }
	for name, c := range map[string]struct {
		h    *guestpb.HomeHandle
		p    string
		want syscall.Errno
	}{
		"through a read handle":                      {openOn(t, s, "0/"+rel, unix.O_RDONLY), "0/" + rel, unix.EBADF},
		"through a read handle on a read-only share": {openOn(t, s, "1", unix.O_RDONLY), "1", unix.EBADF},
		"for writing on a read-only share":           {handle(1000, unix.O_WRONLY), "1", unix.EROFS},
	} {
		r, _ := s.WriteCut(t.Context(), &guestpb.HomeWriteRequest{Path: c.p, Handle: c.h, Data: []byte("new")})
		s.space.mu.Lock()
		held := len(s.space.held)
		s.space.mu.Unlock()
		if syscall.Errno(r.GetErrno()) != c.want || held != 0 {
			t.Errorf("WriteCut %s = %v with %d files recorded for the reserve, want %v and none", name, syscall.Errno(r.GetErrno()), held, c.want)
		}
	}
	if got := readHost(t, host); got != old {
		t.Errorf("the file is %.40q, want the old one", got)
	}
}
