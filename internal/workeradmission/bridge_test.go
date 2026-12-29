package workeradmission

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/provision"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// The bridge is this package's end of a line exchange with a child process
// that reads the current view for a test. The child verifies the view's
// envelope, which this side takes on its word: that is the test's trust
// boundary. The four evidence documents are verified here, by Trust. One
// compact JSON object travels a line, with no null and no key that is
// unknown or repeated; a line that is anything else ends the exchange.

const bridgeLine = 131072

type bridgeRequest struct {
	ID      uint64       `json:"id"`
	Op      string       `json:"op"`
	Channel string       `json:"channel,omitempty"`
	Nonce   string       `json:"nonce,omitempty"`
	Scope   *storedScope `json:"scope,omitempty"`
}

type bridgeWorker struct {
	Worker       string `json:"worker"`
	Action       string `json:"action"`
	Epoch        uint64 `json:"epoch"`
	Seq          uint64 `json:"seq"`
	Ref          string `json:"ref"`
	ResidentOnly bool   `json:"resident_only"`
}

type bridgeView struct {
	IssuedAt signed.Time    `json:"issued_at"`
	NotAfter signed.Time    `json:"not_after"`
	Workers  []bridgeWorker `json:"workers"`
}

type bridgeEvidence struct {
	KeyCertificate  string `json:"key_certificate"`
	Floor           string `json:"floor"`
	TeamCertificate string `json:"team_certificate"`
	DenyList        string `json:"deny_list"`
}

