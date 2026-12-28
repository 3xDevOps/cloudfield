package localfleet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// refusal is an answer that is not 200, as wire/docs/fleet.md has them.
type refusal struct {
	status int
	code   string
	err    error
}

func (r *refusal) Error() string { return r.err.Error() }
func (r *refusal) Unwrap() error { return r.err }

func malformed(err error) error { return &refusal{http.StatusBadRequest, "malformed", err} }
func denied(err error) error    { return &refusal{http.StatusForbidden, "denied", err} }
func conflict(err error) error  { return &refusal{http.StatusConflict, "conflict", err} }

// live is what a machine last reported, in this process.
type live struct {
	report fleetv1.Report
	at     time.Time
}

// Handler is the endpoints a joined machine calls. Every request carries
// the Caller ServeConn was given: one without is refused.
func (i *Issuer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+fleetv1.JoinPath, answer(fleetv1.MaxRequest, i.join))
	mux.HandleFunc("POST "+fleetv1.ReportPath, answer(fleetv1.MaxRequest, i.report))
	mux.HandleFunc("POST "+fleetlink.InventoryRequestPath, answer(fleetv1.MaxRequest, i.inventoryRequest))
	mux.HandleFunc("POST "+fleetlink.InventoryPartPath, answer(fleetv1.MaxRequest, i.inventoryPart))
	mux.HandleFunc("POST "+fleetlink.HeldChallengePath, answer(fleetv1.MaxRequest, i.heldChallenge))
	mux.HandleFunc("POST "+fleetlink.HeldSnapshotPath, answer(fleetlink.MaxHeldSnapshot, i.heldSnapshot))
	return mux
}

type call struct {
	Caller
	// host is the address the machine reached this server by, as its
	// request names it.
	host string
}

// answer reads a request of at most limit bytes into Req and writes what
// serve returns. Anything but a refusal that serve fails with is this
// server's own trouble: the machine asks again.
func answer[Req, Reply any](limit int64, serve func(context.Context, call, Req) (Reply, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var (
			req   Req
			reply any
			err   error
		)
		caller, known := r.Context().Value(callerKey{}).(Caller)
		if !known {
			err = denied(errors.New("the call came on no joined machine's connection"))
		} else if err = json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(&req); err != nil {
			err = malformed(err)
		} else {
			reply, err = serve(r.Context(), call{caller, r.Host}, req)
		}
		status := http.StatusOK
		if err != nil {
			var refused *refusal
			if !errors.As(err, &refused) {
				slog.Warn("localfleet: a joined machine's call was not answered", "machine", caller.Machine, "path", r.URL.Path, "error", err)
				refused = &refusal{http.StatusServiceUnavailable, "retry", errors.New("the main machine cannot answer now")}
			}
			status, reply = refused.status, fleetv1.ErrorBody{Error: refused.code, Reason: refused.Error()}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(reply)
	}
}

// member is the server's own record of the calling machine.
func (i *Issuer) member(ctx context.Context, id string) (Machine, error) {
	machines, err := i.cfg.Machines.List(ctx)
	if err != nil {
		return Machine{}, err
	}
	for _, m := range machines {
		if m.ID == id {
			return m, nil
		}
	}
	return Machine{}, denied(errors.New("this machine is not joined to the main machine"))
}

func (i *Issuer) inTime(at time.Time) error {
	now := i.cfg.Now()
	if off := at.Sub(now); off > signed.ClockTolerance || off < -signed.ClockTolerance {
		return malformed(fmt.Errorf("this machine's clock reads %s and the main machine's %s: they may be %s apart; turn on time synchronization on both",
			at.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339), signed.ClockTolerance))
	}
	return nil
}

// open reads doc, which the caller signed with its host key.
func (c call) open(doc string, kind signed.Kind, v any) error {
	payload, err := signed.Open(doc, kind, c.Key)
	if err == nil {
		err = signed.Decode(payload, v)
	}
	if err != nil {
		return denied(fmt.Errorf("%s: %w", kind, err))
	}
	return nil
}

func (i *Issuer) settings() fleetv1.Settings {
	return fleetv1.Settings{
		Profile: string(hostprobe.ProfileOwn), Targets: []string{}, BuildSHA256: i.cfg.Build, Release: i.cfg.Release, BrowserImage: i.cfg.BrowserImage, SessionImage: i.cfg.SessionImage, MinMicrocode: map[string]uint32{},
	}
}

