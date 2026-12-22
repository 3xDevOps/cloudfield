package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestCarriedRequestsAndAsksReadByKind: in attention.list, a person who
// controls a carried session reads its agent's request (its title, its
// options' labels, its form and its link), its questions' options' labels
// and the label of a default it took, and no person reads the line. An
// outsider's Assistant reads the line in their place and none of an ask's
// options, while that it went ahead on its default still reads; it reads
// the request, and each of its options with its kind, with an id of the
// server's in place of the one its agent gave, the same in run.get, even one shaped as a sudo request's, and
// the time it was asked.
func TestCarriedRequestsAndAsksReadByKind(t *testing.T) {
	c := newLiftEnv(t)
	svc := questionService(t, c.testEnv)
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "ship it", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := c.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err := c.store.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.db.SetRunModel(ctx, run.ID, "quokkamodel"); err != nil {
		t.Fatal(err)
	}
	if err := c.db.SetRunEffort(ctx, run.ID, "quokkaeffort"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	c.runs.mu.Lock()
	c.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {{
		ID: "sudo-quokka", Kind: acphost.RequestPermission, Title: "quokkatool rm -rf build", ToolKind: "execute",
		Schema: json.RawMessage(`{"title":"quokkaform"}`), URL: "https://example.com/quokkalink",
		Options: []acphost.Option{{ID: "quokkaa1", Name: "quokkaallow", Kind: "allow_once"}, {ID: "quokkar1", Name: "quokkareject", Kind: "reject_once"}},
	}}}
	openedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	c.runs.opened = map[domain.RunID]map[domain.RunInputRequest]time.Time{run.ID: {{ID: "sudo-quokka", SessionID: "s1", Kind: "permission"}: openedAt}}
	c.runs.mu.Unlock()
	choice := protocol.CoordQuestionChoice{Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "quokkawait"}, {ID: "go", Label: "quokkago"}}, Default: "wait"}
	open := askOwner(t, svc, run.ID, "open", choice)
	defaulted := askOwner(t, svc, run.ID, "defaulted", choice)
	if _, _, err := c.db.CloseQuestion(ctx, store.QuestionClose{ID: defaulted, To: protocol.QuestionDefaulted, Answer: "wait",
		Kind: protocol.AnswerKindDefault, OptionID: "wait", At: time.Now()}); err != nil {
		t.Fatalf("take the default: %v", err)
	}

	find := func(list protocol.AttentionListResult) (request *protocol.AttentionRequest, asked, went *protocol.AttentionItem) {
		for i, it := range list.Items {
			switch {
			case it.RunID == string(run.ID) && it.Request != nil:
				request = it.Request
			case it.Question != nil && it.Question.ID == open:
				asked = &list.Items[i]
			}
		}
		for i, it := range list.Defaulted {
			if it.Question != nil && it.Question.ID == defaulted {
				went = &list.Defaulted[i]
			}
		}
		return request, asked, went
	}
	reads := func(who string, list protocol.AttentionListResult) {
		t.Helper()
		request, asked, went := find(list)
		if request == nil || request.Title != "quokkatool rm -rf build" || request.URL == "" || len(request.Schema) == 0 ||
			len(request.Options) != 2 || request.Options[0].Label != "quokkaallow" {
			t.Errorf("%s reads the request = %+v, want the agent's own", who, request)
		}
		if asked == nil || asked.Question.Options[0].Label != "quokkawait" {
			t.Errorf("%s reads the ask = %+v, want its labels", who, asked)
		}
		if went == nil || went.Reason != wentAhead+"quokkawait" {
			t.Errorf("%s reads the defaulted ask = %+v, want its default's label", who, went)
		}
	}
	reads("the owner", attentionResult(t, c.testEnv, c.member.ID))

	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	outsiders := carryOutsiders(t, c, run.ID)
	for who, member := range outsiders {
		person := attentionResult(t, c.testEnv, member)
		if who == "a member who controls the session" {
			reads(who, person)
		}
		if raw, err := json.Marshal(person); err != nil || strings.Contains(string(raw), line) {
			t.Errorf("%s, a person, reads the line in attention.list: %s (%v)", who, raw, err)
		}
		raw, perr := c.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodAttentionList, json.RawMessage(`{}`))
		if perr != nil {
			t.Fatalf("%s's Assistant: attention.list: %v", who, perr)
		}
		if strings.Contains(string(raw), "quokka") {
			t.Errorf("%s's Assistant reads the carried session's text in attention.list: %s", who, raw)
		}
		if who != "a member who controls the session" {
			continue
		}
		var list protocol.AttentionListResult
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatal(err)
		}
		who += "'s Assistant"
		request, asked, went := find(list)
		if request == nil || request.Title != line || request.URL != "" || request.Schema != nil || request.ToolKind != "execute" ||
			len(request.Options) != 2 || request.Options[0].Label != line || request.Options[0].Kind != "allow_once" ||
			request.Options[0].ID == request.Options[1].ID {
			t.Errorf("%s reads the request %+v, want the line in its title and labels, with two option ids of the server's and their kinds", who, request)
		}
		var got protocol.RunResult
		params, _ := json.Marshal(protocol.RunIDParams{RunID: string(run.ID)})
		if out, perr := c.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodRunGet, params); perr != nil {
			t.Errorf("%s: run.get: %v", who, perr)
		} else if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		if request == nil || len(got.Run.PendingInputs) != 1 || got.Run.PendingInputs[0].ID != request.ID ||
			strings.HasPrefix(request.ID, domain.SudoRequestPrefix) || got.Run.PendingInputs[0].SessionID == "s1" {
			t.Errorf("%s reads the request %+v in attention.list and %+v in run.get, want one id of the server's in place of the agent's in both",
				who, request, got.Run.PendingInputs)
		}
		if want := openedAt.Format(time.RFC3339Nano); got.Run.NeedsYouSince == nil || *got.Run.NeedsYouSince != want {
			t.Errorf("%s reads in run.get that the session needs someone since %v, want %s", who, got.Run.NeedsYouSince, want)
		}
		if got.Run.Model != "" || got.Run.Effort != "" {
			t.Errorf("%s reads the session's model %q and effort %q in run.get, want none", who, got.Run.Model, got.Run.Effort)
		}
		option, _ := json.Marshal(protocol.RunOptionSetParams{RunID: string(run.ID), Model: "QuokkaNew", Effort: "QuokkaHigh"})
		if out, perr := c.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodRunOptionSet, option); strings.Contains(string(out), "quokka") {
			t.Errorf("%s reads the session's model or effort in the reply to run.option.set: %s (%v)", who, out, perr)
		}
		if asked == nil || asked.Question.Text != line || asked.Question.Options != nil {
			t.Errorf("%s reads the ask %+v, want the line and none of its options", who, asked)
		}
		if went == nil || went.Reason != wentAhead+line {
			t.Errorf("%s reads the defaulted ask %+v, want %q", who, went, wentAhead+line)
		}
	}
}

