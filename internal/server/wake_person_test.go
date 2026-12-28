package server

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/cost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/wake"
)

// personDevice is a subscribed browser behind a fake push service: what
// arrives is decrypted with the browser's keys.
type personDevice struct {
	private  *ecdh.PrivateKey
	auth     []byte
	service  *httptest.Server
	received chan personNotice
}

type personNotice struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Run   string `json:"run"`
	Clear bool   `json:"clear"`
}

func (d *personDevice) open(body []byte) ([]byte, error) {
	if len(body) < 21 || len(body) < 21+int(body[20]) {
		return nil, errors.New("body shorter than the aes128gcm header")
	}
	salt, keyLength := body[:16], int(body[20])
	_ = binary.BigEndian.Uint32(body[16:20])
	sender, err := ecdh.P256().NewPublicKey(body[21 : 21+keyLength])
	if err != nil {
		return nil, err
	}
	shared, err := d.private.ECDH(sender)
	if err != nil {
		return nil, err
	}
	ikm, err := hkdf.Key(sha256.New, shared, d.auth, "WebPush: info\x00"+string(d.private.PublicKey().Bytes())+string(sender.Bytes()), 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, body[21+keyLength:], nil)
	if err != nil {
		return nil, err
	}
	plain = bytes.TrimRight(plain, "\x00")
	if len(plain) == 0 || plain[len(plain)-1] != 0x02 {
		return nil, errors.New("record does not end with the last-record delimiter")
	}
	return plain[:len(plain)-1], nil
}

// asked waits for the push of question text on run, and fails on a clear
// of run's notification before it.
func (d *personDevice) asked(t *testing.T, run domain.RunID, text string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case n := <-d.received:
			if n.Run == string(run) && n.Clear {
				t.Fatalf("the session's notification was cleared: %+v", n)
			}
			if n.Run == string(run) && n.Body == "Asks you: "+text {
				return
			}
		case <-deadline:
			t.Fatalf("no push of %q arrived for session %s", text, run)
		}
	}
}

// noClear fails on a clear of run's notification within quiet.
func (d *personDevice) noClear(t *testing.T, run domain.RunID, quiet time.Duration) {
	t.Helper()
	until := time.After(quiet)
	for {
		select {
		case n := <-d.received:
			if n.Run == string(run) && n.Clear {
				t.Fatalf("the session's notification was cleared: %+v", n)
			}
		case <-until:
			return
		}
	}
}

type personClock struct{ at atomic.Int64 }

func (c *personClock) now() time.Time               { return time.Unix(0, c.at.Load()).UTC() }
func (c *personClock) add(d time.Duration)          { c.at.Add(int64(d)) }
func (c *personClock) set(t time.Time) *personClock { c.at.Store(t.UnixNano()); return c }

type personAgents struct{}

func (personAgents) AssistantAgent(context.Context, domain.MemberID) (string, error) {
	return "claude", nil
}
func (personAgents) AssistantSignedIn(context.Context, domain.MemberID, string) (bool, error) {
	return true, nil
}

type noInputs struct{}

func (noInputs) InputState(domain.RunID) ([]domain.RunInputRequest, bool) { return nil, false }

// oneOffRunner is the fake one-off runner: each member's turn does what
// their entry says.
type oneOffRunner struct {
	mu      sync.Mutex
	turns   map[domain.MemberID]func(ctx context.Context, spec wake.Spec) (wake.Result, error)
	ran     map[domain.MemberID][]string
	stopped []string
}

func (r *oneOffRunner) RunOneOff(ctx context.Context, member domain.MemberID, spec wake.Spec) (wake.Result, error) {
	r.mu.Lock()
	turn := r.turns[member]
	r.ran[member] = append(r.ran[member], spec.Batch)
	r.mu.Unlock()
	return turn(ctx, spec)
}

func (r *oneOffRunner) StopOneOffExec(_ context.Context, _ domain.MemberID, identity string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = append(r.stopped, identity)
	return nil
}

func (r *oneOffRunner) batches(member domain.MemberID) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.ran[member]...)
}

func sendTurn(spec wake.Spec) error {
	if err := spec.Started("exec-" + spec.Batch); err != nil {
		return err
	}
	return spec.Sent()
}

type personWorld struct {
	ctx      context.Context
	db       *store.DB
	bus      *events.InProc
	ctl      *control.Service
	push     *push.Service
	rec      *memberevent.Recorder
	clock    *personClock
	ws       *domain.Workspace
	insecure *http.Client
}

