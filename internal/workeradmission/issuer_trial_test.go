package workeradmission_test

// These tests drive the reader with simulated, preverified inputs. The
// vectors are made-up test data: nothing here checks a signature, a
// certificate chain or a connection, and a passing run shows only how the
// reader decides on facts a caller has already verified. The pinned peer, the
// one-use channel and the challenge are this test's own; a vector supplies
// none of them.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/workeradmission"
)

const (
	trialEnv    = "CLOUDFIELD_ISSUER_TRIAL_FIXTURE"
	trialReader = "trial-current-state-reader"
	trialRelay  = "trial-relay"
	trialLimit  = time.Minute
)

var (
	errTrialDigest  = errors.New("view bytes do not hash to the committed digest")
	errTrialHead    = errors.New("revision or issuance differ from the committed head")
	errTrialBytes   = errors.New("view bytes differ from the encoding of the supplied facts")
	errTrialScope   = errors.New("view scope is not the request scope")
	errTrialTimes   = errors.New("times are not UTC RFC 3339 seconds")
	errTrialWorkers = errors.New("workers are not a sorted, distinct, well-formed list")
)

var trialKnown = []error{
	workeradmission.ErrRequest, workeradmission.ErrScope, workeradmission.ErrStale,
	workeradmission.ErrConflict, workeradmission.ErrInvalidView, workeradmission.ErrNoPayload,
	workeradmission.ErrNoLiveRead, workeradmission.ErrRecoveryUnconfirmed, workeradmission.ErrSuperseded,
	workeradmission.ErrExpired, workeradmission.ErrCertificate, workeradmission.ErrDenied,
	workeradmission.ErrNotAssigned, workeradmission.ErrOrderMismatch,
	errTrialDigest, errTrialHead, errTrialBytes, errTrialScope, errTrialTimes, errTrialWorkers,
}

// trialErr names an error by its class only, so a failure never prints what a
// vector holds.
func trialErr(err error) string {
	if err == nil {
		return "no error"
	}
	for _, known := range trialKnown {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "an error outside the known list"
}

type trialScope struct {
	Operator      string `json:"operator"`
	Cell          string `json:"cell"`
	Team          string `json:"team"`
	ControllerKey string `json:"controller_key"`
	Epoch         uint64 `json:"epoch"`
}

func (s trialScope) scope() workeradmission.Scope {
	return workeradmission.Scope{Operator: s.Operator, Cell: s.Cell, Team: s.Team, ControllerKey: s.ControllerKey, Epoch: s.Epoch}
}

type trialWorker struct {
	Worker       string `json:"worker"`
	Action       string `json:"action"`
	Epoch        uint64 `json:"epoch"`
	Seq          uint64 `json:"seq"`
	Ref          string `json:"ref"`
	ResidentOnly bool   `json:"resident_only"`
}

func (w trialWorker) action() workeradmission.Action {
	switch w.Action {
	case "assign":
		return workeradmission.Assign
	case "withdraw":
		return workeradmission.Withdraw
	}
	return 0
}

// trialInner is the encoded view: compact JSON with the fields in this order.
type trialInner struct {
	Scope    trialScope    `json:"scope"`
	Revision uint64        `json:"revision"`
	Issuance uint64        `json:"issuance"`
	IssuedAt string        `json:"issued_at"`
	NotAfter string        `json:"not_after"`
	Workers  []trialWorker `json:"workers"`
}

type trialCase struct {
	Name        string        `json:"name"`
	Status      string        `json:"status"`
	MinRevision uint64        `json:"min_revision"`
	Revision    uint64        `json:"revision"`
	Issuance    uint64        `json:"issuance"`
	ViewB64     string        `json:"view_b64"`
	SHA256      string        `json:"sha256"`
	IssuedAt    string        `json:"issued_at"`
	NotAfter    string        `json:"not_after"`
	Workers     []trialWorker `json:"workers"`
}

// trialFields is the exact field set of a case of each status: a restrictive
// case carries no facts.
var trialFields = map[string][]string{
	"current":              {"name", "status", "revision", "issuance", "view_b64", "sha256", "issued_at", "not_after", "workers"},
	"superseded":           {"name", "status", "min_revision"},
	"recovery-unconfirmed": {"name", "status"},
}

type trialFixture struct {
	Scope trialScope
	Cases map[string]trialCase
}

func trialDecode(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("data after the value")
	}
	return nil
}

