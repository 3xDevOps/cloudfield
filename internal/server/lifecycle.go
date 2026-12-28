package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/slack"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
)

// DefaultSleepAfter is how long nothing must have used the server before
// its lifecycle socket lets it stop.
const DefaultSleepAfter = 30 * time.Minute

const (
	// lifecycleSample is how often the lifecycle looks for use, so a quiet
	// period starts no later than this after the last of it.
	lifecycleSample = 15 * time.Second
	// lifecycleBound bounds the checks of one lifecycle request. Past it
	// the state is unknown, which holds the server awake.
	lifecycleBound = 4 * time.Second
	// sleepClockFile, in the data directory, holds when the quiet period
	// began for a server that stopped by its lifecycle socket.
	sleepClockFile = "sleep-clock"
	// releaseLead is how near an unused sandbox's release keeps the
	// server from stopping: a stopped server cannot be started again in
	// less.
	releaseLead = 2 * time.Minute
)

// LifecycleStatus is the answer of GET /v1/idle on the lifecycle socket.
type LifecycleStatus struct {
	// Ready is false until the sessions from before this start are
	// recovered.
	Ready    bool   `json:"ready"`
	ServerID string `json:"server_id"`
	// Idle reports that nothing uses the server now, and Sleepable that
	// it also stayed so for SleepAfterSeconds. Busy lists what holds it.
	Idle              bool     `json:"idle"`
	Sleepable         bool     `json:"sleepable"`
	Busy              []string `json:"busy"`
	QuietSeconds      int64    `json:"quiet_seconds"`
	SleepAfterSeconds int64    `json:"sleep_after_seconds"`
	// ActiveSinceStart reports that something used the server since this
	// process started.
	ActiveSinceStart bool `json:"active_since_start"`
	// NextWakeAt is when a stopped server must run again for work only
	// it does: the next release of an unused session's sandbox. Null
	// when there is none.
	NextWakeAt *time.Time `json:"next_wake_at"`
	// DurableMark names the database's files as they are now. It differs
	// after a checkpoint and after a write that grew the write-ahead
	// log; not every write changes it.
	DurableMark string `json:"durable_mark"`
}

// LifecycleSleep is the answer of POST /v1/sleep on the lifecycle socket.
type LifecycleSleep struct {
	Sleeping    bool       `json:"sleeping"`
	Busy        []string   `json:"busy,omitempty"`
	NextWakeAt  *time.Time `json:"next_wake_at"`
	DurableMark string     `json:"durable_mark,omitempty"`
}

// lifecycle serves the lifecycle socket: whether the server is ready,
// whether anything uses it, and a stop once nothing has for sleepAfter.
type lifecycle struct {
	s *Server
	// clients is the SSH server and releases the scheduler's NextRelease,
	// which tests replace.
	clients    lifecycleClients
	releases   func(now time.Time) (due int, next time.Time)
	dataDir    string
	path       string
	sleepAfter time.Duration
	stop       func()
	sample     time.Duration

	http   *http.Server
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// turn is held by one look or one sleep request at a time, so a look
	// never reads a sleep request's own closing as a hold.
	turn sync.Mutex
	// mu guards the quiet clock. quietSince is when the quiet period
	// began, zero while something holds the server; active is set once
	// anything used the server since this start; sleeping once a sleep
	// request was granted.
	mu         sync.Mutex
	quietSince time.Time
	active     bool
	sleeping   bool
}

// sleepHolder is a part of the server that names the work a stop would
// leave owed, one line each.
type sleepHolder interface {
	SleepHolds(context.Context) []string
}

// lifecycleClients is what the lifecycle asks of the SSH server.
type lifecycleClients interface {
	Use() (open int, last time.Time)
	CloseToClients() bool
	KeepClosed() bool
	OpenToClients()
}

