package fleetlink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// The paths at which a service takes a worker's held status, on
// connections that show the worker's certificate.
const (
	HeldChallengePath = "/v1/held/challenge"
	HeldSnapshotPath  = "/v1/held/snapshot"
)

// MaxHeldSnapshot bounds the request that carries a held snapshot.
const MaxHeldSnapshot = 1 << 20

const heldVersion = 1

// heldTimeout bounds one HeldSnapshotAs call, capture included: the
// service takes no snapshot for a challenge that is 15 seconds old.
const heldTimeout = 15 * time.Second

// HeldWorker is the worker a held snapshot is from, as both of its
// requests name it.
type HeldWorker struct {
	Operator string
	CellID   string
	WorkerID string
	// MachineCertificate is the worker's current machine certificate as
	// the fleet service signed it. Its SHA-256 is sent, not the envelope.
	MachineCertificate string
}

// HeldRecord is one session a worker holds for a team whose assignment to
// it was withdrawn. A flag whose Known is false was not read: its value is
// false and says nothing.
type HeldRecord struct {
	TeamID         string `json:"team_id"`
	Session        string `json:"session"`
	Generation     int64  `json:"generation"`
	CreateID       string `json:"create_id"`
	AdmissionEpoch int64  `json:"admission_epoch"`
	// PriorController and CurrentController are placementv1.ControllerName
	// of a team's controller key. CurrentController is "", and Epoch and
	// WithdrawalSeq are 0, where the worker does not have them.
	PriorController string `json:"prior_controller"`
	// HeldSince is nil where the worker does not know it.
	HeldSince            *signed.Time `json:"held_since"`
	Epoch                int64        `json:"epoch"`
	WithdrawalSeq        int64        `json:"withdrawal_seq"`
	CurrentController    string       `json:"current_controller"`
	Frozen               bool         `json:"frozen"`
	FrozenKnown          bool         `json:"frozen_known"`
	Linked               bool         `json:"linked"`
	LinkedKnown          bool         `json:"linked_known"`
	Running              bool         `json:"running"`
	RunningKnown         bool         `json:"running_known"`
	CapacityCounted      bool         `json:"capacity_counted"`
	CapacityCountedKnown bool         `json:"capacity_counted_known"`
}

type heldChallenge struct {
	Version           int    `json:"version"`
	Operator          string `json:"operator"`
	CellID            string `json:"cell_id"`
	WorkerID          string `json:"worker_id"`
	CertificateSHA256 string `json:"certificate_sha256"`
}

type heldSnapshot struct {
	heldChallenge
	Challenge  string       `json:"challenge"`
	ObservedAt signed.Time  `json:"observed_at"`
	Records    []HeldRecord `json:"records"`
}

// HeldSnapshotAs sends the service at e one snapshot of what worker holds,
// on connections that show certificate. It asks the service for a
// challenge, then calls capture, then posts every record capture returned
// with that challenge. It returns nil only when the service answered the
// snapshot with HTTP 200 and an empty object. It makes each request once:
// after any error the service may or may not have the snapshot, and the
// caller starts again with a new call. The whole call, capture included,
// ends with an error 15 seconds after it began, and capture's context ends
// with it.
//
// Nothing is posted when capture fails or outlasts the call, when two
// records have the same team and create id, or when the records do not fit
// in MaxHeldSnapshot:
// a snapshot is all of what the worker holds or it is not sent.
func (e Endpoint) HeldSnapshotAs(ctx context.Context, certificate tls.Certificate, worker HeldWorker, capture func(context.Context) ([]HeldRecord, error)) error {
	if len(certificate.Certificate) == 0 || certificate.PrivateKey == nil {
		return errors.New("the service takes held status from a worker that shows its certificate, and this one has none")
	}
	client, err := e.ClientAs(certificate)
	if err != nil {
		return err
	}
	return e.heldSnapshot(ctx, client, worker, capture)
}

// HeldSnapshot uses the pinned service and client certificate of InventoryAs.
func (i *Inventory) HeldSnapshot(ctx context.Context, worker HeldWorker, capture func(context.Context) ([]HeldRecord, error)) error {
	if !i.authenticated {
		return errors.New("held status requires an inventory connection with a machine certificate")
	}
	return i.endpoint.heldSnapshot(ctx, i.client, worker, capture)
}

