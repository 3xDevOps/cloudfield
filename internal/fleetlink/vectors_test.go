package fleetlink

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const vectorWorker = "worker-test-1"

// TestTheProtocolVectors holds this worker to the vectors the protocol
// module publishes for every implementation.
func TestTheProtocolVectors(t *testing.T) {
	raw, err := os.ReadFile("../../wire/fleet/v1/testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Time       signed.Time       `json:"time"`
		PublicKeys map[string]string `json:"public_keys"`
		Documents  map[string]string `json:"documents"`
	}
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	worker, err := decodeKey(v.PublicKeys["worker"])
	if err != nil {
		t.Fatal(err)
	}
	now := v.Time.Add(time.Second)
	tr := trust{Anchor: v.PublicKeys["root"]}
	for _, name := range []string{"key_certificate_identity", "key_certificate_placement"} {
		if err = tr.addKeyCertificate(v.Documents[name]); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	cert, err := tr.machineCertificate(v.Documents["machine_certificate"], worker, vectorWorker, now)
	if err != nil {
		t.Fatal(err)
	}
	tr.Operator, tr.CellID = cert.Operator, cert.CellID
	if err := drainAt(&tr, v.Documents["machine_order_drain"], now); err != nil {
		t.Error(err)
	}
	if payload, action, err := tr.machineOrder(v.Documents["machine_order_remove_team"], now); err != nil || action != fleet.ActionRemoveTeam {
		t.Errorf("the order to remove a team: action %q, %v", action, err)
	} else if _, err = tr.removeTeamOrder(payload, vectorWorker); err != nil {
		t.Error(err)
	} else if _, err = tr.drainOrder(payload, vectorWorker); err == nil {
		t.Error("an order to remove a team was read as a drain")
	}
	for name, state := range map[string]string{"worker_report_ready": fleet.StateReady, "worker_report_refused": fleet.StateRefused} {
		var r fleet.Report
		if err := open(worker, signed.WorkerReport, v.Documents[name], &r); err != nil || r.State != state || r.MachineCertificate != v.Documents["machine_certificate"] {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
	}
	if _, err := tr.machineCertificate(v.Documents["machine_certificate"], worker, vectorWorker, v.Time.Add(24*time.Hour+31*time.Second)); err == nil {
		t.Error("the machine certificate was accepted 31 s after it expired")
	}
	if err := drainAt(&tr, v.Documents["machine_order_drain"], v.Time.Add(-31*time.Second)); err == nil {
		t.Error("the order was accepted 31 s before it was issued")
	}
	if fresh, err := tr.addDenyList(v.Documents["deny_list"], now); err != nil || !fresh || tr.DenyList == nil || len(tr.DenyList.Workers) != 1 {
		t.Errorf("deny list = %+v, %v", tr.DenyList, err)
	}
	if err := tr.addFloor(v.Documents["floor_placement"]); err != nil {
		t.Fatal(err)
	}
	if err := drainAt(&tr, v.Documents["machine_order_drain"], now); err == nil {
		t.Error("the order was accepted from a key below the floor")
	}
}

// drainAt reads token as a worker does an order to drain it.
func drainAt(tr *trust, token string, now time.Time) error {
	payload, action, err := tr.machineOrder(token, now)
	if err != nil {
		return err
	}
	if action != fleet.ActionDrain {
		return fmt.Errorf("action %q", action)
	}
	o, err := tr.drainOrder(payload, vectorWorker)
	if err != nil {
		return err
	}
	return checkWindow("machine order", o.IssuedAt.Time, o.NotAfter.Time, now)
}
