package home

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// byPathRequests are requests of every method of the service that name the
// pinned file at p with no handle: one with only its paths set, one with
// every other field of a value kind set, and one per such field.
func byPathRequests(t *testing.T, p string) map[string][]proto.Message {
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
		reqs := []proto.Message{fresh().Interface(), all.Interface()}
		for _, fd := range values {
			all.Set(fd, valueFor(t, fd))
			one := fresh()
			one.Set(fd, valueFor(t, fd))
			reqs = append(reqs, one.Interface())
		}
		out[m.Name] = reqs
	}
	if len(out) < 20 {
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

// send sends req to s's method of that name.
func send(t *testing.T, s *server, method string, req proto.Message) {
	reflect.ValueOf(s).MethodByName(method).Call([]reflect.Value{reflect.ValueOf(t.Context()), reflect.ValueOf(req)})
}

// The pinned file is replaced only by a write handle's Fsync or Release
// that publishes its stage: no request of any method naming the file by
// path replaces it, whether the VM holds no handle of it, a writer's
// unpublished stage, a stage only a reader keeps, or a handle that writes
// it in place; only then do the writers' own Fsync and Release, the staged
// one's alone replacing it.
func TestOnlyAStagedWriteHandleReplacesThePinnedFile(t *testing.T) {
	rel := pinnedNames[0]
	p := pinnedShare(rel)
	// staged: the handle setup returns writes a stage; inPlace: it writes
	// the file in place, which a size set by path may then cut.
	type state struct {
		setup           func(t *testing.T, a *measuredVM) *pinnedFile
		staged, inPlace bool
	}
	states := map[string]state{
		"no handle": {setup: func(*testing.T, *measuredVM) *pinnedFile { return nil }},
		"a writer's stage": {staged: true, setup: func(t *testing.T, a *measuredVM) *pinnedFile {
			w := openPinned(t, a.server, p, unix.O_WRONLY)
			w.truncate(0)
			w.write(0, "staged")
			return w
		}},
		"a stage only a reader keeps": {setup: func(t *testing.T, a *measuredVM) *pinnedFile {
			w := openPinned(t, a.server, p, unix.O_WRONLY)
			w.write(0, "staged")
			r := openPinned(t, a.server, p, unix.O_RDONLY)
			w.release()
			return r
		}},
		"a handle writing in place": {inPlace: true, setup: func(t *testing.T, a *measuredVM) *pinnedFile {
			a.free.Store(1 << 30)
			a.next(nil)
			w := openPinned(t, a.server, p, unix.O_WRONLY)
			a.free.Store(50 << 30)
			a.next(nil)
			return w
		}},
	}
	for name, st := range states {
		t.Run(name, func(t *testing.T) {
			for method, reqs := range byPathRequests(t, p) {
				for i, req := range reqs {
					home := pinnedHome(t)
					host := filepath.Join(home, rel)
					a := newMeasuredVM(t, home)
					f := st.setup(t, a)
					before, content := inode(t, host), readHost(t, host)
					send(t, a.server, method, req)
					if inode(t, host) != before {
						t.Fatalf("%s request %d by path (%v) replaced the file", method, i, req)
					}
					if got := readHost(t, host); !st.inPlace && got != content {
						t.Fatalf("%s request %d by path (%v) changed the file to %.40q", method, i, req, got)
					}
					if f == nil {
						continue
					}
					_, _ = a.Fsync(t.Context(), &guestpb.HomeHandleRequest{Path: f.p, Handle: f.h})
					_, _ = a.Release(t.Context(), &guestpb.HomeHandleRequest{Handle: f.h})
					if replaced := inode(t, host) != before; replaced != st.staged {
						t.Fatalf("after %s request %d by path, the handle's fsync and close replaced the file: %v, want %v", method, i, replaced, st.staged)
					}
				}
			}
		})
	}
}

func readHost(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
