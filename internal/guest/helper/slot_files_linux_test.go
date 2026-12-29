package helper

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

func sessionFile(name, data string) *guestpb.HelperFile {
	return &guestpb.HelperFile{Path: coordtransport.MountDir + "/" + name, Data: []byte(data)}
}

// startWithFiles starts helper a with one session-directory file and one
// socket beside it.
func startWithFiles(t *testing.T, table *slots) *guestpb.HelperRef {
	t.Helper()
	req := helperStart("a", "one")
	req.Files = []*guestpb.HelperFile{sessionFile("co-authors", "one\n")}
	req.Sockets = []*guestpb.HelperSocket{{Port: guest.HelperPortBase, Path: coordtransport.SocketPath}}
	if err := table.start(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	return req.GetHelper()
}

func recordedFiles(t *testing.T, records string) []slotFile {
	t.Helper()
	rec, err := readSlotRecord(slotRecordPath(records, "a"))
	if err != nil {
		t.Fatal(err)
	}
	return rec.Files
}

// A set of files becomes the helper's record, which a later change of the
// helper's state keeps and a boot places the helper from.
func TestSetHelperFilesRecordsTheSet(t *testing.T) {
	ctx, records, vm := t.Context(), t.TempDir(), &countedSlots{}
	table, err := newSlots(records, nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	ref := startWithFiles(t, table)
	if err = table.setFiles(ctx, ref, []*guestpb.HelperFile{sessionFile("co-authors", "two\n"), sessionFile("context", "c")}); err != nil {
		t.Fatal(err)
	}
	want := []slotFile{
		{Path: coordtransport.MountDir + "/co-authors", Data: []byte("two\n")},
		{Path: coordtransport.MountDir + "/context", Data: []byte("c")},
	}
	if got := recordedFiles(t, records); !reflect.DeepEqual(got, want) {
		t.Fatalf("recorded files = %+v, want %+v", got, want)
	}
	if !slices.Equal(vm.wrote, []string{"a"}) {
		t.Fatalf("directories written = %v, want the helper's once", vm.wrote)
	}
	if err = table.setFiles(ctx, ref, []*guestpb.HelperFile{sessionFile("co-authors", "two\n")}); err != nil {
		t.Fatal(err)
	}
	if err = table.quiesce(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if got := recordedFiles(t, records); !reflect.DeepEqual(got, want[:1]) {
		t.Fatalf("recorded files after a quiesce = %+v, want %+v", got, want[:1])
	}

	next, err := newSlots(records, nil, slotCheckouts, (&countedSlots{}).system())
	if err != nil {
		t.Fatal(err)
	}
	if got := next.byRun["a"].rec; !reflect.DeepEqual(got.Files, want[:1]) || len(got.Sockets) != 1 {
		t.Fatalf("after a boot the helper has the files %+v and the sockets %+v, want %+v and its one socket", got.Files, got.Sockets, want[:1])
	}
}

// A quiesced helper takes a set of files and stays quiesced.
func TestSetHelperFilesReachesAQuiescedHelper(t *testing.T) {
	ctx, records, vm := t.Context(), t.TempDir(), &countedSlots{}
	table, err := newSlots(records, nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	ref := startWithFiles(t, table)
	if err = table.quiesce(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if err = table.setFiles(ctx, ref, []*guestpb.HelperFile{sessionFile("co-authors", "two\n")}); err != nil {
		t.Fatal(err)
	}
	rec, err := readSlotRecord(slotRecordPath(records, "a"))
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != slotQuiesced || rec.Quiesces != 1 || string(rec.Files[0].Data) != "two\n" || !slices.Equal(vm.wrote, []string{"a"}) {
		t.Fatalf("record = %+v, directories written = %v; want the new file in a helper still quiesced", rec, vm.wrote)
	}
}

// A set that names anything but a plain file of the session directory, one
// of the helper's sockets, or more than a start takes is refused, and so
// is a call for another life, from a caller that is gone or for a helper
// that is being removed. A refused set changes nothing.
func TestSetHelperFilesRefusals(t *testing.T) {
	ctx, records, vm := t.Context(), t.TempDir(), &countedSlots{}
	table, err := newSlots(records, nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	ref := startWithFiles(t, table)
	before := recordedFiles(t, records)
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for _, c := range []struct {
		name  string
		ctx   context.Context
		ref   *guestpb.HelperRef
		files []*guestpb.HelperFile
		want  error
	}{
		{"another incarnation", ctx, &guestpb.HelperRef{RunId: "a", Generation: 3, Incarnation: "two"}, nil, errStale},
		{"an unknown helper", ctx, &guestpb.HelperRef{RunId: "b", Generation: 3, Incarnation: "one"}, nil, errUnknown},
		{"a caller that is gone", gone, ref, []*guestpb.HelperFile{sessionFile("co-authors", "two\n")}, context.Canceled},
		{"a file in a directory beneath", ctx, ref, []*guestpb.HelperFile{sessionFile("sub/co-authors", "x")}, errInvalid},
		{"a file of another directory", ctx, ref, []*guestpb.HelperFile{{Path: "/run/other/co-authors", Data: []byte("x")}}, errInvalid},
		{"the directory above", ctx, ref, []*guestpb.HelperFile{sessionFile("..", "x")}, errInvalid},
		{"one of its sockets", ctx, ref, []*guestpb.HelperFile{sessionFile(coordtransport.SocketName, "x")}, errInvalid},
		{"more than a start takes", ctx, ref, []*guestpb.HelperFile{sessionFile("context", string(make([]byte, slotFilesMax+1)))}, errInvalid},
	} {
		if err = table.setFiles(c.ctx, c.ref, c.files); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	if got := recordedFiles(t, records); !reflect.DeepEqual(got, before) || len(vm.wrote) != 0 {
		t.Fatalf("after the refusals the record holds %+v and %v directories were written; want %+v and none", got, vm.wrote, before)
	}

	if err = table.quiesce(ctx, ref); err != nil {
		t.Fatal(err)
	}
	markParked(t, table, "a")
	table.system.clear = func(context.Context, *slots, *slot) error { return errors.New("the cgroup did not empty") }
	if err = table.remove(ctx, ref); err == nil {
		t.Fatal("the removal ended, want it cut short")
	}
	if err = table.setFiles(ctx, ref, []*guestpb.HelperFile{sessionFile("co-authors", "two\n")}); !errors.Is(err, errPaused) {
		t.Fatalf("a set for a helper that is being removed: %v", err)
	}
	if got := recordedFiles(t, records); !reflect.DeepEqual(got, before) || len(vm.wrote) != 0 {
		t.Fatalf("a helper that is being removed got the files %+v, %v directories written", got, vm.wrote)
	}
}

// A set writes its files whole, removes only the regular files it does not
// name, and leaves a socket and a directory beside them as they are.
func TestSetDirFilesLeavesSockets(t *testing.T) {
	dir := t.TempDir()
	l, err := net.Listen("unix", filepath.Join(dir, coordtransport.SocketName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if err = os.Mkdir(filepath.Join(dir, "captures"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = setDirFiles(dir, map[string][]byte{"co-authors": []byte("one\n"), "context": []byte("c")}); err != nil {
		t.Fatal(err)
	}
	if err = setDirFiles(dir, map[string][]byte{"co-authors": []byte("two\n")}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if want := []string{"captures", "co-authors", coordtransport.SocketName}; !slices.Equal(names, want) {
		t.Fatalf("the directory holds %v, want %v", names, want)
	}
	data, err := os.ReadFile(filepath.Join(dir, "co-authors"))
	info, statErr := os.Stat(filepath.Join(dir, "co-authors"))
	if err != nil || statErr != nil || string(data) != "two\n" || info.Mode().Perm() != 0o644 {
		t.Fatalf("co-authors = %q, %v, %v, %v; want the second set's, readable by all", data, info, err, statErr)
	}
	conn, err := net.Dial("unix", filepath.Join(dir, coordtransport.SocketName))
	if err != nil {
		t.Fatalf("the socket beside the files no longer answers: %v", err)
	}
	_ = conn.Close()
}
