//go:build isolatedworker

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/wakepool"
	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
)

func TestIsolatedWorkerNeedsBothSwitches(t *testing.T) {
	for _, c := range [][2]string{{"", ""}, {"1", ""}, {"", "1"}} {
		t.Setenv(workerPreviewEnv, c[0])
		t.Setenv(workerSessionsEnv, c[1])
		if err := hostIsolatedWorkerServe(t.Context(), t.TempDir(), workerInputs{}); err == nil || !strings.Contains(err.Error(), "disabled") {
			t.Fatalf("switches %q: %v", c, err)
		}
	}
}

func TestIsolatedWorkerInputs(t *testing.T) {
	dir := t.TempDir()
	build := strings.Repeat("a", 64)
	joined := &fleetlink.Joined{
		Endpoint: fleetlink.Endpoint{URL: "https://10.0.0.1:8443", Pin: "sha256:" + strings.Repeat("A", 43)},
		WorkerID: "worker-1", MachineCertificate: "first",
	}
	joined.Operator, joined.CellID = "operator", "cell"
	joined.Settings.BuildSHA256 = build
	p := syntheticParts()
	in := workerInputs{
		Enrolment: inventoryv1.Enrolment{
			Operator: joined.Operator, Cell: joined.CellID, Worker: joined.WorkerID,
			Certificate: inventoryv1.CertificateDigest(joined.MachineCertificate),
		},
		BuildSHA256: build, Revision: "r1", Settings: *p.Slices, Share: p.Share,
		Addresses: p.Addresses, CheckAddresses: p.CheckAddresses, Certificate: certificateNamed(t, "worker.example"),
		Placement: fleetlink.Endpoint{URL: "https://10.0.0.1:9443", Pin: "sha256:" + strings.Repeat("B", 42) + "A"},
		StateName: p.StateName, StateTarget: p.StateTarget,
	}
	parts, err := in.parts(dir, joined, build)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := parts.Inventory.(*fleetlink.Inventory); !ok {
		t.Fatalf("inventory exchange is %T", parts.Inventory)
	}
	basis, err := parts.Basis()
	if cores, physical := scheduler.HostCores(); physical {
		if err != nil || basis.Machine.PhysicalCores != int64(cores) || basis.Machine.MemoryBytes <= 0 ||
			basis.Machine.DiskBytes <= 0 || basis.Machine.Inodes <= 0 || basis.Settings != in.Settings || basis.Revision != in.Revision {
			t.Fatalf("worker basis: %+v, %v", basis, err)
		}
	} else if err == nil {
		t.Error("used logical CPUs when physical cores were unknown")
	}
	for name, edit := range map[string]func(*workerInputs){
		"no placement":      func(i *workerInputs) { i.Placement = fleetlink.Endpoint{} },
		"same port":         func(i *workerInputs) { i.Placement.URL = joined.URL },
		"same pin":          func(i *workerInputs) { i.Placement.Pin = joined.Pin },
		"no placement pin":  func(i *workerInputs) { i.Placement.Pin = "" },
		"other machine":     func(i *workerInputs) { i.Placement.URL = "https://10.0.0.2:9443" },
		"other worker":      func(i *workerInputs) { i.Enrolment.Worker = "worker-2" },
		"other enrolment":   func(i *workerInputs) { i.Enrolment.Certificate = inventoryv1.CertificateDigest("second") },
		"other observation": func(i *workerInputs) { i.BuildSHA256 = strings.Repeat("b", 64) },
		"no revision":       func(i *workerInputs) { i.Revision = "" },
		"no share":          func(i *workerInputs) { i.Share = nil },
		"no address set":    func(i *workerInputs) { i.Addresses = nil },
		"no current head":   func(i *workerInputs) { i.CheckAddresses = nil },
		"no certificate":    func(i *workerInputs) { i.Certificate = tls.Certificate{} },
		"root mount":        func(i *workerInputs) { i.StateTarget = "/" },
		"outside state":     func(i *workerInputs) { i.StateName = "../state" },
	} {
		bad := in
		edit(&bad)
		if _, err := bad.parts(dir, joined, build); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	writeHostFile(t, dir, "fleet.json", joined)
	lifted := false
	lift := func(context.Context) error { lifted = true; return nil }
	changed := errors.New("address head advanced")
	parts.CheckAddresses = func(context.Context) error { return changed }
	if err := parts.lift(t.Context(), dir, lift); !errors.Is(err, changed) || lifted {
		t.Fatalf("changed address evidence: %v, lifted %t", err, lifted)
	}
	parts.CheckAddresses = in.CheckAddresses
	renewed := *joined
	renewed.MachineCertificate = "second"
	writeHostFile(t, dir, "fleet.json", &renewed)
	if err := parts.lift(t.Context(), dir, lift); err == nil || lifted {
		t.Fatalf("renewed enrolment: %v, lifted %t", err, lifted)
	}
	writeHostFile(t, dir, "fleet.json", joined)
	if err := parts.lift(t.Context(), dir, lift); err != nil || !lifted {
		t.Fatalf("unchanged evidence: %v, lifted %t", err, lifted)
	}
	if _, err := in.parts(dir, joined, strings.Repeat("c", 64)); err == nil {
		t.Error("accepted a different running binary")
	}
	joined.Settings.BuildSHA256 = strings.Repeat("d", 64)
	if _, err := in.parts(dir, joined, build); err == nil {
		t.Error("accepted a different fleet build")
	}
}

func TestIsolatedWorkerCounts(t *testing.T) {
	team := teamslice.Team{Key: "taaaaaaaaaaaa", PartMilli: 5000, Awake: 1, Paused: 2, Stopped: 3, Sandboxes: 8}
	admission, weight, err := projectWorkerCounts(team, wakepool.TeamUse{Awake: 1, InFlight: 2})
	want, running := team, team
	want.Awake = 3
	running.Paused, running.Stopped = 0, 0
	if err != nil || admission != want || weight != running {
		t.Fatalf("admission %+v, weight %+v, err %v", admission, weight, err)
	}
	for _, floors := range []wakepool.TeamUse{{Awake: 2}, {Awake: 1, InFlight: -1}, {Awake: 1, InFlight: math.MaxInt64/1000 - 5}} {
		if _, _, err := projectWorkerCounts(team, floors); err == nil {
			t.Errorf("accepted inconsistent or unrepresentable floors %+v", floors)
		}
	}
}
