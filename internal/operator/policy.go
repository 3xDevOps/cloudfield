// Package operator holds the controller's current limits and compute policy.
package operator

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	limitsv1 "github.com/3xDevOps/cloudfield/wire/limits/v1"
)

type Limits = limitsv1.Limits

type SubscriptionLogins struct {
	Claude string `json:"claude,omitempty"`
	Codex  string `json:"codex,omitempty"`
}

type Seconds struct {
	Value uint64
	Set   bool
}

func (s *Seconds) UnmarshalJSON(b []byte) error {
	if err := json.Unmarshal(b, &s.Value); err != nil {
		return err
	}
	if s.Value > math.MaxInt64/uint64(time.Second) {
		return errors.New("duration exceeds supported range")
	}
	s.Set = true
	return nil
}

func (s Seconds) MarshalJSON() ([]byte, error) { return json.Marshal(s.Value) }

type Settings struct {
	VMUnloadSeconds       Seconds            `json:"vm_unload_seconds,omitzero"`
	Spares                int                `json:"spares,omitempty"`
	WaitSeconds           int                `json:"wait_seconds,omitempty"`
	WaitingPerMember      int                `json:"waiting_per_member,omitempty"`
	SessionSliceWeight    int                `json:"session_slice_weight,omitempty"`
	HostReserveMillicores int                `json:"host_reserve_millicores,omitempty"`
	CPUFloorMillicores    int                `json:"cpu_floor_millicores,omitempty"`
	SubscriptionLogins    SubscriptionLogins `json:"subscription_logins"`
	BootVCPUs             int                `json:"boot_vcpus,omitempty"`
	BootMemoryBytes       int64              `json:"boot_memory_bytes,omitempty"`
	AccountSharing        string             `json:"account_sharing,omitempty"`
	AddedLogins           string             `json:"added_logins,omitempty"`
	UsageReads            string             `json:"usage_reads,omitempty"`
}

type Snapshot struct {
	Seq        uint64   `json:"seq"`
	Digest     string   `json:"digest"`
	TeamID     string   `json:"team_id"`
	Managed    bool     `json:"operator-owns"`
	Compute    string   `json:"compute"`
	ReasonCode string   `json:"reason_code,omitempty"`
	Settings   Settings `json:"settings"`
	limits     Limits
}

type Policy struct {
	Verified     func() (Limits, bool)
	VerifiedHold func() (paused, unsupported bool)
	signed       *SignedLimits
	reloadSigned func() error
	current      atomic.Pointer[Snapshot]
	path, cache  string
	workerCPUs   int
	unloadAfter  time.Duration
}

// UseWorkers holds the operator's file to what a controller-only server can
// run with: cpus, the CPUs each worker is verified to have, in place of this
// machine's, and a time above zero before a sleeping VM is unloaded, where
// unloadAfter is the server's own. Call it before RestoreForWorkers and the
// first Reload.
func (p *Policy) UseWorkers(cpus int, unloadAfter time.Duration) error {
	if cpus < 1 {
		return fmt.Errorf("the verified CPU count of each worker must be positive, not %d", cpus)
	}
	if p != nil {
		p.workerCPUs, p.unloadAfter = cpus, unloadAfter
	}
	return nil
}

// RestoreForWorkers refuses restored settings that UseWorkers rules out,
// unless the operator's file now holds a newer version that Reload would
// accept, which it then puts into force the same way.
func (p *Policy) RestoreForWorkers(audit func(string, string) error) error {
	if p == nil {
		return nil
	}
	misfit := p.checkHost(p.Current())
	if misfit == nil {
		return nil
	}
	misfit = fmt.Errorf("operator settings: %w", misfit)
	if p.path == "" {
		return misfit
	}
	if err := p.reloadFile(audit); err != nil {
		return fmt.Errorf("%w; the operator file does not replace them: %w", misfit, err)
	}
	// An operator file identical to the saved one reloads without an error.
	if p.checkHost(p.Current()) != nil {
		return misfit
	}
	return nil
}

