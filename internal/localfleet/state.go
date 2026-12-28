package localfleet

import (
	"bytes"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/provision"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	admissionv1 "github.com/cloudfield-ai/cloudfield/wire/admission/v1"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
	limitsv1 "github.com/cloudfield-ai/cloudfield/wire/limits/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	stateVersion = 1
	operatorName = "self-hosted"
	cellName     = "local"
	// epoch is the server's as its machines' controller. The numbers of
	// its documents rise with the clock instead, see next.
	epoch = 1
	// keySeq is the number of the one key of each purpose.
	keySeq = 1
)

// state is everything an issuer must find again after a restart, in one
// file that is replaced whole.
type state struct {
	Version    int    `json:"version"`
	Operator   string `json:"operator"`
	Cell       string `json:"cell"`
	Team       string `json:"team"`
	Controller string `json:"controller"`

	KeyCertificates map[string]dated  `json:"key_certificates"`
	Floors          map[string]string `json:"floors"`
	TeamCertificate dated             `json:"team_certificate"`
	Limits          dated             `json:"limits"`
	LimitsSeq       int64             `json:"limits_seq"`
	DenyList        string            `json:"deny_list"`
	DenySeq         int64             `json:"deny_seq"`
	DenyIssuedAt    time.Time         `json:"deny_issued_at"`
	// Denied is the gone machines DenyList names.
	Denied []string `json:"denied"`

	Snapshot snapshot            `json:"snapshot"`
	Machines map[string]*machine `json:"machines"`
	// Reservations are by create ID.
	Reservations map[string]*reservation `json:"reservations"`
}

// snapshot is the last controller snapshot issued, and what it says.
type snapshot struct {
	dated
	Cursor   string               `json:"cursor"`
	Seq      int64                `json:"seq"`
	Revision int64                `json:"revision"`
	Bound    [3]string            `json:"bound"`
	Denied   []string             `json:"denied"`
	Workers  []admissionv1.Worker `json:"workers"`
}

// machine is one enrolled machine.
type machine struct {
	// Key is the key of its host connection, in unpadded base64url.
	Key string `json:"key"`
	// Address is where the machine reaches this server.
	Address     string `json:"address"`
	Certificate dated  `json:"certificate"`
	// Order is the serve order in force for it, empty before the first.
	Order    string `json:"order"`
	OrderSeq int64  `json:"order_seq"`
	OrderRef string `json:"order_ref"`
	// Ordered is the address Order assigns, and OrderedAt when it was
	// signed.
	Ordered   string    `json:"ordered"`
	OrderedAt time.Time `json:"ordered_at"`
	// WithdrawnAt is when the machine was first declared gone. Nothing is
	// ever assigned to it again.
	WithdrawnAt     *time.Time `json:"withdrawn_at,omitempty"`
	SessionsStopped bool       `json:"sessions_stopped,omitempty"`

	Applied inventoryv1.Applied `json:"applied"`
	Staged  inventoryv1.Staged  `json:"staged"`
	Events  []inventoryv1.Event `json:"events,omitempty"`
	// StagedBytes is the length of the batches Events came in.
	StagedBytes int                   `json:"staged_bytes,omitempty"`
	Holdings    []inventoryv1.Holding `json:"holdings,omitempty"`
}

func (m *machine) assigned() bool { return m != nil && m.WithdrawnAt == nil && m.Order != "" }

// reservation is the room one create holds on its machine, from the first
// time it is asked for until the machine shows it ended.
type reservation struct {
	Machine string                      `json:"machine"`
	Ask     workerplacement.HoldRequest `json:"ask"`
	Hold    workerplacement.Hold        `json:"hold"`
	// IssuedAt and CreateBy are the create's window, zero until it opened.
	IssuedAt signed.Time `json:"issued_at"`
	CreateBy signed.Time `json:"create_by"`
}

// next is the number after last of a document this server issues. It is
// never below the clock, so a server restored from a backup still numbers
// above what its machines hold.
func next(last int64, now time.Time) int64 { return max(last+1, now.Unix()) }

func randomHex() (string, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}

func newTeam() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "t" + strings.ToLower(base32.StdEncoding.EncodeToString(b))[:12], nil
}

// readState returns the state in the file at path, and nil where there is
// none.
func readState(path string) (*state, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s state
	if err = json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if s.Version != stateVersion {
		return nil, fmt.Errorf("%s is version %d, and this server reads %d", path, s.Version, stateVersion)
	}
	return &s, nil
}