// TestACarriedSessionsModelReadsAsNoneInInsights: in insights.get, an
// outsider's Assistant reads a finished carried session's recent row with
// no model and counts it by agent under none, while it is carried and
// once it is taken over; its owner reads the model in both.
func TestACarriedSessionsModelReadsAsNoneInInsights(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "ship it", Harness: "codex", Model: "quokkamodel", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := c.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	finished := time.Now()
	if _, err := c.store.UpdateRunStatus(ctx, run.ID, domain.RunCompleted, "", "", nil, &finished); err != nil {
		t.Fatal(err)
	}
	from, to := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	params, _ := json.Marshal(protocol.InsightsParams{Scope: protocol.InsightsScopeEveryone, From: from, To: to, TimeZone: "UTC"})
	model := func(who string, raw json.RawMessage, perr *protocol.Error) string {
		t.Helper()
		var res protocol.InsightsResult
		if perr != nil || json.Unmarshal(raw, &res) != nil {
			t.Fatalf("%s: insights.get: %s, %v", who, raw, perr)
		}
		agents := 0
		for _, a := range res.ByAgent {
			if a.Harness == "codex" {
				agents++
			}
		}
		if agents != 1 {
			t.Fatalf("%s lists %+v by agent, want the session's one row", who, res.ByAgent)
		}
		for _, r := range res.Recent {
			if r.RunID == string(run.ID) {
				return r.Model + "|" + res.ByAgent[slices.IndexFunc(res.ByAgent, func(a protocol.InsightsAgent) bool { return a.Harness == "codex" })].Model
			}
		}
		t.Fatalf("%s lists no recent row of the session: %s", who, raw)
		return ""
	}
	raw, perr := c.srv.dispatch(ctx, c.member.ID, protocol.MethodInsightsGet, params)
	if got := model("the owner", raw, perr); got != "quokkamodel|quokkamodel" {
		t.Errorf("the owner reads the model as %q in its recent row and by agent, want quokkamodel in both", got)
	}
	outsiders := carryOutsiders(t, c, run.ID)
	for _, mark := range []string{"carried", "taken over"} {
		if mark == "taken over" {
			if _, err := c.db.SetCarriedTree(ctx, store.CarryWrite{Member: c.member.ID, Run: run.ID, To: store.CarriedTakenOver,
				Source: store.CarrySourcePerson, Device: "dev-test", Version: 1, At: time.Now()}); err != nil {
				t.Fatalf("take the tree over: %v", err)
			}
		}
		for who, member := range outsiders {
			raw, perr = c.srv.AssistantLocal(member).Call(ctx, protocol.MethodInsightsGet, params)
			if got := model(who+"'s Assistant", raw, perr); got != "|" {
				t.Errorf("%s: %s's Assistant reads the model as %q in its recent row and by agent, want none in either", mark, who, got)
			}
		}
	}
}

