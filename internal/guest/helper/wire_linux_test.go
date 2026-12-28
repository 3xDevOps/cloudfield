package helper

import (
	"os"
	"syscall"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	helperv1 "github.com/cloudfield-ai/cloudfield/wire/helper/v1"
)

// Every message, field and enum value the wire module has for the helper
// is the helper's own, under the same name and number, and its methods and
// port are the helper's.
func TestTheWireMessagesAreTheHelpers(t *testing.T) {
	t.Parallel()
	own := guestpb.File_guest_proto
	wire := helperv1.File_helper_proto
	messages := wire.Messages()
	for i := range messages.Len() {
		m := messages.Get(i)
		mine := own.Messages().ByName(m.Name())
		if mine == nil {
			t.Errorf("the helper has no message %s", m.Name())
			continue
		}
		for j := range m.Fields().Len() {
			f := m.Fields().Get(j)
			g := mine.Fields().ByNumber(f.Number())
			if g == nil || g.Name() != f.Name() || g.Kind() != f.Kind() || g.Cardinality() != f.Cardinality() || named(g) != named(f) {
				t.Errorf("%s.%s = %d is not the helper's field: %v", m.Name(), f.Name(), f.Number(), g)
			}
		}
		// A number the helper uses and the wire message does not is
		// reserved there, so that it is never given another meaning.
		for j := range mine.Fields().Len() {
			g := mine.Fields().Get(j)
			if m.Fields().ByNumber(g.Number()) == nil && !m.ReservedRanges().Has(g.Number()) {
				t.Errorf("%s does not reserve %d, the helper's %s", m.Name(), g.Number(), g.Name())
			}
		}
	}
	enums := wire.Enums()
	for i := range enums.Len() {
		e := enums.Get(i)
		mine := own.Enums().ByName(e.Name())
		if mine == nil || mine.Values().Len() != e.Values().Len() {
			t.Errorf("enum %s is not the helper's", e.Name())
			continue
		}
		for j := range e.Values().Len() {
			v := e.Values().Get(j)
			if w := mine.Values().ByNumber(v.Number()); w == nil || w.Name() != v.Name() {
				t.Errorf("%s = %d is not the helper's value", v.Name(), v.Number())
			}
		}
	}
	for wireName, name := range map[string]string{
		helperv1.MethodSpawn: guestpb.Guest_Spawn_FullMethodName, helperv1.MethodRead: guestpb.Guest_Read_FullMethodName,
		helperv1.MethodWrite: guestpb.Guest_Write_FullMethodName, helperv1.MethodSignal: guestpb.Guest_Signal_FullMethodName,
		helperv1.MethodStatus: guestpb.Guest_Status_FullMethodName,
	} {
		if wireName != name {
			t.Errorf("method %s is the helper's %s", wireName, name)
		}
	}
	if helperv1.Port != guest.APIPort {
		t.Errorf("port %d is the helper's %d", helperv1.Port, guest.APIPort)
	}
}

// named is the message or enum a field holds, by its name without the
// package, which differs between the two files.
func named(f protoreflect.FieldDescriptor) protoreflect.Name {
	switch {
	case f.Message() != nil:
		return f.Message().Name()
	case f.Enum() != nil:
		return f.Enum().Name()
	}
	return ""
}

