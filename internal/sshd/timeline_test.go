package sshd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/timeline"
)

// TestHandoffAndWorkspaceTimeline drives the acceptance path of  the
// way a user does: an owner hands a live run to a teammate, ownership and
// attribution follow without the agent being touched, and the workspace
// timeline shows the whole history, filters per member, and exports as
// JSONL that parses back into the same events.
func TestHandoffAndWorkspaceTimeline(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	log, err := events.OpenSQLiteLog(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatalf("event log: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })
	bus, err := events.NewInProc(ctx, log)
	if err != nil {
		t.Fatalf("bus: %v", err)
	}
	t.Cleanup(func() { _ = bus.Close() })

	e := newTestEnv(t, func(c *Config) {
		c.Bus = bus
		c.Services.Timeline = timeline.NewReader(log)
	})
	_, grace := addMember(t, e, "Grace", domain.RoleCollaborator, false)

	publish := func(actor domain.MemberID, payload events.Payload) {
		t.Helper()
		if _, perr := bus.Publish(ctx, events.Event{
			WorkspaceID: e.ws.ID, RunID: e.run.ID, ActorID: actor, Payload: payload,
		}); perr != nil {
			t.Fatalf("publish %s: %v", payload.EventType(), perr)
		}
	}
	// History before the handoff: the run started, and a diff snapshot the
	// curated feed must leave out.
	publish("", events.RunStatusPayload{From: domain.RunQueued, To: domain.RunRunning})
	publish("", events.RunDiffPayload{Files: []events.FileDiffStat{{Path: "main.go", Additions: 3}}})

	// The owner hands the live run to Grace.
	ada := controlClient(t, e)
	if err = ada.Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
		RunID: string(e.run.ID), ToMemberID: string(grace.ID),
	}, nil); err != nil {
		t.Fatalf("run.handoff: %v", err)
	}

	// Ownership moved and the agent was never interrupted: the run is
	// still running, and the only thing the scheduler was asked for is the
	// attribution bookkeeping - the outgoing owner joins the run's
	// steerers, and its container's co-author list is rewritten.
	moved, err := e.store.GetRun(ctx, e.run.ID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if moved.MemberID != grace.ID {
		t.Fatalf("owner = %q, want %q", moved.MemberID, grace.ID)
	}
	if moved.Status != domain.RunRunning {
		t.Fatalf("status = %q, want running", moved.Status)
	}
	want := fmt.Sprintf("handoff-operation:%s:%s", e.run.ID, e.member.ID)
	if calls := e.runs.Calls(); len(calls) != 1 || calls[0] != want {
		t.Fatalf("handoff asked the scheduler for %v, want only %q", calls, want)
	}

	// Attribution follows the owner: the run now lists under Grace only.
	runsOf := func(member domain.MemberID) []string {
		t.Helper()
		var res protocol.RunListResult
		if lerr := ada.Call(protocol.MethodRunList, protocol.RunListParams{MemberID: string(member)}, &res); lerr != nil {
			t.Fatalf("run.list: %v", lerr)
		}
		ids := make([]string, 0, len(res.Runs))
		for _, r := range res.Runs {
			ids = append(ids, r.ID)
		}
		return ids
	}
	if got := runsOf(grace.ID); len(got) != 1 || got[0] != string(e.run.ID) {
		t.Fatalf("runs of the new owner = %v, want [%s]", got, e.run.ID)
	}
	if got := runsOf(e.member.ID); len(got) != 0 {
		t.Fatalf("runs of the previous owner = %v, want none", got)
	}

	// Grace steers the run she now owns.
	publish(grace.ID, events.TimelinePayload{Kind: events.TimelineSteer, Message: "keep going"})

	all := readTimeline(t, ada, protocol.WorkspaceTimelineParams{WorkspaceID: string(e.ws.ID)})
	if types := eventTypes(all); !slices.Equal(types, []string{"run.status", "workspace.timeline", "workspace.timeline"}) {
		t.Fatalf("timeline types = %v, want the status change, the handoff, and the steer", types)
	}
	handoff := all[1]
	if handoff.ActorID != string(e.member.ID) {
		t.Fatalf("handoff actor = %q, want the handing-off owner %q", handoff.ActorID, e.member.ID)
	}
	if handoff.RunID != string(e.run.ID) {
		t.Fatalf("handoff run = %q, want %q", handoff.RunID, e.run.ID)
	}
	if p := decodePayload(t, handoff).(events.TimelinePayload); p.Kind != events.TimelineHandoff || p.Message != string(grace.ID) {
		t.Fatalf("handoff payload = %+v, want a handoff to %s", p, grace.ID)
	}

	// Filtered per member: only what Grace did.
	byGrace := readTimeline(t, ada, protocol.WorkspaceTimelineParams{
		WorkspaceID: string(e.ws.ID), MemberID: string(grace.ID),
	})
	if len(byGrace) != 1 || byGrace[0].Seq != all[2].Seq {
		t.Fatalf("timeline for Grace = %v, want only her steer", eventTypes(byGrace))
	}

	// Filtered per type, including the detail stream the feed hides by
	// default.
	diffs := readTimeline(t, ada, protocol.WorkspaceTimelineParams{
		WorkspaceID: string(e.ws.ID), Types: []string{string(events.TypeRunDiff)},
	})
	if len(diffs) != 1 {
		t.Fatalf("run.diff filter returned %d events, want 1", len(diffs))
	}

	// One entry at a time reads back the same history, so a long workspace
	// pages instead of loading whole.
	paged := readTimeline(t, ada, protocol.WorkspaceTimelineParams{WorkspaceID: string(e.ws.ID), Limit: 1})
	if !slices.Equal(eventSeqs(paged), eventSeqs(all)) {
		t.Fatalf("paged timeline = %v, want %v", eventSeqs(paged), eventSeqs(all))
	}

	// Paging backward from the head one entry at a time reads the same
	// history newest first, skipping the hidden diff on the way.
	var backward []protocol.Event
	params := protocol.WorkspaceTimelineParams{WorkspaceID: string(e.ws.ID), Newest: true, Limit: 1}
	for {
		var res protocol.WorkspaceTimelineResult
		if err = ada.Call(protocol.MethodWorkspaceTimeline, params, &res); err != nil {
			t.Fatalf("workspace.timeline newest: %v", err)
		}
		backward = append(res.Events, backward...)
		if !res.More {
			break
		}
		params.BeforeSeq = res.OlderSeq
	}
	if !slices.Equal(eventSeqs(backward), eventSeqs(all)) {
		t.Fatalf("backward timeline = %v, want %v", eventSeqs(backward), eventSeqs(all))
	}

	// JSONL export round-trips: one JSON event per line, parsed back into
	// the same envelopes and the same typed payloads.
	var jsonl bytes.Buffer
	enc := json.NewEncoder(&jsonl)
	for _, ev := range all {
		if err = enc.Encode(ev); err != nil {
			t.Fatalf("encode jsonl: %v", err)
		}
	}
	var back []protocol.Event
	sc := bufio.NewScanner(&jsonl)
	for sc.Scan() {
		var ev protocol.Event
		if err = json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("parse jsonl line %q: %v", sc.Text(), err)
		}
		back = append(back, ev)
	}
	if err = sc.Err(); err != nil {
		t.Fatalf("scan jsonl: %v", err)
	}
	if len(back) != len(all) {
		t.Fatalf("jsonl round-trip returned %d events, want %d", len(back), len(all))
	}
	for i, ev := range back {
		if ev.ID != all[i].ID || ev.Seq != all[i].Seq || ev.Time != all[i].Time ||
			ev.ActorID != all[i].ActorID || ev.RunID != all[i].RunID || ev.Type != all[i].Type {
			t.Fatalf("jsonl event %d = %+v, want %+v", i, ev, all[i])
		}
		if got, want := decodePayload(t, ev), decodePayload(t, all[i]); !reflect.DeepEqual(got, want) {
			t.Fatalf("jsonl payload %d = %+v, want %+v", i, got, want)
		}
	}
}

