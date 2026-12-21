//go:build inventorytrial

package fleetlink

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// Where a worker posts a signed inventory request and one part of an
// upload.
const (
	inventoryRequestPath = "/v1/inventory/request"
	inventoryPartPath    = "/v1/inventory/part"
)

// firstInventoryBudget is all the time SendFirstInventory has, counted
// from before it asks for a challenge. No lost answer adds to it.
var firstInventoryBudget = 15 * time.Second

func firstInventoryPath(dataDir string) string {
	return filepath.Join(dataDir, "host", "inventory-first.json")
}

func firstInventoryLockPath(dataDir string) string {
	return filepath.Join(dataDir, "host", "inventory-first.lock")
}

// firstInventory is the record of the one first snapshot a data directory
// sends: its header, written before the first part is posted.
type firstInventory struct {
	Header inventoryv1.Header `json:"header"`
	// Settled is true once the service named the header's own tuple.
	Settled bool `json:"settled"`
}

// inventoryEnrolment is the enrolment dataDir holds now, with the key it
// signs under: the worker's certificate is checked as on the day it was
// taken, under the keys in force and against now.
func inventoryEnrolment(dataDir string, now time.Time) (*Joined, ed25519.PrivateKey, inventoryv1.Enrolment, error) {
	var none inventoryv1.Enrolment
	j, err := ReadJoined(dataDir)
	if err != nil {
		return nil, nil, none, err
	}
	key, err := loadKey(dataDir)
	if err != nil {
		return nil, nil, none, err
	}
	cert, err := j.machineCertificate(j.MachineCertificate, key.Public().(ed25519.PublicKey), j.WorkerID, now)
	if err != nil {
		return nil, nil, none, fmt.Errorf("this machine's enrolment is not current: %w", err)
	}
	if cert.Operator != j.Operator || cert.CellID != j.CellID {
		return nil, nil, none, fmt.Errorf("this machine's enrolment is not current: its certificate is for cell %q of operator %q and it joined cell %q of operator %q", cert.CellID, cert.Operator, j.CellID, j.Operator)
	}
	return j, key, inventoryv1.Enrolment{Operator: j.Operator, Cell: j.CellID, Worker: j.WorkerID, Certificate: inventoryv1.CertificateDigest(j.MachineCertificate)}, nil
}

// inventoryRequest signs a request of op with a nonce of its own, posts it
// and returns the answer once it answers that request.
func inventoryRequest(ctx context.Context, j *Joined, client *http.Client, key ed25519.PrivateKey, e inventoryv1.Enrolment, op, purpose string) (inventoryv1.Reply, error) {
	var reply inventoryv1.Reply
	nonce := make([]byte, inventoryv1.NonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return reply, err
	}
	req := inventoryv1.Request{Version: inventoryv1.Version, Op: op, For: purpose, Enrolment: e,
		Nonce: base64.RawURLEncoding.EncodeToString(nonce), IssuedAt: signed.At(time.Now())}
	doc, err := inventoryv1.SignRequest(key, req)
	if err != nil {
		return reply, err
	}
	if err = j.post(ctx, client, inventoryRequestPath, inventoryv1.RequestBody{WorkerID: e.Worker, Request: doc}, &reply); err != nil {
		return inventoryv1.Reply{}, fmt.Errorf("ask %s for an inventory %s: %w", j.URL, op, err)
	}
	if err = reply.Check(req); err != nil {
		return inventoryv1.Reply{}, err
	}
	return reply, nil
}

