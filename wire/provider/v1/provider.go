// Package providerv1 describes evidence of a single writer on a retained
// volume. No document in this package grants access or authorizes a launch.
package providerv1

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const Version = 1

// Header identifies the authorizing document, not the evidence itself.
type Header struct {
	Version        int    `json:"v"`
	Operator       string `json:"operator"`
	OperationID    string `json:"operation_id"`
	DocumentSHA256 string `json:"document_sha256"`
}

type Observation struct {
	Nonce      string    `json:"nonce"`
	ObservedAt time.Time `json:"observed_at"`
}

type Host struct {
	Provider          string `json:"provider"`
	Account           string `json:"account"`
	SiteID            string `json:"site_id"`
	CellID            string `json:"cell_id"`
	InstanceID        string `json:"instance_id"`
	LaunchID          string `json:"launch_id"`
	WorkerID          string `json:"worker_id"`
	EnrolmentDigest   string `json:"enrolment_digest"`
	BootID            string `json:"boot_id"`
	WorkerImageDigest string `json:"worker_image_digest"`
}

type Enrolment struct {
	Header
	Observation
	Host Host `json:"host"`
}

type Writer struct {
	TeamID      string `json:"team_id"`
	Host        Host   `json:"host"`
	VolumeID    string `json:"volume_id"`
	WriterEpoch uint64 `json:"writer_epoch"`
}

type Disk struct {
	Header
	TeamID       string `json:"team_id"`
	Provider     string `json:"provider"`
	Account      string `json:"account"`
	SiteID       string `json:"site_id"`
	CellID       string `json:"cell_id"`
	CreationID   string `json:"creation_id"`
	VolumeID     string `json:"volume_id"`
	Encrypted    bool   `json:"encrypted"`
	Retained     bool   `json:"retained"`
	SingleAttach bool   `json:"single_attach"`
}

type Attachment struct {
	Header
	Observation
	Writer         Writer `json:"writer"`
	DiskDigest     string `json:"disk_digest"`
	DeviceIdentity string `json:"device_identity"`
	Exclusive      bool   `json:"exclusive"`
}

type Fence struct {
	Header
	Observation
	Source           Writer    `json:"source"`
	OffSince         time.Time `json:"off_since"`
	PowerOff         bool      `json:"power_off"`
	RestartPrevented bool      `json:"restart_prevented"`
	FenceRef         string    `json:"fence_ref"`
	Detached         bool      `json:"detached"`
}

// Cutover is issued once the change is committed. Retrying the operation
// returns the same record, including its original accounting boundary.
type Cutover struct {
	Header
	TeamID                 string    `json:"team_id"`
	Prior                  Writer    `json:"prior"`
	Destination            Writer    `json:"destination"`
	FenceDigest            string    `json:"fence_digest"`
	AttachmentDigest       string    `json:"attachment_digest"`
	RecoveryManifestDigest string    `json:"recovery_manifest_digest"`
	UsageMappingSHA256     string    `json:"usage_mapping_sha256"`
	CommittedAt            time.Time `json:"committed_at"`
}

// Document is the closed set of signed provider records.
type Document interface {
	Enrolment | Disk | Attachment | Fence | Cutover
	comparable
	kind() signed.Kind
	header() Header
	valid() bool
}

func (Enrolment) kind() signed.Kind  { return signed.ProviderEnrolment }
func (Disk) kind() signed.Kind       { return signed.ProviderDisk }
func (Attachment) kind() signed.Kind { return signed.ProviderAttachment }
func (Fence) kind() signed.Kind      { return signed.ProviderFence }
func (Cutover) kind() signed.Kind    { return signed.ProviderCutover }
func (h Header) header() Header      { return h }

