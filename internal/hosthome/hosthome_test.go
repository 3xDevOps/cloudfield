package hosthome

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
)

type fakeUnits struct {
	started map[string][]string
	argv    []string
	stopped []string
	err     error
}

func (f *fakeUnits) Property(_ context.Context, name, _ string) (string, error) {
	if _, ok := f.started[name]; ok {
		return "loaded", nil
	}
	return "not-found", f.err
}

func (f *fakeUnits) Start(_ context.Context, name string, argv, properties []string) error {
	if f.err != nil {
		return f.err
	}
	if f.started == nil {
		f.started = map[string][]string{}
	}
	f.started[name], f.argv = properties, argv
	return nil
}

func (f *fakeUnits) Stop(_ context.Context, name string) error {
	f.stopped = append(f.stopped, name)
	return nil
}

func TestStartServesTheHomeFromAUnitOfItsOwn(t *testing.T) {
	data := t.TempDir()
	units := &fakeUnits{}
	m := New(data, "/usr/local/bin/cloudfield-server", units, 1<<30)
	cfg := home.Config{UID: 1000, GID: 1000, Shares: []home.Share{
		{Source: "/srv/homes/m1"}, {Source: "/srv/homes/m1", Subpath: ".claude.json"}, {Source: "/srv/coord", ReadOnly: true},
	}}
	if err := m.Start(t.Context(), "run-7k2m9q4xbd", cfg); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(data, "hosts", "homes", "run-7k2m9q4xbd")
	if got := Socket(data, "run-7k2m9q4xbd"); got != filepath.Join(d, "home.sock") {
		t.Errorf("Socket = %s", got)
	}
	props, ok := units.started["cloudfield-home-run-7k2m9q4xbd.service"]
	if !ok {
		t.Fatalf("started %v", units.started)
	}
	if len(units.argv) != 3 || units.argv[0] != "/usr/local/bin/cloudfield-server" || units.argv[1] != "vm-home" || filepath.Dir(units.argv[2]) != d {
		t.Fatalf("argv = %v, want cloudfield-server vm-home and a config file in %s", units.argv, d)
	}
	configPath := units.argv[2]
	for _, want := range []string{
		"MemoryMax=268435456", "MemorySwapMax=0", "Restart=on-failure", "NoNewPrivileges=yes", "PrivateDevices=yes",
		"RestrictAddressFamilies=AF_UNIX", "SystemCallArchitectures=native", "SystemCallFilter=~connect io_uring_setup io_uring_enter io_uring_register open_by_handle_at",
		"TemporaryFileSystem=" + data + ":ro",
		"DynamicUser=yes", "AmbientCapabilities=CAP_CHOWN CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_FOWNER CAP_FSETID",
		"CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_FOWNER CAP_FSETID",
		`BindPaths="-` + d + `"`, `BindPaths="-/srv/homes/m1"`, `BindReadOnlyPaths="-/srv/coord"`,
		`BindReadOnlyPaths="` + configPath + `"`,
	} {
		if !slices.Contains(props, want) {
			t.Errorf("no %s in %v", want, props)
		}
	}
	if slices.Contains(props, "ProtectHome=yes") != !underHidden(data) {
		t.Errorf("ProtectHome with the data directory at %s: %v", data, props)
	}
	st, err := os.Stat(configPath)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("config: %v, %v", st, err)
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var got config
	if err = json.Unmarshal(raw, &got); err != nil || got.MinFree != 1<<30 || !reflect.DeepEqual(got.Home.Shares, cfg.Shares) || got.Home.UID != 1000 {
		t.Errorf("config = %s, %v", raw, err)
	}

	if err = m.Stop(t.Context(), "run-7k2m9q4xbd"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(units.stopped, []string{"cloudfield-home-run-7k2m9q4xbd.service"}) {
		t.Errorf("stopped %v", units.stopped)
	}
	if _, err = os.Stat(d); !os.IsNotExist(err) {
		t.Errorf("the home's directory is still there: %v", err)
	}
}

// A second Start for a run whose unit is live is refused by systemd and
// leaves the config that unit restarts with as it was.
func TestRefusedStartLeavesTheRunningUnitsConfig(t *testing.T) {
	data := t.TempDir()
	units := &fakeUnits{}
	m := New(data, "/usr/local/bin/cloudfield-server", units, 0)
	const run = "run-7k2m9q4xbd"
	if err := m.Start(t.Context(), run, home.Config{UID: 1000, Shares: []home.Share{{Source: "/srv/homes/m1"}}}); err != nil {
		t.Fatal(err)
	}
	running := units.argv[2]
	before, err := os.ReadFile(running)
	if err != nil {
		t.Fatal(err)
	}
	units.err = errors.New("unit cloudfield-home-run-7k2m9q4xbd.service already exists")
	if err = m.Start(t.Context(), run, home.Config{UID: 0, Shares: []home.Share{{Source: "/"}}}); err == nil {
		t.Fatal("the second Start succeeded")
	}
	after, err := os.ReadFile(running)
	if err != nil || string(after) != string(before) {
		t.Errorf("the running unit's config is now %s, %v; was %s", after, err, before)
	}
}

func TestStartRefusesANameThatIsNotASessionID(t *testing.T) {
	data := t.TempDir()
	units := &fakeUnits{}
	m := New(data, "/usr/local/bin/cloudfield-server", units, 0)
	for _, id := range []string{"", "../run-x", "run/x", "Run-X", ".", "run-x.service"} {
		if err := m.Start(t.Context(), id, home.Config{}); err == nil {
			t.Errorf("Start(%q) started a unit", id)
		}
		if err := m.Stop(t.Context(), id); err == nil {
			t.Errorf("Stop(%q) stopped a unit", id)
		}
	}
	if len(units.started) > 0 || len(units.stopped) > 0 {
		t.Errorf("units touched: %v, %v", units.started, units.stopped)
	}
	if entries, _ := os.ReadDir(data); len(entries) > 0 {
		t.Errorf("wrote %v", entries)
	}
}
