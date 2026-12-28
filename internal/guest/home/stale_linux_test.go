package home

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// The first attempt of an append, read late from the connection the guest
// dropped, comes after its repeat ran on a new connection and a later call
// dropped that result: it is refused, not appended again.
func TestFirstAttemptFromAnOlderConnectionIsRefused(t *testing.T) {
	dir, _ := fixture(t)
	l, err := net.Listen("unix", filepath.Join(dir, "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = Serve(l, Config{Shares: []Share{{Source: filepath.Join(dir, "home")}}}, Reserve{MinFree: -1}, "")
	}()
	t.Cleanup(func() { _ = l.Close() })
	client := func() guestpb.HomeClient {
		conn, dialErr := grpc.NewClient("unix://"+l.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return guestpb.NewHomeClient(conn)
	}
	var service string
	op := func(n, below uint64, attempt int) context.Context {
		return metadata.AppendToOutgoingContext(t.Context(), OpIDKey, "00000000000000b1-"+strconv.FormatUint(n, 10),
			AttemptKey, strconv.Itoa(attempt), DoneBelowKey, strconv.FormatUint(below, 10), ServiceKey, service)
	}
	dropped, current := client(), client()
	h := handle(1, unix.O_WRONLY|unix.O_APPEND)
	var md metadata.MD
	if r, openErr := dropped.Open(op(1, 1, 1), &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h}, grpc.Header(&md)); openErr != nil || r.GetErrno() != 0 {
		t.Fatalf("open = %v, %v", r, openErr)
	}
	service = md.Get(ServiceKey)[0]
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("x")}
	if r, writeErr := current.Write(op(2, 2, 2), write); writeErr != nil || r.GetErrno() != 0 {
		t.Fatalf("the repeat on the new connection = %v, %v", r, writeErr)
	}
	if _, err = current.Getattr(op(3, 3, 1), &guestpb.HomeNodeRequest{Path: "0/a.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err = dropped.Write(op(2, 2, 1), write); !lost(err) {
		t.Errorf("the first attempt read late from the dropped connection = %v, want its result lost", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "home/a.txt")); string(data) != "hellox" {
		t.Errorf("the file = %q, want hellox: the append ran once", data)
	}
}
