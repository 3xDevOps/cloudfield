package coord

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type fakeSizes struct {
	asked  []domain.RunID
	refuse *protocol.Error
}

func (f *fakeSizes) RunSize(_ context.Context, run domain.RunID) (protocol.RunSizeResult, error) {
	f.asked = append(f.asked, run)
	if f.refuse != nil {
		return protocol.RunSizeResult{}, f.refuse
	}
	return protocol.RunSizeResult{Size: "base", Sizes: []protocol.RunSize{{Name: "base", VCPUs: 8, MemoryBytes: 8 << 30}}}, nil
}

func (f *fakeSizes) SetRunSize(_ context.Context, run domain.RunID, asker domain.MemberID, size, reason string) (protocol.RunSizeSetResult, error) {
	f.asked = append(f.asked, run)
	if f.refuse != nil {
		return protocol.RunSizeSetResult{}, f.refuse
	}
	return protocol.RunSizeSetResult{Outcome: "accepted", Detail: string(asker) + "|" + size + "|" + reason}, nil
}

// run.size reads the socket's own session's size, or answers with the
// refusal's reason.
func TestRunSizeReadsTheSocketsSession(t *testing.T) {
	sizes := &fakeSizes{}
	h := newHarness(t, 2, func(c *Config) { c.Sizes = sizes })
	h.start()
	run := h.run(1)
	if _, err := h.svc.Provision(context.Background(), run, nil); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	client := h.dial(t, run)
	var got protocol.RunSizeResult
	if err := client.Call(protocol.MethodRunSize, nil, &got); err != nil {
		t.Fatalf("run.size: %v", err)
	}
	if got.Size != "base" || len(got.Sizes) != 1 || got.Sizes[0].MemoryBytes != 8<<30 || len(sizes.asked) != 1 || sizes.asked[0] != run {
		t.Fatalf("run.size = %+v for %v, want the socket's session's size", got, sizes.asked)
	}
	sizes.refuse = &protocol.Error{Code: protocol.CodeUnavailable, Message: "limit notices are off on this server (limit-notices)"}
	var perr *protocol.Error
	if err := client.Call(protocol.MethodRunSize, nil, nil); !errors.As(err, &perr) || perr.Code != protocol.CodeUnavailable ||
		perr.Message != "run.size: limit notices are off on this server (limit-notices)" {
		t.Fatalf("refused run.size = %v", err)
	}
}

// run.size.set asks for the socket's own session, as its agent.
func TestRunSizeSetAsksForTheSocketsSessionAsItsAgent(t *testing.T) {
	sizes := &fakeSizes{}
	h := newHarness(t, 2, func(c *Config) { c.Sizes = sizes })
	h.start()
	run := h.run(1)
	if _, err := h.svc.Provision(context.Background(), run, nil); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	client := h.dial(t, run)
	var got protocol.RunSizeSetResult
	if err := client.Call(protocol.MethodRunSizeSet, protocol.RunSizeSetParams{Size: "mem-32", Reason: "the build was killed"}, &got); err != nil {
		t.Fatalf("run.size.set: %v", err)
	}
	if got.Outcome != "accepted" || got.Detail != "|mem-32|the build was killed" || len(sizes.asked) != 1 || sizes.asked[0] != run {
		t.Fatalf("run.size.set = %+v for %v, want the socket's session asked for by no member", got, sizes.asked)
	}
	sizes.refuse = &protocol.Error{Code: protocol.CodeUnavailable, Message: "session sizes are not turned on on this server (session-sizes)"}
	var perr *protocol.Error
	if err := client.Call(protocol.MethodRunSizeSet, protocol.RunSizeSetParams{Size: "mem-32"}, nil); !errors.As(err, &perr) || perr.Code != protocol.CodeUnavailable ||
		perr.Message != "run.size.set: session sizes are not turned on on this server (session-sizes)" {
		t.Fatalf("refused run.size.set = %v", err)
	}
}