func (p *Policy) checkHost(v Snapshot) error {
	cpus, owner := runtime.NumCPU(), "machine"
	if p.workerCPUs > 0 {
		cpus, owner = p.workerCPUs, "worker"
		unload := p.unloadAfter
		if seconds := v.Settings.VMUnloadSeconds; seconds.Set {
			unload = time.Duration(seconds.Value) * time.Second
		}
		if unload <= 0 {
			return errors.New("a controller-only server needs vm-unload-after, or the vm_unload_seconds that overrides it, above 0")
		}
	}
	if v.limits.VCPUs > cpus {
		return fmt.Errorf("vcpus exceeds %s CPUs", owner)
	}
	if v.Settings.BootVCPUs > cpus {
		return fmt.Errorf("boot_vcpus exceeds %s CPUs", owner)
	}
	return nil
}

func (p *Policy) Current() Snapshot {
	if p != nil {
		if v := p.current.Load(); v != nil {
			return *v
		}
	}
	return Snapshot{}
}

func ceiling[T int | int64](local, limit T) T {
	if local == 0 || limit > 0 && limit < local {
		return limit
	}
	return local
}

func (p *Policy) Lookup(local Limits) Limits {
	return p.lookup(p.Current(), local)
}

func (p *Policy) lookup(v Snapshot, local Limits) Limits {
	l := v.limits
	if p != nil && p.Verified != nil {
		if verified, ok := p.Verified(); ok {
			l = verified
		}
	}
	return Limits{
		AwakeSessions: ceiling(local.AwakeSessions, l.AwakeSessions),
		VCPUs:         ceiling(local.VCPUs, l.VCPUs),
		MemoryBytes:   ceiling(local.MemoryBytes, l.MemoryBytes),
		DiskBytes:     ceiling(local.DiskBytes, l.DiskBytes),
	}
}

type Status struct {
	Snapshot
	Limits      Limits `json:"limits"`
	SignedSeq   uint64 `json:"signed_seq,omitempty"`
	Stale       bool   `json:"stale,omitempty"`
	Unsupported bool   `json:"unsupported,omitempty"`
}

func (p *Policy) Status() Status {
	v := p.Current()
	if p != nil && p.signed != nil {
		p.signed.mu.RLock()
		doc := p.signed.current
		p.signed.mu.RUnlock()
		if doc.Seq != 0 {
			v.TeamID = doc.TeamID
			if doc.Hold != nil && doc.MinReader <= limitsv1.Version {
				v.Compute, v.ReasonCode = "paused", doc.Hold.ReasonCode
			}
			return Status{Snapshot: v, Limits: doc.Limits, SignedSeq: doc.Seq, Stale: doc.Stale(time.Now()), Unsupported: doc.MinReader > limitsv1.Version}
		}
	}
	return Status{Snapshot: v, Limits: p.lookup(v, Limits{})}
}

func (p *Policy) Boot() (int, int64) {
	s := p.Current().Settings
	return s.BootVCPUs, s.BootMemoryBytes
}

// ClampRun caps an explicit request or a resolved boot size. An omitted
// field must still inherit the local default when it is smaller.
func (p *Policy) ClampRun(l domain.RunLimits) domain.RunLimits {
	return p.SessionBoot(false).Clamp(l)
}

func (p *Policy) holds() (bool, bool) {
	var paused, unsupported bool
	if p != nil && p.VerifiedHold != nil {
		paused, unsupported = p.VerifiedHold()
	}
	return paused || p.Current().Compute == "paused", unsupported
}

func (p *Policy) Paused() bool {
	paused, _ := p.holds()
	return paused
}

func (p *Policy) CheckStart() error {
	paused, unsupported := p.holds()
	if paused {
		return errors.New("compute paused by your operator")
	}
	if unsupported {
		return errors.New("operator limits require a newer server")
	}
	return nil
}

var teamID = regexp.MustCompile(`^t[a-z2-7]{12}$`)
var reason = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// Read exact keys once. encoding/json alone accepts case variants and
// repeated keys, and silently treats null as a missing number.
type object map[string]any