func trialParse(data []byte) (trialFixture, error) {
	var outer struct {
		Scope trialScope        `json:"scope"`
		Cases []json.RawMessage `json:"cases"`
	}
	if trialDecode(data, &outer) != nil {
		return trialFixture{}, errors.New("fixture is not one JSON object holding scope and cases only")
	}
	fx := trialFixture{Scope: outer.Scope, Cases: map[string]trialCase{}}
	for i, raw := range outer.Cases {
		var c trialCase
		var fields map[string]json.RawMessage
		if trialDecode(raw, &c) != nil || json.Unmarshal(raw, &fields) != nil {
			return trialFixture{}, fmt.Errorf("case %d does not decode", i)
		}
		want, ok := trialFields[c.Status]
		if !ok {
			return trialFixture{}, fmt.Errorf("case %d has an unknown status", i)
		}
		if len(fields) != len(want) {
			return trialFixture{}, fmt.Errorf("case %d does not hold exactly the fields of its status", i)
		}
		for _, f := range want {
			if _, has := fields[f]; !has {
				return trialFixture{}, fmt.Errorf("case %d does not hold exactly the fields of its status", i)
			}
		}
		if _, dup := fx.Cases[c.Name]; dup || c.Name == "" {
			return trialFixture{}, fmt.Errorf("case %d has no name of its own", i)
		}
		fx.Cases[c.Name] = c
	}
	return fx, nil
}

func (fx trialFixture) need(t *testing.T, name, status string) trialCase {
	t.Helper()
	c, ok := fx.Cases[name]
	if !ok || c.Status != status {
		t.Fatalf("fixture has no %s case named %s", status, name)
	}
	return c
}

func trialInnerBytes(sc trialScope, c trialCase) ([]byte, error) {
	return json.Marshal(trialInner{
		Scope: sc, Revision: c.Revision, Issuance: c.Issuance,
		IssuedAt: c.IssuedAt, NotAfter: c.NotAfter, Workers: c.Workers,
	})
}

// trialSeal rewrites a case's bytes and digest to match its outer facts, as a
// producer would.
func trialSeal(sc trialScope, c *trialCase) error {
	raw, err := trialInnerBytes(sc, *c)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	c.ViewB64, c.SHA256 = base64.StdEncoding.EncodeToString(raw), hex.EncodeToString(sum[:])
	return nil
}

// trialHead is the committed head a current case names.
func trialHead(c trialCase) (workeradmission.Head, error) {
	digest, err := hex.DecodeString(c.SHA256)
	if err != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != c.SHA256 {
		return workeradmission.Head{}, errTrialDigest
	}
	return workeradmission.Head{Revision: c.Revision, Issuance: c.Issuance, Digest: [sha256.Size]byte(digest)}, nil
}

func trialTime(s string) (time.Time, error) {
	at, err := time.Parse(time.RFC3339, s)
	if err != nil || at.UTC().Format(time.RFC3339) != s {
		return time.Time{}, errTrialTimes
	}
	return at.UTC(), nil
}

func trialHexRef(ref string) bool {
	raw, err := hex.DecodeString(ref)
	return err == nil && len(raw) == sha256.Size && hex.EncodeToString(raw) == ref
}

// trialVerify stands in for the caller's checks on a current answer: the
// bytes hash to the committed digest, equal byte for byte the encoding of the
// facts supplied beside them, and are for the request's scope and the
// committed head. Only a view that passes is marked complete.
func trialVerify(request workeradmission.Scope, committed workeradmission.Head, sc trialScope, c trialCase) (*workeradmission.View, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(c.ViewB64)
	if err != nil || sha256.Sum256(raw) != committed.Digest {
		return nil, errTrialDigest
	}
	if c.Revision != committed.Revision || c.Issuance != committed.Issuance {
		return nil, errTrialHead
	}
	if c.Workers == nil {
		return nil, errTrialWorkers
	}
	want, err := trialInnerBytes(sc, c)
	if err != nil || !bytes.Equal(raw, want) {
		return nil, errTrialBytes
	}
	if sc.scope() != request {
		return nil, errTrialScope
	}
	issued, err := trialTime(c.IssuedAt)
	if err != nil {
		return nil, err
	}
	expires, err := trialTime(c.NotAfter)
	if err != nil {
		return nil, err
	}
	view := &workeradmission.View{Scope: request, Head: committed, IssuedAt: issued, ExpiresAt: expires, Complete: true}
	for i, w := range c.Workers {
		if w.Worker == "" || i > 0 && c.Workers[i-1].Worker >= w.Worker || w.action() == 0 || !trialHexRef(w.Ref) {
			return nil, errTrialWorkers
		}
		view.Workers = append(view.Workers, workeradmission.Entry{
			Worker: w.Worker, Action: w.action(), OrderEpoch: w.Epoch, OrderSeq: w.Seq,
			OrderRef: w.Ref, ResidentOnly: w.ResidentOnly,
		})
	}
	return view, nil
}