func (e Endpoint) heldSnapshot(ctx context.Context, client *http.Client, worker HeldWorker, capture func(context.Context) ([]HeldRecord, error)) error {
	if worker.Operator == "" || worker.CellID == "" || worker.WorkerID == "" || worker.MachineCertificate == "" {
		return errors.New("held status needs the worker's operator, cell, id and machine certificate")
	}
	if capture == nil {
		return errors.New("held status needs a capture of what the worker holds")
	}
	ctx, cancel := context.WithTimeout(ctx, heldTimeout)
	defer cancel()
	sum := sha256.Sum256([]byte(worker.MachineCertificate))
	ask := heldChallenge{
		Version: heldVersion, Operator: worker.Operator, CellID: worker.CellID, WorkerID: worker.WorkerID,
		CertificateSHA256: hex.EncodeToString(sum[:]),
	}
	var raw json.RawMessage
	if err := e.post(ctx, client, HeldChallengePath, ask, &raw, nil); err != nil {
		return fmt.Errorf("ask the fleet service for a held status challenge: %w", err)
	}
	challenge, err := readHeldChallenge(raw)
	if err != nil {
		return unread{fmt.Errorf("the fleet service's held status challenge: %w", err)}
	}

	records, err := capture(ctx)
	if err != nil {
		return fmt.Errorf("capture held status: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return fmt.Errorf("the held status capture outlasted the call: %w", err)
	}
	if records == nil {
		// A worker that holds nothing says so with an empty array.
		records = []HeldRecord{}
	}
	type id struct{ team, create string }
	seen := make(map[id]bool, len(records))
	for _, r := range records {
		k := id{r.TeamID, r.CreateID}
		if seen[k] {
			return fmt.Errorf("the held status capture has team %q create %q twice", r.TeamID, r.CreateID)
		}
		seen[k] = true
	}

	snapshot := heldSnapshot{heldChallenge: ask, Challenge: challenge, ObservedAt: signed.At(time.Now()), Records: records}
	raw = nil
	if err = e.postUpTo(ctx, client, HeldSnapshotPath, snapshot, &raw, nil, MaxHeldSnapshot); err != nil {
		return fmt.Errorf("send the held status of %d sessions: %w", len(records), err)
	}
	fields, err := strictObject(raw)
	if err == nil && len(fields) != 0 {
		err = errors.New("want an empty object")
	}
	if err != nil {
		return unread{fmt.Errorf("the fleet service's answer to a held snapshot: %w", err)}
	}
	return nil
}

// readHeldChallenge returns the challenge of a reply that is exactly
// {"version":1,"challenge":"<64 lowercase hex digits>"}.
func readHeldChallenge(raw []byte) (string, error) {
	fields, err := strictObject(raw)
	if err != nil {
		return "", err
	}
	version, challenge := fields["version"], fields["challenge"]
	if len(fields) != 2 || version == nil || challenge == nil {
		return "", errors.New("want version and challenge, and nothing else")
	}
	if string(version) != "1" {
		return "", fmt.Errorf("version %s, want %d: update this machine if it is older than the fleet service", version, heldVersion)
	}
	if len(challenge) != 2+hex.EncodedLen(32) || challenge[0] != '"' || challenge[len(challenge)-1] != '"' {
		return "", errors.New("the challenge is not 64 lowercase hex digits")
	}
	digits := challenge[1 : len(challenge)-1]
	for _, c := range digits {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", errors.New("the challenge is not 64 lowercase hex digits")
		}
	}
	return string(digits), nil
}

// strictObject returns the fields of raw, one whole JSON value, when it is
// an object that names no field twice: encoding/json takes the last of two
// fields with one name, and a reply is not read that way.
func strictObject(raw []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if first, err := dec.Token(); err != nil || first != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := name.(string)
		if _, twice := fields[key]; twice {
			return nil, fmt.Errorf("field %q is there twice", key)
		}
		var value json.RawMessage
		if err = dec.Decode(&value); err != nil {
			return nil, err
		}
		fields[key] = value
	}
	return fields, nil
}