func newLifecycle(s *Server, cfg Config) (*lifecycle, error) {
	if cfg.LifecycleSocket == "" {
		return nil, nil
	}
	if cfg.Sleep == nil {
		return nil, errors.New("server: a lifecycle socket needs a way to stop the server")
	}
	l := &lifecycle{s: s, clients: s.ssh, releases: s.sched.NextRelease, dataDir: cfg.DataDir, path: cfg.LifecycleSocket, sleepAfter: cfg.SleepAfter, stop: cfg.Sleep, sample: lifecycleSample}
	if l.sleepAfter <= 0 {
		l.sleepAfter = DefaultSleepAfter
	}
	// The clock of the sleep this start ends is read once: a later start
	// after anything else counts from its own beginning.
	clock := filepath.Join(cfg.DataDir, sleepClockFile)
	if data, err := os.ReadFile(clock); err == nil {
		if since, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data))); perr == nil && since.Before(time.Now()) {
			l.quietSince = since
		}
		if err = os.Remove(clock); err != nil {
			return nil, fmt.Errorf("server: remove the stored quiet clock: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("server: read the stored quiet clock: %w", err)
	}
	return l, nil
}

func (l *lifecycle) Start() error {
	if st, err := os.Lstat(l.path); err == nil && st.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("server: lifecycle socket: %s is not a socket", l.path)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("server: lifecycle socket: %w", err)
	}
	// Bind privately so only the server can connect before chmod.
	stage, err := os.MkdirTemp(filepath.Dir(l.path), ".l")
	if err != nil {
		return fmt.Errorf("server: lifecycle socket: %w", err)
	}
	defer func() { _ = os.Remove(stage) }()
	tmp := filepath.Join(stage, "s")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: tmp, Net: "unix"})
	if err != nil {
		return fmt.Errorf("server: lifecycle socket: %w", err)
	}
	if err = os.Chmod(tmp, 0600); err == nil {
		err = os.Rename(tmp, l.path)
	}
	if err != nil {
		_ = listener.Close()
		return fmt.Errorf("server: lifecycle socket: %w", err)
	}
	listener.SetUnlinkOnClose(false)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ready", l.serveReady)
	mux.HandleFunc("GET /v1/idle", l.serveIdle)
	mux.HandleFunc("POST /v1/sleep", l.serveSleep)
	lifetime, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	l.http = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return lifetime }}
	l.wg.Go(func() {
		defer func() { _ = os.Remove(l.path) }()
		if err := l.http.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("serve the lifecycle socket", "error", err)
		}
	})
	l.wg.Go(func() {
		select {
		case <-lifetime.Done():
			return
		case <-l.s.Recovered():
		}
		ticker := time.NewTicker(l.sample)
		defer ticker.Stop()
		for {
			ctx, done := context.WithTimeout(lifetime, lifecycleBound)
			l.look(ctx)
			done()
			select {
			case <-lifetime.Done():
				return
			case <-ticker.C:
			}
		}
	})
	return nil
}

func (l *lifecycle) Close() error {
	if l.cancel == nil {
		return nil
	}
	l.cancel()
	err := l.http.Shutdown(context.Background())
	l.wg.Wait()
	return err
}

func (l *lifecycle) ready() bool {
	select {
	case <-l.s.Recovered():
		return true
	default:
		return false
	}
}

// holds reports what holds the server awake now, empty when nothing does.
// With closing and nothing held it also closes the server to new starts,
// connections and calls, each in the same hold of its lock that found
// none, and returns what opens it again.
func (l *lifecycle) holds(ctx context.Context, closing bool) (holds []string, reopen func()) {
	holds, starts := l.s.sched.SleepHolds(ctx, closing)
	reopen = func() {}
	if starts != nil {
		reopen = starts
	}
	if hold, _ := l.release(); hold != "" {
		holds = append(holds, hold)
	}
	switch open, _ := l.clients.Use(); {
	case !closing || len(holds) > 0:
		if open > 0 {
			holds = append(holds, fmt.Sprintf("%d client connections or calls are open", open))
		}
	case l.clients.CloseToClients():
		reopen = func() {
			l.clients.OpenToClients()
			starts()
		}
	default:
		// A refused close holds this attempt even when the client has
		// left since: the server stayed open to the next one.
		holds = append(holds, "a client connection or call was open")
	}
	stored, err := l.s.db.SleepHolds(ctx, time.Now())
	if err != nil {
		holds = append(holds, "state unknown: "+err.Error())
	}
	holds = append(holds, stored...)
	for _, n := range l.s.services {
		if svc, ok := n.svc.(sleepHolder); ok {
			holds = append(holds, svc.SleepHolds(ctx)...)
		}
	}
	if l.s.connector != nil {
		holds = append(holds, l.s.connector.SleepHolds(ctx)...)
	}
	if _, _, err = slack.ReadTokens(slack.Dir(l.dataDir)); !errors.Is(err, slack.ErrNotSetUp) {
		holds = append(holds, "Slack is set up, which keeps a connection open")
	}
	if l.s.wake != nil {
		holds = append(holds, "assistant-wake is on, so the Assistant takes turns by itself")
	}
	if len(holds) > 0 {
		reopen()
		return holds, nil
	}
	return nil, reopen
}