// bridgeMessage is every line the child writes: the answer to one request,
// or an event.
type bridgeMessage struct {
	Event string `json:"event,omitempty"`

	ID      uint64 `json:"id,omitempty"`
	OK      bool   `json:"ok,omitempty"`
	Error   string `json:"error,omitempty"`
	Channel string `json:"channel,omitempty"`
	Peer    string `json:"peer,omitempty"`

	Scope       *storedScope    `json:"scope,omitempty"`
	Nonce       string          `json:"nonce,omitempty"`
	Status      string          `json:"status,omitempty"`
	Confirmed   bool            `json:"confirmed,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	Revision    uint64          `json:"revision,omitempty"`
	Issuance    uint64          `json:"issuance,omitempty"`
	SHA256      string          `json:"sha256,omitempty"`
	Envelope    string          `json:"envelope,omitempty"`
	View        *bridgeView     `json:"view,omitempty"`
	MinRevision uint64          `json:"min_revision,omitempty"`
	Evidence    *bridgeEvidence `json:"evidence,omitempty"`
}

// plain refuses a null and a repeated key anywhere in the next value.
func plain(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, _ := tok.(json.Delim)
	switch {
	case tok == nil:
		return errors.New("a null")
	case delim == '{':
		seen := map[string]bool{}
		for dec.More() {
			key, keyErr := dec.Token()
			if keyErr != nil {
				return keyErr
			}
			name, _ := key.(string)
			if seen[name] {
				return fmt.Errorf("key %q twice", name)
			}
			seen[name] = true
			if err = plain(dec); err != nil {
				return err
			}
		}
	case delim == '[':
		for dec.More() {
			if err = plain(dec); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = dec.Token()
	return err
}

func readLine(line []byte, v any) error {
	if err := plain(json.NewDecoder(bytes.NewReader(line))); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("more than one value on a line")
	}
	return nil
}

type bridge struct {
	scope Scope
	trust *Trust
	now   func() time.Time
	// review is Links.Review and changed Refresher.Invalidate.
	review  func()
	changed func()

	// write is held for one line.
	write sync.Mutex
	out   io.Writer

	mu      sync.Mutex
	next    uint64
	waiting map[uint64]chan bridgeMessage
	// ended is why the exchange is over, and nil while it goes on.
	ended error
	// signals counts the events and the end of the exchange.
	signals uint64
	// read is the answer to the latest read, begun at signal count begun.
	read  *bridgeMessage
	begun uint64
	// refused is why the evidence of that answer was not taken whole.
	refused error
}

// serve takes the child's lines until the exchange ends. Its end, like an
// event, holds: nothing the child said before it can be confirmed.
func (b *bridge) serve(in io.Reader) {
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 0, 4096), bridgeLine)
	var err error
	for err == nil && lines.Scan() {
		var m bridgeMessage
		if err = readLine(lines.Bytes(), &m); err != nil {
			break
		}
		switch {
		case m.Event == "changed" && m == (bridgeMessage{Event: "changed"}):
			b.mu.Lock()
			b.signals++
			b.mu.Unlock()
			b.changed()
		case m.Event != "":
			err = fmt.Errorf("event %q", m.Event)
		default:
			b.mu.Lock()
			c, asked := b.waiting[m.ID]
			delete(b.waiting, m.ID)
			b.mu.Unlock()
			switch {
			case !asked:
				err = fmt.Errorf("an answer to request %d, which is not outstanding", m.ID)
			case c != nil:
				c <- m
			}
		}
	}
	if err == nil {
		if err = lines.Err(); err == nil {
			err = io.EOF
		}
	}
	// The hold is raised before anyone learns the exchange ended, so no
	// caller goes on between the two.
	b.changed()
	b.mu.Lock()
	b.ended = fmt.Errorf("the exchange ended: %w", err)
	b.signals++
	waiting := b.waiting
	b.waiting = nil
	b.mu.Unlock()
	for _, c := range waiting {
		if c != nil {
			close(c)
		}
	}
	// Whoever waits for a signal is woken again now that the end shows.
	b.changed()
}

func (b *bridge) call(ctx context.Context, req bridgeRequest) (bridgeMessage, error) {
	c := make(chan bridgeMessage, 1)
	b.mu.Lock()
	if b.ended != nil {
		b.mu.Unlock()
		return bridgeMessage{}, b.ended
	}
	b.next++
	req.ID = b.next
	b.waiting[req.ID] = c
	b.mu.Unlock()
	line, err := json.Marshal(req)
	if err != nil {
		return bridgeMessage{}, err
	}
	b.write.Lock()
	_, err = b.out.Write(append(line, '\n'))
	b.write.Unlock()
	if err != nil {
		return bridgeMessage{}, fmt.Errorf("write to the exchange: %w", err)
	}
	select {
	case m, ok := <-c:
		switch {
		case !ok:
			b.mu.Lock()
			defer b.mu.Unlock()
			return bridgeMessage{}, b.ended
		case !m.OK:
			return bridgeMessage{}, fmt.Errorf("the child answered %s with error %q", req.Op, m.Error)
		}
		return m, nil
	case <-ctx.Done():
		// The answer may still come: it is then dropped, and is no fault
		// of the child's.
		b.mu.Lock()
		if _, waiting := b.waiting[req.ID]; waiting {
			b.waiting[req.ID] = nil
		}
		b.mu.Unlock()
		return bridgeMessage{}, ctx.Err()
	}
}

// omits reports a deny list that verifies, is newer than the one the Trust
// holds, and names less. A child that started again knows nothing of what
// an earlier one saw; in this exchange a held denial is lifted by nothing.
func (b *bridge) omits(e Evidence) error {
	t := b.trust
	t.mu.Lock()
	defer t.mu.Unlock()
	held := t.st.DenyList
	if held == nil {
		return nil
	}
	c, err := t.keyCertificate(e.KeyCertificate)
	if err != nil {
		return nil
	}
	key, err := provision.ParseKey(c.PublicKey)
	if err != nil {
		return nil
	}
	d, err := t.denyList(e.DenyList, key, b.now())
	if err != nil || d.Seq <= held.Seq {
		return nil
	}
	for _, names := range [][2][]string{{held.Workers, d.Workers}, {held.Controllers, d.Controllers}, {held.Teams, d.Teams}} {
		for _, name := range names[0] {
			if !slices.Contains(names[1], name) {
				return fmt.Errorf("deny list %d omits %s, which list %d names", d.Seq, name, held.Seq)
			}
		}
	}
	return nil
}

func hexOf(s string, size int) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == size && hex.EncodeToString(b) == s
}

// dial is RefresherConfig.Dial.
func (b *bridge) dial(ctx context.Context) (Exchange, error) {
	b.mu.Lock()
	begun := b.signals
	b.read = nil
	b.mu.Unlock()
	m, err := b.call(ctx, bridgeRequest{Op: "begin"})
	if err != nil {
		return nil, err
	}
	if !hexOf(m.Channel, 32) || m.Peer == "" {
		return nil, errors.New("the child began with no channel or peer")
	}
	return &bridged{b: b, channel: m.Channel, peer: m.Peer, begun: begun}, nil
}

type bridged struct {
	b             *bridge
	channel, peer string
	begun         uint64
}

func (x *bridged) Channel() string { return x.channel }
func (x *bridged) Peer() string    { return x.peer }

func (x *bridged) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := x.b.call(ctx, bridgeRequest{Op: "end", Channel: x.channel})
	return err
}

func count(n uint64) bool { return n >= 1 && n <= math.MaxInt64 }

// Current sends the one read of this connection. Evidence that came with
// the answer is put in force before anything else, whatever the answer is
// and whether or not it is confirmed.
func (x *bridged) Current(ctx context.Context, q Query) (Answer, error) {
	b := x.b
	scope := storedScope(q.Scope)
	m, err := b.call(ctx, bridgeRequest{Op: "read", Channel: q.Channel, Nonce: hex.EncodeToString(q.Nonce[:]), Scope: &scope})
	if err != nil {
		return Answer{}, err
	}
	if m.Scope == nil || Scope(*m.Scope) != q.Scope || m.Channel != q.Channel || m.Nonce != hex.EncodeToString(q.Nonce[:]) {
		return Answer{}, errors.New("the child's answer is to another request")
	}
	var refused error
	if e := m.Evidence; e != nil {
		// A list that drops what the list held names is kept from the
		// Trust: the floor and key beside it are still taken.
		given := Evidence(*e)
		omitted := b.omits(given)
		if omitted != nil {
			given.DenyList = ""
		}
		restricted, applyErr := b.trust.Apply(given, b.now())
		if restricted {
			b.review()
		}
		refused = errors.Join(omitted, applyErr)
	}
	ans := Answer{Query: q, Envelope: m.Envelope, MinRevision: m.MinRevision}
	switch m.Status {
	case "current":
		ans.Kind = Current
		ans.Head = Head{Revision: m.Revision, Issuance: m.Issuance}
		if !count(m.Revision) || !count(m.Issuance) || !hexOf(m.SHA256, len(ans.Head.Digest)) || m.MinRevision != 0 {
			return Answer{}, errors.New("the child's current answer has no whole head")
		}
		_, _ = hex.Decode(ans.Head.Digest[:], []byte(m.SHA256))
	case "superseded":
		ans.Kind = Superseded
		if !count(m.MinRevision) || m.View != nil || m.Envelope != "" {
			return Answer{}, errors.New("the child's superseded answer is not a floor alone")
		}
	case "recovery-unconfirmed":
		ans.Kind = RecoveryUnconfirmed
		if m.View != nil || m.Envelope != "" || m.MinRevision != 0 || m.Revision != 0 {
			return Answer{}, errors.New("the child's recovery-unconfirmed answer carries facts")
		}
	default:
		return Answer{}, fmt.Errorf("the child answered with status %q", m.Status)
	}
	b.mu.Lock()
	b.read, b.begun, b.refused = &m, x.begun, refused
	b.mu.Unlock()
	return ans, nil
}

// confirm is RefresherConfig.Confirm: the child confirmed this very answer,
// its evidence was taken whole, and nothing was signalled and the exchange
// did not end since the connection began.
func (b *bridge) confirm(_ context.Context, a Answer) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := b.read
	switch {
	case b.ended != nil:
		return b.ended
	case m == nil || m.Envelope != a.Envelope:
		return errors.New("no answer of this read to confirm")
	case b.signals != b.begun:
		return errors.New("a change was signalled since this read began")
	case m.Evidence == nil:
		return errors.New("the view came with no evidence")
	case b.refused != nil:
		return fmt.Errorf("the evidence beside the view was not taken whole: %w", b.refused)
	case !m.Confirmed:
		return fmt.Errorf("the child did not confirm the view: %s", m.Reason)
	}
	return nil
}

// open is RefresherConfig.Open: the view the child verified for exactly
// these bytes.
func (b *bridge) open(envelope string, _ time.Time) (*View, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := b.read
	if m == nil || m.View == nil || m.Envelope != envelope {
		return nil, errors.New("the child verified no view for these bytes")
	}
	v := &View{
		Scope: b.scope, Head: Head{Revision: m.Revision, Issuance: m.Issuance},
		IssuedAt: m.View.IssuedAt.Time, ExpiresAt: m.View.NotAfter.Time, Complete: true,
	}
	for _, w := range m.View.Workers {
		e := Entry{Worker: w.Worker, OrderEpoch: w.Epoch, OrderSeq: w.Seq, OrderRef: w.Ref, ResidentOnly: w.ResidentOnly}
		switch w.Action {
		case "assign":
			e.Action = Assign
		case "withdraw":
			e.Action = Withdraw
		default:
			return nil, fmt.Errorf("worker %s has action %q", w.Worker, w.Action)
		}
		v.Workers = append(v.Workers, e)
	}
	return v, nil
}