func (o object) UnmarshalJSON(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return errors.New("expected object")
	}
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		k := tok.(string)
		dst, ok := o[k]
		if !ok {
			return fmt.Errorf("unknown or repeated key %q", k)
		}
		delete(o, k)
		var raw json.RawMessage
		if err = d.Decode(&raw); err != nil {
			return err
		}
		if bytes.Equal(raw, []byte("null")) {
			return fmt.Errorf("null %s", k)
		}
		if sub, ok := dst.(object); ok {
			dst = &sub
		}
		if err = json.Unmarshal(raw, dst); err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
		switch v := dst.(type) {
		case *string:
			if *v == "" {
				return fmt.Errorf("%s must not be empty", k)
			}
		case *int:
			if *v <= 0 {
				return fmt.Errorf("%s must be positive", k)
			}
		case *int64:
			if *v <= 0 {
				return fmt.Errorf("%s must be positive", k)
			}
		}
	}
	return nil
}

func parse(data []byte) (Snapshot, error) {
	var v Snapshot
	l, s := &v.limits, &v.Settings
	fields := object{
		"seq":           &v.Seq,
		"team_id":       &v.TeamID,
		"operator-owns": &v.Managed,
		"compute":       &v.Compute,
		"reason_code":   &v.ReasonCode,
		"limits":        object{"awake_sessions": &l.AwakeSessions, "vcpus": &l.VCPUs, "memory_bytes": &l.MemoryBytes, "disk_bytes": &l.DiskBytes},
		"settings": object{
			"vm_unload_seconds":       &s.VMUnloadSeconds,
			"spares":                  &s.Spares,
			"wait_seconds":            &s.WaitSeconds,
			"waiting_per_member":      &s.WaitingPerMember,
			"session_slice_weight":    &s.SessionSliceWeight,
			"host_reserve_millicores": &s.HostReserveMillicores,
			"cpu_floor_millicores":    &s.CPUFloorMillicores,
			"subscription_logins":     object{"claude": &s.SubscriptionLogins.Claude, "codex": &s.SubscriptionLogins.Codex},
			"boot_vcpus":              &s.BootVCPUs,
			"boot_memory_bytes":       &s.BootMemoryBytes,
			"account_sharing":         &s.AccountSharing,
			"added_logins":            &s.AddedLogins,
			"usage_reads":             &s.UsageReads,
		},
	}
	if !utf8.Valid(data) {
		return v, errors.New("invalid UTF-8")
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return v, err
	}
	if v.Seq == 0 || !teamID.MatchString(v.TeamID) || fields["operator-owns"] != nil || fields["limits"] != nil {
		return v, errors.New("expected positive seq, team_id, operator-owns and limits")
	}
	if v.Compute != "active" && v.Compute != "paused" || (v.Compute == "paused" || v.ReasonCode != "") && !reason.MatchString(v.ReasonCode) {
		return v, errors.New("invalid compute or reason_code")
	}
	if int64(s.WaitSeconds) > math.MaxInt64/int64(time.Second) {
		return v, errors.New("duration exceeds supported range")
	}
	if s.SessionSliceWeight > 10000 {
		return v, errors.New("session_slice_weight exceeds 10000")
	}
	if s.BootMemoryBytes != 0 && s.BootMemoryBytes < 256<<20 {
		return v, errors.New("boot_memory_bytes below 256 MiB")
	}
	if s.SubscriptionLogins.Claude != "" && s.SubscriptionLogins.Claude != "off" ||
		s.SubscriptionLogins.Codex != "" && s.SubscriptionLogins.Codex != "off" ||
		s.AccountSharing != "" && s.AccountSharing != "keys_only" ||
		s.AddedLogins != "" && s.AddedLogins != "keys_only" ||
		s.UsageReads != "" && s.UsageReads != "off" {
		return v, errors.New("invalid login setting")
	}
	v.Digest = fmt.Sprintf("%x", sha256.Sum256(data))
	return v, nil
}

const maxFile = 64 << 10

// Open restores the accepted file even when its source disappeared.
func Open(path, dataDir string) (*Policy, error) {
	if path == "" {
		return nil, nil
	}
	p := &Policy{path: path, cache: filepath.Join(dataDir, "operator.last.json")}
	data, err := os.ReadFile(p.cache)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	v, err := parse(data)
	if err != nil {
		return nil, fmt.Errorf("read saved operator file: %w", err)
	}
	p.current.Store(&v)
	return p, nil
}