// readTimeline pages workspace.timeline to exhaustion, the way the CLI does.
func readTimeline(t *testing.T, c *protocol.Client, params protocol.WorkspaceTimelineParams) []protocol.Event {
	t.Helper()
	var out []protocol.Event
	for {
		var res protocol.WorkspaceTimelineResult
		if err := c.Call(protocol.MethodWorkspaceTimeline, params, &res); err != nil {
			t.Fatalf("workspace.timeline: %v", err)
		}
		out = append(out, res.Events...)
		if !res.More || res.NextSeq <= params.AfterSeq {
			return out
		}
		params.AfterSeq = res.NextSeq
	}
}

func decodePayload(t *testing.T, ev protocol.Event) events.Payload {
	t.Helper()
	p, err := events.DecodePayload(events.Type(ev.Type), ev.Payload)
	if err != nil {
		t.Fatalf("decode %s payload: %v", ev.Type, err)
	}
	return p
}

func eventTypes(evs []protocol.Event) []string {
	out := make([]string, 0, len(evs))
	for _, ev := range evs {
		out = append(out, ev.Type)
	}
	return out
}

func eventSeqs(evs []protocol.Event) []string {
	out := make([]string, 0, len(evs))
	for _, ev := range evs {
		out = append(out, ev.ID)
	}
	return out
}

// TestWorkspaceTimelineUnavailableWithoutReader proves the seam degrades
// like the others rather than panicking when no history is wired.
func TestWorkspaceTimelineUnavailableWithoutReader(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	err := controlClient(t, e).Call(protocol.MethodWorkspaceTimeline,
		protocol.WorkspaceTimelineParams{WorkspaceID: string(e.ws.ID)}, nil)
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeUnavailable {
		t.Fatalf("workspace.timeline without a reader = %v, want CodeUnavailable", err)
	}
}