func newPersonWorld(t *testing.T) *personWorld {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	costs, err := cost.New(cost.Config{Store: db, Bus: bus})
	if err != nil {
		t.Fatal(err)
	}
	if err = costs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = costs.Close() })
	w := &personWorld{ctx: ctx, db: db, bus: bus, ctl: control.New(control.Config{}), clock: (&personClock{}).set(time.Now()),
		insecure: &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}} //nolint:gosec // test push services only
	w.push, err = push.New(push.Config{Store: db, Bus: bus, Runs: noInputs{}, Control: w.ctl, Budgets: costs,
		KeyPath: filepath.Join(t.TempDir(), "vapid_key.pem"), Client: w.insecure, Quiet: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err = w.push.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.push.Close() })
	w.ws = &domain.Workspace{Name: "proj", BaseBranch: domain.DefaultBaseBranch}
	if err = db.CreateWorkspace(ctx, w.ws); err != nil {
		t.Fatal(err)
	}
	if err = db.SetWorkspaceQuestions(ctx, w.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	reach := wakeReach{db: db, control: w.ctl}
	levels := &contextlevel.Resolver{Trees: db, Logins: db, Reaches: reach.ReachesWorkspace,
		Holder: func(domain.RunID) domain.MemberID { return "" }}
	w.rec = &memberevent.Recorder{Store: db, Now: w.clock.now, Wake: true, Level: eventLevel(levels), Held: db.AssistantHeld}
	return w
}