func trialCurrent(t *testing.T, fx trialFixture, request workeradmission.Scope, name string) (trialCase, *workeradmission.View) {
	t.Helper()
	c := fx.need(t, name, "current")
	head, err := trialHead(c)
	if err != nil {
		t.Fatalf("%s: %s", name, trialErr(err))
	}
	view, err := trialVerify(request, head, fx.Scope, c)
	if err != nil {
		t.Fatalf("%s: %s", name, trialErr(err))
	}
	return c, view
}

func trialAnswer(v *workeradmission.View) workeradmission.Response {
	return workeradmission.Response{Kind: workeradmission.Current, Head: v.Head, View: v}
}

type trialStore struct {
	st    workeradmission.State
	found bool
}

func (s *trialStore) Load() (workeradmission.State, bool, error) { return s.st, s.found, nil }

func (s *trialStore) Save(st workeradmission.State) error {
	s.st, s.found = st, true
	return nil
}

// trialSession is one controller: its own scope, clock and stored state, and
// the reader built on them. restart builds a new reader on the same store.
type trialSession struct {
	t        *testing.T
	scope    workeradmission.Scope
	store    *trialStore
	now      time.Time
	r        *workeradmission.Reader
	channels int
}

func trialStart(t *testing.T, scope workeradmission.Scope, now time.Time) *trialSession {
	t.Helper()
	s := &trialSession{t: t, scope: scope, store: &trialStore{}, now: now}
	s.restart()
	return s
}

func (s *trialSession) restart() {
	s.t.Helper()
	r, err := workeradmission.New(workeradmission.Config{
		Scope:          s.scope,
		Reader:         trialReader,
		Store:          s.store,
		Rand:           rand.Reader,
		RequestTimeout: trialLimit,
		Now:            func() time.Time { return s.now },
		Denied:         func(string) bool { return false },
	})
	if err != nil {
		s.t.Fatalf("start the reader: %s", trialErr(err))
	}
	s.r = r
}

// open starts a read on a channel no earlier read used.
func (s *trialSession) open() workeradmission.Request {
	s.t.Helper()
	s.channels++
	req, err := s.r.Begin(fmt.Sprintf("trial-channel-%d", s.channels))
	if err != nil {
		s.t.Fatalf("begin a read: %s", trialErr(err))
	}
	return req
}

// bind addresses an answer as the pinned peer would on the request's own
// channel.
func (s *trialSession) bind(req workeradmission.Request, resp workeradmission.Response) workeradmission.Response {
	resp.Channel, resp.Peer, resp.Nonce, resp.Scope = req.Channel, trialReader, req.Nonce, s.scope
	return resp
}

func (s *trialSession) read(resp workeradmission.Response) error {
	s.t.Helper()
	return s.r.Apply(s.bind(s.open(), resp))
}

func (s *trialSession) want(step string, got, want error) {
	s.t.Helper()
	if want == nil && got != nil || want != nil && !errors.Is(got, want) {
		s.t.Fatalf("%s: got %s, want %s", step, trialErr(got), trialErr(want))
	}
}

func (s *trialSession) candidate(w trialWorker) workeradmission.Candidate {
	valid := workeradmission.Validity{NotBefore: s.now.Add(-time.Hour), NotAfter: s.now.Add(time.Hour)}
	return workeradmission.Candidate{
		Controller: s.scope, ControllerCert: valid,
		Worker: w.Worker, WorkerOperator: s.scope.Operator, WorkerCell: s.scope.Cell, WorkerCert: valid,
		OrderAction: w.action(), OrderRef: w.Ref, OrderEpoch: w.Epoch, OrderSeq: w.Seq,
	}
}