// carriedAsk asks, on a carried session of c's member, a question in a
// group with a picture, and replaces it, so it is at version 2.
func carriedAsk(t *testing.T, c *liftEnv) (*domain.Run, string) {
	t.Helper()
	svc := questionService(t, c.testEnv)
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "ship it", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := c.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	packet := retainPictures(t, c.testEnv, run)
	choice := func(artifact string) protocol.CoordQuestionChoice {
		return protocol.CoordQuestionChoice{Default: "wait", Pick: "go", Reason: "quokkareason", Group: &protocol.QuestionGroup{ID: "g1", Name: "quokkagroup"},
			Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "quokkawait"}, {ID: "go", Label: "quokkago",
				Pictures: []protocol.QuestionPicture{{PacketID: packet, ArtifactID: artifact, Viewport: protocol.PictureViewportDesktop,
					Caption: "quokkacaption", Alt: "quokkaalt"}}}}}
	}
	asked, perr := svc.Ask(ctx, run.ID, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "quokkaquestion", IdempotencyKey: "k1", CoordQuestionChoice: choice("ar1")})
	if perr != nil {
		t.Fatalf("ask: %v", perr)
	}
	replaced, perr := svc.Ask(ctx, run.ID, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "quokkaquestion", IdempotencyKey: "k2",
		Replaces: asked.QuestionID, CoordQuestionChoice: choice("ar2")})
	if perr != nil || replaced.Version != 2 {
		t.Fatalf("replace = %+v, %v", replaced, perr)
	}
	return run, asked.QuestionID
}

