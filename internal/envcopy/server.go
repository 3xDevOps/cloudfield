package envcopy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

const (
	packEvery = time.Minute
	// sendRate is what all machines together are sent each second, in
	// bytes, and sendChunk the most of it one write takes.
	sendRate  = 32 << 20
	sendChunk = 256 << 10
	// sendStall ends a download whose machine takes nothing for so long.
	sendStall = 30 * time.Second
	// sendRecheck is Server.recheck.
	sendRecheck = 5 * time.Second
	maxHeld     = 1 << 20
	indexFile   = "index.json"
	packedExt   = ".zst"
)

// Images is the main server's image store.
type Images interface {
	LookupBase(ref string) (vmimage.Base, error)
	PackBase(ctx context.Context, ref, dst string) (vmimage.PackedBase, error)
}

// Config is what a Server reads of the rest of the main server.
type Config struct {
	// Dir holds the packed environments. The Server owns it.
	Dir    string
	Images Images
	// Wanted is the saved environments sessions start from now, in the
	// order to copy them. One for no machine is not packed.
	Wanted func(context.Context) ([]Wanted, error)
	// Caller is the machine a request is from.
	Caller func(context.Context) (machine string, ok bool)
}

// Wanted is a saved environment by its image name, and the machines that may
// have it: those that take its member's sessions.
type Wanted struct {
	Ref      string
	Machines []string
}

// Server packs the wanted environments and serves them to the machines.
type Server struct {
	cfg  Config
	send *rate.Limiter
	// recheck is how often a download under way is checked to be allowed.
	recheck time.Duration

	// reading keeps an older read from replacing a newer one.
	reading sync.Mutex
	mu      sync.Mutex
	// wants is what was wanted when it was last read.
	wants []want
	// entries is what was packed, by base ID; held is what each machine
	// last reported, and has no
	// entry for one that did not since this server started.
	entries map[string]vmimage.PackedBase
	held    map[string]report
}

// report is what a machine said it holds, and when.
type report struct {
	digests map[string]bool
	at      time.Time
}

// presentFor is how long a machine that reports nothing more counts as one
// that will take a copy.
const presentFor = 5 * time.Minute

// lacksLocked reports whether machine m, which reports, lacks digest.
func (s *Server) lacksLocked(m, digest string) bool {
	r, reported := s.held[m]
	return reported && time.Since(r.at) < presentFor && !r.digests[digest]
}

type want struct {
	Wanted
	id string
}

// NewServer reads what cfg.Dir holds of an earlier run.
func NewServer(cfg Config) (*Server, error) {
	s := &Server{cfg: cfg, send: rate.NewLimiter(sendRate, sendChunk), recheck: sendRecheck, entries: map[string]vmimage.PackedBase{}, held: map[string]report{}}
	data, err := os.ReadFile(filepath.Join(cfg.Dir, indexFile))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("envcopy: %w", err)
	}
	if err = json.Unmarshal(data, &s.entries); err != nil {
		// It is only a record of work that can be done again.
		slog.Warn("envcopy: the record of packed environments cannot be read; they are packed again", "error", err)
		s.entries = map[string]vmimage.PackedBase{}
	}
	return s, nil
}

