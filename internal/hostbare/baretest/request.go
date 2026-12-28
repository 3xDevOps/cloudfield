package baretest

import (
	"crypto/ed25519"
	"time"

	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// Request is a create of the bare VM id for ten minutes, with the grant
// the controller srv1 of the team tlocal signs with key for the worker
// host1, at epoch 2 and generation 1.
func Request(key ed25519.PrivateKey, id, image string, memoryBytes int64) (*workerv1.CreateRequest, error) {
	now := time.Now()
	spec := &workerv1.VMSpec{Kind: workerv1.Kind_KIND_BARE, Image: image, CpuMillis: 1000, MemoryBytes: memoryBytes, LifetimeSeconds: 600}
	grant, err := placementv1.Sign(key, placementv1.Grant{
		Version: placementv1.Version, Worker: "host1", Team: workerv1.TeamLocal, Controller: "srv1", Epoch: 2,
		Session: id, Kind: placementv1.KindBare, Generation: 1, Shape: placementv1.Shape{CPUMillis: 1000, MemoryBytes: memoryBytes},
		EndBy: signed.At(now.Add(11 * time.Minute)), GrantID: "grantfor" + id + "generation1", IssuedAt: signed.At(now), CreateBy: signed.At(now.Add(placementv1.Life)),
	})
	if err != nil {
		return nil, err
	}
	return &workerv1.CreateRequest{VmId: id, Spec: spec, Grant: grant}, nil
}