// join enrols the calling machine, whose host connection is the credential:
// the token says nothing, and the proof only that the caller signs with the
// connection's own key. A machine enrolled before is answered the same.
func (i *Issuer) join(ctx context.Context, c call, req fleetv1.JoinRequest) (fleetv1.JoinReply, error) {
	none := fleetv1.JoinReply{}
	var proof fleetv1.WorkerJoin
	if err := c.open(req.Proof, signed.WorkerJoin, &proof); err != nil {
		return none, err
	}
	key := encodeKey(c.Key)
	credential := sha256.Sum256([]byte(req.Token))
	switch {
	case req.Version != fleetv1.Version || proof.Version != fleetv1.Version:
		return none, malformed(fmt.Errorf("the join is version %d and this server reads %d", req.Version, fleetv1.Version))
	case req.PublicKey != key || proof.PublicKey != key || proof.CredentialSHA256 != hex.EncodeToString(credential[:]):
		return none, denied(errors.New("the join is not for the key of this connection"))
	}
	if err := i.inTime(proof.IssuedAt.Time); err != nil {
		return none, err
	}
	if err := address(c.host); err != nil {
		return none, err
	}
	m, err := i.member(ctx, c.Machine)
	if err != nil {
		return none, err
	}
	if m.Gone != nil {
		return none, denied(errGone)
	}
	st, err := i.enrolled(m, c)
	if err != nil {
		return none, err
	}
	reply := fleetv1.JoinReply{
		WorkerID: m.ID, OperatorAnchor: encodeKey(i.Anchor()), MachineCertificate: st.Machines[m.ID].Certificate.Envelope, Settings: i.settings(),
	}
	for _, purpose := range purposes {
		reply.KeyCertificates = append(reply.KeyCertificates, st.KeyCertificates[purpose].Envelope)
	}
	return reply, nil
}

// addressEvery is how soon after a machine's last order one is signed for
// another address.
const addressEvery = time.Minute

var errGone = errors.New("this machine was removed from the main machine")

func address(host string) error {
	if name, port, err := net.SplitHostPort(host); err != nil || name == "" || port == "" || len(host) > 255 {
		return malformed(fmt.Errorf("the address %q this machine reached the main machine by is no name:port", host))
	}
	return nil
}

// enrolled brings what is issued to m up to date and returns the state it
// is in then, which nothing changes: a certificate for its key, and, once
// a person turned it on, the order to serve this server's team at the
// address it dials.
func (i *Issuer) enrolled(m Machine, c call) (*state, error) {
	i.mu.Lock()
	had := ""
	if old := i.st.Machines[m.ID]; old != nil {
		had = old.Certificate.Envelope
	}
	sources, err := i.commitLocked(func(s *state) error {
		e := s.Machines[m.ID]
		if e == nil {
			e = &machine{Key: encodeKey(c.Key)}
			s.Machines[m.ID] = e
		}
		switch {
		case e.WithdrawnAt != nil:
			return denied(errGone)
		case e.Key != encodeKey(c.Key):
			return denied(errors.New("this machine is enrolled with another key"))
		}
		now := i.cfg.Now()
		if err := s.certify(i.keys, m.ID, now); err != nil {
			return err
		}
		// Each order holds every machine's creates until the server's own
		// controller has read it, so an address that keeps changing is
		// taken once in a while and not at every call.
		ahead := now.Before(e.OrderedAt)
		settled := e.Order != "" && !ahead && now.Sub(e.OrderedAt) < addressEvery
		if c.host != "" && address(c.host) == nil && !settled {
			e.Address = c.host
		}
		if m.Mode == modeJoined || e.Address == "" || e.Order != "" && e.Ordered == e.Address && !ahead {
			return nil
		}
		return s.order(i.keys, m.ID, now)
	})
	st := i.st
	i.mu.Unlock()
	for _, s := range sources {
		s.reports.Changed()
	}
	if err != nil {
		return nil, err
	}
	if certificate := st.Machines[m.ID].Certificate.Envelope; certificate != had && i.renewed != nil {
		i.renewed(m.ID, certificate)
	}
	return st, nil
}

