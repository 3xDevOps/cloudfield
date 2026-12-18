package fleetlink

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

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
	cert, err := tr.machineCertificate(v.Documents["machine_certificate"], worker, testWorker, now)
	if err != nil {
		t.Fatal(err)
	}
	tr.Operator, tr.CellID = cert.Operator, cert.CellID
	if _, err := tr.drainOrder(v.Documents["machine_order_drain"], testWorker, now); err != nil {
		t.Error(err)
	}
	for name, state := range map[string]string{"worker_report_ready": fleet.StateReady, "worker_report_refused": fleet.StateRefused} {
		var r fleet.Report
		if err := open(worker, signed.WorkerReport, v.Documents[name], &r); err != nil || r.State != state || r.MachineCertificate != v.Documents["machine_certificate"] {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
	}
	if _, err := tr.machineCertificate(v.Documents["machine_certificate"], worker, testWorker, v.Time.Add(24*time.Hour+31*time.Second)); err == nil {
		t.Error("the machine certificate was accepted 31 s after it expired")
	}
	if _, err := tr.drainOrder(v.Documents["machine_order_drain"], testWorker, v.Time.Add(-31*time.Second)); err == nil {
		t.Error("the order was accepted 31 s before it was issued")
	}
	if err := tr.addDenyList(v.Documents["deny_list"], now); err != nil || tr.DenyList == nil || len(tr.DenyList.Workers) != 1 {
		t.Errorf("deny list = %+v, %v", tr.DenyList, err)
	}
	if err := tr.addFloor(v.Documents["floor_placement"]); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.drainOrder(v.Documents["machine_order_drain"], testWorker, now); err == nil {
		t.Error("the order was accepted from a key below the floor")
	}
}
