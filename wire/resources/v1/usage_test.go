package resourcesv1

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"testing"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
	usagev1 "github.com/cloudfield-ai/cloudfield/wire/usage/v1"
)

func TestWorkerUsageAndObservations(t *testing.T) {
	var vectors struct{ Subscribe, Post string }
	var usage struct{ Record usagev1.Record }
	for path, dst := range map[string]any{"testdata/vectors.json": &vectors, "../../usage/v1/testdata/record.json": &usage} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(data, dst); err != nil {
			t.Fatal(err)
		}
	}
	var sub SubscribeRequest
	var post SampleRequest
	var sample Sample
	for _, v := range []struct {
		data string
		dst  any
	}{{vectors.Subscribe, &sub}, {vectors.Post, &post}} {
		if err := signed.Decode([]byte(v.data), v.dst); err != nil {
			t.Fatal(err)
		}
	}
	if err := signed.Decode(post.Sample, &sample); err != nil {
		t.Fatal(err)
	}
	// Give the usage record the same signer and scope as the observations.
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	pub := key.Public().(ed25519.PublicKey)
	usage.Record.Worker = sample.WorkerID
	usage.Record.Team = sample.Teams[0].TeamID
	usage.Record.Session = sample.Teams[0].VMs[0].VMID
	doc, err := usagev1.Sign(key, usage.Record)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = usagev1.Verify(doc, pub, usage.Record.Scope, usagev1.Head{}); err != nil {
		t.Fatal(err)
	}
	for kind, proof := range map[signed.Kind]string{signed.WorkerResourceSubscribe: sub.Proof, signed.WorkerResourceSample: post.Proof} {
		if _, err = signed.Open(proof, kind, pub); err != nil {
			t.Fatal(err)
		}
		if _, err = signed.Open(doc, kind, pub); err == nil {
			t.Errorf("usage accepted as %s", kind)
		}
		if _, _, err = usagev1.Verify(proof, pub, usage.Record.Scope, usagev1.Head{}); err == nil {
			t.Errorf("%s accepted as usage", kind)
		}
		// Even a valid usage body must fail verification under a different signing context.
		body, openErr := signed.Open(doc, signed.UsageRecord, pub)
		if openErr != nil {
			t.Fatal(openErr)
		}
		other, sealErr := signed.Seal(key, kind, body)
		if sealErr != nil {
			t.Fatal(sealErr)
		}
		if _, _, err = usagev1.Verify(other, pub, usage.Record.Scope, usagev1.Head{}); err == nil {
			t.Errorf("usage signed as %s accepted", kind)
		}
	}
}