func (s *trialSession) admitted(step string, w trialWorker, residentOnly bool) workeradmission.Admission {
	s.t.Helper()
	a, err := s.r.Admit(s.candidate(w))
	s.want(step, err, nil)
	if a.Worker != w.Worker || a.OrderRef != w.Ref || a.OrderEpoch != w.Epoch || a.ResidentOnly != residentOnly {
		s.t.Fatalf("%s: admission does not record the order it was admitted on, resident-only %t", step, residentOnly)
	}
	return a
}

func (s *trialSession) refused(step string, w trialWorker, want error) {
	s.t.Helper()
	_, err := s.r.Admit(s.candidate(w))
	s.want(step, err, want)
}

func (s *trialSession) reviewed(step string, a workeradmission.Admission, residentOnly bool) {
	s.t.Helper()
	got, err := s.r.Review(a)
	s.want(step, err, nil)
	if got != residentOnly {
		s.t.Fatalf("%s: review says resident-only %t, want %t", step, got, residentOnly)
	}
}

// admitAll asks for a new link for every worker a case lists and returns the
// admissions: an assigned worker is admitted, a withdrawn one only with
// resident coverage and then for residents only.
func (s *trialSession) admitAll(step string, c trialCase) map[string]workeradmission.Admission {
	s.t.Helper()
	links := map[string]workeradmission.Admission{}
	for _, w := range c.Workers {
		if w.Action == "withdraw" && !w.ResidentOnly {
			s.refused(step, w, workeradmission.ErrNotAssigned)
			continue
		}
		links[w.Worker] = s.admitted(step, w, w.Action == "withdraw")
	}
	return links
}

// trialTampered checks that the stand-in verification refuses facts, keys and
// bytes that do not belong together, before any of them reaches the reader.
func trialTampered(t *testing.T, fx trialFixture, request workeradmission.Scope, first, next trialCase) {
	t.Helper()
	otherKey := strings.Repeat("0f", 32)
	for _, tc := range []struct {
		name   string
		edit   func(sc *trialScope, c *trialCase)
		reseal bool
		want   error
	}{
		{"changed worker facts", func(_ *trialScope, c *trialCase) { c.Workers[0].Seq++ }, false, errTrialBytes},
		{"worker facts of another case", func(_ *trialScope, c *trialCase) { c.Workers = next.Workers }, false, errTrialBytes},
		{"another controller key", func(sc *trialScope, _ *trialCase) { sc.ControllerKey = otherKey }, false, errTrialBytes},
		{"another team", func(sc *trialScope, _ *trialCase) { sc.Team += "-other" }, false, errTrialBytes},
		{"bytes of another case", func(_ *trialScope, c *trialCase) { c.ViewB64 = next.ViewB64 }, false, errTrialDigest},
		{"changed counters", func(_ *trialScope, c *trialCase) { c.Issuance++ }, false, errTrialHead},
		{"resealed for another controller key", func(sc *trialScope, _ *trialCase) { sc.ControllerKey = otherKey }, true, errTrialScope},
		{"resealed for another team", func(sc *trialScope, _ *trialCase) { sc.Team += "-other" }, true, errTrialScope},
		{"resealed with a repeated worker", func(_ *trialScope, c *trialCase) { c.Workers = append(c.Workers, c.Workers[0]) }, true, errTrialWorkers},
		{"resealed with null workers", func(_ *trialScope, c *trialCase) { c.Workers = nil }, true, errTrialWorkers},
		{"resealed with an unknown action", func(_ *trialScope, c *trialCase) { c.Workers[0].Action = "serve" }, true, errTrialWorkers},
	} {
		sc, c := fx.Scope, first
		c.Workers = slices.Clone(first.Workers)
		head, err := trialHead(c)
		if err != nil {
			t.Fatalf("%s: %s", tc.name, trialErr(err))
		}
		tc.edit(&sc, &c)
		if tc.reseal {
			if err = trialSeal(sc, &c); err != nil {
				t.Fatalf("%s: encode the changed case", tc.name)
			}
			if head, err = trialHead(c); err != nil {
				t.Fatalf("%s: %s", tc.name, trialErr(err))
			}
		}
		if _, err = trialVerify(request, head, sc, c); !errors.Is(err, tc.want) {
			t.Errorf("%s: verification gave %s, want %s", tc.name, trialErr(err), trialErr(tc.want))
		}
	}
	nextHead, err := trialHead(next)
	if err != nil {
		t.Fatalf("head of another case: %s", trialErr(err))
	}
	if _, err = trialVerify(request, nextHead, fx.Scope, first); !errors.Is(err, errTrialDigest) {
		t.Errorf("head of another case: verification gave %s, want %s", trialErr(err), trialErr(errTrialDigest))
	}
}