// look moves the quiet clock by what holds the server now, and returns
// the holds and how long the server has been quiet.
func (l *lifecycle) look(ctx context.Context) ([]string, time.Duration) {
	l.turn.Lock()
	defer l.turn.Unlock()
	if l.granted() {
		return []string{"the server is stopping"}, 0
	}
	holds, _ := l.holds(ctx, false)
	return holds, l.observe(holds)
}

func (l *lifecycle) granted() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sleeping
}

// observe moves the quiet clock for a look that found holds: they end the
// quiet period, and the first look without any begins one, no earlier
// than a member's last connection or call.
func (l *lifecycle) observe(holds []string) time.Duration {
	now := time.Now()
	_, last := l.clients.Use()
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case len(holds) > 0:
		l.quietSince, l.active = time.Time{}, true
		return 0
	case l.quietSince.IsZero():
		l.quietSince = now
	}
	if last.After(l.quietSince) {
		l.quietSince, l.active = last, true
	}
	return max(now.Sub(l.quietSince), 0)
}

func (l *lifecycle) serveReady(w http.ResponseWriter, _ *http.Request) {
	ready := l.ready()
	status := http.StatusOK
	if !ready {
		status = http.StatusServiceUnavailable
	}
	writeLifecycle(w, status, map[string]bool{"ready": ready})
}

func (l *lifecycle) serveIdle(w http.ResponseWriter, r *http.Request) {
	mark, markErr := durableMark(l.dataDir)
	out := LifecycleStatus{
		ServerID:          edgeproto.ServerID(l.s.ssh.HostKey().PublicKey()),
		SleepAfterSeconds: int64(l.sleepAfter / time.Second),
		DurableMark:       mark,
	}
	if out.Ready = l.ready(); !out.Ready {
		out.Busy = []string{"sessions from before this start are not recovered yet"}
	} else {
		ctx, done := context.WithTimeout(r.Context(), lifecycleBound)
		holds, quiet := l.look(ctx)
		done()
		if markErr != nil {
			holds = append(holds, "state unknown: "+markErr.Error())
		}
		out.Busy, out.Idle = holds, len(holds) == 0
		out.QuietSeconds = int64(quiet / time.Second)
		out.Sleepable = out.Idle && quiet >= l.sleepAfter
	}
	out.NextWakeAt = l.nextWake()
	if out.Busy == nil {
		out.Busy = []string{}
	}
	l.mu.Lock()
	out.ActiveSinceStart = l.active
	l.mu.Unlock()
	writeLifecycle(w, http.StatusOK, out)
}

