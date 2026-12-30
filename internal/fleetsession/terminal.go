package fleetsession

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// TerminalDestroy names the exact stopped export the controller has kept.
// The worker reconstructs the call from its admission and the locked VM.
func TerminalDestroy(worker, team, controller, run string, generation int64, admission workercheck.Admission, wake uint64, disk artifact.Digest, seq int64) (*hostpb.CallRequest, error) {
	kind, _ := vmkind.WorkerSandbox(run)
	if kind != vmkind.Terminal || worker == "" || team == "" || controller == "" || generation < 1 ||
		admission.Under != workercheck.UnderOrder || admission.GrantID == "" || admission.LeaseID != "" ||
		admission.Epoch < 1 || admission.Seq < 1 || admission.CreateID == "" || admission.CreatedAt.IsZero() ||
		wake == 0 || disk == (artifact.Digest{}) || seq < 1 {
		return nil, errors.New("fleet sessions: incomplete terminal removal")
	}
	body, err := json.Marshal([]any{"terminal-destroy-v1", worker, team, controller, run, generation, admission, wake, disk, seq})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	return &hostpb.CallRequest{OpId: hex.EncodeToString(sum[:]), RunId: run, Generation: generation, Seq: seq, Op: "destroy"}, nil
}

func (r *Residents) removeTerminal(ctx context.Context, l *workercheck.Link, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	run, generation := req.GetRunId(), req.GetGeneration()
	reply := &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused, Error: "no matching stopped terminal export"}
	if generation < 1 || req.GetSeq() < 1 || len(req.GetOpId()) != 2*sha256.Size ||
		!proto.Equal(req, &hostpb.CallRequest{OpId: req.GetOpId(), RunId: run, Generation: generation, Seq: req.GetSeq(), Op: "destroy"}) {
		return reply, nil
	}
	leave, err := r.turn(ctx, l.Team.String()+"/"+run)
	if err != nil {
		return nil, status.FromContextError(err).Err()
	}
	defer leave()
	done, err := r.during(l.Team)
	if err != nil {
		return nil, err
	}
	defer done()

	w := r.sessions.worker
	record, err := w.VM(l, run)
	retired := errors.Is(err, workercheck.ErrNoSuchSession) && w.Retired(l, run, generation)
	if !retired && (err != nil || record.Kind != string(vmkind.Terminal) || record.Generation != generation ||
		record.Unmade || record.Grant != record.Admission.CreateID || record.Admission.Epoch != l.Epoch) {
		return reply, nil
	}
	// Once the VM is gone the mark must still bind the call to the link
	// and sequence independently of the controller-supplied operation ID.
	sum := sha256.Sum256(fmt.Appendf(nil, "terminal %q %q %q %d %q %d %d %q", w.Name(), l.Team, l.Controller, l.Epoch, run, generation, req.GetSeq(), req.GetOpId()))
	mark := hex.EncodeToString(sum[:])
	if err = r.teams.Finish(ctx, run, generation, mark); err == nil {
		reply.Repeat = true
	} else {
		if retired {
			return reply, nil
		}
		states, readErr := r.teams.Sessions(ctx, map[string]int64{run: generation})
		if readErr != nil {
			return nil, errUnread
		}
		if len(states) != 1 || states[0].GetSeq()+1 != req.GetSeq() {
			return reply, nil
		}
		err = r.teams.Release(ctx, run, generation, func(h hostvm.Held) (string, error) {
			if !h.Booted || !h.Stopped || h.Wake == 0 || h.State == nil || h.Instance == "" || len(h.Checkouts) != 0 {
				return "", errUnreleased
			}
			inv, readErr := r.inventory(h)
			if readErr != nil {
				return "", readErr
			}
			current, verifyErr := w.VM(l, run)
			if verifyErr != nil || current != record || ctx.Err() != nil {
				return "", errUnreleased
			}
			want, verifyErr := TerminalDestroy(inv.Worker, record.Team, record.Controller, run, generation, record.Admission, inv.Wake, inv.Disk, req.GetSeq())
			if verifyErr != nil || !proto.Equal(want, req) {
				return "", errUnreleased
			}
			return mark, nil
		})
		if errors.Is(err, hostvm.ErrBegun) {
			return nil, errUntaken
		}
		if err != nil {
			return reply, nil
		}
	}
	if made, readErr := r.teams.Made(ctx, run); readErr != nil || made != 0 {
		return nil, errUnread
	}
	if !retired && w.Destroy(l, run, generation) != nil || !w.Retired(l, run, generation) {
		return nil, errUntaken
	}
	r.removed(l.Team, run, generation)
	reply.Status, reply.Error = hostcall.StatusDone, ""
	return reply, nil
}
