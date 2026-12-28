package server

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// A synthetic worker serves a frozen state disk over the same admitted
// link as its numbered pause and resume. Only the worker end is simulated.
func TestAWorkerSessionSleepsWithItsStateAndWakesInPlace(t *testing.T) {
	for _, tc := range []struct {
		name, lose, calls string
		exports           int32
	}{
		{"saved", "", "create boot pause resume", 1},
		{"interrupted export", "", "create boot pause resume", 3},
		{"lost pause answer", "pause", "create boot pause pause resume", 1},
		{"lost resume answer", "resume", "create boot pause resume resume", 1},
		{"pause after lost resume", "resume", "create boot pause resume resume pause resume", 2},
		{"recovered pause", "", "create boot pause resume", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fail := tc.name == "interrupted export"
			c := newRunningLinkCase(t)
			ctx, s := c.ctx, c.e.s
			h := s.hosts().(vm.SessionSleeper)
			at := vm.HostRun{Run: c.id, Host: "w0", Generation: 1}
			before, runErr := s.db.GetRun(ctx, c.run)
			if runErr != nil {
				t.Fatal(runErr)
			}
			r, ok, reservationErr := s.placer.Reservation(c.id, 1)
			if reservationErr != nil || !ok {
				t.Fatalf("reservation: %v, %v", ok, reservationErr)
			}
			data := strings.Repeat("a saved conversation\n", 300)
			digest := sha256.Sum256([]byte(data))
			var exports atomic.Int32
			var refuse atomic.Bool
			refuse.Store(fail)
			c.lost.set(func(l *linkEnd) {
				l.loseAnswer = tc.lose
				l.export = func(nc ssh.NewChannel, ask linkwire.ExportAsk) {
					exports.Add(1)
					if ask.Run != c.id || ask.Generation != 1 || ask.Create != r.Request.CreateID || ask.Epoch != 3 || ask.Kind != int(fleetsession.ExportFrozen) || refuse.Load() {
						_ = nc.Reject(ssh.Prohibited, "no frozen disk")
						return
					}
					ch, requests, err := nc.Accept()
					if err != nil {
						return
					}
					defer func() { _ = ch.Close() }()
					go ssh.DiscardRequests(requests)
					raw, err := json.Marshal(linkwire.ExportHeader{
						Kind: ask.Kind, StateName: s.state.Dir, StateTarget: s.state.Target, Instance: "vm", Size: int64(len(data)),
						Inventory: workerrelease.Inventory{Worker: "w0", Booted: true, Wake: 1, Disk: digest},
					})
					if err != nil || binary.Write(ch, binary.BigEndian, uint32(len(raw))) != nil {
						return
					}
					if _, err = ch.Write(raw); err != nil {
						return
					}
					lines := bufio.NewReader(ch)
					line, err := linkwire.ReadExportLine(lines)
					if err == nil && line.Body {
						if _, err = io.WriteString(ch, data); err != nil {
							return
						}
						line, err = linkwire.ReadExportLine(lines)
					}
					if err == nil && line.OK {
						_, _ = ch.Write([]byte{linkwire.ExportEnded})
					}
				}
			})
			if err := h.WakeSession(ctx, at, 0); err == nil {
				t.Fatal("resumed a session that never slept")
			}
			wrong := at
			wrong.Generation++
			if _, err := h.SleepSession(ctx, wrong); err == nil {
				t.Fatal("slept a different generation")
			}
			saved, err := h.SleepSession(ctx, at)
			if fail || tc.lose == "pause" {
				if !errors.Is(err, runtime.ErrHaltPending) || saved != 0 {
					t.Fatalf("unfinished sleep: %d, %v", saved, err)
				}
			} else if err != nil || saved == 0 {
				t.Fatalf("pause: %d, %v", saved, err)
			}
			if fail {
				if err = h.WakeSession(ctx, at, saved); err == nil {
					t.Fatal("woke without the owed disk")
				}
				if points, pointsErr := s.db.StatePoints(ctx, c.run); pointsErr != nil || len(points) != 0 {
					t.Fatalf("after interruption: %v, %v", points, pointsErr)
				}
				refuse.Store(false)
			}
			if tc.name == "recovered pause" {
				saved = 0
			}
			wrong = at
			wrong.Host = "w1"
			if err = h.WakeSession(ctx, wrong, saved); err == nil {
				t.Fatal("woke on another worker")
			}
			if calls, _ := c.lost.took(); calls != "create boot pause" {
				t.Fatalf("before wake: %s", calls)
			}
			if tc.lose == "resume" && h.WakeSession(ctx, at, saved) == nil {
				t.Fatal("a lost answer was accepted")
			}
			wantCalls := 2
			if tc.name == "pause after lost resume" {
				if saved, err = h.SleepSession(ctx, at); err != nil || saved == 0 {
					t.Fatalf("pause after lost resume: %d, %v", saved, err)
				}
				wantCalls = 4
			}
			if err = h.WakeSession(ctx, at, saved); err != nil {
				t.Fatal(err)
			}
			if count, countErr := s.db.WorkerCallCount(ctx, c.run, 1); countErr != nil || count != wantCalls {
				t.Fatalf("worker call records: %d, %v", count, countErr)
			}
			points, err := s.db.StatePoints(ctx, c.run)
			if err != nil || len(points) != 1 {
				t.Fatalf("kept points: %v, %v", points, err)
			}
			p := points[0]
			if p.Disk != digest || p.Size != int64(len(data)) || p.Generation != 1 || p.Wake != 1 || p.Live || p.Clean {
				t.Fatalf("wrong point: %+v", p)
			}
			if err = s.recovery.CheckState(ctx, p); err != nil {
				t.Fatal(err)
			}
			if exports.Load() != tc.exports {
				t.Fatalf("%d exports", exports.Load())
			}
			if calls, stages := c.lost.took(); calls != tc.calls || len(stages) != 1 {
				t.Fatalf("calls %s, %d stages", calls, len(stages))
			}
			if calls, stages := c.taking.took(); calls != "" || len(stages) != 0 {
				t.Fatalf("second worker took %s and %d stages", calls, len(stages))
			}
			after, err := s.db.GetRun(ctx, c.run)
			if err != nil || after.MemberID != before.MemberID || after.Machine != "w0" || after.VMGeneration != 1 {
				t.Fatalf("changed placement or member: %v", err)
			}
			if got := askStream(t, c.lostEnd, "after sleep"); got != "coord:after sleep" {
				t.Fatalf("original stream: %q", got)
			}
		})
	}
}

func TestWorkerSleepReplayFindsARolledBackPause(t *testing.T) {
	c := newRunningLinkCase(t)
	h := c.e.s.hosts().(vm.SessionSleeper)
	at := vm.HostRun{Run: c.id, Host: "w0", Generation: 1}
	c.lost.set(func(l *linkEnd) { l.loseAnswer = "pause"; l.failPause = true })
	if _, err := h.SleepSession(c.ctx, at); !errors.Is(err, runtime.ErrHaltPending) {
		t.Fatalf("lost pause: %v", err)
	}
	if err := h.WakeSession(c.ctx, at, 0); err == nil {
		t.Fatal("accepted a rollback without observing the guest")
	}
	c.lost.set(func(l *linkEnd) {
		l.listed = []*hostpb.VMState{{RunId: c.id, Generation: 1, Booted: true, UnitActive: true}}
	})
	if err := h.WakeSession(c.ctx, at, 0); err != nil {
		t.Fatalf("the guest runs again: %v", err)
	}
	if calls, _ := c.lost.took(); calls != "create boot pause pause" {
		t.Fatalf("calls: %s", calls)
	}
}