var (
	id        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,255}$`)
	operation = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	hash      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func digest(s string) bool {
	return hash.MatchString(s) && s != strings.Repeat("0", 64)
}

func instant(t time.Time) bool {
	return t.Location() == time.UTC && t.UnixNano() > 0 && time.Unix(0, t.UnixNano()).Equal(t)
}

func (h Header) valid() bool {
	return h.Version == Version && id.MatchString(h.Operator) && operation.MatchString(h.OperationID) && digest(h.DocumentSHA256)
}

func (o Observation) valid() bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(o.Nonce)
	return err == nil && len(o.Nonce) == 43 && len(raw) == 32 && instant(o.ObservedAt)
}

// Check compares a live observation with the reader's fresh challenge and clock.
func (o Observation) Check(nonce string, now time.Time) error {
	if !o.valid() || o.Nonce != nonce || o.ObservedAt.Before(now.Add(-signed.ClockTolerance)) || o.ObservedAt.After(now.Add(signed.ClockTolerance)) {
		return errors.New("provider: expected a current observation for this challenge")
	}
	return nil
}

func (h Host) valid() bool {
	image, ok := strings.CutPrefix(h.WorkerImageDigest, "sha256:")
	return ok && digest(image) && digest(h.EnrolmentDigest) && fleet.ValidWorkerID(h.WorkerID) &&
		id.MatchString(h.Provider) && id.MatchString(h.Account) && id.MatchString(h.SiteID) &&
		id.MatchString(h.CellID) && id.MatchString(h.InstanceID) && id.MatchString(h.LaunchID) && id.MatchString(h.BootID)
}

func (w Writer) valid() bool {
	return id.MatchString(w.TeamID) && w.Host.valid() && id.MatchString(w.VolumeID) && w.WriterEpoch > 0
}

func (e Enrolment) valid() bool { return e.Observation.valid() && e.Host.valid() }

func (d Disk) valid() bool {
	return id.MatchString(d.TeamID) && id.MatchString(d.Provider) && id.MatchString(d.Account) &&
		id.MatchString(d.SiteID) && id.MatchString(d.CellID) && id.MatchString(d.CreationID) &&
		id.MatchString(d.VolumeID) && d.Encrypted && d.Retained && d.SingleAttach
}

func (a Attachment) valid() bool {
	return a.Observation.valid() && a.Writer.valid() && digest(a.DiskDigest) && id.MatchString(a.DeviceIdentity) && a.Exclusive
}

func (f Fence) valid() bool {
	return f.Observation.valid() && f.Source.valid() && instant(f.OffSince) && !f.OffSince.After(f.ObservedAt) &&
		f.PowerOff && f.RestartPrevented && id.MatchString(f.FenceRef) && f.Detached
}

// CheckAutomatic requires the full interval on both clocks. A separate
// operator decision never changes the evidence required of the observer.
func (f Fence) CheckAutomatic(nonce string, now time.Time) error {
	if err := f.Check(nonce, now); err != nil {
		return err
	}
	if !f.valid() || f.ObservedAt.Sub(f.OffSince) < 15*time.Minute || now.Sub(f.OffSince) < 15*time.Minute {
		return errors.New("provider: automatic transfer requires 900 seconds continuously off")
	}
	return nil
}

// Follows reports whether b is a later writer on a different machine
// for the same team's retained disk within the same site.
func (b Writer) Follows(a Writer) bool {
	return a.valid() && b.valid() && a.TeamID == b.TeamID &&
		a.VolumeID == b.VolumeID && a.WriterEpoch < b.WriterEpoch &&
		a.Host.Provider == b.Host.Provider && a.Host.Account == b.Host.Account &&
		a.Host.SiteID == b.Host.SiteID && a.Host.CellID == b.Host.CellID &&
		a.Host.InstanceID != b.Host.InstanceID && a.Host.WorkerID != b.Host.WorkerID
}

func (c Cutover) valid() bool {
	return c.Destination.Follows(c.Prior) && c.TeamID == c.Prior.TeamID &&
		digest(c.FenceDigest) && digest(c.AttachmentDigest) && digest(c.RecoveryManifestDigest) &&
		digest(c.UsageMappingSHA256) && instant(c.CommittedAt)
}

// Digest identifies the exact envelope, including its signature.
func Digest(doc string) string {
	sum := sha256.Sum256([]byte(doc))
	return hex.EncodeToString(sum[:])
}

func Sign[T Document](key ed25519.PrivateKey, value T) (string, error) {
	if !value.header().valid() || !value.valid() {
		return "", errors.New("provider: incomplete or inconsistent evidence")
	}
	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return signed.Seal(key, value.kind(), b)
}

// Open checks the expected kind, issuer key, operation and document shape.
// The caller pins the key for that role, compares the subject with trusted
// state and checks each live Observation against its own fresh challenge.
func Open[T Document](doc string, key ed25519.PublicKey, want Header) (T, error) {
	var value, zero T
	b, err := signed.Open(doc, value.kind(), key)
	if err != nil {
		return zero, err
	}
	if err := signed.Decode(b, &value); err != nil {
		return zero, err
	}
	if !want.valid() || value.header() != want || !value.valid() {
		return zero, errors.New("provider: unexpected operation or evidence")
	}
	return value, nil
}

// OpenCutover compares both writers with the authorized transition. Callers
// still check that the destination is current before using restored state.
func OpenCutover(doc string, key ed25519.PublicKey, want Header, prior, destination Writer) (Cutover, error) {
	c, err := Open[Cutover](doc, key, want)
	if err != nil {
		return Cutover{}, err
	}
	if c.Prior != prior || c.Destination != destination {
		return Cutover{}, errors.New("provider: unexpected writer transition")
	}
	return c, nil
}
