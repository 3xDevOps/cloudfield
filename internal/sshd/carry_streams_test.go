package sshd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// outputPTY is the fake PTY whose session writes what out carries while
// attached; a refused write ends the attach with the error, as the PTY
// host does.
type outputPTY struct {
	*fakePTY
	out chan []byte
}

func (p *outputPTY) Attach(ctx context.Context, key ptyhost.SessionKey, client ptyhost.AttachClient, conn io.ReadWriter, resize <-chan [2]uint) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	failed := make(chan error, 1)
	go func() {
		for {
			select {
			case b := <-p.out:
				if _, err := conn.Write(b); err != nil {
					failed <- err
					cancel()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	err := p.fakePTY.Attach(ctx, key, client, conn, resize)
	select {
	case werr := <-failed:
		return werr
	default:
		return err
	}
}

type carriedStreamEnv struct {
	*liftEnv
	acpRun    *domain.Run
	pty       *outputPTY
	line      string
	outsiders []struct {
		name string
		id   domain.MemberID
	}
}

// newCarriedStreamEnv has the owner's terminal session and ACP session,
// another member, a workspace admin who is not the owner, and a member
// who holds the control lease of both sessions.
func newCarriedStreamEnv(t *testing.T) *carriedStreamEnv {
	t.Helper()
	c := &carriedStreamEnv{liftEnv: newLiftEnv(t), line: fmt.Sprintf(carry.HiddenLine, "Ada")}
	c.pty = &outputPTY{fakePTY: c.testEnv.pty, out: make(chan []byte)}
	c.srv.cfg.PTY = c.pty
	c.acpRun = &domain.Run{WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := c.store.CreateRun(t.Context(), c.acpRun); err != nil {
		t.Fatal(err)
	}
	_, cy := addMember(t, c.testEnv, "Cy", domain.RoleCollaborator, false)
	_, bo := addMember(t, c.testEnv, "Bo", domain.RoleAdmin, false)
	_, di := addMember(t, c.testEnv, "Di", domain.RoleCollaborator, false)
	for _, run := range []domain.RunID{c.run.ID, c.acpRun.ID} {
		if _, _, err := c.srv.cfg.Control.Acquire(string(run), string(di.ID), "di-tab", false); err != nil {
			t.Fatal(err)
		}
	}
	c.outsiders = []struct {
		name string
		id   domain.MemberID
	}{{"another member", cy.ID}, {"a workspace admin who is not the owner", bo.ID}, {"a member who controls the session", di.ID}}
	return c
}

func (c *carriedStreamEnv) carry(t *testing.T, run domain.RunID) {
	t.Helper()
	if _, err := c.db.SetCarriedTree(t.Context(), store.CarryWrite{Member: c.member.ID, Run: run, To: store.CarriedCarried,
		Source: store.CarrySourcePerson, Device: "dev-test", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func (c *carriedStreamEnv) attach(t *testing.T, local *Local, framed bool) (*LocalTerminal, protocol.AttachResponse, error) {
	t.Helper()
	term, ack, err := local.Attach(t.Context(), protocol.AttachRequest{
		RunID: string(c.run.ID), ReadOnly: true, Framed: framed, Cols: 80, Rows: 24,
	})
	if term != nil {
		t.Cleanup(func() { _ = term.Close() })
	}
	return term, ack, err
}

// eachKind runs f with each member reading as a person, whom no stream
// refuses, then as their Assistant, which reads only its owner's.
func eachKind(t *testing.T, f func(t *testing.T, agent bool, local func(*carriedStreamEnv, domain.MemberID) *Local)) {
	t.Run("person", func(t *testing.T) {
		f(t, false, func(c *carriedStreamEnv, m domain.MemberID) *Local { return c.srv.Local(m) })
	})
	t.Run("agent", func(t *testing.T) {
		f(t, true, func(c *carriedStreamEnv, m domain.MemberID) *Local { return c.srv.AssistantLocal(m) })
	})
}

func TestCarriedAttachRefusesOnlyAnOutsideAgent(t *testing.T) {
	eachKind(t, func(t *testing.T, agent bool, local func(*carriedStreamEnv, domain.MemberID) *Local) {
		c := newCarriedStreamEnv(t)
		c.testEnv.pty.replay = []byte("before the mark")
		c.carry(t, c.run.ID)
		reads := func(who string, member domain.MemberID) {
			term, ack, err := c.attach(t, local(c, member), false)
			if err != nil || ack.Replay != len("before the mark") {
				t.Fatalf("%s attaches: %+v, %v", who, ack, err)
			}
			replay := make([]byte, ack.Replay)
			if _, err = io.ReadFull(term, replay); err != nil || string(replay) != "before the mark" {
				t.Fatalf("%s's replay %q: %v", who, replay, err)
			}
		}
		for _, o := range c.outsiders {
			if !agent {
				reads(o.name, o.id)
				continue
			}
			if _, ack, err := c.attach(t, local(c, o.id), false); err == nil || ack.Code != protocol.CodeDenied || ack.Error != c.line {
				t.Errorf("%s attaches: %+v, %v", o.name, ack, err)
			}
		}
		reads("the owner", c.member.ID)
	})
}

func TestCarriedAttachClosesOnAnOutsideAgent(t *testing.T) {
	eachKind(t, func(t *testing.T, agent bool, local func(*carriedStreamEnv, domain.MemberID) *Local) {
		for _, framed := range []bool{false, true} {
			t.Run(fmt.Sprintf("framed=%v", framed), func(t *testing.T) {
				c := newCarriedStreamEnv(t)
				term, _, err := c.attach(t, local(c, c.outsiders[0].id), framed)
				if err != nil {
					t.Fatal(err)
				}
				tr := &protocol.TerminalReader{Reader: term}
				read := func(p []byte) (int, error) {
					if !framed {
						return term.Read(p)
					}
					n, _, err := tr.Read(p)
					return n, err
				}
				output := func(text string) {
					t.Helper()
					c.pty.out <- []byte(text)
					got := make([]byte, len(text))
					if _, err := io.ReadFull(readerFunc(read), got); err != nil || string(got) != text {
						t.Fatalf("output %q: %v", got, err)
					}
				}
				output("before the mark")
				c.carry(t, c.run.ID)
				if !agent {
					output("after the mark")
					return
				}
				c.pty.out <- []byte("after the mark")
				var rest []byte
				buf := make([]byte, 256)
				var exit *protocol.RemoteExitError
				for {
					n, rerr := read(buf)
					rest = append(rest, buf[:n]...)
					if framed && tr.Control != nil {
						if tr.Control.Code != protocol.CodeDenied || tr.Control.Error != c.line {
							t.Fatalf("control record %+v", tr.Control)
						}
						rest = append(rest, tr.Control.Error...)
					}
					if rerr != nil {
						if !errors.As(rerr, &exit) || exit.Status != 1 {
							t.Fatalf("stream end: %v", rerr)
						}
						break
					}
				}
				want := c.line + "\r\n"
				if framed {
					want = c.line
				}
				if string(rest) != want {
					t.Fatalf("after the mark the outsider reads %q, want %q", rest, want)
				}
			})
		}
	})
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestCarriedACPStreamRefusesOnlyAnOutsideAgent(t *testing.T) {
	eachKind(t, func(t *testing.T, agent bool, local func(*carriedStreamEnv, domain.MemberID) *Local) {
		c := newCarriedStreamEnv(t)
		c.runs.acpStream = scheduler.ACPStream{Replay: []acphost.Item{{Seq: 1, Kind: acphost.KindTurnStart}}, Items: make(chan acphost.Item)}
		c.carry(t, c.acpRun.ID)
		reads := func(who string, member domain.MemberID) {
			stream, ack, err := local(c, member).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(c.acpRun.ID)})
			if err != nil || ack.Replay != 1 {
				t.Fatalf("%s opens the stream: %+v, %v", who, ack, err)
			}
			defer func() { _ = stream.Close() }()
			if f := readFrames(t, bufio.NewReader(stream), 1)[0]; f.Seq != 1 {
				t.Fatalf("%s's replay %+v", who, f)
			}
		}
		for _, o := range c.outsiders {
			if !agent {
				reads(o.name, o.id)
				continue
			}
			_, ack, err := local(c, o.id).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(c.acpRun.ID)})
			if err == nil || ack.Code != protocol.CodeDenied || ack.Error != c.line {
				t.Errorf("%s opens the stream: %+v, %v", o.name, ack, err)
			}
		}
		reads("the owner", c.member.ID)
	})
}

func TestCarriedACPStreamClosesOnAnOutsideAgent(t *testing.T) {
	eachKind(t, func(t *testing.T, agent bool, local func(*carriedStreamEnv, domain.MemberID) *Local) {
		c := newCarriedStreamEnv(t)
		live := make(chan acphost.Item)
		c.runs.acpStream = scheduler.ACPStream{Items: live}
		stream, _, err := local(c, c.outsiders[0].id).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(c.acpRun.ID)})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = stream.Close() }()
		r := bufio.NewReader(stream)
		live <- acphost.Item{Seq: 1, Kind: acphost.KindTurnStart}
		if f := readFrames(t, r, 1)[0]; f.Seq != 1 {
			t.Fatalf("frame before the mark %+v", f)
		}
		c.carry(t, c.acpRun.ID)
		live <- acphost.Item{Seq: 2, Kind: acphost.KindTurnEnd, StopReason: "after the mark"}
		if !agent {
			if f := readFrames(t, r, 1)[0]; f.Seq != 2 || !strings.Contains(string(f.Item), "after the mark") {
				t.Fatalf("frame after the mark %+v", f)
			}
			return
		}
		line, err := protocol.ReadLine(r)
		if err != nil {
			t.Fatal(err)
		}
		var ctl protocol.DashAttachControl
		if err = json.Unmarshal(line, &ctl); err != nil || ctl.Code != protocol.CodeDenied || ctl.Error != c.line || strings.Contains(string(line), "after the mark") {
			t.Fatalf("after the mark the outsider reads %s (%v)", line, err)
		}
		var exit *protocol.RemoteExitError
		if _, err = r.ReadByte(); !errors.As(err, &exit) || exit.Status != 1 {
			t.Fatalf("stream end: %v", err)
		}
	})
}