// trialRun takes one controller through the agreed sequence of answers.
func trialRun(t *testing.T, fx trialFixture) {
	t.Helper()
	t.Log("simulated preverified inputs: no signature, certificate or connection is checked, and no result here is evidence about a live issuer or link")

	scope := fx.Scope.scope()
	first, firstView := trialCurrent(t, fx, scope, "current-7-12")
	next, nextView := trialCurrent(t, fx, scope, "current-8-13")
	superseded := fx.need(t, "superseded-8", "superseded")
	fx.need(t, "recovery-unconfirmed", "recovery-unconfirmed")

	// before and after are one worker's orders: assigned at 7/12, withdrawn
	// with resident coverage at 8/13.
	var before, after trialWorker
	for _, w := range first.Workers {
		for _, x := range next.Workers {
			if w.Action == "assign" && x.Worker == w.Worker && x.Action == "withdraw" && x.ResidentOnly {
				before, after = w, x
			}
		}
	}
	if before.Worker == "" {
		t.Fatal("fixture has no worker assigned at 7/12 and withdrawn with resident coverage at 8/13")
	}
	if superseded.MinRevision != next.Revision || first.Revision >= next.Revision || first.Issuance >= next.Issuance {
		t.Fatal("fixture cases do not run 7/12, minimum 8, 8/13 in rising order")
	}

	trialTampered(t, fx, scope, first, next)

	s := trialStart(t, scope, firstView.IssuedAt.Add(time.Second))
	s.refused("cold start", before, workeradmission.ErrNoLiveRead)

	s.want("install 7/12", s.read(trialAnswer(firstView)), nil)
	links := s.admitAll("7/12", first)
	unlisted := before
	unlisted.Worker += "-unlisted"
	s.refused("7/12, worker not in the view", unlisted, workeradmission.ErrNotAssigned)
	otherOrder := before
	otherOrder.Seq++
	s.refused("7/12, another order sequence", otherOrder, workeradmission.ErrOrderMismatch)
	otherOrder = before
	otherOrder.Ref = after.Ref
	s.refused("7/12, another order reference", otherOrder, workeradmission.ErrOrderMismatch)
	for step, edit := range map[string]func(*workeradmission.Candidate){
		"7/12, another controller key": func(c *workeradmission.Candidate) { c.Controller.ControllerKey += "0f" },
		"7/12, another team":           func(c *workeradmission.Candidate) { c.Controller.Team += "-other" },
		"7/12, worker of another cell": func(c *workeradmission.Candidate) { c.WorkerCell += "-other" },
	} {
		c := s.candidate(before)
		edit(&c)
		_, err := s.r.Admit(c)
		s.want(step, err, workeradmission.ErrScope)
	}

	// Wrong peer, wrong channel, wrong challenge and replay change nothing,
	// and none of them uses up the outstanding request.
	req := s.open()
	genuine := s.bind(req, trialAnswer(firstView))
	forged := genuine
	forged.Peer = trialRelay
	s.want("answer from another peer", s.r.Apply(forged), workeradmission.ErrRequest)
	forged = genuine
	forged.Channel = "trial-channel-of-the-relay"
	s.want("answer on another channel", s.r.Apply(forged), workeradmission.ErrRequest)
	forged = genuine
	forged.Nonce[0] ^= 0xff
	s.want("answer to another challenge", s.r.Apply(forged), workeradmission.ErrRequest)
	s.want("genuine answer after refused ones", s.r.Apply(genuine), nil)
	s.want("the same answer again", s.r.Apply(genuine), workeradmission.ErrRequest)
	later := s.open()
	s.want("old answer on a later connection", s.r.Apply(genuine), workeradmission.ErrRequest)
	forged = genuine
	forged.Channel = later.Channel
	s.want("old challenge on the later channel", s.r.Apply(forged), workeradmission.ErrRequest)
	s.r.Abandon(later.Channel)
	s.admitted("after refused answers", before, false)

	// Silence is transport loss: the request ends and the decision stays.
	req = s.open()
	s.r.Abandon(req.Channel)
	s.want("answer after the channel closed", s.r.Apply(s.bind(req, trialAnswer(firstView))), workeradmission.ErrRequest)
	s.admitted("after transport loss with continuity", before, false)

	s.want("superseded, minimum 8", s.read(workeradmission.Response{Kind: workeradmission.Superseded, MinRevision: superseded.MinRevision}), nil)
	s.refused("after superseded", before, workeradmission.ErrSuperseded)
	if s.store.st.MinRevision != superseded.MinRevision {
		t.Fatal("after superseded: the minimum revision was not stored")
	}
	s.reviewed("admitted link after superseded", links[before.Worker], false)

	// Delayed answers: to a request a newer one replaced, 7/12 again on a
	// fresh request, and one that comes after the limit.
	req = s.open()
	newer := s.open()
	s.want("answer to a replaced request", s.r.Apply(s.bind(req, trialAnswer(firstView))), workeradmission.ErrRequest)
	s.want("delayed 7/12 on a fresh request", s.r.Apply(s.bind(newer, trialAnswer(firstView))), workeradmission.ErrStale)
	if nextView.IssuedAt.After(s.now) {
		s.now = nextView.IssuedAt
	}
	req = s.open()
	s.now = s.now.Add(trialLimit + time.Second)
	s.want("answer after the limit", s.r.Apply(s.bind(req, trialAnswer(nextView))), workeradmission.ErrRequest)
	if s.store.st.Bound != firstView.Head {
		t.Fatal("after delayed answers: the bound head moved")
	}
	s.refused("after delayed answers", before, workeradmission.ErrSuperseded)

	// 8/13 with its bytes missing binds the head and opens nothing.
	s.want("8/13 without bytes", s.read(workeradmission.Response{Kind: workeradmission.Current, Head: nextView.Head}), workeradmission.ErrNoPayload)
	if s.store.st.Bound != nextView.Head {
		t.Fatal("8/13 without bytes: the head was not stored")
	}
	s.refused("8/13 without bytes", after, workeradmission.ErrSuperseded)
	otherDigest := nextView.Head
	otherDigest.Digest[0] ^= 0xff
	s.want("8/13 with another digest", s.read(workeradmission.Response{Kind: workeradmission.Current, Head: otherDigest}), workeradmission.ErrConflict)
	s.want("8/13 head with the 7/12 facts", s.read(workeradmission.Response{Kind: workeradmission.Current, Head: nextView.Head, View: firstView}), workeradmission.ErrInvalidView)
	s.refused("8/13 not yet verified", after, workeradmission.ErrSuperseded)

	s.want("install verified 8/13", s.read(trialAnswer(nextView)), nil)
	resident := s.admitAll("8/13", next)[after.Worker]
	s.refused("8/13, the withdrawn worker's earlier order", before, workeradmission.ErrOrderMismatch)
	for _, w := range first.Workers {
		link, ok := links[w.Worker]
		if !ok {
			continue
		}
		i := slices.IndexFunc(next.Workers, func(x trialWorker) bool { return x.Worker == w.Worker })
		if i < 0 {
			_, err := s.r.Review(link)
			s.want("8/13, link of a removed worker", err, workeradmission.ErrNotAssigned)
			continue
		}
		s.reviewed("8/13, link admitted at 7/12", link, next.Workers[i].Action == "withdraw")
	}
	s.reviewed("8/13, link opened under the withdrawal", resident, true)

	// Restart, then silence: closed by the restart alone, with no recovery
	// hold, and an answer from another peer cannot set one.
	s.restart()
	s.refused("after restart", after, workeradmission.ErrNoLiveRead)
	s.reviewed("resident link after restart", resident, true)
	req = s.open()
	forged = s.bind(req, workeradmission.Response{Kind: workeradmission.RecoveryUnconfirmed})
	forged.Peer = trialRelay
	s.want("recovery-unconfirmed from another peer", s.r.Apply(forged), workeradmission.ErrRequest)
	s.r.Abandon(req.Channel)
	if s.store.st.NeedLiveRead {
		t.Fatal("after transport loss: a recovery hold was stored")
	}
	s.refused("after restart and transport loss", after, workeradmission.ErrNoLiveRead)
	s.want("fresh read of 8/13 after restart", s.read(trialAnswer(nextView)), nil)
	s.admitted("after the fresh read", after, true)

	// The authenticated recovery-unconfirmed answer is a stored hold that
	// outlives the channel and a restart, until a verified current read.
	s.want("recovery-unconfirmed", s.read(workeradmission.Response{Kind: workeradmission.RecoveryUnconfirmed}), nil)
	if !s.store.st.NeedLiveRead {
		t.Fatal("recovery-unconfirmed: the hold was not stored")
	}
	s.refused("recovery-unconfirmed", after, workeradmission.ErrRecoveryUnconfirmed)
	s.restart()
	s.refused("recovery-unconfirmed after restart", after, workeradmission.ErrRecoveryUnconfirmed)
	s.want("held, 8/13 without bytes", s.read(workeradmission.Response{Kind: workeradmission.Current, Head: nextView.Head}), workeradmission.ErrNoPayload)
	s.refused("held, 8/13 without bytes", after, workeradmission.ErrRecoveryUnconfirmed)
	req = s.open()
	forged = s.bind(req, trialAnswer(nextView))
	forged.Peer = trialRelay
	s.want("held, 8/13 from another peer", s.r.Apply(forged), workeradmission.ErrRequest)
	s.refused("held, 8/13 from another peer", after, workeradmission.ErrRecoveryUnconfirmed)
	s.want("held, verified 8/13", s.r.Apply(s.bind(req, trialAnswer(nextView))), nil)
	s.admitted("after the hold cleared", after, true)
	s.reviewed("resident link after the hold cleared", resident, true)

	// An answer or a view for another scope never installs.
	other := trialStart(t, scope, firstView.IssuedAt.Add(time.Second))
	forged = other.bind(other.open(), trialAnswer(firstView))
	forged.Scope.ControllerKey += "0f"
	other.want("answer for another controller key", other.r.Apply(forged), workeradmission.ErrScope)
	otherTeam := *firstView
	otherTeam.Scope.Team += "-other"
	other.want("view for another team", other.read(trialAnswer(&otherTeam)), workeradmission.ErrScope)
	if other.store.st.View != nil {
		t.Fatal("a view for another scope was stored")
	}

	if _, ok := fx.Cases["current-empty"]; ok {
		_, emptyView := trialCurrent(t, fx, scope, "current-empty")
		if len(emptyView.Workers) != 0 {
			t.Fatal("current-empty lists workers")
		}
		empty := trialStart(t, scope, emptyView.IssuedAt.Add(time.Second))
		empty.want("install the empty view", empty.read(trialAnswer(emptyView)), nil)
		empty.refused("empty view", before, workeradmission.ErrNotAssigned)
	}
}

