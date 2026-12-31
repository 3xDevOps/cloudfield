package main

import (
	"context"
	"crypto/ed25519"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/provision/provisiontest"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func sharedTestEnrolment(t *testing.T, dir string) *fleetlink.Joined {
	t.Helper()
	issuer := provisiontest.New(t)
	now := time.Now()
	j := sharedTestJoined()
	j.Operator, j.CellID, j.Anchor = issuer.Operator, issuer.CellID, provisiontest.Key(issuer.Root)
	j.URL = "https://fleet.example"
	j.KeyCertificates = []string{issuer.Certificate(t, issuer.Identity, fleet.PurposeIdentity, 1, now.Add(-time.Minute))}
	writeHostFile(t, dir, "fleet.json", j)
	key, err := fleetlink.Key(dir)
	if err != nil {
		t.Fatal(err)
	}
	j.MachineCertificate = checktest.Sign(issuer.Identity, signed.MachineCertificate, fleet.MachineCertificate{
		Version: 1, Operator: j.Operator, CellID: j.CellID, WorkerID: j.WorkerID, Classes: []string{},
		PublicKey: provisiontest.Key(key), IssuedAt: signed.At(now.Add(-time.Minute)), NotAfter: signed.At(now.Add(time.Hour)),
	})
	j.Settings.BuildSHA256, err = fleetlink.BinarySHA256()
	if err != nil {
		t.Fatal(err)
	}
	writeHostFile(t, dir, "fleet.json", j)
	return j
}

func TestSharedWorkerServe(t *testing.T) {
	original := loadSharedWorker
	t.Cleanup(func() { loadSharedWorker = original })
	loadSharedWorker = nil
	dir := t.TempDir()
	start := func() error { return hostSharedWorkerServe(t.Context(), dir, fleetOptions(dir), nil) }
	if err := start(); err == nil || !strings.Contains(err.Error(), "team's slice") {
		t.Fatal("the default build needs a profile loader")
	}
	count := 0
	loadSharedWorker = func(_ context.Context, _ string, j *fleetlink.Joined) (sharedWorkerInput, error) {
		count++
		return sharedTestInput(t, j), nil
	}
	if err := start(); err == nil || count != 0 {
		t.Fatal("loaded a profile without an enrolment")
	}
	if _, err := os.Stat(hostlink.KeyPath(dir)); !os.IsNotExist(err) {
		t.Fatal("a start without an enrolment created a host identity")
	}
	j := sharedTestEnrolment(t, dir)
	for _, change := range []func(*fleetlink.Joined){
		func(j *fleetlink.Joined) { j.OfServer = true },
		func(j *fleetlink.Joined) { j.Settings.Profile = "own" },
		func(j *fleetlink.Joined) { j.Settings.BuildSHA256 = "" },
		func(j *fleetlink.Joined) { j.MachineCertificate = "" },
	} {
		bad := *j
		change(&bad)
		writeHostFile(t, dir, "fleet.json", &bad)
		if err := start(); err == nil || count != 0 {
			t.Fatal("loaded a profile for a different worker")
		}
	}
	writeHostFile(t, dir, "fleet.json", j)
	if err := start(); err == nil || !strings.Contains(err.Error(), "watchdog") || count != 1 {
		t.Fatalf("expected the session path to require its watchdog, got %v", err)
	}
}

func TestSharedWorkerBeforeThaw(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	j := sharedTestEnrolment(t, dir)
	in := sharedTestInput(t, j)
	in.StateName, in.StateTarget = ".codex/vm-sqlite", "/home/cloudfield/.codex/vm-sqlite"
	list := slices.Clone(syntheticAddresses)
	in.Addresses = func(context.Context) ([]netip.Addr, error) { return list, nil }
	p, err := sharedWorkerParts(ctx, dir, j, in)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(list)
	if _, err = p.Addresses(); err != nil {
		t.Fatal(err)
	}
	cores, physical := scheduler.HostCores()
	basis, err := p.Basis()
	if !physical {
		if err == nil {
			t.Fatal("accepted a logical core count")
		}
		t.Skip("no physical CPU topology for the pre-thaw check")
	}
	if err != nil || basis.Machine.PhysicalCores != int64(cores) || basis.Machine.MemoryBytes <= 0 ||
		basis.Machine.DiskBytes <= 0 || basis.Machine.Inodes <= 0 {
		t.Fatalf("worker capacity unavailable: %v", err)
	}
	store := t.TempDir()
	images, err := vmimage.Open(store, "", noSandboxPull{}, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(store, "tags.json"), map[string]string{in.SandboxImage: in.SandboxConfigID})
	base := filepath.Join(store, "bases", strings.ReplaceAll(in.SandboxConfigID, ":", "-"))
	writeJSON(t, filepath.Join(base, "image.json"), map[string]any{"id": in.SandboxConfigID, "config": vmimage.ImageConfig{User: "1000:1000"}})
	writeScratch(t, filepath.Join(base, "disk.raw"))
	sessions, err := fleetsession.StartServing(ctx, dir, j, &held{}, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sessions.Close()
	check := func() error { return p.checkSharedStart(ctx, dir, images, sessions) }
	if err = check(); err == nil {
		t.Fatal("ready before receiving signed settings")
	}
	now := time.Now()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := checktest.Sign(key, signed.Settings, workercheck.SettingsDocument{
		Version: 1, MinReader: 1, Operator: j.Operator, CellID: j.CellID, Seq: in.SettingsSeq,
		IssuedAt: signed.At(now.Add(-time.Minute)), NotAfter: signed.At(now.Add(time.Hour)),
		Settings: workercheck.Settings{CPUFloorMillicores: &basis.Settings.SlotFloorMilliCores, WakeAllowanceMilli: &basis.Settings.WakeAllowance},
	})
	if err = sessions.Options(fleetlink.Options{}).ApplyPolicy(ctx, j.Operator, j.CellID, string(signed.Settings), doc, []ed25519.PublicKey{pub}, now); err != nil {
		t.Fatal(err)
	}
	if err = check(); err != nil {
		t.Fatal(err)
	}
	list[0] = netip.MustParseAddr("192.0.2.99")
	if err = check(); err == nil {
		t.Fatal("ready with a changed protected set")
	}
	list = syntheticAddresses
	j.URL = "https://another.example"
	writeHostFile(t, dir, "fleet.json", j)
	if err = check(); err == nil {
		t.Fatal("ready under a different fleet origin")
	}
}
