package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

func testJoinCode(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	code, err := hostproto.NewJoinCode(edgeproto.ServerID(key))
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// onRead runs do before the first read of r: what happens on the machine
// while a join waits for its code or token.
type onRead struct {
	r  io.Reader
	do func()
}

func (o *onRead) Read(p []byte) (int, error) {
	if o.do != nil {
		o.do()
		o.do = nil
	}
	return o.r.Read(p)
}

// Nothing listens on this address: a join that dials it was not refused
// before it dialed.
const noServer = "127.0.0.1:1"

func TestAJoinChecksTheOtherRegistrationAgain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stdin := &onRead{r: strings.NewReader(testJoinCode(t) + "\n"), do: func() {
		writeHostFile(t, dir, "fleet.json", map[string]any{
			"url": "https://fleet.example:8443", "pin": "sha256:test", "worker_id": "worker-1", "cell_id": "cell-1",
			"settings": map[string]any{"profile": "shared"},
		})
	}}
	err := hostJoin(t.Context(), &bytes.Buffer{}, stdin, dir, noServer, "", true, true, false)
	if err == nil || !strings.Contains(err.Error(), "is worker worker-1 of the fleet at https://fleet.example:8443") {
		t.Fatalf("host join on a machine that joined a fleet while it read the code = %v", err)
	}
	if _, err = hostlink.ReadLink(dir); !errors.Is(err, hostlink.ErrNotJoined) {
		t.Errorf("after the refusal ReadLink = %v, want ErrNotJoined", err)
	}

	dir = t.TempDir()
	config := filepath.Join(t.TempDir(), "fleet.json")
	if err = os.WriteFile(config, []byte(`{"url":"https://`+noServer+`","pin":"sha256:test"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stdin = &onRead{r: strings.NewReader("token\n"), do: func() {
		writeHostFile(t, dir, "link.json", hostlink.Link{Primary: "server.example:2222", ServerID: "sid", HostID: "host-1"})
	}}
	err = hostFleetJoin(t.Context(), &bytes.Buffer{}, stdin, dir, config, "", true)
	if err == nil || !strings.Contains(err.Error(), "cannot also join a fleet") || !strings.Contains(err.Error(), "link.json") {
		t.Fatalf("fleet join on a machine that joined a server while it read the token = %v", err)
	}
	if _, err = fleetlink.ReadJoined(dir); !errors.Is(err, fleetlink.ErrNotJoined) {
		t.Errorf("after the refusal ReadJoined = %v, want ErrNotJoined", err)
	}
}

func TestAServerJoinIsRefusedDuringAnotherJoin(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeHostFile(t, dir, "join.lock", "")
	lock, err := os.OpenFile(filepath.Join(dir, "host", "join.lock"), os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close() //nolint:errcheck // held for the lock only
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	err = hostJoin(t.Context(), &bytes.Buffer{}, strings.NewReader(testJoinCode(t)+"\n"), dir, noServer, "", true, true, false)
	if err == nil || !strings.Contains(err.Error(), "join.lock") {
		t.Fatalf("host join during another join of the directory = %v", err)
	}
}

func TestFleetStatusKeepsTheLastReportTaken(t *testing.T) {
	t.Parallel()
	now := time.Now()
	dir := fleetWorker(t)
	const refusal = "the fleet service answered HTTP 503 retry: try again"
	for _, c := range []struct {
		name  string
		taken any
		ok    bool
		want  []string
	}{
		{"taken 15 seconds before a failure", now.Add(-15 * time.Second), true,
			[]string{"state: ready, reported", "the fleet service did not take the last report: " + refusal, "the fleet service last took a report at "}},
		{"taken two minutes before a failure", now.Add(-2 * time.Minute), false,
			[]string{"the fleet service did not take the last report: " + refusal, "the fleet service last took a report at "}},
		{"never taken", nil, false, []string{"the fleet service did not take the last report: " + refusal}},
	} {
		status := map[string]any{"state": fleet.StateReady, "vms": 0, "accepted": false, "error": refusal, "updated_at": now}
		if c.taken != nil {
			status["accepted_at"] = c.taken
		}
		writeHostFile(t, dir, "fleet-status.json", status)
		var out bytes.Buffer
		err := hostStatus(&out, dir, now)
		if c.ok != (err == nil) || (err != nil && !errors.Is(err, errFleetNotReporting)) {
			t.Errorf("%s: %v\n%s", c.name, err, out.String())
		}
		for _, want := range c.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: no %q in\n%s", c.name, want, out.String())
			}
		}
		if c.taken == nil && strings.Contains(out.String(), "last took a report") {
			t.Errorf("%s: a report taken is named in\n%s", c.name, out.String())
		}
	}
}

func TestADrainNamesARegistrationItCannotRead(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"fleet.json", "link.json"} {
		dir := t.TempDir()
		writeHostFile(t, dir, name, "not a registration")
		err := hostDrain(&bytes.Buffer{}, dir, time.Now())
		if err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "nothing to drain") {
			t.Errorf("drain beside a %s that cannot be read = %v, want the error of reading it", name, err)
		}
		if mark, markErr := fleetlink.ReadDrain(dir); markErr != nil || mark != nil {
			t.Errorf("drain beside a %s that cannot be read left the mark %+v, %v", name, mark, markErr)
		}
	}
}
