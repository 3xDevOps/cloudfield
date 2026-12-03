// Package spike is the throwaway prototype of the several-machines spike
// (docs/plans/2026-11-27-multi-machine.md, "The spike, before any phase 1
// code"). It is never merged: see README.md beside this file.
package spike

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
)

// linkUser is the SSH user a host signs in as.
const linkUser = "cf-host"

// Channel and request names on the link.
const (
	chanCall   = "call"   // primary to host: one numbered call, answered on the channel
	chanStream = "stream" // primary to host: bytes to one VM's vsock device
	chanHome   = "home"   // host to primary: one connection of a VM's home client
	reqBeat    = "hb"     // host to primary: heartbeat
	reqPing    = "ping"   // primary to host: round trip, timed by the primary
)

// Call is one numbered call to a host.
type Call struct {
	OpID string        `json:"op_id"`
	VM   string        `json:"vm"`
	Gen  int64         `json:"gen"`
	Seq  int64         `json:"seq"`
	Op   string        `json:"op"`
	Spec *runtime.Spec `json:"spec,omitempty"`
	// RemoteHome on create: the VM's home is served by the primary.
	RemoteHome bool `json:"remote_home,omitempty"`
	// Test hooks: KillAfterMS has the agent SIGKILL itself that long after
	// it wrote the call down; Watch samples the VM's record during the call.
	KillAfterMS float64 `json:"kill_after_ms,omitempty"`
	Watch       bool    `json:"watch,omitempty"`
}

// VMInfo is one VM as the host presents it on a list call.
type VMInfo struct {
	Key      string         `json:"key"`
	Gen      int64          `json:"gen"`
	Seq      int64          `json:"seq"`
	Snapshot bool           `json:"snapshot"`
	State    *vm.SpikeState `json:"state,omitempty"`
}

// Result statuses.
const (
	StatusDone        = "done"
	StatusFailed      = "failed"
	StatusRefused     = "refused"
	StatusInterrupted = "interrupted" // the host agent died with the call written down and no result
)

type Step struct {
	Name string  `json:"name"`
	MS   float64 `json:"ms"`
}

type Result struct {
	OpID   string         `json:"op_id"`
	Status string         `json:"status"`
	Err    string         `json:"err,omitempty"`
	Repeat bool           `json:"repeat,omitempty"`
	HostMS float64        `json:"host_ms"`
	Steps  []Step         `json:"steps,omitempty"`
	State  *vm.SpikeState `json:"state,omitempty"`
	// Snapshot: the VM's saved memory is on disk.
	Snapshot    bool     `json:"snapshot"`
	Watch       []string `json:"watch,omitempty"`
	VMs         []VMInfo `json:"vms,omitempty"`
	GroupFrozen bool     `json:"group_frozen,omitempty"`
	Fenced      bool     `json:"fenced,omitempty"`
	Note        string   `json:"note,omitempty"`
}

type streamRequest struct {
	VM string `json:"vm"`
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// loadOrMakeKey reads the ed25519 key at path, making it and path.pub first
// when it does not exist. The private key never leaves the machine.
func loadOrMakeKey(path string) (ssh.Signer, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		_, priv, genErr := ed25519.GenerateKey(rand.Reader)
		if genErr != nil {
			return nil, genErr
		}
		block, marshalErr := ssh.MarshalPrivateKey(priv, "spike")
		if marshalErr != nil {
			return nil, marshalErr
		}
		data = pem.EncodeToMemory(block)
		if err = os.WriteFile(path, data, 0o600); err != nil {
			return nil, err
		}
		signer, parseErr := ssh.ParsePrivateKey(data)
		if parseErr != nil {
			return nil, parseErr
		}
		return signer, os.WriteFile(path+".pub", ssh.MarshalAuthorizedKey(signer.PublicKey()), 0o644)
	}
	if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(data)
}

func readPublicKey(path string) (ssh.PublicKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return key, nil
}

// pipe copies both ways and closes both ends when either way ends.
func pipe(a, b io.ReadWriteCloser) {
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(a, b); done <- struct{}{} }()
	go func() { _, _ = io.Copy(b, a); done <- struct{}{} }()
	<-done
	_ = a.Close()
	_ = b.Close()
	<-done
}

const stepsMsg = "spike-steps"

// stepCapture keeps the lines runtime.LogSteps writes (the launch step log
// of #1158) so a call can return its steps.
type stepCapture struct {
	slog.Handler
	mu  sync.Mutex
	got map[string][]Step
}

func installStepCapture() *stepCapture {
	h := &stepCapture{Handler: slog.NewTextHandler(os.Stderr, nil), got: map[string][]Step{}}
	slog.SetDefault(slog.New(h))
	return h
}

func (h *stepCapture) Handle(ctx context.Context, r slog.Record) error {
	if r.Message != stepsMsg {
		return h.Handler.Handle(ctx, r)
	}
	var op string
	var steps []Step
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "op" {
			op = a.Value.String()
		} else if name, ok := strings.CutSuffix(a.Key, "_ms"); ok {
			steps = append(steps, Step{Name: name, MS: a.Value.Float64()})
		}
		return true
	})
	h.mu.Lock()
	h.got[op] = steps
	h.mu.Unlock()
	return nil
}

// take logs ctx's steps under op and returns them; "total" comes first.
func (h *stepCapture) take(ctx context.Context, op string) []Step {
	runtime.LogSteps(ctx, stepsMsg, "op", op)
	h.mu.Lock()
	defer h.mu.Unlock()
	steps := h.got[op]
	delete(h.got, op)
	return steps
}

// engineOp runs one engine operation under a step log.
func engineOp(eng *vm.Spike, capture *stepCapture, c Call) (steps []Step, err error) {
	ctx := runtime.WithSteps(context.Background())
	switch c.Op {
	case "create":
		if c.Spec == nil {
			return nil, fmt.Errorf("create needs a spec")
		}
		err = eng.Create(ctx, c.VM, *c.Spec)
	case "boot":
		err = eng.Start(ctx, c.VM)
	case "save":
		err = eng.Save(ctx, c.VM)
	case "restore":
		err = eng.Restore(ctx, c.VM)
	case "stop":
		err = eng.Stop(ctx, c.VM, 0)
	case "destroy":
		err = eng.Destroy(ctx, c.VM)
	case "state":
	default:
		return nil, fmt.Errorf("unknown operation %q", c.Op)
	}
	return capture.take(ctx, c.OpID), err
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[min(len(sorted)-1, int(p*float64(len(sorted))))]
}

type Dist struct {
	N    int     `json:"n"`
	P50  float64 `json:"p50_ms"`
	P90  float64 `json:"p90_ms"`
	P99  float64 `json:"p99_ms"`
	Max  float64 `json:"max_ms"`
	Mean float64 `json:"mean_ms"`
}

func dist(ms []float64) Dist {
	s := slices.Clone(ms)
	slices.Sort(s)
	var sum float64
	for _, v := range s {
		sum += v
	}
	d := Dist{N: len(s), P50: percentile(s, 0.5), P90: percentile(s, 0.9), P99: percentile(s, 0.99)}
	if len(s) > 0 {
		d.Max, d.Mean = s[len(s)-1], sum/float64(len(s))
	}
	return d
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
