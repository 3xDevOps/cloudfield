package scheduler

import (
	"errors"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestASizeRequestIsAnsweredOnlyByTheMemberItAsks(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "build the app")
	owner := e.member.ID
	const other = domain.MemberID("mem-someone-else")
	op := &store.SizeOp{
		RunID: run.ID, WorkspaceID: run.WorkspaceID, FromSize: "base", FromMemory: 16 << 30, ToSize: "mem-32", ToMemory: 32 << 30,
		ByAgent: true, CreatedAt: e.sched.cfg.Now(),
	}
	if err := e.db.CreateSizeOp(ctx, op); err != nil {
		t.Fatalf("record the operation: %v", err)
	}
	card := sizeCard(op, "", "8 vCPUs, 16 GiB", "8 vCPUs, 32 GiB", sizeStops{terminals: []string{"build, running"}})
	if err := e.sched.ShowSizeRequest(ctx, run.ID, op.ID, card, owner, op.CreatedAt); err != nil {
		t.Fatalf("show: %v", err)
	}
	id := sizeRequestID(op.ID, owner)
	shown := func() (domain.RunInputRequest, bool) {
		inputs := e.sched.PendingInputs(run.ID)
		i := slices.IndexFunc(inputs, func(in domain.RunInputRequest) bool { return in.ID == id })
		if i < 0 {
			return domain.RunInputRequest{}, false
		}
		return inputs[i], true
	}
	in, ok := shown()
	if !ok || in.SessionID != domain.SizeSessionID || in.Kind != "permission" || in.For != owner ||
		in.Title+"\n"+in.Body != card || in.Title != "This session's agent asks to restart this session's sandbox at another size." {
		t.Fatalf("shown %v as %+v", ok, in)
	}

	if err := e.sched.AnswerSizeRequest(ctx, run.ID, id, other, true); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("another member's answer: %v", err)
	}
	answers, err := e.db.SizeConsents(ctx, op.ID)
	if _, still := shown(); err != nil || len(answers) != 0 || !still {
		t.Fatalf("after a refused answer: answers %v, shown %v, %v", answers, still, err)
	}

	if err = e.sched.AnswerSizeRequest(ctx, run.ID, id, owner, true); err != nil {
		t.Fatalf("its member's answer: %v", err)
	}
	answers, err = e.db.SizeConsents(ctx, op.ID)
	if _, still := shown(); err != nil || len(answers) != 1 || !answers[owner].Allow || still {
		t.Fatalf("after its member allowed: answers %v, shown %v, %v", answers, still, err)
	}
	if err = e.sched.AnswerSizeRequest(ctx, run.ID, id, owner, false); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a second answer: %v", err)
	}

	if _, err = e.db.AdvanceSizeOp(ctx, op.ID, store.SizeOpPending, store.SizeOpDropped, "", e.sched.cfg.Now()); err != nil {
		t.Fatalf("end the operation: %v", err)
	}
	if err = e.sched.ShowSizeRequest(ctx, run.ID, op.ID, card, owner, op.CreatedAt); err != nil {
		t.Fatalf("show again: %v", err)
	}
	if err = e.sched.AnswerSizeRequest(ctx, run.ID, id, owner, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an answer to an ended operation: %v", err)
	}
}