// Reload has a single writer. Readers see the new generation only
// after both the audit entries and the recovery copy are durable.
func (p *Policy) Reload(audit func(string, string) error) error {
	var signedErr error
	if p.reloadSigned != nil {
		signedErr = p.reloadSigned()
	}
	if p.path == "" {
		return signedErr
	}
	return errors.Join(signedErr, p.reloadFile(audit))
}

func (p *Policy) reloadFile(audit func(string, string) error) error {
	f, err := os.OpenFile(p.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return errors.New("expected a regular file owned by root, writable only by root")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return err
	}
	if len(data) > maxFile {
		return errors.New("file exceeds 64 KiB")
	}
	return p.apply(data, audit)
}

func (p *Policy) apply(data []byte, audit func(string, string) error) error {
	old := p.Current()
	v, err := parse(data)
	if err != nil {
		return err
	}
	if v.Digest == old.Digest {
		return nil
	}
	if old.Seq > 0 && v.TeamID != old.TeamID || p.signed != nil && v.TeamID != p.signed.team {
		return errors.New("team_id changed")
	}
	if v.Seq <= old.Seq {
		return fmt.Errorf("seq must exceed %d", old.Seq)
	}
	if err = p.checkHost(v); err != nil {
		return err
	}
	for _, change := range []struct {
		name          string
		before, after any
	}{
		{"awake_sessions", old.limits.AwakeSessions, v.limits.AwakeSessions},
		{"vcpus", old.limits.VCPUs, v.limits.VCPUs},
		{"memory_bytes", old.limits.MemoryBytes, v.limits.MemoryBytes},
		{"disk_bytes", old.limits.DiskBytes, v.limits.DiskBytes},
		{"compute", old.Compute, v.Compute},
		{"subscription_logins", old.Settings.SubscriptionLogins, v.Settings.SubscriptionLogins},
		{"cpu_floor_millicores", old.Settings.CPUFloorMillicores, v.Settings.CPUFloorMillicores},
		{"host_reserve_millicores", old.Settings.HostReserveMillicores, v.Settings.HostReserveMillicores},
		{"session_slice_weight", old.Settings.SessionSliceWeight, v.Settings.SessionSliceWeight},
		{"waiting_per_member", old.Settings.WaitingPerMember, v.Settings.WaitingPerMember},
		{"wait_seconds", old.Settings.WaitSeconds, v.Settings.WaitSeconds},
		{"spares", old.Settings.Spares, v.Settings.Spares},
		{"vm_unload_seconds", old.Settings.VMUnloadSeconds, v.Settings.VMUnloadSeconds},
		{"operator-owns", old.Managed, v.Managed},
		{"boot_vcpus", old.Settings.BootVCPUs, v.Settings.BootVCPUs},
		{"boot_memory_bytes", old.Settings.BootMemoryBytes, v.Settings.BootMemoryBytes},
		{"account_sharing", old.Settings.AccountSharing, v.Settings.AccountSharing},
		{"added_logins", old.Settings.AddedLogins, v.Settings.AddedLogins},
		{"usage_reads", old.Settings.UsageReads, v.Settings.UsageReads},
	} {
		if change.before == change.after {
			continue
		}
		target := ""
		switch change.name {
		case "awake_sessions", "vcpus", "memory_bytes", "disk_bytes",
			"compute":
			target = fmt.Sprintf("%v -> %v", change.before, change.after)
		}
		if err := audit(change.name, target); err != nil {
			return err
		}
	}
	if err := selfupdate.WriteFileAtomic(p.cache, data); err != nil {
		return err
	}
	p.current.Store(&v)
	return nil
}

func (s Settings) KeysOnly(agent string, added, shared bool) bool {
	return shared && s.AccountSharing == "keys_only" || added && s.AddedLogins == "keys_only" ||
		agent == "claude" && s.SubscriptionLogins.Claude == "off" || agent == "codex" && s.SubscriptionLogins.Codex == "off"
}
