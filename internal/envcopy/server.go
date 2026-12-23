package envcopy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

const (
	packEvery = time.Minute
	// sendRate is what all machines together are sent each second, in
	// bytes, and sendChunk the most of it one write takes.
	sendRate  = 32 << 20
	sendChunk = 256 << 10
	// sendStall ends a download whose machine takes nothing for so long.
	sendStall = 30 * time.Second
	maxHeld   = 1 << 20
	indexFile = "index.json"
	packedExt = ".zst"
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
	// Wanted is the image names of the saved environments sessions start
	// from now, in the order to copy them.
	Wanted func(context.Context) ([]string, error)
	// Machines is the joined machines that take sessions. With none,
	// nothing is packed.
	Machines func(context.Context) ([]string, error)
	// Caller is the machine a request is from.
	Caller func(context.Context) (machine string, ok bool)
}

// packed is a stored entry of the index, by the ID of its base disk.
type packed struct {
	vmimage.PackedBase
	// ref is one name of it that is wanted now, and order its place.
	ref   string
	order int
}

// Server packs the wanted environments and serves them to the machines.
type Server struct {
	cfg  Config
	send *rate.Limiter

	mu sync.Mutex
	// entries is by base ID; held is what each machine last reported.
	entries map[string]*packed
	held    map[string]map[string]bool
	wanted  int
}

// NewServer reads what cfg.Dir holds of an earlier run.
func NewServer(cfg Config) (*Server, error) {
	s := &Server{cfg: cfg, send: rate.NewLimiter(sendRate, sendChunk), entries: map[string]*packed{}, held: map[string]map[string]bool{}}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("envcopy: %w", err)
	}
	data, err := os.ReadFile(filepath.Join(cfg.Dir, indexFile))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("envcopy: %w", err)
	}
	if err = json.Unmarshal(data, &s.entries); err != nil {
		return nil, fmt.Errorf("envcopy: read %s: %w", filepath.Join(cfg.Dir, indexFile), err)
	}
	return s, nil
}

