package sshd

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/version"
)

// maxHostConns is how many connections one host key may hold: its control,
// bulk and copy connections, and one more that may replace a dead one of
// them.
const maxHostConns = 4

// hostRegistry is what this server knows of its hosts' links. It lives in
// memory only: a restart starts every host at never connected.
type hostRegistry struct {
	mu    sync.Mutex
	hosts map[domain.HostID]*hostLink
}

func newHostRegistry() *hostRegistry {
	return &hostRegistry{hosts: map[domain.HostID]*hostLink{}}
}

type hostConn struct {
	sconn *ssh.ServerConn
	abort func()
	role  string
	// join marks the connection a join came on, which closes once the
	// joining machine said Hello.
	join bool
	// greeted is set once the host's Hello on this control connection was
	// answered; down while its down channel on it is being opened or is
	// open, and calls is the client of the calls it serves there.
	greeted bool
	down    bool
	calls   hostpb.HostClient
	// http counts the fleet or copy channels open on the connection.
	http atomic.Int32
}

type hostLink struct {
	conns   map[*hostConn]struct{}
	control *hostConn
	bulk    *hostConn
	copying *hostConn
	// claimed is when control took its role; heard is the last Hello or
	// heartbeat answered on it, and up when its Hello was. All on this
	// server's clock.
	claimed, heard, up time.Time
	// touched is when last_seen_at was last written.
	touched            time.Time
	roundTrip          time.Duration
	needsUpdate        bool
	report             *hostpb.MachineReport
	reportAt           time.Time
	secondConnectionAt time.Time
	refusal            string
	refusalAt          time.Time
}

// live says the control connection answers: it took its role or was
// heard from within the grace period.
func (l *hostLink) live(now time.Time) bool {
	if l.control == nil {
		return false
	}
	last := l.heard
	if l.claimed.After(last) {
		last = l.claimed
	}
	return now.Sub(last) <= hostproto.Grace
}

// silent says whether c is the host's control connection and answered no
// heartbeat within the grace period.
func (r *hostRegistry) silent(id domain.HostID, c *hostConn, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.hosts[id]
	return l != nil && l.control == c && !l.live(now)
}

func (r *hostRegistry) link(id domain.HostID) *hostLink {
	l := r.hosts[id]
	if l == nil {
		l = &hostLink{conns: map[*hostConn]struct{}{}}
		r.hosts[id] = l
	}
	return l
}

// refused keeps why a connection with the host's key was refused, until
// the next Hello is accepted.
func (r *hostRegistry) refused(id domain.HostID, why string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.link(id)
	l.refusal, l.refusalAt = why, now
	if why == BannerSecondHostCopy {
		l.secondConnectionAt = now
	}
}

// full reports a host whose live connections leave no room for another.
func (r *hostRegistry) full(id domain.HostID, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.hosts[id]
	return l != nil && len(l.conns) >= maxHostConns && l.live(now)
}

// add registers c unless the host's connections leave no room. Room is
// made by evicting the control and bulk connections of a host whose
// control stopped answering; evict are the ones to close.
func (r *hostRegistry) add(id domain.HostID, c *hostConn, now time.Time) (ok bool, evict []*hostConn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.link(id)
	if len(l.conns) >= maxHostConns && !l.live(now) {
		for _, old := range []*hostConn{l.control, l.bulk, l.copying} {
			if old != nil {
				delete(l.conns, old)
				evict = append(evict, old)
			}
		}
		l.control, l.bulk, l.copying = nil, nil, nil
	}
	if len(l.conns) >= maxHostConns {
		return false, evict
	}
	l.conns[c] = struct{}{}
	return true, evict
}

// drop forgets c and says whether it was the control connection that had
// said Hello, and when it was last heard from.
func (r *hostRegistry) drop(id domain.HostID, c *hostConn) (heard time.Time, wasUp bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.link(id)
	delete(l.conns, c)
	if l.bulk == c {
		l.bulk = nil
	}
	if l.copying == c {
		l.copying = nil
	}
	if l.control != c {
		return time.Time{}, false
	}
	l.control = nil
	return l.heard, !l.up.Before(l.claimed)
}

// claimControl gives c the control role, replacing a control connection
// that stopped answering; old is the one to close. A live one keeps it.
func (r *hostRegistry) claimControl(id domain.HostID, c *hostConn, now time.Time) (old *hostConn, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.link(id)
	if l.control != nil && l.live(now) {
		return nil, false
	}
	old, l.control, l.claimed, c.role = l.control, c, now, hostproto.ChannelControl
	return old, true
}

// claimBulk gives c the bulk role unless a connection other than replace
// holds it, and otherwise returns that one.
func (r *hostRegistry) claimBulk(id domain.HostID, c, replace *hostConn) (holder *hostConn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.link(id)
	if l.bulk != nil && l.bulk != replace {
		return l.bulk
	}
	l.bulk, c.role = c, hostproto.ChannelBulk
	return nil
}

// claimCopy makes c the host's copy connection, or returns why not. A newer
// one takes over from the older, which is returned to be closed.
func (r *hostRegistry) claimCopy(id domain.HostID, c *hostConn) (old *hostConn, why string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.link(id)
	switch {
	case c.role == hostproto.ChannelCopy:
		return nil, ""
	case c.role != "":
		return nil, "a host connection carries one channel"
	case !l.helloed(l.control):
		return nil, errHostCopyEarly
	}
	old, l.copying, c.role = l.copying, c, hostproto.ChannelCopy
	return old, ""
}