// consumer is a consumer on the world's store, as a server start builds it.
func (w *personWorld) consumer(t *testing.T, runner wake.Runner) *wake.Consumer {
	t.Helper()
	picks := &shadow.Recorder{Store: w.db, Reach: wakeReach{db: w.db, control: w.ctl}, Admit: shadow.LeaseAdmit(w.ctl)}
	c, err := wake.New(wake.Config{Store: w.db, Runner: runner, Agents: personAgents{}, Contexts: wakeContexts{w.db}, Notify: w.push,
		Eligible: w.rec, Pack: assistant.WakePack(nil), Handled: picks.Handled, HeldSince: heldSince(w.db),
		Limits: store.DefaultBudgetLimits, Now: w.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// person is a member who has prompted their Assistant, with a device and
// a running session.
func (w *personWorld) person(t *testing.T, name string) (*domain.Member, *personDevice, *domain.Run) {
	t.Helper()
	m := &domain.Member{DisplayName: name, TailnetLogin: name + "@example.test", Role: domain.RoleCollaborator}
	if err := w.db.CreateMember(w.ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := w.db.GrantWorkspace(w.ctx, w.ws.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := w.db.MarkAssistantFirstPrompt(w.ctx, m.ID, w.clock.now()); err != nil {
		t.Fatal(err)
	}
	private, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	d := &personDevice{private: private, auth: make([]byte, 16), received: make(chan personNotice, 32)}
	if _, err = rand.Read(d.auth); err != nil {
		t.Fatal(err)
	}
	d.service = httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		plain, openErr := d.open(body)
		if openErr != nil {
			t.Errorf("push does not decrypt: %v", openErr)
			return
		}
		var n personNotice
		if jsonErr := json.Unmarshal(plain, &n); jsonErr != nil {
			t.Errorf("push %q: %v", plain, jsonErr)
			return
		}
		d.received <- n
		rw.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(d.service.Close)
	b64 := base64.RawURLEncoding
	if err = w.push.Subscribe(w.ctx, m.ID, d.service.URL+"/send/"+name, b64.EncodeToString(private.PublicKey().Bytes()),
		b64.EncodeToString(d.auth)); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: w.ws.ID, MemberID: m.ID, Task: name + "'s session", Harness: "claude", Mode: domain.LaunchACP, ACP: true,
		Status: domain.RunRunning}
	if err = w.db.CreateRun(w.ctx, run); err != nil {
		t.Fatal(err)
	}
	return m, d, run
}

// ask files a blocking question on run as coord does: the row, the event
// pushes and Needs you read, and the owner's member event.
func (w *personWorld) ask(t *testing.T, run *domain.Run, text string) *store.Question {
	t.Helper()
	q := &store.Question{RunID: run.ID, Source: store.QuestionFromAsk, IdempotencyKey: "k-" + text, Text: text,
		Options: []store.QuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge"}}, Default: "wait",
		Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := w.db.CreateQuestion(w.ctx, q, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := w.bus.Publish(w.ctx, events.Event{WorkspaceID: run.WorkspaceID, RunID: run.ID,
		Payload: events.RunQuestionPayload{QuestionID: q.ID, State: q.State}}); err != nil {
		t.Fatal(err)
	}
	if err := w.rec.Record(w.ctx, memberevent.QuestionEvent(q)); err != nil {
		t.Fatal(err)
	}
	return q
}

// closeBatches moves past the batch window and closes the batches due.
func (w *personWorld) closeBatches(t *testing.T) {
	t.Helper()
	w.clock.add(store.BlockingBatchWindow + time.Second)
	if err := w.rec.CloseBatches(w.ctx); err != nil {
		t.Fatal(err)
	}
}

// stillNeedsYou fails unless q is open among its owner's Needs you
// questions.
func (w *personWorld) stillNeedsYou(t *testing.T, member domain.MemberID, q *store.Question) {
	t.Helper()
	open, err := w.db.OpenQuestionsOwnedBy(w.ctx, w.ws.ID, member)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range open {
		if o.ID == q.ID {
			return
		}
	}
	t.Fatalf("question %s is not open among %s's questions: %+v", q.ID, member, open)
}

func TestSessionNeedReachesThePersonWhateverTheWake(t *testing.T) {
	w := newPersonWorld(t)
	runner := &oneOffRunner{turns: map[domain.MemberID]func(context.Context, wake.Spec) (wake.Result, error){},
		ran: map[domain.MemberID][]string{}}
	c := w.consumer(t, runner)
	done := func(ctx context.Context, spec wake.Spec) (wake.Result, error) {
		if err := sendTurn(spec); err != nil {
			return wake.Result{}, err
		}
		return wake.Result{Agent: "claude", Ended: wake.EndedDone, Reply: "prepared"}, nil
	}
	cases := []struct {
		name string
		// before runs before the question is asked.
		before func(t *testing.T, m *domain.Member)
		turn   func(ctx context.Context, spec wake.Spec) (wake.Result, error)
		called bool
		// state is how the turn ended, "" for no turn.
		state string
	}{
		{name: "runs", turn: done, called: true, state: store.WakeDone},
		{name: "breaker", called: true, state: store.WakeStopped, turn: func(ctx context.Context, spec wake.Spec) (wake.Result, error) {
			if err := sendTurn(spec); err != nil {
				return wake.Result{}, err
			}
			for {
				stop, err := c.NoteCall(context.Background(), spec.Batch, store.WakeTry{Method: "run.inject", Outcome: store.WakeCallParked}, "")
				if err != nil {
					return wake.Result{}, err
				}
				if stop {
					break
				}
			}
			<-ctx.Done()
			return wake.Result{Agent: "claude", Ended: wake.EndedCancelled}, nil
		}},
		{name: "cancelled", called: true, state: store.WakeCancelled},
		{name: "busy", called: true, state: store.WakeClaimed, turn: func(context.Context, wake.Spec) (wake.Result, error) {
			return wake.Result{}, wake.ErrBusy
		}},
		{name: "held", turn: done, before: func(t *testing.T, m *domain.Member) {
			until := w.clock.now().Add(time.Hour)
			if err := w.db.HoldWakes(w.ctx, store.WakeHold{Member: m.ID, Reason: store.WakeHoldUsageLimit, Agent: "claude", Since: w.clock.now(), Until: &until}); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "never starts", called: true, state: store.WakeFailed, turn: func(context.Context, wake.Spec) (wake.Result, error) {
			return wake.Result{}, errors.New("assistant: start the one-off's adapter: exec: no such container")
		}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, phone, run := w.person(t, "p"+string(rune('a'+i)))
			turn := tc.turn
			if tc.name == "cancelled" {
				turn = func(ctx context.Context, spec wake.Spec) (wake.Result, error) {
					if err := sendTurn(spec); err != nil {
						return wake.Result{}, err
					}
					if err := c.Cancel(context.Background(), m.ID, wake.ErrPaused); err != nil {
						return wake.Result{}, err
					}
					<-ctx.Done()
					return wake.Result{Agent: "claude", Ended: wake.EndedCancelled}, nil
				}
			}
			runner.mu.Lock()
			runner.turns[m.ID], runner.ran[m.ID] = turn, nil
			runner.mu.Unlock()
			if tc.before != nil {
				tc.before(t, m)
			}
			q := w.ask(t, run, "Merge #12 now? ("+tc.name+")")
			phone.asked(t, run.ID, q.Text)
			w.closeBatches(t)
			if err := c.Tick(w.ctx); err != nil {
				t.Fatal(err)
			}
			c.Wait()
			if ran := runner.batches(m.ID); (len(ran) > 0) != tc.called {
				t.Fatalf("turns run = %v; want the runner called %v", ran, tc.called)
			}
			wakes, err := w.db.MemberWakes(w.ctx, m.ID, time.Unix(0, 0))
			if err != nil {
				t.Fatal(err)
			}
			state := ""
			if len(wakes) == 1 {
				state = wakes[0].State
			}
			if len(wakes) > 1 || state != tc.state {
				t.Fatalf("turns recorded = %+v; want one %q", wakes, tc.state)
			}
			phone.noClear(t, run.ID, time.Second)
			w.stillNeedsYou(t, m.ID, q)
		})
	}
}

func TestWakeRunsForAClosedBatchAndSurvivesRestart(t *testing.T) {
	w := newPersonWorld(t)
	before := &oneOffRunner{turns: map[domain.MemberID]func(context.Context, wake.Spec) (wake.Result, error){},
		ran: map[domain.MemberID][]string{}}
	m, phone, run := w.person(t, "ada")
	started := make(chan string, 1)
	before.turns[m.ID] = func(ctx context.Context, spec wake.Spec) (wake.Result, error) {
		if err := sendTurn(spec); err != nil {
			return wake.Result{}, err
		}
		started <- spec.Batch
		<-ctx.Done()
		return wake.Result{Agent: "claude", Ended: wake.EndedCancelled}, nil
	}
	q := w.ask(t, run, "Merge #12 now?")
	phone.asked(t, run.ID, q.Text)
	w.closeBatches(t)
	evs, err := w.db.OpenMemberEvents(w.ctx, m.ID)
	if err != nil || len(evs) != 1 || evs[0].BatchID == "" {
		t.Fatalf("events = %+v, %v; want the question in a batch", evs, err)
	}
	closed := evs[0].BatchID

	stopServer, cancel := context.WithCancel(w.ctx)
	ran := make(chan error, 1)
	go func() { ran <- w.consumer(t, before).Run(stopServer) }()
	select {
	case batch := <-started:
		if batch != closed {
			t.Fatalf("the turn ran for batch %s; want the closed batch %s", batch, closed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no turn started for the closed batch")
	}
	cancel()
	<-ran

	after := &oneOffRunner{turns: map[domain.MemberID]func(context.Context, wake.Spec) (wake.Result, error){},
		ran: map[domain.MemberID][]string{}}
	after.turns[m.ID] = func(_ context.Context, spec wake.Spec) (wake.Result, error) {
		if sendErr := sendTurn(spec); sendErr != nil {
			return wake.Result{}, sendErr
		}
		return wake.Result{Agent: "claude", Ended: wake.EndedDone, Reply: "prepared"}, nil
	}
	restarted := w.consumer(t, after)
	if err = restarted.Tick(w.ctx); err != nil {
		t.Fatal(err)
	}
	restarted.Wait()
	if len(after.stopped) != 1 || after.stopped[0] != "exec-"+closed {
		t.Fatalf("execs stopped after the restart = %v; want the cut turn's exec-%s", after.stopped, closed)
	}
	w.closeBatches(t)
	if err = restarted.Tick(w.ctx); err != nil {
		t.Fatal(err)
	}
	restarted.Wait()
	again := after.batches(m.ID)
	if len(again) != 1 || again[0] == closed {
		t.Fatalf("turns after the restart = %v; want one for a new batch of the reopened need", again)
	}
	wakes, err := w.db.MemberWakes(w.ctx, m.ID, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, wk := range wakes {
		states[wk.BatchID] = wk.State
	}
	if len(states) != 2 || states[closed] != store.WakeInterrupted || states[again[0]] != store.WakeDone {
		t.Fatalf("turns = %v; want %s interrupted and %s done", states, closed, again[0])
	}
	phone.noClear(t, run.ID, time.Second)
	w.stillNeedsYou(t, m.ID, q)
}
