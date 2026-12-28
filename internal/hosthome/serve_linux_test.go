package hosthome

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
)

// homeClient speaks to the file service on socket, as the guest does.
func homeClient(t *testing.T, socket string) guestpb.HomeClient {
	t.Helper()
	conn, err := grpc.NewClient("passthrough:///home", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return guestpb.NewHomeClient(conn)
}

// lookup asks the file service on socket for path.
func lookup(t *testing.T, socket, path string) *guestpb.HomeEntryReply {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	r, err := homeClient(t, socket).Lookup(ctx, &guestpb.HomeNodeRequest{Path: path}, grpc.WaitForReady(true))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestServeAnswersOnTheHomesSocket(t *testing.T) {
	d, share := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(share, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config{Home: home.Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []home.Share{{Source: share}}}, MinFree: -1}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(d, "home-1.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	// A socket left by the unit's last run does not stop the next.
	if err = os.WriteFile(filepath.Join(d, socketFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- Serve([]string{filepath.Join(d, "home-1.json")}) }()
	if r := lookup(t, filepath.Join(d, socketFile), "0/a.txt"); r.GetErrno() != 0 || r.GetAttr().GetSize() != 5 {
		t.Errorf("lookup = %+v", r)
	}
	select {
	case err = <-served:
		t.Fatalf("the service stopped: %v", err)
	default:
	}
}

func TestServeRefusesARelativeDirectory(t *testing.T) {
	if err := Serve([]string{"hosts/homes/run-x"}); err == nil {
		t.Error("served a relative directory")
	}
}