// Run packs what is wanted until ctx ends.
func (s *Server) Run(ctx context.Context) {
	tick := time.NewTicker(packEvery)
	defer tick.Stop()
	for {
		if err := s.Pack(ctx); err != nil && ctx.Err() == nil {
			logPass("pack the saved environments for the joined machines", err)
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}

// logPass logs each error of a pass. Short room is no fault.
func logPass(what string, err error) {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, one := range joined.Unwrap() {
			logPass(what, one)
		}
		return
	}
	level := slog.LevelWarn
	if errors.As(err, new(*disk.Shortage)) {
		level = slog.LevelInfo
	}
	slog.Log(context.Background(), level, "envcopy: "+what+"; trying again later", "error", err)
}

// read reads what is wanted now. What a machine is listed and sent goes by
// it, so a refusal counts from the moment it is stored.
func (s *Server) read(ctx context.Context) ([]want, error) {
	s.reading.Lock()
	defer s.reading.Unlock()
	wanted, err := s.cfg.Wanted(ctx)
	if err != nil {
		return nil, err
	}
	wants := make([]want, 0, len(wanted))
	for _, w := range wanted {
		base, lookErr := s.cfg.Images.LookupBase(w.Ref)
		if errors.Is(lookErr, runtime.ErrNotFound) {
			continue
		}
		if lookErr != nil {
			return nil, lookErr
		}
		wants = append(wants, want{w, base.ID})
	}
	s.mu.Lock()
	s.wants = wants
	s.mu.Unlock()
	return wants, nil
}

// Pack makes one pass: it drops what is not wanted any more and every packed
// copy no machine lacks, then packs, one after another, what one does. One
// that cannot be packed does not hold up the next.
func (s *Server) Pack(ctx context.Context) error {
	wants, err := s.read(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	for id := range s.entries {
		if !slices.ContainsFunc(wants, func(w want) bool { return w.id == id }) {
			delete(s.entries, id)
		}
	}
	err = errors.Join(s.storeLocked(), s.dropFilesLocked(false))
	s.mu.Unlock()
	if err != nil {
		return err
	}
	var failed error
	tried := map[string]bool{}
	for {
		// Packing takes minutes: what is wanted may have changed.
		if wants, err = s.read(ctx); err != nil {
			return errors.Join(failed, err)
		}
		next := slices.IndexFunc(wants, func(w want) bool { return !tried[w.id] && s.lacking(w) })
		if next < 0 {
			return failed
		}
		tried[wants[next].id] = true
		if err = s.packOne(ctx, wants[next]); errors.As(err, new(*disk.Shortage)) {
			// The copies kept for a machine that does not report make room
			// for one that waits. They are packed again when it does.
			s.mu.Lock()
			dropErr := s.dropFilesLocked(true)
			s.mu.Unlock()
			if dropErr == nil {
				err = s.packOne(ctx, wants[next])
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			failed = errors.Join(failed, err)
		}
	}
}

// lacking reports whether a machine lacks w and there is no packed copy. A
// machine that did not report since this server started may hold it.
func (s *Server) lacking(w want) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, known := s.entries[w.id]
	if !slices.ContainsFunc(w.Machines, func(m string) bool { return s.lacksLocked(m, e.Digest) }) {
		return false
	}
	return !known || !s.whole(e)
}

// whole reports whether the packed copy of e is there at its size.
func (s *Server) whole(e vmimage.PackedBase) bool {
	info, err := os.Stat(s.file(e.Digest))
	return err == nil && info.Size() == e.PackedSize
}

func (s *Server) packOne(ctx context.Context, w want) error {
	if err := os.MkdirAll(s.cfg.Dir, 0o700); err != nil {
		return fmt.Errorf("envcopy: %w", err)
	}
	tmp := filepath.Join(s.cfg.Dir, "new")
	p, err := s.cfg.Images.PackBase(ctx, w.Ref, tmp)
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, s.file(p.Digest)); err != nil {
		return fmt.Errorf("envcopy: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[w.id] = p
	return s.storeLocked()
}

// dropFilesLocked deletes incomplete copies and those no machine may lack.
// With pressed it also drops copies kept only for silent machines.
// A download under way keeps its open file.
func (s *Server) dropFilesLocked(pressed bool) error {
	files, err := os.ReadDir(s.cfg.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("envcopy: %w", err)
	}
	keep := map[string]bool{indexFile: true}
	for _, w := range s.wants {
		e, known := s.entries[w.id]
		if !known || !s.whole(e) {
			continue
		}
		if slices.ContainsFunc(w.Machines, func(m string) bool {
			return s.lacksLocked(m, e.Digest) || !pressed && !s.held[m].digests[e.Digest]
		}) {
			keep[e.Digest+packedExt] = true
		}
	}
	for _, f := range files {
		if !keep[f.Name()] {
			err = errors.Join(err, os.Remove(filepath.Join(s.cfg.Dir, f.Name())))
		}
	}
	return err
}

func (s *Server) storeLocked() error {
	data, err := json.Marshal(s.entries)
	if err != nil {
		return fmt.Errorf("envcopy: %w", err)
	}
	path := filepath.Join(s.cfg.Dir, indexFile)
	if _, statErr := os.Stat(s.cfg.Dir); errors.Is(statErr, fs.ErrNotExist) && len(s.entries) == 0 {
		return nil
	}
	if err = os.WriteFile(path+".tmp", data, 0o600); err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		return fmt.Errorf("envcopy: %w", err)
	}
	return nil
}

func (s *Server) file(digest string) string { return filepath.Join(s.cfg.Dir, digest+packedExt) }

// Digest names the saved environment ref to a machine, and is empty while
// it was not packed.
func (s *Server) Digest(ref string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.digestLocked(ref)
}

// HeldDigest names ref only after machine reports that exact copy.
func (s *Server) HeldDigest(ref, machine string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	digest := s.digestLocked(ref)
	if !s.held[machine].digests[digest] {
		return ""
	}
	return digest
}

func (s *Server) digestLocked(ref string) string {
	for _, w := range s.wants {
		if w.Ref == ref {
			return s.entries[w.id].Digest
		}
	}
	return ""
}

// Holding is those of machines that hold the saved environment ref.
func (s *Server) Holding(ref string, machines []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	digest := s.digestLocked(ref)
	var holding []string
	for _, m := range machines {
		if digest != "" && s.held[m].digests[digest] {
			holding = append(holding, m)
		}
	}
	return holding
}

// Copied is how many saved environments machine is to have, and how many
// of them it holds.
func (s *Server) Copied(machine string) (held, wanted int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.wants {
		if !slices.Contains(w.Machines, machine) {
			continue
		}
		wanted++
		if s.held[machine].digests[s.entries[w.id].Digest] {
			held++
		}
	}
	return held, wanted
}

// listed is what machine is to have of wants and was packed, in order.
func (s *Server) listed(wants []want, machine string) []vmimage.PackedBase {
	s.mu.Lock()
	defer s.mu.Unlock()
	listed := []vmimage.PackedBase{}
	for _, w := range wants {
		if e, known := s.entries[w.id]; known && slices.Contains(w.Machines, machine) {
			listed = append(listed, e)
		}
	}
	return listed
}

// Handler is the service. Every request is from a machine cfg.Caller knows.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+ListPath, s.list)
	mux.HandleFunc("GET "+ListPath+"/{digest}", s.download)
	mux.HandleFunc("POST "+HeldPath, s.reported)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.cfg.Caller(r.Context()); !ok {
			http.Error(w, "this connection is no joined machine's", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	machine, _ := s.cfg.Caller(r.Context())
	wants, err := s.read(r.Context())
	if err != nil {
		// A machine drops what is not listed.
		slog.Warn("envcopy: read the saved environments a machine may have", "machine", machine, "error", err)
		http.Error(w, "the saved environments cannot be read now", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(Listing{Environments: s.listed(wants, machine)})
}

// allowed reports whether machine may have the environment with digest now.
func (s *Server) allowed(ctx context.Context, machine, digest string) (bool, error) {
	wants, err := s.read(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(s.listed(wants, machine), func(e vmimage.PackedBase) bool { return e.Digest == digest }), nil
}

func (s *Server) reported(w http.ResponseWriter, r *http.Request) {
	var held Held
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxHeld)).Decode(&held); err != nil {
		http.Error(w, "read what the machine holds: "+err.Error(), http.StatusBadRequest)
		return
	}
	machine, _ := s.cfg.Caller(r.Context())
	s.mu.Lock()
	defer s.mu.Unlock()
	holds := map[string]bool{}
	for _, e := range s.entries {
		if slices.Contains(held.Digests, e.Digest) {
			holds[e.Digest] = true
		}
	}
	s.held[machine] = report{holds, time.Now()}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	digest := r.PathValue("digest")
	if !vmimage.ValidDigest(digest) {
		http.Error(w, "that is not the SHA-256 of a saved environment", http.StatusBadRequest)
		return
	}
	machine, _ := s.cfg.Caller(r.Context())
	listed, err := s.allowed(r.Context(), machine, digest)
	if err != nil {
		slog.Warn("envcopy: read the saved environments a machine may have", "machine", machine, "error", err)
		http.Error(w, "the saved environments cannot be read now", http.StatusServiceUnavailable)
		return
	}
	if !listed {
		http.Error(w, "no such saved environment is listed for this machine", http.StatusNotFound)
		return
	}
	f, err := os.Open(s.file(digest))
	if errors.Is(err, fs.ErrNotExist) {
		http.Error(w, "this saved environment is not packed now", http.StatusNotFound)
		return
	}
	if err != nil {
		slog.Warn("envcopy: open a packed environment", "error", err)
		http.Error(w, "read the saved environment", http.StatusInternalServerError)
		return
	}
	defer func() { _ = f.Close() }()
	s.mu.Lock()
	whole := slices.ContainsFunc(slices.Collect(maps.Values(s.entries)), func(e vmimage.PackedBase) bool { return e.Digest == digest && s.whole(e) })
	s.mu.Unlock()
	if !whole {
		// The next pass packs it again.
		http.Error(w, "this saved environment is not packed now", http.StatusNotFound)
		return
	}
	// The connection's own limits are for short requests; the read limit
	// would end r's context while the answer is written.
	control := http.NewResponseController(w)
	if err = control.SetReadDeadline(time.Time{}); err != nil {
		slog.Debug("envcopy: a download keeps its connection's read deadline", "error", err)
	}
	w.Header().Set("Content-Type", "application/zstd")
	http.ServeContent(&slowWriter{
		ResponseWriter: w, control: control, ctx: r.Context(), limit: s.send, recheck: s.recheck, checked: time.Now(),
		allowed: func() (bool, error) { return s.allowed(r.Context(), machine, digest) },
	}, r, "", time.Time{}, struct{ io.ReadSeeker }{f})
}

var errNotAllowed = errors.New("envcopy: the machine may not have this saved environment any more")

// slowWriter writes at most at limit's rate, for as long as the machine
// keeps taking it and may have it.
type slowWriter struct {
	http.ResponseWriter
	control *http.ResponseController
	ctx     context.Context
	limit   *rate.Limiter
	allowed func() (bool, error)
	recheck time.Duration
	checked time.Time
}

func (w *slowWriter) Write(p []byte) (n int, err error) {
	for len(p) > 0 {
		if time.Since(w.checked) >= w.recheck {
			may, checkErr := w.allowed()
			if checkErr != nil {
				return n, checkErr
			}
			if !may {
				return n, errNotAllowed
			}
			w.checked = time.Now()
		}
		chunk := p[:min(len(p), sendChunk)]
		if err = w.limit.WaitN(w.ctx, len(chunk)); err != nil {
			return n, err
		}
		if err = w.control.SetWriteDeadline(time.Now().Add(sendStall)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return n, err
		}
		wrote, writeErr := w.ResponseWriter.Write(chunk)
		if n += wrote; writeErr != nil {
			return n, writeErr
		}
		p = p[len(chunk):]
	}
	return n, nil
}

// heldRefs is the digests among refs, the names of a machine's store.
func heldRefs(refs []string) []string {
	digests := []string{}
	for _, ref := range refs {
		if d := strings.TrimPrefix(ref, repo+":"); vmimage.ValidDigest(d) {
			digests = append(digests, d)
		}
	}
	return digests
}