func (s *state) clone() (*state, error) {
	raw, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	var c state
	if err = json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if c.Machines == nil {
		c.Machines = map[string]*machine{}
	}
	if c.Reservations == nil {
		c.Reservations = map[string]*reservation{}
	}
	return &c, nil
}

func (s *state) save(path string) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return selfupdate.WriteFileAtomic(path, raw)
}

// cellOf is the cell a document for purpose names: a limits key serves
// every cell and names none.
func (s *state) cellOf(purpose string) string {
	if purpose == fleetv1.PurposeLimits {
		return ""
	}
	return s.Cell
}

// issue brings every document of s that ends or names what changed up to
// date at now. It is run before each save, so what is stored is always a
// whole set.
func (s *state) issue(k keys, now time.Time) error {
	at := now.UTC().Truncate(time.Second)
	for _, purpose := range purposes {
		if s.KeyCertificates == nil {
			s.KeyCertificates, s.Floors = map[string]dated{}, map[string]string{}
		}
		if s.KeyCertificates[purpose].due(now) {
			d := dated{IssuedAt: at, NotAfter: at.Add(provision.KeyCertificateTTL)}
			var err error
			if d.Envelope, err = k.seal(rootKey, signed.KeyCertificate, fleetv1.KeyCertificate{
				Version: fleetv1.Version, Operator: s.Operator, Purpose: purpose, CellID: s.cellOf(purpose), Seq: keySeq,
				PublicKey: encodeKey(k.public(purpose)), IssuedAt: signed.At(d.IssuedAt), NotAfter: signed.At(d.NotAfter),
			}); err != nil {
				return err
			}
			s.KeyCertificates[purpose] = d
		}
		if s.Floors[purpose] == "" {
			doc, err := k.seal(rootKey, signed.Floor, fleetv1.Floor{
				Version: fleetv1.Version, Operator: s.Operator, Purpose: purpose, CellID: s.cellOf(purpose), MinSeq: keySeq,
			})
			if err != nil {
				return err
			}
			s.Floors[purpose] = doc
		}
	}
	if s.TeamCertificate.due(now) {
		d := dated{IssuedAt: at, NotAfter: at.Add(workercheck.CertificateLife)}
		var err error
		if d.Envelope, err = k.seal(fleetv1.PurposeIdentity, signed.TeamCertificate, workercheck.TeamCertificate{
			Version: workercheck.Version, Operator: s.Operator, CellID: s.Cell, TeamID: s.Team, Epoch: epoch,
			PublicKey: s.Controller, IssuedAt: signed.At(d.IssuedAt), NotAfter: signed.At(d.NotAfter),
		}); err != nil {
			return err
		}
		s.TeamCertificate = d
	}
	if s.Limits.due(now) {
		d := dated{IssuedAt: at, NotAfter: at.Add(workercheck.PolicyLife)}
		seq := next(s.LimitsSeq, now)
		var err error
		if d.Envelope, err = k.seal(fleetv1.PurposeLimits, signed.Limits, limitsv1.Document{
			Version: limitsv1.Version, MinReader: 1, Operator: s.Operator, TeamID: s.Team, Seq: uint64(seq),
			IssuedAt: signed.At(d.IssuedAt), NotAfter: signed.At(d.NotAfter),
		}); err != nil {
			return err
		}
		s.Limits, s.LimitsSeq = d, seq
	}
	if err := s.issueDenyList(k, now); err != nil {
		return err
	}
	return s.issueSnapshot(k, now)
}

func (s *state) issueDenyList(k keys, now time.Time) error {
	denied := []string{}
	for _, id := range slices.Sorted(maps.Keys(s.Machines)) {
		if s.Machines[id].WithdrawnAt != nil {
			denied = append(denied, id)
		}
	}
	// One dated ahead of a clock that was set back is refused everywhere.
	if s.DenyList != "" && slices.Equal(denied, s.Denied) && !now.Before(s.DenyIssuedAt) {
		return nil
	}
	seq := next(s.DenySeq, now)
	doc, err := k.seal(fleetv1.PurposeIdentity, signed.DenyList, fleetv1.DenyList{
		Version: fleetv1.Version, Operator: s.Operator, CellID: s.Cell, Seq: uint64(seq), IssuedAt: signed.At(now),
		Controllers: []string{}, Workers: denied, Teams: []string{},
	})
	if err != nil {
		return err
	}
	s.DenyList, s.DenySeq, s.DenyIssuedAt, s.Denied = doc, seq, signed.At(now).Time, denied
	return nil
}

