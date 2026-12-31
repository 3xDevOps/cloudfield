package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
)

func sharedTestJoined() *fleetlink.Joined {
	j := &fleetlink.Joined{WorkerID: "wabcdefghijkl", MachineCertificate: "test machine certificate"}
	j.Operator, j.CellID, j.Settings.Profile = "operator", "cell", "shared"
	return j
}

func sharedTestAllocation(j *fleetlink.Joined) admissionReply {
	r := admissionReply{
		admissionScope: admissionScope{1, j.Operator, j.CellID, j.WorkerID},
		Revision:       "fixture-v1", Seq: 3,
		Shares: []admissionShare{{Team: "taaaaaaaaaaaa", Part: 1000, Revision: "fixture-v1"}},
	}
	s := &r.Settings
	s.SlotFloorMilliCores, s.MemberVMFloorMilliCores, s.HostReserveMilliCores = 500, 125, 1000
	s.FloorOversell, s.WakeAllowance, s.PausedMemAllowance = 1000, 500, 750
	s.SlotMemBytes, s.MemberVMMemBytes, s.HostReserveMemBytes = 4<<30, 512<<20, 2<<30
	s.MemFloor, s.MemFloorMinBytes = 100, 1<<30
	s.SandboxProtectedBytes, s.DiskPlaceStop = 1<<30, 850
	return r
}

func sharedTestSocket(t *testing.T, reply admissionReply) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "alloc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "service")
	service, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := service.Accept()
			if err != nil {
				return
			}
			var scope admissionScope
			if json.NewDecoder(conn).Decode(&scope) == nil && scope == reply.admissionScope {
				_ = json.NewEncoder(conn).Encode(reply)
			}
			_ = conn.Close()
		}
	}()
	return path
}