// The helper answers a caller that has only the wire module's messages:
// it runs a program, gives its output from an offset, takes its input and
// a signal, and says how it ended.
func TestTheHelperAnswersTheWireMessages(t *testing.T) {
	if !apart(t) {
		return
	}
	socket, _ := startHelper(t)
	conn, err := guest.DialConn(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	api := helperv1.NewClient(conn)
	ctx := testContext(t)
	process := func(id string, argv ...string) *helperv1.SpawnRequest {
		return &helperv1.SpawnRequest{Process: &helperv1.Process{
			Id: t.Name() + "/" + id, Argv: argv, Env: []string{"PATH=" + os.Getenv("PATH")}, User: self, Lossless: true, NoNewPrivileges: true,
		}}
	}
	read := func(id string, stream helperv1.Stream, offset int64, want string) {
		t.Helper()
		var got []byte
		for len(got) < len(want) {
			reply, readErr := api.Read(ctx, &helperv1.ReadRequest{Id: t.Name() + "/" + id, Stream: stream, Offset: offset + int64(len(got)), MaxBytes: 1 << 10})
			if readErr != nil || reply.GetOffset() != offset+int64(len(got)) || (len(reply.GetData()) == 0 && reply.GetEof()) {
				t.Fatalf("read of %s at %d = %v, %v; have %q, want %q", id, offset, reply, readErr, got, want)
			}
			got = append(got, reply.GetData()...)
		}
		if string(got) != want {
			t.Fatalf("%s from %d is %q, want %q", id, offset, got, want)
		}
	}

	first := process("p1", "/bin/sh", "-c", "echo out; echo err >&2; cat")
	if _, err = api.Spawn(ctx, first); err != nil {
		t.Fatal(err)
	}
	read("p1", helperv1.Stream_STREAM_STDOUT, 0, "out\n")
	read("p1", helperv1.Stream_STREAM_STDERR, 0, "err\n")
	written, err := api.Write(ctx, &helperv1.WriteRequest{Id: first.GetProcess().GetId(), Data: []byte("typed\n")})
	if err != nil || written.GetWritten() != 6 {
		t.Fatalf("write = %v, %v", written, err)
	}
	read("p1", helperv1.Stream_STREAM_STDOUT, 4, "typed\n")
	// The read at 4 acknowledged the bytes before it, which the helper no
	// longer holds: a read from before them starts where the stream is held.
	held, err := api.Read(ctx, &helperv1.ReadRequest{Id: first.GetProcess().GetId(), Stream: helperv1.Stream_STREAM_STDOUT, Offset: 1, MaxBytes: 1 << 10})
	if err != nil || held.GetOffset() != 4 || string(held.GetData()) != "typed\n" {
		t.Fatalf("read from before an acknowledged offset = %v, %v", held, err)
	}
	state, err := api.Status(ctx, &helperv1.StatusRequest{Id: first.GetProcess().GetId()})
	if err != nil || state.GetExited() {
		t.Fatalf("status of a process that reads its input = %v, %v", state, err)
	}
	if _, err = api.Write(ctx, &helperv1.WriteRequest{Id: first.GetProcess().GetId(), Close: true}); err != nil {
		t.Fatal(err)
	}
	state, err = api.Status(ctx, &helperv1.StatusRequest{Id: first.GetProcess().GetId(), Wait: true})
	if err != nil || !state.GetExited() || state.GetExitCode() != 0 {
		t.Fatalf("status after its input closed = %v, %v", state, err)
	}
	end, err := api.Read(ctx, &helperv1.ReadRequest{Id: first.GetProcess().GetId(), Stream: helperv1.Stream_STREAM_STDOUT, Offset: 10, MaxBytes: 1 << 10})
	if err != nil || !end.GetEof() || len(end.GetData()) != 0 || end.GetOffset() != 10 {
		t.Fatalf("read at the end = %v, %v", end, err)
	}

	if _, err = api.Spawn(ctx, first); status.Code(err) != codes.AlreadyExists {
		t.Errorf("a second process under a used id = %v", err)
	}
	_, err = api.Spawn(ctx, process("p2", "/nonexistent/program"))
	if failure, ok := helperv1.StartFailure(err); !ok || failure.GetExitCode() != 127 {
		t.Errorf("a program that does not exist = %v, %v", failure, err)
	}
	if _, ok := helperv1.StartFailure(status.Error(codes.NotFound, "other")); ok {
		t.Error("an error without the detail counts as a failed start")
	}
	if _, err = api.Status(ctx, &helperv1.StatusRequest{Id: t.Name() + "/never"}); status.Code(err) != codes.NotFound {
		t.Errorf("status of an id never used = %v", err)
	}

	third := process("p3", "/bin/sh", "-c", "sleep 600")
	if _, err = api.Spawn(ctx, third); err != nil {
		t.Fatal(err)
	}
	if _, err = api.Signal(ctx, &helperv1.SignalRequest{Id: third.GetProcess().GetId(), Signal: int32(syscall.SIGKILL)}); err != nil {
		t.Fatal(err)
	}
	state, err = api.Status(ctx, &helperv1.StatusRequest{Id: third.GetProcess().GetId(), Wait: true})
	if err != nil || state.GetExitCode() != 128+int32(syscall.SIGKILL) {
		t.Fatalf("status after SIGKILL = %v, %v", state, err)
	}
}
