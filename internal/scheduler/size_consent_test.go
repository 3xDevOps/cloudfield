package scheduler

import (
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestSizeAskedV1(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	const owner, bob, vera = domain.MemberID("mem-owner"), domain.MemberID("mem-bob"), domain.MemberID("mem-vera")
	for name, tc := range map[string]struct {
		asker       domain.MemberID
		helpers     int
		attachments []sizeAttachment
		want        []domain.MemberID
	}{
		"nobody attached, no helper: nobody is asked": {},
		"nobody attached, a helper would stop: the owner, though detached": {
			helpers: 1, want: []domain.MemberID{owner}},
		"watching the agent's terminal is not attached": {
			attachments: []sizeAttachment{{member: bob}}},
		"a running process in a shell tab": {
			attachments: []sizeAttachment{{member: bob, shellProcess: true}}, want: []domain.MemberID{bob, owner}},
		"input nine minutes ago": {
			attachments: []sizeAttachment{{member: bob, lastInput: now.Add(-9 * time.Minute)}}, want: []domain.MemberID{bob, owner}},
		"input ten minutes ago": {
			attachments: []sizeAttachment{{member: bob, lastInput: now.Add(-10 * time.Minute)}}},
		"an SSH connection": {
			attachments: []sizeAttachment{{member: bob, ssh: true}}, want: []domain.MemberID{bob, owner}},
		"a viewer with a forward counts like anyone": {
			attachments: []sizeAttachment{{member: vera, forward: true}}, want: []domain.MemberID{owner, vera}},
		"control": {
			attachments: []sizeAttachment{{member: bob, control: true}}, want: []domain.MemberID{bob, owner}},
		"the owner attached is asked once": {
			attachments: []sizeAttachment{{member: owner, ssh: true}, {member: owner, forward: true}}, want: []domain.MemberID{owner}},
		"two people attached and the owner detached: all three": {
			attachments: []sizeAttachment{{member: vera, forward: true}, {member: bob, ssh: true}}, want: []domain.MemberID{bob, owner, vera}},
		"the member who asked is not asked, the owner still is": {
			asker: bob, attachments: []sizeAttachment{{member: bob, ssh: true}, {member: vera, forward: true}}, want: []domain.MemberID{owner, vera}},
		"the asker alone attached: nobody is asked": {
			asker: bob, attachments: []sizeAttachment{{member: bob, ssh: true}}},
		"the owner asks with a helper inside: nobody else to ask": {
			asker: owner, helpers: 2},
		"another member asks with a helper inside: the owner": {
			asker: bob, helpers: 2, want: []domain.MemberID{owner}},
	} {
		if got := sizeAsked(now, owner, tc.asker, tc.helpers, tc.attachments); !slices.Equal(got, tc.want) {
			t.Errorf("%s: asked %v, want %v", name, got, tc.want)
		}
	}
}

func TestSizeConsentV1(t *testing.T) {
	t.Parallel()
	asked := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	const owner, bob = domain.MemberID("mem-owner"), domain.MemberID("mem-bob")
	allow := func(after time.Duration) sizeAnswer {
		return sizeAnswer{Allow: true, At: asked.Add(after)}
	}
	notNow := func(after time.Duration) sizeAnswer { return sizeAnswer{At: asked.Add(after)} }
	for name, tc := range map[string]struct {
		after   time.Duration
		asked   []domain.MemberID
		answers map[domain.MemberID]sizeAnswer
		state   sizeConsentState
		until   time.Duration
		waiting []domain.MemberID
	}{
		"nobody asked": {state: sizeConsentReady},
		"all allowed": {after: time.Minute, asked: []domain.MemberID{bob, owner},
			answers: map[domain.MemberID]sizeAnswer{bob: allow(10 * time.Second), owner: allow(20 * time.Second)}, state: sizeConsentReady},
		"the others allowed, the owner has not": {after: time.Minute, asked: []domain.MemberID{bob, owner},
			answers: map[domain.MemberID]sizeAnswer{bob: allow(10 * time.Second)}, state: sizeConsentWaiting, waiting: []domain.MemberID{owner}},
		"someone who detached is no longer asked": {after: time.Minute, asked: []domain.MemberID{owner},
			answers: map[domain.MemberID]sizeAnswer{owner: allow(10 * time.Second)}, state: sizeConsentReady},
		"someone attached since the ask must allow too": {after: time.Minute, asked: []domain.MemberID{bob, owner},
			answers: map[domain.MemberID]sizeAnswer{owner: allow(10 * time.Second)}, state: sizeConsentWaiting, waiting: []domain.MemberID{bob}},
		"not now defers thirty minutes from the answer": {after: 6 * time.Minute, asked: []domain.MemberID{bob, owner},
			answers: map[domain.MemberID]sizeAnswer{bob: notNow(5 * time.Minute), owner: allow(time.Minute)},
			state:   sizeConsentDeferred, until: 35 * time.Minute, waiting: []domain.MemberID{bob}},
		"thirty minutes unanswered defers thirty more": {after: 30 * time.Minute, asked: []domain.MemberID{owner},
			state: sizeConsentDeferred, until: 60 * time.Minute, waiting: []domain.MemberID{owner}},
		"twenty-nine minutes unanswered still waits": {after: 29 * time.Minute, asked: []domain.MemberID{owner},
			state: sizeConsentWaiting, waiting: []domain.MemberID{owner}},
		"an Allow given to an earlier ask does not count": {after: time.Minute, asked: []domain.MemberID{owner},
			answers: map[domain.MemberID]sizeAnswer{owner: allow(-time.Hour)}, state: sizeConsentWaiting, waiting: []domain.MemberID{owner}},
	} {
		state, until, waiting := sizeConsent(asked.Add(tc.after), asked, tc.asked, tc.answers)
		wantUntil := time.Time{}
		if tc.until != 0 {
			wantUntil = asked.Add(tc.until)
		}
		if state != tc.state || !until.Equal(wantUntil) || !slices.Equal(waiting, tc.waiting) {
			t.Errorf("%s: sizeConsent = %d until %v waiting %v; want %d until %v waiting %v", name, state, until, waiting, tc.state, wantUntil, tc.waiting)
		}
	}
}