// issueSnapshot signs a new snapshot when what the server's placer may see
// changed, or the last one is past half its life. Its revision rises only
// with its rows.
func (s *state) issueSnapshot(k keys, now time.Time) error {
	rows := []admissionv1.Worker{}
	for _, id := range slices.Sorted(maps.Keys(s.Machines)) {
		if m := s.Machines[id]; m.assigned() {
			rows = append(rows, admissionv1.Worker{Worker: id, Action: admissionv1.ActionAssign, Epoch: epoch, Seq: m.OrderSeq, Ref: m.OrderRef})
		}
	}
	identity := s.KeyCertificates[fleetv1.PurposeIdentity].Envelope
	floor, team := s.Floors[fleetv1.PurposeIdentity], s.TeamCertificate.Envelope
	bound := [3]string{admissionv1.SHA256(identity), admissionv1.SHA256(floor), admissionv1.SHA256(team)}
	old := s.Snapshot
	moved := !slices.Equal(rows, old.Workers)
	if !old.due(now) && !moved && bound == old.Bound && slices.Equal(s.Denied, old.Denied) {
		return nil
	}
	cursor, err := randomHex()
	if err != nil {
		return err
	}
	at := now.UTC().Truncate(time.Second)
	n := snapshot{
		dated:  dated{IssuedAt: at, NotAfter: at.Add(admissionv1.Life)},
		Cursor: cursor, Seq: next(old.Seq, now), Revision: old.Revision, Bound: bound, Denied: s.Denied, Workers: rows,
	}
	if moved || n.Revision == 0 {
		n.Revision = next(old.Revision, now)
	}
	if n.Envelope, err = k.seal(fleetv1.PurposeIdentity, signed.ControllerSnapshot, admissionv1.Snapshot{
		Scope:      admissionv1.Scope{Operator: s.Operator, Cell: s.Cell, Team: s.Team, ControllerKey: s.Controller, Epoch: epoch},
		Generation: 1, Cursor: n.Cursor, Seq: n.Seq, IssuedAt: signed.At(n.IssuedAt), NotAfter: signed.At(n.NotAfter),
		KeyCertificateSHA256: bound[0], FloorSHA256: bound[1], TeamCertificateSHA256: bound[2],
		DeniedWorkers: s.Denied, Status: admissionv1.StatusCurrent, Revision: n.Revision, Issuance: n.Seq, Workers: rows,
	}); err != nil {
		return err
	}
	s.Snapshot = n
	return nil
}

// certify gives id a machine certificate for its key when it has none or
// the one it has is past half its life.
func (s *state) certify(k keys, id string, now time.Time) error {
	m := s.Machines[id]
	if !m.Certificate.due(now) {
		return nil
	}
	at := now.UTC().Truncate(time.Second)
	d := dated{IssuedAt: at, NotAfter: at.Add(workercheck.CertificateLife)}
	var err error
	if d.Envelope, err = k.seal(fleetv1.PurposeIdentity, signed.MachineCertificate, fleetv1.MachineCertificate{
		Version: fleetv1.Version, Operator: s.Operator, CellID: s.Cell, WorkerID: id, PublicKey: m.Key, Classes: []string{Class},
		IssuedAt: signed.At(d.IssuedAt), NotAfter: signed.At(d.NotAfter),
	}); err != nil {
		return err
	}
	m.Certificate = d
	return nil
}

// order signs the serve order of id: an assignment at the address the
// machine reaches this server by, or, once it is gone, the withdrawal.
func (s *state) order(k keys, id string, now time.Time) error {
	m := s.Machines[id]
	o := workercheck.ServeOrder{
		Version: workercheck.Version, Operator: s.Operator, CellID: s.Cell, WorkerID: id, TeamID: s.Team, Epoch: epoch,
		Action: workercheck.ActionAssign, Address: m.Address, Seq: next(m.OrderSeq, now), IssuedAt: signed.At(now),
	}
	if m.WithdrawnAt != nil {
		o.Action, o.Address = workercheck.ActionWithdraw, ""
	}
	doc, err := k.seal(fleetv1.PurposeIdentity, signed.ServeOrder, o)
	if err != nil {
		return err
	}
	m.Order, m.OrderSeq, m.OrderRef, m.Ordered, m.OrderedAt = doc, o.Seq, workercheck.Reference(doc), o.Address, o.IssuedAt.Time
	return nil
}

func same(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}
