package main

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

func TestWorkerAllocation(t *testing.T) {
	const fixture = `{"version":1,"operator":"operator","cell_id":"cell","worker_id":"worker","revision":"fixture-v1","settings_seq":1,"settings":{"slot_floor_milli_cores":500,"member_vm_floor_milli_cores":125,"floor_oversell":1000,"wake_allowance":500,"host_reserve_milli_cores":1000,"slot_mem_bytes":4294967296,"member_vm_mem_bytes":536870912,"paused_mem_allowance":750,"mem_floor":100,"mem_floor_min_bytes":1073741824,"host_reserve_mem_bytes":2147483648,"sandbox_protected_bytes":1073741824,"disk_operator_reserve_bytes":0,"disk_place_stop":850},"shares":[{"team":"taaaaaaaaaaaa","part_milli":1000,"revision":"fixture-v1"}]}`
	dir, err := os.MkdirTemp("", "allocation-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "service")
	service, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = service.Close() }()
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var joined fleetlink.Joined
	joined.Operator, joined.CellID, joined.WorkerID = "operator", "cell", "worker"
	m := teamslice.Machine{PhysicalCores: 8}
	var p workerParts
	source := localAdmission{Socket: path, Measure: func() (teamslice.Machine, error) { return m, nil }}
	if err = p.bindAdmission(ctx, &joined, source); err != nil {
		t.Fatal(err)
	}
	serve := func(body string) {
		t.Helper()
		go func() {
			conn, acceptErr := service.Accept()
			if acceptErr != nil {
				t.Error(acceptErr)
				return
			}
			defer func() { _ = conn.Close() }()
			line, readErr := bufio.NewReader(conn).ReadString('\n')
			if readErr != nil || line != `{"version":1,"operator":"operator","cell_id":"cell","worker_id":"worker"}`+"\n" {
				t.Errorf("request %q, %v", line, readErr)
				return
			}
			_, _ = conn.Write([]byte(body + "\n"))
		}()
	}
	serve(fixture)
	basis, err := p.Basis()
	if err != nil || basis.SettingsSeq != 1 || basis.Revision != "fixture-v1" || basis.Settings.SlotFloorMilliCores != 500 || basis.Settings.WakeAllowance != 500 || basis.Machine != m {
		t.Fatalf("basis %+v, %v", basis, err)
	}
	share, ok, err := p.Share("taaaaaaaaaaaa")
	if err != nil || !ok || share.Revision != basis.Revision || share.PartMilli != 1000 {
		t.Fatalf("allocation %+v, %v, %v", share, ok, err)
	}
	if _, ok, _ = p.Share("tbbbbbbbbbbbb"); ok {
		t.Fatal("unexpected team")
	}
	row := fixture[strings.Index(fixture, `[{`)+1 : len(fixture)-2]
	for name, bad := range map[string]string{
		"scope":    strings.Replace(fixture, `"cell"`, `"elsewhere"`, 1),
		"revision": strings.Replace(fixture, "fixture-v1", "newer", 1),
		"absent":   strings.Replace(fixture, `"disk_operator_reserve_bytes":0,`, "", 1),
		"repeated": strings.Replace(fixture, row, row+","+row, 1),
		"sequence": strings.Replace(fixture, `"settings_seq":1`, `"settings_seq":0`, 1),
		"length":   strings.Repeat(" ", allocationLimit),
	} {
		serve(bad)
		if _, err = p.Basis(); err == nil {
			t.Fatalf("%s: read invalid reply", name)
		}
		if _, ok, _ = p.Share("taaaaaaaaaaaa"); ok {
			t.Fatalf("%s: kept an earlier allocation", name)
		}
	}
	serve(fixture)
	pin, err := (admissionScope{1, joined.Operator, joined.CellID, joined.WorkerID}).read(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	p = workerParts{shared: &sharedStartup{pin: &pin}}
	if err = p.bindAdmission(ctx, &joined, source); err != nil {
		t.Fatal(err)
	}
	for name, changed := range map[string]string{
		"revision": strings.ReplaceAll(fixture, "fixture-v1", "newer"),
		"sequence": strings.Replace(fixture, `"settings_seq":1`, `"settings_seq":2`, 1),
		"settings": strings.Replace(fixture, `"slot_floor_milli_cores":500`, `"slot_floor_milli_cores":750`, 1),
		"team":     strings.Replace(fixture, "taaaaaaaaaaaa", "tbbbbbbbbbbbb", 1),
		"share":    strings.Replace(fixture, `"part_milli":1000`, `"part_milli":750`, 1),
	} {
		serve(fixture)
		if _, err = p.Basis(); err != nil {
			t.Fatal(err)
		}
		serve(changed)
		if _, err = p.Basis(); err == nil {
			t.Fatalf("%s: accepted a changed allocation", name)
		}
		if _, ok, _ = p.Share("taaaaaaaaaaaa"); ok {
			t.Fatalf("%s: retained a share after a change", name)
		}
	}
	if err = os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Basis(); err == nil {
		t.Fatal("read a shared socket")
	}
}
