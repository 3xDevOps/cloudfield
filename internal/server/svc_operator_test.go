package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestOperatorStatusAfterRestart(t *testing.T) {
	dir := t.TempDir()
	db, err := openStore(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	data := []byte(`{"seq":7,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{"vcpus":4}}`)
	if err = os.WriteFile(filepath.Join(dir, "operator.last.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source")
	if err = os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := operator.Open(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := &operatorService{d: Deps{Config: Config{Operator: policy}, DataDir: dir, Store: db}, apply: func(context.Context) error { return nil }}
	if err = svc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	socket := filepath.Join(dir, "operator.sock")
	st, err := os.Stat(socket)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("operator socket: %v %v", st, err)
	}
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	defer client.CloseIdleConnections()
	status := func() operator.Status {
		resp, getErr := client.Get("http://localhost/v1/operator")
		if getErr != nil {
			t.Fatal(getErr)
		}
		defer func() { _ = resp.Body.Close() }()
		var out operator.Status
		if getErr = json.NewDecoder(resp.Body).Decode(&out); getErr != nil {
			t.Fatal(getErr)
		}
		return out
	}
	if got := status(); got.Seq != 7 || got.Limits.VCPUs != 4 || got.Digest != policy.Current().Digest || !got.Managed {
		t.Fatalf("status %+v", got)
	}
	if os.Geteuid() != 0 {
		return
	}
	if err = os.WriteFile(path, []byte(`{"seq":8,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{"vcpus":2}}`), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for status().Seq != 8 {
		if time.Now().After(deadline) {
			t.Fatal("operator file still not active")
		}
		time.Sleep(100 * time.Millisecond)
	}
	entries, err := db.ListAudit(t.Context(), store.AuditQuery{Method: "operator.vcpus", Limit: 10})
	if err != nil || len(entries) != 1 || entries[0].Via != "operator" || entries[0].Target != "4 -> 2" {
		t.Fatalf("audit: %v %v", entries, err)
	}
}

func TestOperatorSocketKeepsExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "operator.sock")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	svc := &operatorService{d: Deps{DataDir: dir}}
	if err := svc.Start(t.Context()); err == nil {
		t.Fatal("replaced a regular file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
		t.Fatalf("file: %q, %v", data, err)
	}
}