// report takes a machine's report and answers with everything issued to
// it. A certificate that ran out while the machine was away does not
// refuse it: the connection proved its key, and the reply renews it.
func (i *Issuer) report(ctx context.Context, c call, req fleetv1.ReportRequest) (fleetv1.ReportReply, error) {
	none := fleetv1.ReportReply{}
	var r fleetv1.Report
	if err := c.open(req.Report, signed.WorkerReport, &r); err != nil {
		return none, err
	}
	switch {
	case r.Version != fleetv1.Version:
		return none, malformed(fmt.Errorf("the report is version %d and this server reads %d", r.Version, fleetv1.Version))
	case req.WorkerID != c.Machine || r.WorkerID != c.Machine:
		return none, denied(errors.New("the report is of another machine than this connection's"))
	}
	if err := i.inTime(r.IssuedAt.Time); err != nil {
		return none, err
	}
	if err := i.issued(r.MachineCertificate, c); err != nil {
		return none, err
	}
	m, err := i.member(ctx, c.Machine)
	if err != nil {
		return none, err
	}
	if m.Gone != nil {
		// Withdrawn first where that is still owed, so that the machine is
		// answered with nothing it could go on under.
		if err = i.Withdraw(ctx, m.ID, *m.Gone, false); err != nil {
			return none, err
		}
		return none, denied(errGone)
	}
	i.mu.Lock()
	last := i.live[m.ID].report.Seq
	i.mu.Unlock()
	if r.Seq <= last {
		return none, conflict(fmt.Errorf("report %d came after report %d", r.Seq, last))
	}
	st, err := i.enrolled(m, c)
	if err != nil {
		return none, err
	}
	i.mu.Lock()
	was := i.live[m.ID].report
	i.live[m.ID] = live{report: r, at: i.cfg.Now()}
	i.mu.Unlock()
	if was.State != r.State || was.Reason != r.Reason {
		slog.Info("localfleet: a joined machine reports another state", "machine", m.ID, "name", m.Name, "state", r.State, "reason", r.Reason)
	}

	e, settings := st.Machines[m.ID], i.settings()
	reply := fleetv1.ReportReply{MachineCertificate: e.Certificate.Envelope, Settings: &settings}
	for _, purpose := range purposes {
		reply.Documents = append(reply.Documents,
			fleetv1.Document{Kind: signed.KeyCertificate, Envelope: st.KeyCertificates[purpose].Envelope},
			fleetv1.Document{Kind: signed.Floor, Envelope: st.Floors[purpose]})
	}
	reply.Documents = append(reply.Documents, fleetv1.Document{Kind: signed.DenyList, Envelope: st.DenyList})
	if e.assigned() {
		// Limits are of a team the machine serves, so they follow its order.
		reply.Documents = append(reply.Documents,
			fleetv1.Document{Kind: signed.ServeOrder, Envelope: e.Order},
			fleetv1.Document{Kind: signed.Limits, Envelope: st.Limits.Envelope})
	}
	return reply, nil
}

// issued refuses a machine certificate this issuer did not sign for the
// caller. It reads no date.
func (i *Issuer) issued(doc string, c call) error {
	var m fleetv1.MachineCertificate
	payload, err := signed.Open(doc, signed.MachineCertificate, i.keys.public(fleetv1.PurposeIdentity))
	if err == nil {
		err = signed.Decode(payload, &m)
	}
	if err != nil || m.WorkerID != c.Machine || m.PublicKey != encodeKey(c.Key) {
		return denied(errors.New("the report's machine certificate is not one the main machine issued to this machine"))
	}
	return nil
}

// heldLife is how long a machine may take from its challenge to its
// snapshot of what it holds.
const heldLife = 15 * time.Second

type heldAsk struct {
	Version           int    `json:"version"`
	Operator          string `json:"operator"`
	CellID            string `json:"cell_id"`
	WorkerID          string `json:"worker_id"`
	CertificateSHA256 string `json:"certificate_sha256"`
}

type heldChallenge struct {
	Version   int    `json:"version"`
	Challenge string `json:"challenge"`
}

type heldSnapshot struct {
	heldAsk
	Challenge string                 `json:"challenge"`
	Records   []fleetlink.HeldRecord `json:"records"`
}

func (i *Issuer) heldAsked(a heldAsk, c call) error {
	who, err := i.enrolment(c)
	if err != nil {
		return err
	}
	if a.Version != 1 || a.Operator != who.Operator || a.CellID != who.Cell || a.WorkerID != who.Worker || a.CertificateSHA256 != who.Certificate {
		return conflict(errors.New("the held status is of another enrolment than this machine's"))
	}
	return nil
}

func (i *Issuer) heldChallenge(_ context.Context, c call, a heldAsk) (heldChallenge, error) {
	if err := i.heldAsked(a, c); err != nil {
		return heldChallenge{}, err
	}
	value, err := randomHex()
	if err != nil {
		return heldChallenge{}, err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.upload(c.Machine).held = challenge{value, i.cfg.Now()}
	return heldChallenge{Version: 1, Challenge: value}, nil
}

// heldSnapshot takes what a machine still holds of a withdrawn team. A
// machine is withdrawn here only when it is gone, so none is expected.
func (i *Issuer) heldSnapshot(_ context.Context, c call, s heldSnapshot) (struct{}, error) {
	if err := i.heldAsked(s.heldAsk, c); err != nil {
		return struct{}{}, err
	}
	i.mu.Lock()
	u := i.upload(c.Machine)
	asked := u.held
	u.held = challenge{}
	i.mu.Unlock()
	if asked.value == "" || s.Challenge != asked.value || i.cfg.Now().Sub(asked.at) > heldLife {
		return struct{}{}, conflict(errors.New("the held status answers no challenge in force"))
	}
	if n := len(s.Records); n != 0 {
		slog.Warn("localfleet: a joined machine holds sessions no order covers", "machine", c.Machine, "sessions", n)
	}
	return struct{}{}, nil
}