// TestCarriedAskGroupAndPicturesReadByKind: in attention.list, the owner
// of a carried session reads its question's group name and its pictures'
// captions and alt text, and the Assistant of a member who controls it
// reads the line and none of the options, pick, default or group the
// session chose.
func TestCarriedAskGroupAndPicturesReadByKind(t *testing.T) {
	c := newLiftEnv(t)
	run, id := carriedAsk(t, c)
	find := func(list protocol.AttentionListResult) *protocol.AttentionQuestion {
		for _, it := range list.Items {
			if it.Question != nil && it.Question.ID == id {
				return it.Question
			}
		}
		return nil
	}
	picture := func(q *protocol.AttentionQuestion) *protocol.QuestionPicture {
		if q == nil || q.Group == nil || len(q.Options) != 2 || len(q.Options[1].Pictures) != 1 {
			return nil
		}
		return &q.Options[1].Pictures[0]
	}
	owner := find(attentionResult(t, c.testEnv, c.member.ID))
	if p := picture(owner); p == nil || owner.Group.Name != "quokkagroup" || p.Caption != "quokkacaption" || p.Alt != "quokkaalt" {
		t.Errorf("the owner reads the ask %+v, want its group name, caption and alt text", owner)
	}
	di := carryOutsiders(t, c, run.ID)["a member who controls the session"]
	c.srv.cfg.AssistantScreens = true
	if err := c.db.AddPresentRequest(t.Context(), &store.PresentRequest{MemberID: di, WorkspaceID: string(c.ws.ID), Kind: "recommend",
		Key: "r1", Subject: "{}", Body: fmt.Sprintf(`{"question":%q,"version":2,"option":"go"}`, id), State: "shown", Origin: "conversation", ContextLevel: "own", QuestionID: id,
		CreatedAt: time.Now()}); err != nil {
		t.Fatalf("record Di's recommend: %v", err)
	}
	if q := find(attentionResult(t, c.testEnv, di)); q == nil || q.Recommends != "go" {
		t.Fatalf("Di reads the ask %+v, want their Assistant's recommended option", q)
	}
	raw, perr := c.srv.AssistantLocal(di).Call(t.Context(), protocol.MethodAttentionList, json.RawMessage(`{}`))
	if perr != nil {
		t.Fatalf("attention.list: %v", perr)
	}
	if strings.Contains(string(raw), "quokka") {
		t.Errorf("the Assistant reads the carried session's text in attention.list: %s", raw)
	}
	var list protocol.AttentionListResult
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	if q := find(list); q == nil || q.Text != line || q.Options != nil || q.Pick != "" || q.Reason != "" || q.Default != "" || q.Group != nil || q.Recommends != "" {
		t.Errorf("the Assistant reads the ask %+v, want the line and none of its options, pick, default, group or recommended option", q)
	}
}

// TestCarriedSudoRequestReadsByKind: a carried session's sudo request,
// which lists for every workspace admin, holds the agent's command in its
// title: an admin reads it in attention.list, and an admin's Assistant
// reads the line in its place, with the server's options, and is refused
// an answer to it with the line.
func TestCarriedSudoRequestReadsByKind(t *testing.T) {
	c := newLiftEnv(t)
	run := c.run.ID
	if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{run}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	const title = "Run as 'root' in /work: echo quokka"
	id := domain.SudoRequestPrefix + "r1"
	c.runs.mu.Lock()
	c.runs.sudo = map[domain.RunID][]domain.RunInputRequest{run: {{ID: id, SessionID: domain.SudoSessionID, Kind: "permission", Title: title}}}
	c.runs.mu.Unlock()
	_, ann := addMember(t, c.testEnv, "Ann", domain.RoleAdmin, false)
	request := func(who string, list protocol.AttentionListResult) *protocol.AttentionRequest {
		t.Helper()
		for _, it := range list.Items {
			if it.RunID == string(run) && it.Request != nil && it.Request.ID == id {
				return it.Request
			}
		}
		t.Fatalf("%s's attention.list holds no sudo request: %+v", who, list.Items)
		return nil
	}
	if got := request("Ann", attentionResult(t, c.testEnv, ann.ID)); got.Title != title {
		t.Errorf("Ann reads the sudo request %+v, want its command", got)
	}
	raw, perr := c.srv.AssistantLocal(ann.ID).Call(t.Context(), protocol.MethodAttentionList, json.RawMessage(`{}`))
	if perr != nil {
		t.Fatalf("Ann's Assistant: attention.list: %v", perr)
	}
	if strings.Contains(string(raw), "quokka") {
		t.Errorf("Ann's Assistant reads the carried agent's command in attention.list: %s", raw)
	}
	var list protocol.AttentionListResult
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	got := request("Ann's Assistant", list)
	if line := fmt.Sprintf(carry.HiddenLine, "Ada"); got.Title != line || len(got.Options) != 2 || got.Options[0].Label != "Allow once" {
		t.Errorf("Ann's Assistant reads the sudo request %+v, want the line as its title with the server's options", got)
	}
	respond, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(run), RequestID: id, OptionID: got.Options[0].ID})
	if _, perr := c.srv.AssistantLocal(ann.ID).Call(t.Context(), protocol.MethodRunInputRespond, respond); perr == nil ||
		perr.Code != protocol.CodeDenied || perr.Message != fmt.Sprintf(carry.HiddenLine, "Ada") {
		t.Errorf("Ann's Assistant answers the carried sudo request = %v, want CodeDenied with the line", perr)
	}
}

