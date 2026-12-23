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

	mu sync.Mutex
	// wants is by base ID too, and nil until the first pass read it.
	wants []want
	// entries is what was packed, by base ID; held is what each machine
	// last reported.
	entries map[string]vmimage.PackedBase
	held    map[string]map[string]bool
}

type want struct {
	Wanted
	id string
}

// NewServer reads what cfg.Dir holds of an earlier run.
func NewServer(cfg Config) (*Server, error) {
	s := &Server{cfg: cfg, send: rate.NewLimiter(sendRate, sendChunk), entries: map[string]vmimage.PackedBase{}, held: map[string]map[string]bool{}}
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
// copy no machine lacks, then packs, one after another, what one does.
func (s *Server) Pack(ctx context.Context) error {
	wanted, err := s.cfg.Wanted(ctx)
	if err != nil {
		return err
	}
	wants := []want{}
	for _, w := range wanted {
		base, lookErr := s.cfg.Images.LookupBase(w.Ref)
		if errors.Is(lookErr, runtime.ErrNotFound) {
			continue
		}
		if lookErr != nil {
			return lookErr
		}
		wants = append(wants, want{w, base.ID})
	}
	s.mu.Lock()
	s.wants = wants
	for id := range s.entries {
		if !slices.ContainsFunc(wants, func(w want) bool { return w.id == id }) {
			delete(s.entries, id)
		}
	}
	err = errors.Join(s.storeLocked(), s.dropFilesLocked())
	s.mu.Unlock()
	if err != nil {
		return err
	}
	for _, w := range wants {
		if !s.lacking(w) {
			continue
		}
		if err = s.packOne(ctx, w); err != nil {
			return err
		}
	}
	return nil
}

// lacking reports whether a machine needs a packed copy of w and there is
// none.
func (s *Server) lacking(w want) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.neededLocked(w) {
		return false
	}
	e, known := s.entries[w.id]
	if !known {
		return true
	}
	_, err := os.Stat(s.file(e.Digest))
	return err != nil
}

func (s *Server) neededLocked(w want) bool {
	return slices.ContainsFunc(w.Machines, func(m string) bool { return !s.held[m][s.entries[w.id].Digest] })
}

func (s *Server) packOne(ctx context.Context, w want) error {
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

// dropFilesLocked deletes every packed copy no machine needs. A download
// under way keeps its open file.
func (s *Server) dropFilesLocked() error {
	files, err := os.ReadDir(s.cfg.Dir)
	if err != nil {
		return fmt.Errorf("envcopy: %w", err)
	}
	keep := map[string]bool{indexFile: true}
	for _, w := range s.wants {
		if s.neededLocked(w) {
			keep[s.entries[w.id].Digest+packedExt] = true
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

// Digest names the saved environment ref to a machine, and is empty while
// it was not packed.
func (s *Server) Digest(ref string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.wants {
		if w.Ref == ref {
			return s.entries[w.id].Digest
		}
	}
	return ""
}

// Holding is those of machines that hold the saved environment ref.
func (s *Server) Holding(ref string, machines []string) []string {
	digest := s.Digest(ref)
	s.mu.Lock()
	defer s.mu.Unlock()
	var holding []string
	for _, m := range machines {
		if digest != "" && s.held[m][digest] {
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
		if s.held[machine][s.entries[w.id].Digest] {
			held++
		}
	}
	return held, wanted
}

// listedLocked is what machine is to have and was packed, in order.
func (s *Server) listedLocked(machine string) []vmimage.PackedBase {
	listed := []vmimage.PackedBase{}
	for _, w := range s.wants {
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
	mux.HandleFunc("POST "+HeldPath, s.report)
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
	s.mu.Lock()
	known, listing := s.wants != nil, Listing{Environments: s.listedLocked(machine)}
	s.mu.Unlock()
	if !known {
		// A machine drops what is not listed.
		http.Error(w, "the saved environments are not read yet", http.StatusServiceUnavailable)
		return
	}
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
	for _, e := range s.listedLocked(machine) {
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
	machine, _ := s.cfg.Caller(r.Context())
	s.mu.Lock()
	listed := slices.ContainsFunc(s.listedLocked(machine), func(e vmimage.PackedBase) bool { return e.Digest == digest })
	s.mu.Unlock()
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