// Run packs what is wanted until ctx ends.
func (s *Server) Run(ctx context.Context) {
	tick := time.NewTicker(packEvery)
	defer tick.Stop()
	for {
		var short *disk.Shortage
		switch err := s.Pack(ctx); {
		case ctx.Err() != nil:
			return
		case errors.As(err, &short):
			slog.Info("envcopy: no room to pack a saved environment for the joined machines; trying again later", "error", err)
		case err != nil:
			slog.Warn("envcopy: pack the saved environments for the joined machines", "error", err)
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}

// Pack makes one pass: it drops what is not wanted any more and every packed
// copy all machines hold, then packs, one after another, what a machine
// lacks.
func (s *Server) Pack(ctx context.Context) error {
	machines, err := s.cfg.Machines(ctx)
	if err != nil {
		return err
	}
	refs, err := s.cfg.Wanted(ctx)
	if err != nil {
		return err
	}
	type want struct{ id, ref string }
	var wants []want
	for _, ref := range refs {
		base, lookErr := s.cfg.Images.LookupBase(ref)
		if errors.Is(lookErr, runtime.ErrNotFound) {
			continue
		}
		if lookErr != nil {
			return lookErr
		}
		if !slices.ContainsFunc(wants, func(w want) bool { return w.id == base.ID }) {
			wants = append(wants, want{base.ID, ref})
		}
	}
	s.mu.Lock()
	s.wanted = len(wants)
	for id, e := range s.entries {
		e.order = slices.IndexFunc(wants, func(w want) bool { return w.id == id })
		if e.order < 0 {
			delete(s.entries, id)
			continue
		}
		e.ref = wants[e.order].ref
	}
	err = s.storeLocked()
	s.mu.Unlock()
	if err = errors.Join(err, s.dropFiles(machines)); err != nil {
		return err
	}
	for i, w := range wants {
		if !s.lacking(w.id, machines) {
			continue
		}
		if err = s.packOne(ctx, w.id, w.ref, i); err != nil {
			return err
		}
	}
	return nil
}

// lacking reports whether a machine still needs the packed copy of the base
// id and there is none.
func (s *Server) lacking(id string, machines []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[id]
	if e == nil {
		return len(machines) > 0
	}
	if !s.neededLocked(e.Digest, machines) {
		return false
	}
	_, err := os.Stat(s.file(e.Digest))
	return err != nil
}

func (s *Server) neededLocked(digest string, machines []string) bool {
	return slices.ContainsFunc(machines, func(m string) bool { return !s.held[m][digest] })
}

func (s *Server) packOne(ctx context.Context, id, ref string, order int) error {
	tmp := filepath.Join(s.cfg.Dir, "new")
	p, err := s.cfg.Images.PackBase(ctx, ref, tmp)
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, s.file(p.Digest)); err != nil {
		return fmt.Errorf("envcopy: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[id] = &packed{PackedBase: p, ref: ref, order: order}
	return s.storeLocked()
}

// dropFiles deletes every packed copy no machine needs. A download under
// way keeps its open file.
func (s *Server) dropFiles(machines []string) error {
	files, err := os.ReadDir(s.cfg.Dir)
	if err != nil {
		return fmt.Errorf("envcopy: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	keep := map[string]bool{indexFile: true}
	for _, e := range s.entries {
		if s.neededLocked(e.Digest, machines) {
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
	if err = os.WriteFile(path+".tmp", data, 0o600); err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		return fmt.Errorf("envcopy: %w", err)
	}
	return nil
}

func (s *Server) file(digest string) string { return filepath.Join(s.cfg.Dir, digest+packedExt) }

// Holding is the digest of the saved environment ref names, and those of
// machines that hold it. The digest is empty while it is not packed yet.
func (s *Server) Holding(ref string, machines []string) (digest string, holding []string) {
	base, err := s.cfg.Images.LookupBase(ref)
	if err != nil {
		return "", nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[base.ID]
	if e == nil {
		return "", nil
	}
	for _, m := range machines {
		if s.held[m][e.Digest] {
			holding = append(holding, m)
		}
	}
	return e.Digest, holding
}

// Copied is how many of the wanted environments machine holds, and how many
// are wanted.
func (s *Server) Copied(machine string) (held, wanted int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if s.held[machine][e.Digest] {
			held++
		}
	}
	return held, s.wanted
}

// Handler is the service. Every request is from a machine cfg.Caller knows.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+ListPath, s.list)
	mux.HandleFunc("GET "+ListPath+"/{digest}", s.download)
	mux.HandleFunc("POST "+HeldPath, s.report)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.cfg.Caller(r.Context()); !ok {
			http.Error(w, "this connection is no joined machine's", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) list(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	entries := make([]*packed, 0, len(s.entries))
	for _, e := range s.entries {
		entries = append(entries, e)
	}
	slices.SortFunc(entries, func(a, b *packed) int { return a.order - b.order })
	listing := Listing{Environments: []vmimage.PackedBase{}}
	for _, e := range entries {
		listing.Environments = append(listing.Environments, e.PackedBase)
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(listing)
}

func (s *Server) report(w http.ResponseWriter, r *http.Request) {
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
	s.held[machine] = holds
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	digest := r.PathValue("digest")
	if !vmimage.ValidDigest(digest) {
		http.Error(w, "that is not the SHA-256 of a saved environment", http.StatusBadRequest)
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
	// The connection's own limits are for short requests; the read limit
	// would end r's context while the answer is written.
	control := http.NewResponseController(w)
	if err = control.SetReadDeadline(time.Time{}); err != nil {
		slog.Debug("envcopy: a download keeps its connection's read deadline", "error", err)
	}
	w.Header().Set("Content-Type", "application/zstd")
	http.ServeContent(&slowWriter{ResponseWriter: w, control: control, ctx: r.Context(), limit: s.send}, r, "", time.Time{}, struct{ io.ReadSeeker }{f})
}

// slowWriter writes at most at limit's rate, for as long as the machine
// keeps taking it.
type slowWriter struct {
	http.ResponseWriter
	control *http.ResponseController
	ctx     context.Context
	limit   *rate.Limiter
}

func (w *slowWriter) Write(p []byte) (n int, err error) {
	for len(p) > 0 {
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