// changedCarryStore runs change once, when a list first asks whether the
// store carries anything: after its items are built and before they are read.
type changedCarryStore struct {
	store.CarryStore
	change func()
}

func (c *changedCarryStore) CarriesNothing() bool {
	if change := c.change; change != nil {
		c.change = nil
		change()
	}
	return c.CarryStore.CarriesNothing()
}

// goneCarryStore deletes gone, once, when a reader first asks who reads its
// text, before it answers.
type goneCarryStore struct {
	store.CarryStore
	gone   domain.RunID
	delete func()
}

func (g *goneCarryStore) WroteCarried(ctx context.Context, run domain.RunID) (domain.MemberID, error) {
	if remove := g.delete; remove != nil && run == g.gone {
		g.delete = nil
		remove()
	}
	return g.CarryStore.WroteCarried(ctx, run)
}

// TestAnItemReadsByTheStatusItWasBuiltFrom: an item built from a carried
// session's status reads to an outsider's Assistant by that status when
// the session's changes while the list is read: the line for a reason the
// session wrote and the reason as written for one the server wrote, as it
// reads while the status stays. An ordinary session reads as written.
func TestAnItemReadsByTheStatusItWasBuiltFrom(t *testing.T) {
	c := newLiftEnv(t)
	f := keptFamily{testEnv: c.testEnv, t: t}
	ada := c.member.ID
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	type status struct {
		status   domain.RunStatus
		reason   string
		activity domain.RunActivity
	}
	working := status{domain.RunRunning, "", domain.ActivityWorking}
	blocked := status{domain.RunNeedsAttention, "blocked: quokka later", domain.ActivityNeedsYou}
	const stopped = " before it finished · open it to see where it stopped"
	for _, tc := range []struct {
		name, kind     string
		built, later   status
		written, agent string
	}{
		{"disconnected, the session's reason", protocol.AttentionKindDisconnected, status{domain.RunNeedsAttention, "agent: quokka", domain.ActivityDisconnected}, working, "agent: quokka", line},
		{"disconnected, the server's reason", protocol.AttentionKindDisconnected, status{domain.RunNeedsAttention, "enhanced session ended: eof", domain.ActivityDisconnected}, blocked, "Agent disconnected: eof", "Agent disconnected: eof"},
		{"blocked", protocol.AttentionKindBlocked, status{domain.RunNeedsAttention, "blocked: quokka", domain.ActivityNeedsYou}, working, "Blocked: quokka", line},
		{"needs-input, the session's reason", protocol.AttentionKindNeedsInput, status{domain.RunNeedsAttention, "needs input: quokka", domain.ActivityNeedsYou}, working, "Agent asks: quokka", line},
		{"needs-input, the server's reason", protocol.AttentionKindNeedsInput, status{domain.RunNeedsAttention, "turn interrupted", domain.ActivityNeedsYou}, blocked, "Turn interrupted · reply to continue", "Turn interrupted · reply to continue"},
		{"failed, the session's reason", protocol.AttentionKindFailed, status{domain.RunNeedsAttention, "agent: quokka", domain.ActivityFailed}, working, "agent: quokka", line},
		{"ended, the session's reason", protocol.AttentionKindEnded, status{domain.RunFailed, "agent: quokka", ""}, working, "Ended: agent: quokka" + stopped, line},
		{"ended, the server's reason", protocol.AttentionKindEnded, status{domain.RunInterrupted, "server restarted", ""}, blocked, "Ended by a server restart" + stopped, "Ended by a server restart" + stopped},
	} {
		for _, ordinary := range []bool{false, true} {
			name, want := tc.name, tc.agent
			if ordinary {
				name, want = name+", ordinary session", tc.written
			}
			t.Run(name, func(t *testing.T) {
				ctx := t.Context()
				run := f.session("typed")
				if err := c.store.CreateRun(ctx, run); err != nil {
					t.Fatal(err)
				}
				if !ordinary {
					if _, err := c.db.AdoptCarriedTrees(ctx, ada, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
						t.Fatalf("carry the tree: %v", err)
					}
				}
				set := func(s status) {
					t.Helper()
					write := c.store.UpdateRunStatus
					if s.activity == domain.ActivityFailed {
						write = c.store.FinishRunReported
					}
					var finished *time.Time
					if s.status.Terminal() {
						now := time.Now().UTC()
						finished = &now
					}
					if _, err := write(ctx, run.ID, s.status, s.reason, s.activity, nil, finished); err != nil {
						t.Fatal(err)
					}
				}
				set(tc.built)
				if err := c.db.TransferRun(ctx, run.ID, bob.ID); err != nil {
					t.Fatal(err)
				}
				if it := attentionItems(t, c.testEnv, bob.ID, protocol.AttentionListParams{})[run.ID]; it.Kind != tc.kind || it.Reason != tc.written {
					t.Fatalf("Bob reads %+v, want %s %q", it, tc.kind, tc.written)
				}
				read := func(when string) {
					t.Helper()
					items, _ := assistantItems(t, c.testEnv, bob.ID)
					if it := items[run.ID]; it.Kind != tc.kind || it.Reason != want {
						t.Errorf("%s, Bob's Assistant reads %+v, want %s %q", when, it, tc.kind, want)
					}
				}
				read("while the status stays")
				changed := &changedCarryStore{CarryStore: c.db, change: func() { set(tc.later) }}
				svc := carry.NewService(changed, c.marks, &carrytest.Sink{})
				svc.SetSessions(c.sessions)
				c.srv.cfg.Carry = svc
				defer func() { c.srv.cfg.Carry = c.svc }()
				read("when the status changes")
				if changed.change != nil {
					t.Fatal("the status did not change while the list was read")
				}
			})
		}
	}
}

