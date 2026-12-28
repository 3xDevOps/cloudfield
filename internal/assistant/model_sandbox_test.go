package assistant

import (
	"context"
	"errors"
	goruntime "runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// codexWorld is a sandboxed member's Assistant on Codex, with model chosen
// for Codex when it started.
func codexWorld(t *testing.T, wrap func(Store) Store, model string) *queueWorld {
	t.Helper()
	w := newIdleWorld(t)
	w.wrap = wrap
	w.configure = func(c *Config) {
		c.Sandbox, c.Caller = true, func(domain.MemberID) tools.Caller { return codexLister{} }
	}
	w.boot()
	w.chooseModel("codex", model)
	if live, err := w.svc.ensure(t.Context(), w.member, "codex"); err != nil || live == nil {
		t.Fatalf("start the assistant on Codex = %v, %v", live, err)
	}
	return w
}

func (w *queueWorld) chooseModel(agent, model string) {
	w.t.Helper()
	st, err := w.db.AssistantSettings(w.t.Context(), w.member)
	if err != nil {
		w.t.Fatal(err)
	}
	st.ModelAgent, st.Model = agent, model
	if err = w.db.PutAssistantSettings(w.t.Context(), w.member, st); err != nil {
		w.t.Fatal(err)
	}
}

func TestCodexModelChangeReopensUnderANewCatalog(t *testing.T) {
	w := codexWorld(t, nil, "gpt-a")
	first := w.lastExec()
	if first.model != "gpt-a" {
		t.Fatalf("Codex started on %q, want the chosen gpt-a", first.model)
	}
	w.chooseModel("codex", "gpt-b")
	w.until(w.prompt("hello", "k1").ID, protocol.AssistantQueueDone)
	if len(first.agent.Prompts()) != 0 {
		t.Fatal("the prompt went to the adapter started on the earlier model")
	}
	i := slices.IndexFunc(w.host.started(), func(e *mockExec) bool { return len(e.agent.Prompts()) > 0 })
	if i < 0 || w.host.started()[i].model != "gpt-b" {
		t.Fatal("the prompt did not go to an adapter started on gpt-b")
	}
}

func TestModelSettingReadErrorRefusesThePrompt(t *testing.T) {
	reads := &onModelRead{}
	w := codexWorld(t, func(st Store) Store { reads.Store = st; return reads }, "gpt-a")
	reads.fail = errors.New("database is locked")
	reads.armed.Store(true)
	e, err := w.svc.Prompt(t.Context(), w.member, "hello", "k1", nil, Door(protocol.AssistantDoorPhone))
	if err == nil || !strings.Contains(err.Error(), "read your model setting") {
		t.Fatalf("Prompt with the model setting unreadable = %+v, %v; want it refused", e, err)
	}
	if sent := w.sent(); len(sent) != 0 {
		t.Fatalf("sent %q with the model setting unreadable", sent)
	}
}

// calledFrom reports whether fn, a function's full name, is on the caller's
// stack.
func calledFrom(fn string) bool {
	pc := make([]uintptr, 64)
	frames := goruntime.CallersFrames(pc[:goruntime.Callers(2, pc)])
	for {
		f, more := frames.Next()
		if strings.HasSuffix(f.Function, fn) {
			return true
		}
		if !more {
			return false
		}
	}
}

// onModelRead runs do, when set, and fails with fail, when set, the first
// settings read applyModel makes after it is armed.
type onModelRead struct {
	Store
	armed atomic.Bool
	do    func()
	fail  error
}

func (o *onModelRead) AssistantSettings(ctx context.Context, id domain.MemberID) (store.AssistantSettings, error) {
	if calledFrom(".(*Service).applyModel") && o.armed.CompareAndSwap(true, false) {
		if o.do != nil {
			o.do()
		}
		if o.fail != nil {
			return store.AssistantSettings{}, o.fail
		}
	}
	return o.Store.AssistantSettings(ctx, id)
}

func TestAPromptRetriedOnANewAdapterGetsTheModelCheck(t *testing.T) {
	was := modelTimeout
	modelTimeout = 100 * time.Millisecond
	t.Cleanup(func() { modelTimeout = was })
	reads := &onModelRead{}
	w := codexWorld(t, func(st Store) Store { reads.Store = st; return reads }, "gpt-a")
	first := w.svc.member(w.member).live()
	reads.do = func() {
		other := "gpt-z"
		w.host.lastModel.Store(&other)
		w.host.set(func() { w.host.holdSetOption = make(chan struct{}) })
		e := w.lastExec()
		_ = e.agentOut.Close()
		_ = e.agentIn.Close()
		select {
		case <-first.acp.Done():
		case <-time.After(5 * time.Second):
			t.Error("the first adapter's session did not end")
		}
	}
	reads.armed.Store(true)
	e, err := w.svc.Prompt(t.Context(), w.member, "hello", "k1", nil, Door(protocol.AssistantDoorPhone))
	if err == nil || !strings.Contains(err.Error(), "did not take") {
		t.Fatalf("Prompt on an adapter that refused the chosen model = %+v, %v; want it refused", e, err)
	}
	if sent := w.sent(); len(sent) != 0 {
		t.Fatalf("sent %q to an adapter that refused the chosen model", sent)
	}
}

func TestCodexRefusingItsChosenModelRefusesThePrompt(t *testing.T) {
	was := modelTimeout
	modelTimeout = 100 * time.Millisecond
	t.Cleanup(func() { modelTimeout = was })
	w := codexWorld(t, nil, "gpt-a")
	other := "gpt-z"
	w.host.lastModel.Store(&other)
	w.host.set(func() { w.host.holdSetOption = make(chan struct{}) })
	w.chooseModel("codex", "gpt-b")
	e, err := w.svc.Prompt(t.Context(), w.member, "hello", "k1", nil, Door(protocol.AssistantDoorPhone))
	if err == nil || !strings.Contains(err.Error(), "did not take") {
		t.Fatalf("Prompt on an adapter that refused the chosen model = %+v, %v; want it refused", e, err)
	}
	if sent := w.sent(); len(sent) != 0 {
		t.Fatalf("sent %q to an adapter that refused the chosen model", sent)
	}
}

// failModelReads fails the settings reads that open an adapter or apply
// its model, and lets the others through.
type failModelReads struct{ Store }

func (f failModelReads) AssistantSettings(ctx context.Context, id domain.MemberID) (store.AssistantSettings, error) {
	if calledFrom(".(*Service).openSession") || calledFrom(".(*Service).applyModel") {
		return store.AssistantSettings{}, errors.New("database is locked")
	}
	return f.Store.AssistantSettings(ctx, id)
}

func TestAColdStartOffTheCodexSandboxNotesAnUnreadableModelSetting(t *testing.T) {
	w := newIdleWorld(t)
	w.wrap = func(st Store) Store { return failModelReads{st} }
	w.boot()
	w.until(w.prompt("hello", "k1").ID, protocol.AssistantQueueDone)
	if sent := w.sent(); len(sent) != 1 {
		t.Fatalf("sent %q, want the prompt", sent)
	}
	page, err := w.svc.History(w.member, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(page.Items, func(it acphost.Item) bool {
		return it.Kind == acphost.KindNotice && strings.HasPrefix(it.Notice.Description, "Reading your model setting failed")
	}) {
		t.Fatal("no notice says the model setting could not be read")
	}
}

func TestCodexWithNoChoiceKeepsTheModelItStartedOn(t *testing.T) {
	w := codexWorld(t, nil, "")
	m := w.svc.member(w.member)
	m.op.Lock()
	err := w.svc.stop(t.Context(), m)
	m.op.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	row, err := w.db.GetAssistantSession(t.Context(), w.member)
	if err != nil {
		t.Fatal(err)
	}
	row.DefaultModel = "gpt-old"
	if err = w.db.PutAssistantSession(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	w.until(w.prompt("hello", "k1").ID, protocol.AssistantQueueDone)
	if set := w.host.lastModel.Load(); set != nil {
		t.Fatalf("set the model %q on Codex started with no choice", *set)
	}
}
