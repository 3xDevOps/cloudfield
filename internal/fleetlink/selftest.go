package fleetlink

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

// MaxJoinRTT is the furthest, as a round trip, a worker may be from the
// machines it serves. A fleet's settings may lower it.
const MaxJoinRTT = fleet.MaxRoundTripMicros * time.Microsecond

// A round trip is the median of rttSamples TCP connects to one target, each
// given rttDialTimeout. At most maxTargets targets are measured, within
// rttBudget in all.
const (
	rttSamples     = 60
	rttDialTimeout = time.Second
	rttBudget      = 30 * time.Second
	maxTargets     = 8
)

// Failure is one reason a worker is not ready: Code is what a report
// carries, Detail what this machine read.
type Failure struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// Machine is what a self-test reads of the machine it runs on. Tests
// replace its parts.
type Machine struct {
	DataDir string
	Host    hostprobe.Host
	// KVM is nil when this machine can run session VMs.
	KVM func() error
	// Clock is nil when the kernel says the clock is synchronized.
	Clock func() error
	// Build is the SHA-256 of the running binary, in hex.
	Build func() (string, error)
	// Dial times one connection to a target.
	Dial func(ctx context.Context, target string) (time.Duration, error)
}

// BinarySHA256 is the SHA-256, in hex, of the binary this process was
// started from. It reads the process's own image and not the path the
// binary was at, which an update gives to another build.
func BinarySHA256() (string, error) {
	f, err := os.Open("/proc/self/exe")
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read only
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// DialTCP times opening one TCP connection to target, which takes one
// round trip.
func DialTCP(ctx context.Context, target string) (time.Duration, error) {
	var d net.Dialer
	start := time.Now()
	conn, err := d.DialContext(ctx, "tcp", target)
	took := time.Since(start)
	if err != nil {
		return 0, err
	}
	return took, conn.Close()
}

// Probe reads the host's settings against the profile and the microcode
// minimums of s. A profile this build does not know holds the machine to
// every check.
func (m Machine) Probe(s fleet.Settings) []hostprobe.Finding {
	return m.Host.Probe(hostprobe.Policy{Profile: hostprobe.Profile(s.Profile), DataDir: VMStore(m.DataDir), MinMicrocode: s.MinMicrocode})
}

// VMStore is the directory whose filesystem holds the session VMs of the
// machine with data directory dataDir: dataDir/vm, which may be a
// filesystem of its own, or dataDir on a machine that has not made it yet.
func VMStore(dataDir string) string {
	store := filepath.Join(dataDir, "vm")
	if _, err := os.Stat(store); errors.Is(err, fs.ErrNotExist) {
		return dataDir
	}
	return store
}

// Local checks everything a worker can check without the network: the
// host's settings, KVM, the clock and the binary. It returns the binary's
// digest and every failure, in a fixed order.
func (m Machine) Local(s fleet.Settings) (build string, failures []Failure) {
	var refused *hostprobe.Refused
	if errors.As(hostprobe.Refusal(m.Probe(s)), &refused) {
		for _, f := range refused.Failed {
			failures = append(failures, Failure{Code: string(f.Check), Detail: f.Detail})
		}
	}
	if err := m.KVM(); err != nil {
		failures = append(failures, Failure{Code: fleet.ReasonKVM, Detail: err.Error()})
	}
	if err := m.Clock(); err != nil {
		failures = append(failures, Failure{Code: fleet.ReasonClock, Detail: err.Error()})
	}
	build, failure := m.build(s)
	if failure != nil {
		failures = append(failures, *failure)
	}
	return build, failures
}

// build reads the digest of the running binary and holds it to the build
// s names.
func (m Machine) build(s fleet.Settings) (string, *Failure) {
	build, err := m.Build()
	switch {
	case err != nil:
		return build, &Failure{Code: fleet.ReasonBuild, Detail: fmt.Sprintf("cannot read this machine's binary: %v", err)}
	case s.BuildSHA256 == "":
		return build, &Failure{Code: fleet.ReasonBuild, Detail: "the fleet service named no build for this machine to run"}
	case !strings.EqualFold(build, s.BuildSHA256):
		return build, &Failure{Code: fleet.ReasonBuild, Detail: fmt.Sprintf("this machine runs the binary with SHA-256 %s and must run %s", build, s.BuildSHA256)}
	}
	return build, nil
}

// limit is the round-trip limit s sets: MaxJoinRTT unless it names a lower
// one, whatever the profile. RoundTrip holds ProfileOwn to none.
func limit(s fleet.Settings) time.Duration {
	if d := time.Duration(s.MaxRTTMicros) * time.Microsecond; d > 0 && d < MaxJoinRTT {
		return d
	}
	return MaxJoinRTT
}

// millis writes d to the microsecond, so that a round trip just over the
// limit does not read the same as the limit.
func millis(d time.Duration) string {
	return strconv.FormatFloat(float64(d.Microseconds())/1000, 'f', -1, 64) + " ms"
}

// RoundTrip measures the round trip to every target of s and returns the
// worst median, with a failure when it is over the limit, when a target
// did not answer every sample or when there is no target to measure. A
// machine under ProfileOwn may be anywhere and need name no target: it has
// no limit.
func (m Machine) RoundTrip(ctx context.Context, s fleet.Settings) (time.Duration, *Failure) {
	own := s.Profile == string(hostprobe.ProfileOwn)
	if own && len(s.Targets) == 0 {
		return 0, nil
	}
	if len(s.Targets) == 0 {
		return 0, &Failure{Code: fleet.ReasonControllerUnreachable, Detail: "the fleet service named no machine to measure the round trip to"}
	}
	if len(s.Targets) > maxTargets {
		return 0, &Failure{Code: fleet.ReasonControllerUnreachable, Detail: fmt.Sprintf("the fleet service named %d machines to measure and the limit is %d", len(s.Targets), maxTargets)}
	}
	ctx, cancel := context.WithTimeout(ctx, rttBudget)
	defer cancel()
	var worst time.Duration
	worstTarget := ""
	for _, target := range s.Targets {
		samples := make([]time.Duration, 0, rttSamples)
		for range rttSamples {
			dialCtx, done := context.WithTimeout(ctx, rttDialTimeout)
			took, err := m.Dial(dialCtx, target)
			done()
			if err != nil {
				return 0, &Failure{Code: fleet.ReasonControllerUnreachable, Detail: fmt.Sprintf("no round trip to %s could be measured: %v", target, err)}
			}
			samples = append(samples, took)
		}
		slices.Sort(samples)
		// Up to the next microsecond, the unit of a report and of the
		// limit: a round trip over the limit by less never reads as the
		// limit.
		if median := (samples[len(samples)/2] + time.Microsecond - 1).Truncate(time.Microsecond); median > worst {
			worst, worstTarget = median, target
		}
	}
	if limit := limit(s); !own && worst > limit {
		return worst, &Failure{Code: fleet.ReasonControllerRTT, Detail: fmt.Sprintf("the round trip to %s is %s, over the limit of %s", worstTarget, millis(worst), millis(limit))}
	}
	return worst, nil
}