// A view that draws state changes asks for run.status without rereads, which
// would otherwise fill its pages; a caller that does not ask keeps them.
func TestWorkspaceTimelineLeavesRereadsOutWhenAsked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	log, err := events.OpenSQLiteLog(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("event log: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })
	bus, err := events.NewInProc(ctx, log)
	if err != nil {
		t.Fatalf("bus: %v", err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEnv(t, func(c *Config) {
		c.Bus = bus
		c.Services.Timeline = timeline.NewReader(log)
	})
	for _, payload := range []events.RunStatusPayload{
		{From: domain.RunQueued, To: domain.RunRunning},
		{From: domain.RunRunning, To: domain.RunRunning, Reread: true},
		{From: domain.RunRunning, To: domain.RunRunning, Reread: true},
		{From: domain.RunRunning, To: domain.RunCompleted},
	} {
		if _, perr := bus.Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: e.run.ID, Payload: payload}); perr != nil {
			t.Fatalf("publish: %v", perr)
		}
	}
	client := controlClient(t, e)
	page := func(noRereads bool) protocol.WorkspaceTimelineResult {
		t.Helper()
		var res protocol.WorkspaceTimelineResult
		if err := client.Call(protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{
			WorkspaceID: string(e.ws.ID), Types: []string{string(events.TypeRunStatus)}, Newest: true, Limit: 2, NoRereads: noRereads,
		}, &res); err != nil {
			t.Fatalf("workspace.timeline: %v", err)
		}
		return res
	}
	rereads := func(res protocol.WorkspaceTimelineResult) int {
		t.Helper()
		n := 0
		for _, ev := range res.Events {
			var payload events.RunStatusPayload
			if err := json.Unmarshal(ev.Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Reread {
				n++
			}
		}
		return n
	}
	if got := page(false); len(got.Events) != 2 || rereads(got) != 1 || !got.More {
		t.Fatalf("by type: %d events, %d rereads, more %v; want the newest 2 of 4 with 1 reread, and more", len(got.Events), rereads(got), got.More)
	}
	if got := page(true); len(got.Events) != 2 || rereads(got) != 0 || got.More {
		t.Fatalf("without rereads: %d events, %d rereads, more %v; want the 2 status changes in one page and no more", len(got.Events), rereads(got), got.More)
	}
}

// A page that stops inside a run of filtered-out rereads says how far back
// it read, so a view does not call that stretch unread.
func TestWorkspaceTimelineSaysHowFarBackAFilteredPageRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	log, err := events.OpenSQLiteLog(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("event log: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })
	bus, err := events.NewInProc(ctx, log)
	if err != nil {
		t.Fatalf("bus: %v", err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEnv(t, func(c *Config) {
		c.Bus = bus
		c.Services.Timeline = timeline.NewReader(log)
	})
	publish := func(payload events.RunStatusPayload) {
		t.Helper()
		if _, perr := bus.Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: e.run.ID, Payload: payload}); perr != nil {
			t.Fatalf("publish: %v", perr)
		}
	}
	publish(events.RunStatusPayload{From: domain.RunQueued, To: domain.RunRunning})
	// More rereads than one read's scan budget for a one-event page.
	for range 200 {
		publish(events.RunStatusPayload{From: domain.RunRunning, To: domain.RunRunning, Reread: true})
	}
	publish(events.RunStatusPayload{From: domain.RunRunning, To: domain.RunCompleted})

	var page protocol.WorkspaceTimelineResult
	if err = controlClient(t, e).Call(protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{
		WorkspaceID: string(e.ws.ID), Types: []string{string(events.TypeRunStatus)}, Newest: true, Limit: 2, NoRereads: true,
	}, &page); err != nil {
		t.Fatalf("workspace.timeline: %v", err)
	}
	if len(page.Events) != 1 || !page.More || page.OlderSeq == 0 {
		t.Fatalf("page = %d events, more %v, older_seq %d; want the newest change alone with more behind it", len(page.Events), page.More, page.OlderSeq)
	}
	reached, err := time.Parse(time.RFC3339Nano, page.OlderTime)
	if err != nil {
		t.Fatalf("older_time %q: %v", page.OlderTime, err)
	}
	// The time must be that of the event the read stopped on.
	var stopped string
	for _, ev := range readTimeline(t, controlClient(t, e), protocol.WorkspaceTimelineParams{WorkspaceID: string(e.ws.ID), Types: []string{string(events.TypeRunStatus)}}) {
		if ev.Seq == page.OlderSeq {
			stopped = ev.Time
		}
	}
	if stopped == "" || page.OlderTime != stopped || page.OlderSeq >= page.Events[0].Seq || !reached.Before(mustTime(t, page.Events[0].Time)) {
		t.Fatalf("older_time %q at older_seq %d, want %q, the time of that event, before the page's only event (seq %d, %s)",
			page.OlderTime, page.OlderSeq, stopped, page.Events[0].Seq, page.Events[0].Time)
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}