func sharedTestCertificate(t *testing.T, usage x509.ExtKeyUsage, now time.Time) tls.Certificate {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(1), ExtKeyUsage: []x509.ExtKeyUsage{usage},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func sharedTestInput(t *testing.T, joined *fleetlink.Joined) sharedWorkerInput {
	t.Helper()
	reply := sharedTestAllocation(joined)
	pin := sha256.Sum256([]byte("inventory service"))
	return sharedWorkerInput{
		Operator: joined.Operator, CellID: joined.CellID, WorkerID: joined.WorkerID,
		CertificateDigest: inventoryv1.CertificateDigest(joined.MachineCertificate),
		AllocationSocket:  sharedTestSocket(t, reply), AllocationRevision: reply.Revision, SettingsSeq: reply.Seq,
		Inventory:    fleetlink.Endpoint{URL: "https://192.0.2.1:8443", Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(pin[:])},
		InventoryTLS: sharedTestCertificate(t, x509.ExtKeyUsageClientAuth, time.Now()),
		Addresses:    func(context.Context) ([]netip.Addr, error) { return slices.Clone(syntheticAddresses), nil },
		StateName:    "var/lib/state", StateTarget: "/var/lib/state", ProgramTarget: "/opt/cloudfield/program",
		SandboxImage: "example.test/standard:v1", SandboxConfigID: "sha256:" + strings.Repeat("a", 64), FrozenRelease: true,
	}
}

func TestSharedWorkerParts(t *testing.T) {
	j := sharedTestJoined()
	in := sharedTestInput(t, j)
	dir := t.TempDir()
	p, err := sharedWorkerParts(t.Context(), dir, j, in)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.check(); err != nil {
		t.Fatal(err)
	}
	if p.Own || !p.FrozenRelease || p.StateName != in.StateName || p.StateTarget != in.StateTarget ||
		p.ProgramTarget != in.ProgramTarget || p.SandboxImage != in.SandboxImage ||
		p.Basis == nil || p.Share == nil || p.Project == nil || p.Slices.MemberVMFloorMilliCores != 125 {
		t.Fatal("shared worker did not use its session, image and allocation settings")
	}
	addresses, err := p.Addresses()
	if err != nil || !slices.Contains(addresses, syntheticAddresses[4]) {
		t.Fatal("missing the retiring controller from the whole set of addresses")
	}
	server := sharedTestCertificate(t, x509.ExtKeyUsageServerAuth, time.Now())
	expired := sharedTestCertificate(t, x509.ExtKeyUsageClientAuth, time.Now().Add(-2*time.Hour))
	for name, edit := range map[string]func(*sharedWorkerInput){
		"operator":     func(i *sharedWorkerInput) { i.Operator = "another" },
		"cell":         func(i *sharedWorkerInput) { i.CellID = "elsewhere" },
		"worker":       func(i *sharedWorkerInput) { i.WorkerID = "wmnopqrstuvwx" },
		"certificate":  func(i *sharedWorkerInput) { i.CertificateDigest = inventoryv1.CertificateDigest("other") },
		"socket":       func(i *sharedWorkerInput) { i.AllocationSocket = "relative" },
		"state":        func(i *sharedWorkerInput) { i.StateName = "../state" },
		"program":      func(i *sharedWorkerInput) { i.ProgramTarget = i.StateTarget },
		"image":        func(i *sharedWorkerInput) { i.SandboxImage = "" },
		"image config": func(i *sharedWorkerInput) { i.SandboxConfigID = "sha256:" + strings.Repeat("0", 64) },
		"release":      func(i *sharedWorkerInput) { i.FrozenRelease = false },
		"pin":          func(i *sharedWorkerInput) { i.Inventory.Pin = "" },
		"origin":       func(i *sharedWorkerInput) { i.Inventory.URL = "http://192.0.2.1" },
		"hostname":     func(i *sharedWorkerInput) { i.Inventory.URL = "https://inventory.example" },
		"dialer":       func(i *sharedWorkerInput) { i.Inventory.Dialer = &net.Dialer{} },
		"missing leaf": func(i *sharedWorkerInput) { i.InventoryTLS.Certificate = nil },
		"key":          func(i *sharedWorkerInput) { i.InventoryTLS.PrivateKey = nil },
		"other key":    func(i *sharedWorkerInput) { i.InventoryTLS.PrivateKey = server.PrivateKey },
		"server leaf":  func(i *sharedWorkerInput) { i.InventoryTLS = server },
		"expired leaf": func(i *sharedWorkerInput) { i.InventoryTLS = expired },
		"addresses":    func(i *sharedWorkerInput) { i.Addresses = nil },
		"read addresses": func(i *sharedWorkerInput) {
			i.Addresses = func(context.Context) ([]netip.Addr, error) { return nil, errors.New("unavailable") }
		},
		"inventory address": func(i *sharedWorkerInput) {
			i.Addresses = func(context.Context) ([]netip.Addr, error) { return slices.Clone(syntheticAddresses[1:]), nil }
		},
		"invalid address": func(i *sharedWorkerInput) {
			i.Addresses = func(context.Context) ([]netip.Addr, error) {
				return append(slices.Clone(syntheticAddresses), netip.Addr{}), nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := in
			edit(&bad)
			if _, err := sharedWorkerParts(t.Context(), dir, j, bad); err == nil {
				t.Fatal("accepted an incomplete or mismatched input")
			}
		})
	}
}

func TestSharedWorkerAllocation(t *testing.T) {
	j := sharedTestJoined()
	in := sharedTestInput(t, j)
	for name, edit := range map[string]func(*admissionReply){
		"allocation revision": func(r *admissionReply) { r.Revision, r.Shares[0].Revision = "newer", "newer" },
		"settings sequence":   func(r *admissionReply) { r.Seq++ },
		"floor":               func(r *admissionReply) { r.Settings.SlotFloorMilliCores = 0 },
		"team":                func(r *admissionReply) { r.Shares[0].Team = "tlocal" },
		"duplicate":           func(r *admissionReply) { r.Shares = append(r.Shares, r.Shares[0]) },
		"share revision":      func(r *admissionReply) { r.Shares[0].Revision = "previous" },
	} {
		t.Run(name, func(t *testing.T) {
			reply := sharedTestAllocation(j)
			edit(&reply)
			bad := in
			bad.AllocationSocket = sharedTestSocket(t, reply)
			if _, err := sharedWorkerParts(t.Context(), t.TempDir(), j, bad); err == nil {
				t.Fatal("accepted an invalid allocation")
			}
		})
	}
}

func TestSharedWorkerInventoryAndHeld(t *testing.T) {
	j := sharedTestJoined()
	in := sharedTestInput(t, j)
	seen := make(chan string, 4)
	service := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !bytes.Equal(r.TLS.PeerCertificates[0].Raw, in.InventoryTLS.Certificate[0]) {
			t.Error("unexpected client certificate")
		}
		select {
		case seen <- r.URL.Path:
		default:
			t.Error("extra request")
		}
		if r.URL.Path == fleetlink.HeldChallengePath {
			_, _ = w.Write([]byte(`{"version":1,"challenge":"` + strings.Repeat("1", 64) + `"}`))
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	service.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAnyClientCert}
	service.StartTLS()
	t.Cleanup(service.Close)
	pin := sha256.Sum256(service.Certificate().RawSubjectPublicKeyInfo)
	in.Inventory = fleetlink.Endpoint{URL: service.URL, Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(pin[:])}
	in.Addresses = func(context.Context) ([]netip.Addr, error) {
		return append(slices.Clone(syntheticAddresses), service.Listener.Addr().(*net.TCPAddr).AddrPort().Addr().Unmap()), nil
	}
	p, err := sharedWorkerParts(t.Context(), t.TempDir(), j, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.Inventory.Request(t.Context(), inventoryv1.RequestBody{WorkerID: j.WorkerID}); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Inventory.Part(t.Context(), inventoryv1.PartBody{}); err != nil {
		t.Fatal(err)
	}
	worker := fleetlink.HeldWorker{Operator: j.Operator, CellID: j.CellID, WorkerID: j.WorkerID, MachineCertificate: j.MachineCertificate}
	if err = p.Inventory.HeldSnapshot(t.Context(), worker, func(context.Context) ([]fleetlink.HeldRecord, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{fleetlink.InventoryRequestPath, fleetlink.InventoryPartPath, fleetlink.HeldChallengePath, fleetlink.HeldSnapshotPath} {
		if len(seen) == 0 || <-seen != path {
			t.Fatalf("expected a request to %s", path)
		}
	}
}