// hello records an accepted Hello on c, which must still be the control
// connection, and says whether last_seen_at is due to be written.
func (r *hostRegistry) hello(id domain.HostID, c *hostConn, release string, now time.Time) (current, touch bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.link(id)
	if l.control != c {
		return false, false
	}
	l.up, l.refusal, l.refusalAt = now, "", time.Time{}
	l.needsUpdate = olderRelease(release, version.Version)
	return true, l.answered(now)
}

// heartbeat records an answered heartbeat on c, as hello does.
func (r *hostRegistry) heartbeat(id domain.HostID, c *hostConn, roundTrip time.Duration, now time.Time) (current, touch bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.link(id)
	if l.control != c {
		return false, false
	}
	l.roundTrip = roundTrip
	return true, l.answered(now)
}

func (l *hostLink) answered(now time.Time) (touch bool) {
	l.heard = now
	if now.Sub(l.touched) < time.Minute {
		return false
	}
	l.touched = now
	return true
}

func (r *hostRegistry) reported(id domain.HostID, c *hostConn, report *hostpb.MachineReport, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.link(id)
	if l.control != c {
		return false
	}
	l.report, l.reportAt = report, now
	return true
}

// helloed says whether c is the control connection and its Hello was
// accepted.
func (l *hostLink) helloed(c *hostConn) bool {
	return l != nil && c != nil && l.control == c && c.greeted
}

// greeted marks c's Hello answered, once it is recorded.
func (r *hostRegistry) greeted(c *hostConn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c.greeted = true
}

// current returns the host's control connection once its Hello was
// accepted, and the client of the calls the host serves on it, nil until
// it opened its down channel.
func (r *hostRegistry) current(id domain.HostID) (*hostConn, hostpb.HostClient) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.hosts[id]
	if l == nil || !l.helloed(l.control) {
		return nil, nil
	}
	return l.control, l.control.calls
}

func (r *hostRegistry) isCurrent(id domain.HostID, c *hostConn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hosts[id].helloed(c)
}

// claimDown marks the down channel opened on c, or returns why not.
func (r *hostRegistry) claimDown(id domain.HostID, c *hostConn) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case !r.hosts[id].helloed(c):
		return errHostChannelEarly
	case c.down:
		return "a host connection carries one down channel"
	}
	c.down = true
	return ""
}

func (r *hostRegistry) releaseDown(c *hostConn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c.down = false
}

func (r *hostRegistry) setCalls(c *hostConn, calls hostpb.HostClient) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c.calls = calls
}

// olderRelease says whether a host's release, as version.String() put it,
// is older than ours. Either one unparsable is not older.
func olderRelease(host, ours string) bool {
	release, _, _ := strings.Cut(host, " ")
	return selfupdate.Behind(release, ours)
}

// State returns the host's link as it is now.
func (r *hostRegistry) State(id domain.HostID) HostLinkState { return r.stateAt(id, time.Now()) }

func (r *hostRegistry) stateAt(id domain.HostID, now time.Time) HostLinkState {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.hosts[id]
	if l == nil {
		return HostLinkState{Link: protocol.HostLinkNever}
	}
	v := HostLinkState{Link: protocol.HostLinkNever, RoundTrip: l.roundTrip, NeedsUpdate: l.needsUpdate,
		SecondConnectionAt: l.secondConnectionAt, Refusal: l.refusal, RefusalAt: l.refusalAt}
	switch {
	case !l.up.IsZero() && l.control != nil && !l.up.Before(l.claimed) && now.Sub(l.heard) <= hostproto.Grace:
		v.Link, v.Since = protocol.HostLinkConnected, l.up
	case !l.up.IsZero():
		v.Link, v.Since = protocol.HostLinkUnreachable, l.heard
	}
	if l.report != nil && now.Sub(l.reportAt) <= hostproto.Grace {
		v.Report, v.ReportAt = hostReport(l.report), l.reportAt
	}
	return v
}

// Close closes every connection of the host, as removing it must; the
// store marking it removed is what refuses its key from then on.
func (r *hostRegistry) Close(id domain.HostID) {
	r.mu.Lock()
	var doomed []*hostConn
	if l := r.hosts[id]; l != nil {
		for c := range l.conns {
			doomed = append(doomed, c)
		}
	}
	r.mu.Unlock()
	for _, c := range doomed {
		c.abort()
	}
}

func hostReport(m *hostpb.MachineReport) *protocol.HostReport {
	return &protocol.HostReport{
		MemTotalBytes: m.GetMemTotalBytes(), MemAvailableBytes: m.GetMemAvailableBytes(), MemFloorBytes: m.GetMemFloorBytes(),
		StallAvg60: m.GetStallAvg60(), StallMeasured: m.GetStallMeasured(),
		DiskTotalBytes: m.GetDiskTotalBytes(), DiskFreeBytes: m.GetDiskFreeBytes(), DiskFloorBytes: m.GetDiskFloorBytes(),
		CPUCount: int(m.GetCpuCount()), Load1: m.GetLoad1(),
		VMsAwake: int(m.GetVmsAwake()), VMsPaused: int(m.GetVmsPaused()), VMsFrozen: int(m.GetVmsFrozen()), VMsSaved: int(m.GetVmsSaved()),
		KVM: m.GetKvm(), VMHostError: m.GetVmHostError(),
	}
}