// serveSleep stops the server when nothing has used it for sleepAfter. It
// closes the server to new work first and checks under that, so nothing
// begins between the check and the stop; a refusal opens it again.
func (l *lifecycle) serveSleep(w http.ResponseWriter, r *http.Request) {
	if !l.ready() {
		writeLifecycle(w, http.StatusServiceUnavailable, LifecycleSleep{Busy: []string{"sessions from before this start are not recovered yet"}})
		return
	}
	l.turn.Lock()
	defer l.turn.Unlock()
	if l.granted() {
		writeLifecycle(w, http.StatusConflict, LifecycleSleep{Busy: []string{"the server is stopping"}})
		return
	}
	ctx, done := context.WithTimeout(r.Context(), lifecycleBound)
	defer done()
	holds, reopen := l.holds(ctx, true)
	quiet := l.observe(holds)
	if len(holds) == 0 && quiet < l.sleepAfter {
		holds = []string{fmt.Sprintf("quiet for %s of %s", quiet.Truncate(time.Second), l.sleepAfter)}
		reopen()
	}
	var mark string
	if len(holds) == 0 {
		var err error
		if mark, err = l.settle(ctx); err != nil {
			holds = []string{"state unknown: " + err.Error()}
			reopen()
		}
	}
	// The release is read again once the checkpoint is done, and that
	// reading is the one answered: time passed since the first. A
	// connection or call that came while this request was answered waits
	// to be served, so the server does not stop under it either.
	var next *time.Time
	if len(holds) == 0 {
		var hold string
		if hold, next = l.release(); hold == "" && !l.clients.KeepClosed() {
			hold = "a client connected while the server prepared to stop"
		}
		if hold != "" {
			holds = []string{hold}
			if err := os.Remove(filepath.Join(l.dataDir, sleepClockFile)); err != nil {
				holds = append(holds, "state unknown: "+err.Error())
			}
			reopen()
		}
	}
	if len(holds) > 0 {
		writeLifecycle(w, http.StatusConflict, LifecycleSleep{Busy: holds})
		return
	}
	l.mu.Lock()
	l.sleeping = true
	l.mu.Unlock()
	slog.Info("server: stopping because nothing used it", "quiet", quiet.Truncate(time.Second))
	writeLifecycle(w, http.StatusOK, LifecycleSleep{Sleeping: true, NextWakeAt: next, DurableMark: mark})
	l.stop()
}

// nextWake is when a stopped server must run again, nil when nothing it
// alone does falls due.
func (l *lifecycle) nextWake() *time.Time {
	if _, next := l.releases(time.Now().UTC()); !next.IsZero() {
		return &next
	}
	return nil
}

// release names the hold of unused sandboxes whose release is due within
// releaseLead, empty when none is, and then when the next one is due, nil
// for none.
func (l *lifecycle) release() (hold string, next *time.Time) {
	due, at := l.releases(time.Now().UTC().Add(releaseLead))
	switch {
	case due == 1:
		return fmt.Sprintf("1 unused session's sandbox is due for release within %s", releaseLead), nil
	case due > 1:
		return fmt.Sprintf("%d unused sessions' sandboxes are due for release within %s", due, releaseLead), nil
	case at.IsZero():
		return "", nil
	}
	return "", &at
}

// settle writes the database's write-ahead log into the database, reads
// the durable mark, and only then stores the quiet clock for the next
// start: a sleep that is refused leaves no clock.
func (l *lifecycle) settle(ctx context.Context) (string, error) {
	if err := l.s.db.CheckpointWAL(ctx); err != nil {
		return "", err
	}
	mark, err := durableMark(l.dataDir)
	if err != nil {
		return "", err
	}
	l.mu.Lock()
	since := l.quietSince
	l.mu.Unlock()
	clock := filepath.Join(l.dataDir, sleepClockFile)
	if err = os.WriteFile(clock, []byte(since.UTC().Format(time.RFC3339Nano)+"\n"), 0600); err != nil {
		return "", errors.Join(err, os.Remove(clock))
	}
	return mark, nil
}

// durableMark names the state of the database's files: a write changes the
// write-ahead log's size, and a checkpoint the database's time.
func durableMark(dataDir string) (string, error) {
	path := StorePath(dataDir)
	db, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	var wal int64
	switch st, werr := os.Stat(path + "-wal"); {
	case werr == nil:
		wal = st.Size()
	case !errors.Is(werr, os.ErrNotExist):
		return "", werr
	}
	return fmt.Sprintf("%x-%x-%x", db.ModTime().UnixNano(), db.Size(), wal), nil
}

func writeLifecycle(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Warn("write a lifecycle answer", "error", err)
	}
}

// heldHTTP counts each request next serves as open on ssh, so the server
// does not stop under one, and refuses them while it is closed to clients.
type heldHTTP struct {
	next http.Handler
	ssh  *sshd.Server
}

func (h heldHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	release, ok := h.ssh.HoldRequest()
	if !ok {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "the server is stopping because nothing was using it; try again in a few seconds", http.StatusServiceUnavailable)
		return
	}
	defer release()
	h.next.ServeHTTP(w, r)
}