// TestIssuerTrialReader runs the sequence on vectors another test produced.
// The file at trialEnv holds that one JSON object and nothing else.
func TestIssuerTrialReader(t *testing.T) {
	path := os.Getenv(trialEnv)
	if path == "" {
		t.Skipf("%s is not set", trialEnv)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the fixture: %v", err)
	}
	fx, err := trialParse(data)
	if err != nil {
		t.Fatal(err)
	}
	trialRun(t, fx)
}

func trialLocalCurrent(t *testing.T, sc trialScope, name string, revision, issuance uint64, issuedAt, notAfter string, workers []trialWorker) map[string]any {
	t.Helper()
	c := trialCase{Revision: revision, Issuance: issuance, IssuedAt: issuedAt, NotAfter: notAfter, Workers: workers}
	if err := trialSeal(sc, &c); err != nil {
		t.Fatalf("encode %s", name)
	}
	return map[string]any{
		"name": name, "status": "current", "revision": revision, "issuance": issuance,
		"view_b64": c.ViewB64, "sha256": c.SHA256, "issued_at": issuedAt, "not_after": notAfter, "workers": workers,
	}
}

// TestIssuerTrialLocalVectors runs the same sequence on vectors this test
// builds itself, so the path is exercised where no fixture is supplied. They
// follow this test's reading of the producer's shape and prove nothing about
// the producer.
func TestIssuerTrialLocalVectors(t *testing.T) {
	sc := trialScope{Operator: "trial-operator", Cell: "trial-cell", Team: "trial-team", ControllerKey: strings.Repeat("c0", 32), Epoch: 1}
	a := trialWorker{Worker: "trial-worker-a", Action: "assign", Epoch: 1, Seq: 1, Ref: strings.Repeat("a1", 32)}
	b := trialWorker{Worker: "trial-worker-b", Action: "assign", Epoch: 1, Seq: 2, Ref: strings.Repeat("b2", 32)}
	c := trialWorker{Worker: "trial-worker-c", Action: "assign", Epoch: 1, Seq: 3, Ref: strings.Repeat("c3", 32)}
	aGone := trialWorker{Worker: a.Worker, Action: "withdraw", Epoch: 1, Seq: 4, Ref: strings.Repeat("a4", 32), ResidentOnly: true}
	bGone := trialWorker{Worker: b.Worker, Action: "withdraw", Epoch: 1, Seq: 5, Ref: strings.Repeat("b5", 32)}
	data, err := json.Marshal(map[string]any{
		"scope": sc,
		"cases": []map[string]any{
			trialLocalCurrent(t, sc, "current-7-12", 7, 12, "2026-12-01T00:00:00Z", "2026-12-02T00:00:00Z", []trialWorker{a, b, c}),
			{"name": "superseded-8", "status": "superseded", "min_revision": 8},
			trialLocalCurrent(t, sc, "current-8-13", 8, 13, "2026-12-01T01:00:00Z", "2026-12-02T01:00:00Z", []trialWorker{aGone, bGone}),
			{"name": "recovery-unconfirmed", "status": "recovery-unconfirmed"},
			trialLocalCurrent(t, sc, "current-empty", 9, 14, "2026-12-01T02:00:00Z", "2026-12-02T02:00:00Z", []trialWorker{}),
		},
	})
	if err != nil {
		t.Fatalf("encode the local vectors: %v", err)
	}
	fx, err := trialParse(data)
	if err != nil {
		t.Fatal(err)
	}
	trialRun(t, fx)
}

