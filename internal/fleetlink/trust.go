package fleetlink

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const documentVersion = 1

// trust is what a worker checks the fleet's documents against: the
// operator's root key, the keys it certified for this worker's cell and
// the floors that revoke them. Operator and CellID are empty until the
// worker's first machine certificate names them.
type trust struct {
	Anchor          string            `json:"operator_anchor"`
	Operator        string            `json:"operator,omitempty"`
	CellID          string            `json:"cell_id,omitempty"`
	KeyCertificates []string          `json:"key_certificates,omitempty"`
	Floors          map[string]uint64 `json:"floors,omitempty"`
	// fleet.DenyList is the newest list the service sent of what this cell no
	// longer trusts, kept once its signature was checked.
	DenyList *fleet.DenyList `json:"deny_list,omitempty"`
}

func checkWindow(what string, issued, notAfter, now time.Time) error {
	switch {
	case issued.IsZero() || notAfter.IsZero():
		return fmt.Errorf("the %s has no issue or expiry time", what)
	case now.Before(issued.Add(-signed.ClockTolerance)):
		return fmt.Errorf("the %s is issued at %s, after this machine's clock (%s)", what, issued.Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	case now.After(notAfter.Add(signed.ClockTolerance)):
		return fmt.Errorf("the %s expired at %s", what, notAfter.Format(time.RFC3339))
	}
	return nil
}

// addKeyCertificate keeps token once the root has signed it. Whether its
// key may be used is decided at each use.
func (t *trust) addKeyCertificate(token string) error {
	if _, err := t.keyCertificate(token); err != nil {
		return err
	}
	for _, have := range t.KeyCertificates {
		if have == token {
			return nil
		}
	}
	t.KeyCertificates = append(t.KeyCertificates, token)
	return nil
}

func (t *trust) keyCertificate(token string) (fleet.KeyCertificate, error) {
	var c fleet.KeyCertificate
	anchor, err := decodeKey(t.Anchor)
	if err != nil {
		return c, fmt.Errorf("the operator's root key: %w", err)
	}
	if err := open(anchor, signed.KeyCertificate, token, &c); err != nil {
		return c, err
	}
	known := c.Purpose == fleet.PurposeIdentity || c.Purpose == fleet.PurposePlacement || c.Purpose == fleet.PurposeLimits
	if c.Version != documentVersion || !known || c.Operator == "" || (c.CellID == "" && c.Purpose != fleet.PurposeLimits) || c.Seq == 0 {
		return c, fmt.Errorf("the key certificate (version %d, purpose %q, cell %q, key number %d) is not one this machine reads", c.Version, c.Purpose, c.CellID, c.Seq)
	}
	return c, nil
}

// addFloor raises the floor token names. A floor never goes down.
func (t *trust) addFloor(token string) error {
	anchor, err := decodeKey(t.Anchor)
	if err != nil {
		return fmt.Errorf("the operator's root key: %w", err)
	}
	var f fleet.Floor
	if err := open(anchor, signed.Floor, token, &f); err != nil {
		return err
	}
	global := f.CellID == "" && f.Purpose == fleet.PurposeLimits
	if f.Version != documentVersion || f.Operator != t.Operator || (f.CellID != t.CellID && !global) {
		return fmt.Errorf("the floor is for operator %q, cell %q, version %d: not this machine's", f.Operator, f.CellID, f.Version)
	}
	if name := floorName(f.Purpose, f.CellID); f.MinSeq > t.Floors[name] {
		if t.Floors == nil {
			t.Floors = map[string]uint64{}
		}
		t.Floors[name] = f.MinSeq
	}
	return nil
}

// floorName is where trust.Floors keeps the floor of purpose: under the
// purpose for the worker's cell, and apart for the keys that serve every
// cell, which are numbered on their own.
func floorName(purpose, cellID string) string {
	if cellID == "" {
		return purpose + "/every-cell"
	}
	return purpose
}

// keys are the keys certified for purpose that may be used now: inside
// their time window, at or above the floor and, once the worker knows its
// cell, for that operator and either that cell or, for limits, every cell.
func (t *trust) keys(purpose string, now time.Time) []fleet.KeyCertificate {
	var live []fleet.KeyCertificate
	for _, token := range t.KeyCertificates {
		c, err := t.keyCertificate(token)
		if err != nil || c.Purpose != purpose || c.Seq < t.Floors[floorName(purpose, c.CellID)] {
			continue
		}
		if checkWindow("key certificate", c.IssuedAt.Time, c.NotAfter.Time, now) != nil {
			continue
		}
		if t.CellID != "" && (c.Operator != t.Operator || (c.CellID != t.CellID && c.CellID != "")) {
			continue
		}
		live = append(live, c)
	}
	return live
}

// openPayload returns the payload of token once a key of purpose that is
// usable now signed it as a document of kind, with that key's certificate.
func (t *trust) openPayload(purpose string, kind signed.Kind, token string, now time.Time) ([]byte, fleet.KeyCertificate, error) {
	keys := t.keys(purpose, now)
	if len(keys) == 0 {
		return nil, fleet.KeyCertificate{}, fmt.Errorf("this machine holds no usable %s key for the %s", purpose, kind)
	}
	var last error
	for _, c := range keys {
		key, err := decodeKey(c.PublicKey)
		if err != nil {
			last = err
			continue
		}
		payload, err := signed.Open(token, kind, key)
		if err != nil {
			last = fmt.Errorf("%s: %w", kind, err)
			continue
		}
		return payload, c, nil
	}
	return nil, fleet.KeyCertificate{}, last
}

// openSigned checks token as a document of kind signed by a key of
// purpose, and returns the certificate of the key that signed it.
func (t *trust) openSigned(purpose string, kind signed.Kind, token string, v any, now time.Time) (fleet.KeyCertificate, error) {
	payload, c, err := t.openPayload(purpose, kind, token, now)
	if err != nil {
		return fleet.KeyCertificate{}, err
	}
	return c, decode(kind, payload, v)
}

// machineCertificate checks token as this worker's certificate: signed by
// an identity key, for the key the worker holds and, once it has an id,
// that id, operator and cell.
func (t *trust) machineCertificate(token string, own ed25519.PublicKey, workerID string, now time.Time) (fleet.MachineCertificate, error) {
	var c fleet.MachineCertificate
	signer, err := t.openSigned(fleet.PurposeIdentity, signed.MachineCertificate, token, &c, now)
	if err != nil {
		return c, err
	}
	switch {
	case c.Version != documentVersion:
		return c, fmt.Errorf("the machine certificate is version %d and this machine reads %d", c.Version, documentVersion)
	case c.PublicKey != encodeKey(own):
		return c, errors.New("the machine certificate is for another machine's key")
	case c.WorkerID == "" || (workerID != "" && c.WorkerID != workerID):
		return c, fmt.Errorf("the machine certificate is for worker %q, not %q", c.WorkerID, workerID)
	case c.Operator != signer.Operator || c.CellID != signer.CellID:
		return c, fmt.Errorf("the machine certificate is for cell %q and the key that signed it serves cell %q", c.CellID, signer.CellID)
	case t.CellID != "" && (c.Operator != t.Operator || c.CellID != t.CellID):
		return c, fmt.Errorf("the machine certificate is for cell %q and this machine joined cell %q", c.CellID, t.CellID)
	}
	return c, checkWindow("machine certificate", c.IssuedAt.Time, c.NotAfter.Time, now)
}

// machineOrder returns the payload and the action of token once a
// placement key that is usable now signed it as a machine order. The
// action decides which payload the order has, so it is read first, and
// only from bytes whose signature held.
func (t *trust) machineOrder(token string, now time.Time) (payload []byte, action string, err error) {
	payload, _, err = t.openPayload(fleet.PurposePlacement, signed.MachineOrder, token, now)
	if err != nil {
		return nil, "", err
	}
	var head struct {
		Action string `json:"action"`
	}
	if err = json.Unmarshal(payload, &head); err != nil {
		return nil, "", fmt.Errorf("%s: %w", signed.MachineOrder, err)
	}
	return payload, head.Action, nil
}

// drainOrder reads payload as an order to drain this worker. The caller
// checks the order's own dates.
func (t *trust) drainOrder(payload []byte, workerID string) (fleet.MachineOrder, error) {
	var o fleet.MachineOrder
	if err := decode(signed.MachineOrder, payload, &o); err != nil {
		return o, err
	}
	switch {
	case o.Version != documentVersion:
		return o, fmt.Errorf("the machine order is version %d and this machine reads %d", o.Version, documentVersion)
	case o.Operator != t.Operator || o.CellID != t.CellID || o.WorkerID != workerID:
		return o, fmt.Errorf("the machine order is for worker %q in cell %q, not this machine", o.WorkerID, o.CellID)
	case o.OrderID == "" || o.Deadline.IsZero():
		return o, errors.New("the machine order has no id or no deadline")
	case o.Deadline.Before(o.NotAfter.Time):
		return o, errors.New("the machine order's deadline is before the end of its own dates")
	}
	return o, nil
}

// removeTeamOrder checks that payload is an order for this worker to drop
// a team. Whether the order is in its dates, new or a repeat, and matches
// a withdrawal, is for whoever holds the teams.
func (t *trust) removeTeamOrder(payload []byte, workerID string) error {
	var o fleet.RemoveTeamOrder
	if err := decode(signed.MachineOrder, payload, &o); err != nil {
		return err
	}
	switch {
	case o.Version != documentVersion:
		return fmt.Errorf("the machine order is version %d and this machine reads %d", o.Version, documentVersion)
	case o.Operator != t.Operator || o.CellID != t.CellID || o.WorkerID != workerID:
		return fmt.Errorf("the machine order is for worker %q in cell %q, not this machine", o.WorkerID, o.CellID)
	case o.OrderID == "" || o.TeamID == "" || o.Epoch == 0 || o.WithdrawalSeq == 0:
		return errors.New("the machine order to remove a team has no id, team, epoch or withdrawal number")
	case !o.IssuedAt.Before(o.NotAfter.Time):
		return errors.New("the machine order to remove a team does not end after it was issued")
	}
	return nil
}

// addDenyList keeps token when it is a deny list for this cell newer than
// the one held. An older or equal list is not an error: the service sends
// the current one with every reply.
func (t *trust) addDenyList(token string, now time.Time) error {
	var d fleet.DenyList
	if _, err := t.openSigned(fleet.PurposeIdentity, signed.DenyList, token, &d, now); err != nil {
		return err
	}
	if d.Version != documentVersion || d.Operator != t.Operator || d.CellID != t.CellID || d.Seq == 0 {
		return fmt.Errorf("the deny list is for operator %q, cell %q, version %d, number %d: not one this machine reads", d.Operator, d.CellID, d.Version, d.Seq)
	}
	if d.IssuedAt.After(now.Add(signed.ClockTolerance)) {
		return fmt.Errorf("the deny list is dated %s, after this machine's clock", d.IssuedAt.UTC().Format(time.RFC3339))
	}
	if t.DenyList == nil || d.Seq > t.DenyList.Seq {
		t.DenyList = &d
	}
	return nil
}