// TestAnItemsTitleFollowsTheStoredTitle: a session titled while the list is
// read shows the new title in its item: as written for an ordinary session
// and for one a person typed on a carried session, and as HiddenTitle for
// one the carried session set.
func TestAnItemsTitleFollowsTheStoredTitle(t *testing.T) {
	c := newLiftEnv(t)
	f := keptFamily{testEnv: c.testEnv, t: t}
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	other := f.session("other")
	if err := c.store.CreateRun(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{other.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the other tree: %v", err)
	}
	for _, tc := range []struct {
		name           string
		carried, typed bool
		want           string
	}{
		{"ordinary", false, false, "Tests"},
		{"carried", true, false, fmt.Sprintf(carry.HiddenTitle, "Ada")},
		{"carried, typed", true, true, "Tests"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			run := f.session("")
			run.Branch, run.Worktree = "cloudfield/"+tc.name, "/data/checkouts/"+tc.name
			if err := c.store.CreateRun(ctx, run); err != nil {
				t.Fatal(err)
			}
			if err := c.db.SetRunTitle(ctx, run.ID, "Build"); err != nil {
				t.Fatal(err)
			}
			if tc.typed {
				if err := c.store.CreateRoomMessage(ctx, &store.RoomMessage{WorkspaceID: c.ws.ID, RunID: run.ID, ActorID: c.member.ID, ActorDisplayName: "Ada",
					Kind: store.RoomMessageComment, Body: "Tests", IdempotencyKey: "m1"}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := c.store.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "blocked: a key is missing", domain.ActivityNeedsYou, nil, nil); err != nil {
				t.Fatal(err)
			}
			if tc.carried {
				if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
					t.Fatalf("carry the tree: %v", err)
				}
			}
			if err := c.db.TransferRun(ctx, run.ID, bob.ID); err != nil {
				t.Fatal(err)
			}
			changed := &changedCarryStore{CarryStore: c.db, change: func() {
				if err := c.db.SetRunTitle(ctx, run.ID, "Tests"); err != nil {
					t.Fatal(err)
				}
			}}
			svc := carry.NewService(changed, c.marks, &carrytest.Sink{})
			svc.SetSessions(c.sessions)
			c.srv.cfg.Carry = svc
			defer func() { c.srv.cfg.Carry = c.svc }()
			items, _ := assistantItems(t, c.testEnv, bob.ID)
			if it := items[run.ID]; it.Kind != protocol.AttentionKindBlocked || it.Title != tc.want {
				t.Errorf("Bob's Assistant reads %+v, want the title %q", it, tc.want)
			}
			if changed.change != nil {
				t.Fatal("the title did not change while the list was read")
			}
		})
	}
}

