package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
)

var _ scheduler.WorkerAssistants = (*workerSessions)(nil)

func (s *workerSessions) WorkerAssistantsEnabled() bool {
	return !s.joined && s.sandboxImage != ""
}

// A managed exec can outlive the controller. Keep its worker identity on
// restart so recovery never mistakes an unreachable VM for a local absence.
func (h workerHosts) Runs(ctx context.Context) ([]vm.HostRun, error) {
	runs, err := h.Hosts.Runs(ctx)
	if err != nil || !h.s.WorkerAssistantsEnabled() {
		return runs, err
	}
	h.s.routes.mu.Lock()
	defer h.s.routes.mu.Unlock()
	for name, route := range h.s.routes.routes {
		if kind, _ := vmkind.WorkerSandbox(name); kind == vmkind.Assistant && route.Generation == 1 && route.Held == nil {
			runs = append(runs, vm.HostRun{Run: name, Host: domain.HostID(route.Worker), Generation: route.Generation})
		}
	}
	return runs, nil
}

// The scheduler serializes starts and removals for this member. A start
// that lost its reply is still the only VM that may hold the home.
func (s *workerSessions) assistantRecord(member domain.MemberID) string {
	sum := sha256.Sum256([]byte(member))
	return filepath.Join(filepath.Dir(s.routes.dir), "assistants", hex.EncodeToString(sum[:])+".json")
}

func (s *workerSessions) assistantRoute(r workerplacement.Reservation) error {
	q := r.Request
	kind, _ := vmkind.WorkerSandbox(q.Session)
	if !s.WorkerAssistantsEnabled() || kind != vmkind.Assistant || q.Kind != string(kind) || q.Generation != 1 ||
		q.Team != s.placing.Team || q.Controller != s.placing.Controller || q.Epoch != s.placing.Epoch ||
		!r.Held || r.HoldID == "" || q.CreateID == "" || !q.EndBy.After(time.Now()) {
		return workerplacement.ErrReserved
	}
	_, err := s.assignedOrder(r)
	return err
}

func (s *workerSessions) assistantMember(ctx context.Context, member domain.MemberID) error {
	m, err := s.db.GetMember(ctx, member)
	if err != nil {
		return err
	}
	if m.ID != member || m.Pending {
		return permissions.ErrNoAccess
	}
	return permissions.Check(permissions.Launch, permissions.ActorOf(m), permissions.Target{})
}

func assistantAnswer(op string, reply *hostpb.CallReply, err error) error {
	if err != nil {
		return err
	}
	if reply.GetStatus() != hostcall.StatusDone {
		return fmt.Errorf("server: Assistant %s was %s: %s", op, reply.GetStatus(), reply.GetError())
	}
	return nil
}

func (s *workerSessions) StartWorkerAssistant(ctx context.Context, member domain.MemberID, spec runtime.Spec) (runtime.ID, error) {
	if !s.WorkerAssistantsEnabled() || member == "" || spec.Image != s.sandboxImage ||
		spec.CreationKey != "assistant:"+string(member) || spec.Name != "assistant-"+string(member) {
		return "", errors.New("server: invalid worker Assistant launch")
	}
	hs, files, ports, err := vm.AssistantSpec(spec)
	if err != nil {
		return "", err
	}
	return s.launchWorkerAssistant(ctx, member, hs, files, ports)
}

func (s *workerSessions) launchWorkerAssistant(ctx context.Context, member domain.MemberID, hs *hostpb.HostSpec, files *home.Config, ports map[uint32]string) (_ runtime.ID, resultErr error) {
	routes := s.signInRoutes.Load()
	if routes == nil {
		return "", errors.New("server: no worker Assistant route")
	}
	if err := s.assistantMember(ctx, member); err != nil {
		return "", err
	}
	record := s.assistantRecord(member)
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		return "", errors.Join(errors.New("server: previous worker Assistant has not been removed"), err)
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	name := "assistant-" + hex.EncodeToString(id[:])
	want := workerplacement.Want{Session: name, Generation: 1, Class: s.class, Kind: vmkind.Assistant, EndBy: time.Now().Add(s.lifetime)}
	held, err := s.placer.Select(ctx, want, hs)
	if err != nil {
		return "", err
	}
	if err = s.assistantRoute(held); err != nil {
		return "", err
	}
	raw, err := json.Marshal(assistantReservation{Member: member, Held: held})
	if err != nil {
		return "", err
	}
	if err = selfupdate.WriteFileAtomic(record, raw); err != nil {
		return "", err
	}
	defer func() {
		if resultErr != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), workerReadTimeout)
			defer cancel()
			resultErr = errors.Join(resultErr, s.RemoveWorkerAssistant(cleanup, member, vm.AssistantID(name)))
		}
	}()
	check := func(ctx context.Context, r workerplacement.Reservation) error {
		if installDestination(held) != installDestination(r) || r.Request.Session != name || r.Closed {
			return workerplacement.ErrReserved
		}
		current, readErr := os.ReadFile(record)
		if readErr != nil || !bytes.Equal(raw, current) {
			return workerplacement.ErrReserved
		}
		if eligibleErr := s.eligible(ctx, r.Worker); eligibleErr != nil {
			return eligibleErr
		}
		if memberErr := s.assistantMember(ctx, member); memberErr != nil {
			return memberErr
		}
		return s.assistantRoute(r)
	}
	ctx = withSandboxCheck(ctx, check)
	reply, err := s.placer.Create(ctx, want, hs)
	if err = assistantAnswer("create", reply, err); err != nil {
		return "", err
	}
	if err = check(ctx, held); err != nil {
		return "", err
	}
	if err = s.routes.Serve(ctx, name, 1, held.Spec, files, ports); err != nil {
		return "", err
	}
	reply, err = s.placer.FirstBoot(ctx, name, 1)
	if err = assistantAnswer("first boot", reply, err); err != nil {
		return "", err
	}
	if err = check(ctx, held); err != nil {
		return "", err
	}
	return routes.reach(name, domain.HostID(held.Worker), 1), nil
}

type assistantReservation struct {
	Member domain.MemberID             `json:"member"`
	Held   workerplacement.Reservation `json:"held"`
}

func (s *workerSessions) RemoveWorkerAssistant(ctx context.Context, member domain.MemberID, id runtime.ID) error {
	record := s.assistantRecord(member)
	raw, err := os.ReadFile(record)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var saved assistantReservation
	if err = json.Unmarshal(raw, &saved); err != nil {
		return err
	}
	held := saved.Held
	name := held.Request.Session
	if kind, _ := vmkind.WorkerSandbox(name); kind != vmkind.Assistant || held.Request.Kind != string(kind) || saved.Member != member ||
		held.Request.Generation != 1 || held.Request.Team != s.placing.Team || id != "" && id != vm.AssistantID(name) {
		return workerplacement.ErrReserved
	}
	r, ok, err := s.placer.Reservation(name, 1)
	if errors.Is(err, workerplacement.ErrSuperseded) {
		r, ok, err = s.placer.Superseded(name, 1)
	}
	if err != nil {
		return err
	}
	if !ok || installDestination(held) != installDestination(r) {
		return workerplacement.ErrReserved
	}
	if r.Create.State != "" {
		if err = s.destroyAttempt(ctx, r.Worker, name); err != nil {
			return err
		}
	}
	if err = s.routes.End(ctx, name); err != nil {
		return err
	}
	if routes := s.signInRoutes.Load(); routes != nil {
		routes.forget(name)
	}
	return os.Remove(record)
}