// SendFirstInventory sends the first inventory of a worker that has never
// held anything, and returns what the fleet service applied for it. It
// asks the service for a challenge, takes one snapshot from capture under
// it, and posts that snapshot, all within 15 seconds of the call and of
// ctx: no answer that was lost adds time, and nothing is sent again.
//
// The service must hold nothing for the worker, applied or staged, and
// the snapshot must be one link that is up with no holding, lease or
// event, each list present and empty, at cursor 0, captured after the
// challenge and before capture returns, to the second. Anything else is
// refused: no empty list is put where capture gave none.
//
// The snapshot's header is written under dataDir before the first part is
// posted, and a data directory sends one first snapshot ever: a call
// beside another, or after one that wrote a header, is refused, whatever
// became of that header. The result is the header's own tuple, and only
// when the service named exactly it for this worker with nothing staged.
// When the answer to the last part is lost, one read of the service's
// cursor inside the same 15 seconds may stand in for it, under the same
// rule. No other snapshot is ever made in its place.
func SendFirstInventory(ctx context.Context, dataDir string, capture func(context.Context, inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error)) (inventoryv1.Applied, error) {
	var none inventoryv1.Applied
	ctx, cancel := context.WithTimeout(ctx, firstInventoryBudget)
	defer cancel()
	// Each answer is checked against expired after it is read: one that
	// arrives as the time ends counts for nothing.
	expired := func() error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("the first inventory did not end within %s of its start: %w", firstInventoryBudget, err)
		}
		return nil
	}

	j, key, enrolment, err := inventoryEnrolment(dataDir, time.Now())
	if err != nil {
		return none, err
	}
	lock, err := os.OpenFile(firstInventoryLockPath(dataDir), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return none, err
	}
	defer lock.Close() //nolint:errcheck // held for the lock only
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return none, fmt.Errorf("another first inventory of this machine is running and holds %s: %w", firstInventoryLockPath(dataDir), err)
	}
	switch raw, readErr := os.ReadFile(firstInventoryPath(dataDir)); {
	case errors.Is(readErr, fs.ErrNotExist):
	case readErr != nil:
		return none, fmt.Errorf("cannot tell whether this machine already sent a first inventory, so it sends none: %w", readErr)
	default:
		var have firstInventory
		if err = json.Unmarshal(raw, &have); err != nil {
			return none, fmt.Errorf("%s does not read, so this machine sends no first inventory: %w", firstInventoryPath(dataDir), err)
		}
		if have.Settled {
			return none, fmt.Errorf("this machine already sent its first inventory, snapshot %s: %s", have.Header.Digest(), firstInventoryPath(dataDir))
		}
		return none, fmt.Errorf("%s holds the header of a first inventory, snapshot %s, that the fleet service is not known to have applied: this machine sends no other", firstInventoryPath(dataDir), have.Header.Digest())
	}

	client, err := j.Client()
	if err != nil {
		return none, err
	}
	challenge, err := inventoryRequest(ctx, j, client, key, enrolment, inventoryv1.OpChallenge, inventoryv1.OpSnapshot)
	if err != nil {
		return none, err
	}
	challenged := time.Now()
	if err = expired(); err != nil {
		return none, err
	}
	if challenge.Applied != (inventoryv1.Applied{}) || challenge.Staged != (inventoryv1.Staged{}) {
		return none, fmt.Errorf("the fleet service already holds an inventory for worker %s (snapshot %d applied, events staged through %d): this is not its first", enrolment.Worker, challenge.Applied.Seq, challenge.Staged.Through)
	}

	snapshot, capturedAt, cursor, err := capture(ctx, enrolment)
	if err != nil {
		return none, fmt.Errorf("capture the first inventory: %w", err)
	}
	returned := time.Now()
	if err = expired(); err != nil {
		return none, err
	}
	// A header's time is in whole seconds, so the window is too.
	if at := signed.At(capturedAt); at.Before(signed.At(challenged).Time) || at.After(returned) {
		return none, fmt.Errorf("the snapshot was captured at %s, outside the time between the challenge (%s) and the end of the capture (%s)",
			capturedAt.UTC().Format(time.RFC3339Nano), challenged.UTC().Format(time.RFC3339Nano), returned.UTC().Format(time.RFC3339Nano))
	}
	switch {
	case len(snapshot.Links) != 1:
		return none, fmt.Errorf("a first inventory has one link: the snapshot has %d", len(snapshot.Links))
	case snapshot.Links[0].State != inventoryv1.LinkUp:
		return none, fmt.Errorf("a first inventory's link is up: the snapshot's is %q", snapshot.Links[0].State)
	case snapshot.Holdings == nil || snapshot.Leases == nil || snapshot.Events == nil:
		return none, errors.New("a first inventory lists its holdings, leases and events, each empty: the snapshot leaves a list out")
	case len(snapshot.Holdings) != 0 || len(snapshot.Leases) != 0 || len(snapshot.Events) != 0 || cursor != 0:
		return none, fmt.Errorf("a first inventory holds nothing: the snapshot has %d holdings, %d leases and %d events at cursor %d",
			len(snapshot.Holdings), len(snapshot.Leases), len(snapshot.Events), cursor)
	}
	// `host serve` may have taken a renewed certificate since the
	// challenge: the snapshot would then be signed under an enrolment
	// the service no longer holds.
	_, _, current, err := inventoryEnrolment(dataDir, returned)
	if err != nil {
		return none, err
	}
	if current != enrolment {
		return none, errors.New("this machine's enrolment changed while its first inventory was captured: nothing was sent")
	}

	header, bodies, err := inventoryv1.SignSnapshot(key, inventoryv1.Header{
		Version: inventoryv1.Version, Op: inventoryv1.OpSnapshot, Enrolment: enrolment, Challenge: challenge.Challenge,
		Seq: 1, CapturedAt: signed.At(capturedAt),
	}, snapshot)
	if err != nil {
		return none, err
	}
	record := firstInventory{Header: header}
	if err = writeJSON(firstInventoryPath(dataDir), record); err != nil {
		return none, err
	}
	last := len(bodies) - 1
	for i, body := range bodies[:last] {
		var answer inventoryv1.Settlement
		if err = j.post(ctx, client, inventoryPartPath, body, &answer); err != nil {
			return none, fmt.Errorf("post part %d of %d of the first inventory to %s: %w", i+1, len(bodies), j.URL, err)
		}
		if answer != (inventoryv1.Settlement{}) {
			return none, fmt.Errorf("the fleet service answered part %d of %d of the first inventory as if it were the last", i+1, len(bodies))
		}
		if err = expired(); err != nil {
			return none, err
		}
	}
	var settlement inventoryv1.Settlement
	err = j.post(ctx, client, inventoryPartPath, bodies[last], &settlement)
	var lost unanswered
	switch {
	case errors.As(err, &lost):
		if expiredErr := expired(); expiredErr != nil {
			return none, fmt.Errorf("%w: the answer to its last part was lost: %w", expiredErr, err)
		}
		held, readErr := inventoryRequest(ctx, j, client, key, enrolment, inventoryv1.OpCursor, "")
		if readErr != nil {
			return none, fmt.Errorf("the answer to the last part of the first inventory was lost (%w), and so was what the service holds: %w", err, readErr)
		}
		settlement = inventoryv1.Settlement{Worker: enrolment.Worker, Applied: held.Applied, Staged: held.Staged}
	case err != nil:
		return none, fmt.Errorf("post the last part of the first inventory to %s: %w", j.URL, err)
	}
	if err = expired(); err != nil {
		return none, err
	}
	settled, err := settlement.Check(header)
	if err != nil {
		return none, err
	}
	if !settled {
		return none, fmt.Errorf("the fleet service has applied nothing for worker %s: snapshot %s is not settled", enrolment.Worker, header.Digest())
	}
	if settlement.Staged != (inventoryv1.Staged{}) {
		return none, fmt.Errorf("the fleet service holds staged events through %d for worker %s beside its first inventory", settlement.Staged.Through, enrolment.Worker)
	}
	record.Settled = true
	if err = writeJSON(firstInventoryPath(dataDir), record); err != nil {
		return none, fmt.Errorf("the fleet service applied the first inventory and this machine could not record it: %w", err)
	}
	return header.Settled(), nil
}