// TestAnItemWhoseSessionIsGoneFailsTheList: a list whose item's session is
// deleted once the item is built is refused, whatever run the item was
// built from, also when the session goes as the list asks who reads its
// text; an entry of Kept whose session goes then leaves the item.
func TestAnItemWhoseSessionIsGoneFailsTheList(t *testing.T) {
	c := newLiftEnv(t)
	f := keptFamily{testEnv: c.testEnv, t: t}
	run, other := f.session("typed"), f.session("other")
	for _, r := range []*domain.Run{run, other} {
		if err := c.store.CreateRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{run.ID, other.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the trees: %v", err)
	}
	if err := c.store.DeleteRun(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	items := []protocol.AttentionItem{{Kind: protocol.AttentionKindBlocked, RunID: string(run.ID), Reason: "Blocked: quokka"}}
	err := c.srv.attentionReads(context.WithValue(t.Context(), assistantCallKey{}, true), c.member.ID, map[domain.RunID]*domain.Run{run.ID: run}, items)
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the list reads %+v, %v, want the session not found", items, err)
	}

	agent := context.WithValue(t.Context(), assistantCallKey{}, true)
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	for _, kept := range []bool{false, true} {
		gone := f.session("typed")
		if err := c.store.CreateRun(t.Context(), gone); err != nil {
			t.Fatal(err)
		}
		if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{gone.ID}, "dev-test", time.Now()); err != nil {
			t.Fatalf("carry the tree: %v", err)
		}
		asked := &goneCarryStore{CarryStore: c.db, gone: gone.ID, delete: func() {
			if err := c.store.DeleteRun(t.Context(), gone.ID); err != nil {
				t.Fatal(err)
			}
		}}
		c.srv.cfg.Carry = carry.NewService(asked, c.marks, &carrytest.Sink{})
		if kept {
			items = []protocol.AttentionItem{{Kind: protocol.AttentionKindCheckoutKept, RunID: string(other.ID), Reason: "Checkout kept for 1 subsession",
				Kept: []protocol.AttentionKept{{RunID: string(gone.ID), Title: "quokka", Reason: "quokka"}}}}
			if err := c.srv.attentionReads(agent, bob.ID, nil, items); err != nil || len(items[0].Kept) != 0 {
				t.Errorf("the item reads %+v, %v, want no entry", items, err)
			}
		} else {
			items = []protocol.AttentionItem{{Kind: protocol.AttentionKindBlocked, RunID: string(gone.ID), Reason: "Blocked: quokka"}}
			if err := c.srv.attentionReads(agent, bob.ID, map[domain.RunID]*domain.Run{gone.ID: gone}, items); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("the list reads %+v, %v, want the session not found", items, err)
			}
		}
		if asked.delete != nil {
			t.Fatal("the list did not ask who reads the session")
		}
	}
}

