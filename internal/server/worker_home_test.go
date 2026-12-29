package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hosthome"
)

type reconnectUnits struct {
	checkErr error
	active   bool
	starts   int
	files    home.Config
}

func (u *reconnectUnits) Property(_ context.Context, name, property string) (string, error) {
	if name != "cloudfield-home-run-a.service" || property != "LoadState" {
		return "", errors.New("unexpected unit or property")
	}
	if u.active {
		return "loaded", nil
	}
	return "not-found", u.checkErr
}

func (u *reconnectUnits) Start(_ context.Context, name string, argv, _ []string) error {
	u.starts++
	if u.active || name != "cloudfield-home-run-a.service" {
		return errors.New("unexpected unit start")
	}
	data, err := os.ReadFile(argv[2])
	if err != nil {
		return err
	}
	var cfg struct{ Home home.Config }
	if err = json.Unmarshal(data, &cfg); err != nil {
		return err
	}
	u.files, u.active = cfg.Home, true
	return nil
}

func (u *reconnectUnits) Stop(context.Context, string) error {
	return errors.New("unexpected unit stop")
}

func TestWorkerHomeOnReconnection(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	const run = "run-a"
	b.make(run, 1, "worker-a")
	files := &home.Config{UID: 1001, GID: 1100, Shares: []home.Share{
		{Source: "/srv/homes/ada"}, {Source: "/srv/tools", ReadOnly: true, Subpath: "bin"},
	}}
	if err := b.streams.Serve(t.Context(), run, 1, specOf(run, 1), files, nil); err != nil {
		t.Fatal(err)
	}
	b.restart(t)
	units := &reconnectUnits{}
	b.streams.homes = hosthome.New(b.dataDir, "/usr/local/bin/cloudfield-server", units, 0)
	conn := &streamTestConn{}
	b.link("worker-a", conn)
	// Type=exec can return before the service has bound its socket.
	if nc := b.refusedOn(t, conn, 1); nc.reason != ssh.ConnectionFailed || units.starts != 1 || !sameHome(files, &units.files) {
		t.Fatalf("reply %q, starts %d, home %+v", nc.text, units.starts, units.files)
	}
	echoSocket(t, hosthome.Socket(b.dataDir, run), "restored")
	for i := range 2 {
		if i == 1 {
			b.restart(t)
			b.streams.homes = hosthome.New(b.dataDir, "/usr/local/bin/cloudfield-server", units, 0)
		}
		ch, got := streamTo(t, b.workerEnd(t, conn), run, 1, home.Port)
		_ = ch.Close()
		if got != "restored:hello" || units.starts != 1 {
			t.Fatalf("reply %q, starts %d", got, units.starts)
		}
	}
}

func TestWorkerHomeRestoreRequiresTheCurrentPlacement(t *testing.T) {
	t.Parallel()
	b := newStreamBench(t)
	const run = "run-a"
	b.make(run, 1, "worker-a")
	b.serve(t, run, 1, nil)
	b.restart(t)
	units := &reconnectUnits{}
	b.streams.homes = hosthome.New(b.dataDir, "/usr/local/bin/cloudfield-server", units, 0)
	conn := &streamTestConn{}
	b.link("worker-a", conn)
	if nc := b.refusedOn(t, &streamTestConn{}, 1); nc.reason != ssh.Prohibited || units.starts != 0 {
		t.Fatal("an earlier link reached the home")
	}
	b.rows[run] = 2
	if nc := b.refusedOn(t, conn, 1); nc.reason != ssh.Prohibited || units.starts != 0 {
		t.Fatal("a superseded placement reached the home")
	}
	delete(b.rows, run)
	units.checkErr = errors.New("unit state unavailable")
	if nc := b.refusedOn(t, conn, 1); nc.text != "no such session" || units.starts != 0 {
		t.Fatalf("unit check: %q, starts %d", nc.text, units.starts)
	}
	units.checkErr = nil
	if nc := b.refusedOn(t, conn, 1); nc.reason != ssh.ConnectionFailed || units.starts != 1 {
		t.Fatalf("retry: %q, starts %d", nc.text, units.starts)
	}
}