func TestIssuerTrialMalformedFixture(t *testing.T) {
	for name, data := range map[string]string{
		"not an object":            `[]`,
		"a field beside the two":   `{"scope":{},"cases":[],"channel":"x"}`,
		"data after the object":    `{"scope":{},"cases":[]} {}`,
		"a case that is null":      `{"scope":{},"cases":[null]}`,
		"an unknown status":        `{"scope":{},"cases":[{"name":"x","status":"other"}]}`,
		"superseded with facts":    `{"scope":{},"cases":[{"name":"x","status":"superseded","min_revision":8,"workers":[]}]}`,
		"superseded with a head":   `{"scope":{},"cases":[{"name":"x","status":"superseded","min_revision":8,"issuance":13}]}`,
		"superseded, no minimum":   `{"scope":{},"cases":[{"name":"x","status":"superseded"}]}`,
		"unconfirmed with a head":  `{"scope":{},"cases":[{"name":"x","status":"recovery-unconfirmed","revision":8}]}`,
		"current without workers":  `{"scope":{},"cases":[{"name":"x","status":"current","revision":7,"issuance":12,"view_b64":"","sha256":"","issued_at":"","not_after":""}]}`,
		"a case with a nonce":      `{"scope":{},"cases":[{"name":"x","status":"recovery-unconfirmed","nonce":"00"}]}`,
		"a worker with an address": `{"scope":{},"cases":[{"name":"x","status":"current","revision":7,"issuance":12,"view_b64":"","sha256":"","issued_at":"","not_after":"","workers":[{"worker":"w","address":"x"}]}]}`,
		"a name used twice":        `{"scope":{},"cases":[{"name":"x","status":"recovery-unconfirmed"},{"name":"x","status":"recovery-unconfirmed"}]}`,
		"a case with no name":      `{"scope":{},"cases":[{"name":"","status":"recovery-unconfirmed"}]}`,
	} {
		if _, err := trialParse([]byte(data)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}