// TestARequestsKindsReadAsTheProtocolsWords: an outsider's Assistant reads
// a carried session's request with its tool kind and its options' kinds
// where the protocol defines them, and with an empty one in place of any
// other; the session's owner in person, and that Assistant for an ordinary
// session, read every kind as written.
func TestARequestsKindsReadAsTheProtocolsWords(t *testing.T) {
	c := newLiftEnv(t)
	f := keptFamily{testEnv: c.testEnv, t: t}
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	request := func(tool string, options ...string) acphost.Request {
		r := acphost.Request{ID: "ask-1", Kind: acphost.RequestPermission, Title: "run", ToolKind: tool}
		for i, kind := range options {
			r.Options = append(r.Options, acphost.Option{ID: fmt.Sprint("o", i), Name: "option", Kind: kind})
		}
		return r
	}
	kinds := func(r *protocol.AttentionRequest) []string {
		if r == nil {
			return nil
		}
		out := []string{r.ToolKind}
		for _, o := range r.Options {
			out = append(out, o.Kind)
		}
		return out
	}
	var known []acphost.Request
	for _, tool := range []string{"read", "edit", "delete", "move", "search", "execute", "think", "fetch", "switch_mode", "other"} {
		known = append(known, request(tool, "allow_once", "allow_always", "reject_once", "reject_always"))
	}
	for _, ordinary := range []bool{false, true} {
		run := f.session("typed")
		if err := c.store.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		if _, err := c.store.UpdateRunStatus(t.Context(), run.ID, domain.RunNeedsAttention, "", domain.ActivityNeedsYou, nil, nil); err != nil {
			t.Fatal(err)
		}
		if !ordinary {
			if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
				t.Fatalf("carry the tree: %v", err)
			}
		}
		if err := c.db.TransferRun(t.Context(), run.ID, bob.ID); err != nil {
			t.Fatal(err)
		}
		for _, r := range append(slices.Clone(known), request("quokka", "allow_once", "quokka"), request("Execute", "", "allow_once ")) {
			c.runs.mu.Lock()
			c.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {r}}
			c.runs.mu.Unlock()
			written := []string{r.ToolKind}
			for _, o := range r.Options {
				written = append(written, o.Kind)
			}
			want := written
			if !ordinary {
				switch r.ToolKind {
				case "quokka":
					want = []string{"", "allow_once", ""}
				case "Execute":
					want = []string{"", "", ""}
				}
			}
			if got := kinds(attentionItems(t, c.testEnv, bob.ID, protocol.AttentionListParams{})[run.ID].Request); !slices.Equal(got, written) {
				t.Errorf("ordinary %v: Bob reads the kinds %q, want %q", ordinary, got, written)
			}
			items, _ := assistantItems(t, c.testEnv, bob.ID)
			if got := kinds(items[run.ID].Request); !slices.Equal(got, want) {
				t.Errorf("ordinary %v: Bob's Assistant reads the kinds %q, want %q", ordinary, got, want)
			}
		}
	}
}
