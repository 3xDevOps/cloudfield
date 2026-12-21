package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// A slot is a helper of the VM's session that runs beside it
// (engineering/vm-guest.md#helpers): trees of its own, a cgroup under the
// session's, a holder process that owns its PID, network and IPC
// namespaces, and sockets only it reaches. The VM stays the wall: these
// keep helpers of one owner from tripping over each other.
const (
	// slotRecordsDir holds each slot's record and temporary directory, on
	// the data disk and out of the session's reach.
	slotRecordsDir = dataRoot + "/helpers"
	// slotRunDir holds what a boot makes for each slot.
	slotRunDir = privateDir + "/helpers"
	// slotTreesDir holds each tree with its repository, by key, at the one
	// path the files git keeps of a linked worktree name: the git service
	// and the tree's slot both find them there.
	slotTreesDir = "/run/cloudfield-helpers"
	// slotCgroups holds one cgroup per slot.
	slotCgroups = "/sys/fs/cgroup" + sessionCgroupParent + "/helpers"
	maxSlots    = 64
	// slotFilesMax bounds the files of one slot's socket directories.
	slotFilesMax = 64 << 10
	slotDrained  = 10 * time.Second
	slotSampled  = time.Minute
	maxRetired   = 1024
	maxPrivate   = 16
)

type slotState string

const (
	slotActive   slotState = "active"
	slotQuiesced slotState = "quiesced"
	slotRemoving slotState = "removing"
)

// slotRecord is what the guest keeps of a slot on the data disk. PID 1
// writes it and the git service reads it: the session can do neither, so
// the paths git is given come from here and never from a tree.
type slotRecord struct {
	Run         string         `json:"run"`
	Generation  uint64         `json:"generation"`
	Incarnation string         `json:"incarnation"`
	Index       int            `json:"index"`
	State       slotState      `json:"state"`
	UID         int            `json:"uid"`
	GID         int            `json:"gid"`
	Trees       []slotTree     `json:"trees"`
	Sockets     []guest.Socket `json:"sockets,omitempty"`
	Files       []slotFile     `json:"files,omitempty"`
	// Private are the directories the slot gets one of its own over.
	Private []string `json:"private,omitempty"`
	// Overlay are the directories the slot sees through a layer of its
	// own, Seed the files copied once into its private directories, and
	// Loopbacks the ports of its own loopback relayed to its sockets.
	Overlay   []string         `json:"overlay,omitempty"`
	Seed      []string         `json:"seed,omitempty"`
	Loopbacks []guest.Loopback `json:"loopbacks,omitempty"`
	// Through are the files beneath Overlay the slot writes as the session
	// does.
	Through []string `json:"through,omitempty"`
	// Conversations are the directories beneath Overlay whose files a copy
	// brings from the slot's layer into the VM's own.
	Conversations []string `json:"conversations,omitempty"`
	// Shown are the directories beneath Overlay the slot also finds inside
	// one of Private.
	Shown []slotShown `json:"shown,omitempty"`
	// RootPrivate are the directories the slot gets one of its own over
	// that root owns.
	RootPrivate []string `json:"root_private,omitempty"`
	// Quiesces counts the times the slot went from active to quiesced. A
	// parked marker names the one it was made in and stands for no other:
	// the slot may have run in between.
	Quiesces uint64 `json:"quiesces,omitempty"`
	// Source is the address the slot's packets leave the VM under; the
	// zero one is the VM's own.
	Source netip.Addr `json:"source,omitzero"`
}

// slotTree is one tree of a slot: a linked worktree on Branch, cut from
// the checkout ParentKey at Commit and shown to the slot at Target, where
// the session sees that checkout.
type slotTree struct {
	Key       string `json:"key"`
	ParentKey string `json:"parent_key"`
	Commit    string `json:"commit"`
	Branch    string `json:"branch"`
	Target    string `json:"target"`
}

type slotFile struct {
	Path string `json:"path"`
	Data []byte `json:"data"`
}

// A tree's directory holds three: the worktree itself, the repository it
// is linked to, which is the slot's to write, and the objects of the
// checkout it was cut from as they were then, which only the guest writes.
const (
	treeFiles   = "tree"
	treeGit     = "git"
	treeObjects = "objects"
)

// disk is the tree's directory on its checkout's disk, beside the checkout
// and so on one filesystem with its objects.
func (t slotTree) disk(disks string) string {
	return filepath.Join(disks, t.ParentKey, "helpers", t.Key)
}

func (t slotTree) shown(trees string) string { return filepath.Join(trees, t.Key) }

func slotRecordPath(dir, run string) string { return filepath.Join(dir, run+".json") }

// parkedPath is the marker the git service leaves once it parked key's
// tree in the checkout it was cut from, and cutPath the one it
// leaves once the tree is cut. branchPath holds the commit the git service
// last gave that checkout's copy of the branch.
func parkedPath(dir, run, key string) string { return filepath.Join(dir, run+".parked."+key) }

// parkedMark is what a parked marker holds: the life of the helper and the
// quiesce the tree was parked in, and what the park left in the checkout.
// Head is the commit of the tree's branch there, on the checkout's copy of
// the branch or, when the checkout had moved that, under the ref Kept.
// Dropped is a park with discard whose checkout took nothing.
type parkedMark struct {
	Incarnation string `json:"incarnation"`
	Quiesces    uint64 `json:"quiesces"`
	Discard     bool   `json:"discard,omitempty"`
	Head        string `json:"head,omitempty"`
	Kept        string `json:"kept,omitempty"`
	Dropped     bool   `json:"dropped,omitempty"`
}

func writeParked(path string, mark parkedMark) error {
	data, err := json.Marshal(mark)
	if err != nil {
		return err
	}
	return replaceAtomically(path, data)
}

func readParked(path string) (parkedMark, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return parkedMark{}, err
	}
	var mark parkedMark
	if err = json.Unmarshal(data, &mark); err != nil {
		return parkedMark{}, fmt.Errorf("read %s: %w", path, err)
	}
	return mark, nil
}

func cutPath(dir, run, key string) string    { return filepath.Join(dir, run+".cut."+key) }
func branchPath(dir, run, key string) string { return filepath.Join(dir, run+".branch."+key) }

// landingPath holds the commit a park is about to move that branch to,
// from before the move until branchPath holds it.
func landingPath(dir, run, key string) string { return filepath.Join(dir, run+".landing."+key) }

// treeNotes are the files the git service keeps of one tree of a run.
func treeNotes(dir, run, key string) []string {
	return []string{parkedPath(dir, run, key), cutPath(dir, run, key), branchPath(dir, run, key), landingPath(dir, run, key)}
}

var branchName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)

var commitID = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

func writeSlotRecord(dir string, rec slotRecord) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return replaceAtomically(slotRecordPath(dir, rec.Run), data)
}

// replaceAtomically writes a file a reader in another process sees whole.
func replaceAtomically(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readSlotRecord(path string) (slotRecord, error) {
	var rec slotRecord
	data, err := os.ReadFile(path)
	if err != nil {
		return rec, err
	}
	if err = json.Unmarshal(data, &rec); err != nil {
		return rec, fmt.Errorf("read %s: %w", path, err)
	}
	return rec, nil
}

func readSlotRecords(dir string) ([]slotRecord, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var recs []slotRecord
	for _, path := range paths {
		if filepath.Base(path) == retiredFile {
			continue
		}
		rec, readErr := readSlotRecord(path)
		if readErr != nil {
			return nil, readErr
		}
		recs = append(recs, rec)
	}
	return recs, nil
}

const retiredFile = "retired.json"

// slot is one helper the guest holds. But for its Files, rec never changes
// once the slot is in the table, so it is read without a lock; its State is
// only what the slot started with, and state the one that stands. op
// serializes the calls that change the slot, Files among them, and a spawn
// holds it shared. A call takes op before
// the table's mu, never after.
type slot struct {
	op    sync.RWMutex
	rec   slotRecord
	state slotState
	// quiesces is the record's Quiesces as it stands.
	quiesces uint64
	// gone is set once the slot left the table: a call that waited for op
	// meanwhile holds a slot that is no longer the run's.
	gone bool
	// ready is set once everything the slot needs is in place.
	ready    bool
	frozen   bool
	cgroup   string
	procs    *os.File
	holder   *process
	forwards []*forward
	// loopbacks listen in the holder's network namespace.
	loopbacks []net.Listener
	stop      context.CancelFunc
	// treeBytes and treeAt are the last measurement of the trees.
	treeBytes atomic.Uint64
	treeAt    atomic.Int64
	// conns are the connections ConnectHelper made to this life's
	// sockets, which its removal hangs up.
	connMu sync.Mutex
	conns  []*process
}

// recorded is the slot's record in state.
func (s *slot) recorded(state slotState) slotRecord {
	rec := s.rec
	rec.State, rec.Quiesces = state, s.quiesces
	return rec
}

func (s *slot) dir() string  { return filepath.Join(slotRunDir, s.rec.Run) }
func (s *slot) view() string { return filepath.Join(s.dir(), "view.json") }
func (s *slot) tmp() string  { return filepath.Join(slotRecordsDir, s.rec.Run+".tmp") }

// private is the slot's own directory for the i-th of its record's.
func (s *slot) private(i int) string {
	return filepath.Join(slotRecordsDir, s.rec.Run+".private", strconv.Itoa(i))
}

// slotSystem is what a slot needs of the VM, which tests replace.
type slotSystem struct {
	// place makes the slot's cgroup, mounts, holder, network and sockets.
	place func(ctx context.Context, t *slots, s *slot) error
	// freeze freezes or thaws the slot's cgroup.
	freeze func(ctx context.Context, s *slot, frozen bool) error
	// clear ends the slot's processes and removes what place made.
	clear func(ctx context.Context, t *slots, s *slot) error
	// check refuses a new slot whose record names what the VM does not
	// have, before anything of it is recorded.
	check func(rec slotRecord) error
	// upper is the upper directory of the slot's layer over the i-th of its
	// record's Overlay.
	upper func(s *slot, i int) string
	// dialDir is the slot's own directory for dir of its view, one of its
	// root directories or its /tmp, where Connect dials.
	dialDir func(s *slot, dir string) string
	// files writes the files of the slot's session directory, as its
	// record holds them, where a placed slot reads them.
	files func(t *slots, s *slot) error
	// group makes a cgroup of its own for one command of the slot.
	group func(s *slot) (*commandGroup, error)
}

// slots are the helpers of the VM's session.
type slots struct {
	records   string
	procs     *processes
	checkouts []guest.CheckoutMount
	sockets   []guest.Socket
	system    slotSystem

	mu    sync.Mutex
	byRun map[string]*slot
	// targets lives as long as /run's tmpfs. Placement and removal hold
	// the slot's op before taking mu to change it.
	targets map[string]*slotTarget
	// retired are the incarnations that were removed: a start that names
	// one arrives after its replacement and is refused.
	retired []string
}

func retiredName(run, incarnation string) string { return run + "/" + incarnation }

// newSlots reads the records an earlier boot left.
func newSlots(records string, procs *processes, cfg guest.Config, system slotSystem) (*slots, error) {
	t := &slots{records: records, procs: procs, checkouts: cfg.Checkouts, sockets: cfg.Sockets, system: system, byRun: map[string]*slot{}}
	data, err := os.ReadFile(filepath.Join(records, retiredFile))
	if err == nil {
		err = json.Unmarshal(data, &t.retired)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the retired helpers: %w", err)
	}
	recs, err := readSlotRecords(records)
	if err != nil {
		return nil, err
	}
	for _, rec := range recs {
		t.byRun[rec.Run] = &slot{rec: rec, state: rec.State, quiesces: rec.Quiesces}
	}
	return t, nil
}

// recover gives every recorded slot its place back after a boot, and ends
// the removal a boot cut short. A slot it cannot place stays recorded and
// refuses processes, for a repeated start or a removal.
func (t *slots) recover(ctx context.Context) {
	t.mu.Lock()
	held := make([]*slot, 0, len(t.byRun))
	for _, s := range t.byRun {
		held = append(held, s)
	}
	t.mu.Unlock()
	for _, s := range held {
		s.op.Lock()
		var err error
		if s.state == slotRemoving {
			err = t.finishRemoval(ctx, s)
		} else if err = t.place(ctx, s); err == nil && s.state == slotQuiesced {
			err = t.system.freeze(ctx, s, true)
			s.frozen = err == nil
		}
		s.op.Unlock()
		if err != nil {
			slog.Error("guest: recover a helper", "run", s.rec.Run, "error", err)
		}
	}
}

func (t *slots) place(ctx context.Context, s *slot) error {
	if err := t.system.place(ctx, t, s); err != nil {
		return err
	}
	s.ready = true
	return nil
}

// errStale is a call that names another life of the helper than the one
// the guest holds.
var errStale = errors.New("the call names another incarnation of the helper")

// held returns the slot a call names, refusing one of another generation
// or incarnation.
func (t *slots) held(ref *guestpb.HelperRef) (*slot, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.byRun[ref.GetRunId()]
	if !ok {
		return nil, fmt.Errorf("%w: helper %s", errUnknown, ref.GetRunId())
	}
	if s.rec.Generation != ref.GetGeneration() || s.rec.Incarnation != ref.GetIncarnation() {
		return nil, fmt.Errorf("%w: %s runs as generation %d, incarnation %s", errStale, s.rec.Run, s.rec.Generation, s.rec.Incarnation)
	}
	return s, nil
}

// lock returns the slot a call names with its op held, for a change. A slot
// that left the table while the call waited is refused: the run may be
// another life's by now.
func (t *slots) lock(ref *guestpb.HelperRef) (*slot, error) {
	s, err := t.held(ref)
	if err != nil {
		return nil, err
	}
	s.op.Lock()
	if s.gone {
		s.op.Unlock()
		return nil, fmt.Errorf("%w: helper %s was removed", errStale, s.rec.Run)
	}
	return s, nil
}

// record checks a start request against the VM and makes its record.
func (t *slots) record(req *guestpb.StartHelperRequest) (slotRecord, error) {
	ref := req.GetHelper()
	rec := slotRecord{
		Run: ref.GetRunId(), Generation: ref.GetGeneration(), Incarnation: ref.GetIncarnation(),
		State: slotActive, UID: int(req.GetUid()), GID: int(req.GetGid()),
	}
	if !guest.ValidCheckoutKey(rec.Run) || !guest.ValidCheckoutKey(rec.Incarnation) {
		return rec, fmt.Errorf("%w: a helper needs a run and an incarnation of letters, digits, - and _", errInvalid)
	}
	if len(req.GetTrees()) == 0 {
		return rec, fmt.Errorf("%w: a helper needs a tree", errInvalid)
	}
	if address := req.GetAddress(); address != "" {
		source, err := netip.ParseAddr(address)
		if err != nil || !source.Is4() {
			return rec, fmt.Errorf("%w: address %q is no IPv4 address", errInvalid, address)
		}
		rec.Source = source
	}
	for _, tree := range req.GetTrees() {
		i := slices.IndexFunc(t.checkouts, func(m guest.CheckoutMount) bool { return m.Key == tree.GetParentKey() })
		switch {
		case i < 0:
			return rec, fmt.Errorf("%w: the VM has no checkout %q", errInvalid, tree.GetParentKey())
		case !guest.ValidCheckoutKey(tree.GetKey()) || slices.ContainsFunc(t.checkouts, func(m guest.CheckoutMount) bool { return m.Key == tree.GetKey() }):
			return rec, fmt.Errorf("%w: tree key %q", errInvalid, tree.GetKey())
		case !commitID.MatchString(tree.GetCommit()):
			return rec, fmt.Errorf("%w: tree %s needs a full commit id", errInvalid, tree.GetKey())
		case !branchName.MatchString(tree.GetBranch()) || strings.Contains(tree.GetBranch(), ".."):
			return rec, fmt.Errorf("%w: tree %s needs a branch name", errInvalid, tree.GetKey())
		case slices.ContainsFunc(rec.Trees, func(o slotTree) bool { return o.Key == tree.GetKey() || o.ParentKey == tree.GetParentKey() }):
			return rec, fmt.Errorf("%w: tree %s is named twice", errInvalid, tree.GetKey())
		}
		rec.Trees = append(rec.Trees, slotTree{Key: tree.GetKey(), ParentKey: tree.GetParentKey(), Commit: tree.GetCommit(), Branch: tree.GetBranch(), Target: t.checkouts[i].Target})
	}
	for _, s := range req.GetSockets() {
		if err := slotPath(s.GetPath()); err != nil || s.GetPort() < guest.HelperPortBase {
			return rec, fmt.Errorf("%w: socket %q on port %d", errInvalid, s.GetPath(), s.GetPort())
		}
		rec.Sockets = append(rec.Sockets, guest.Socket{Port: s.GetPort(), Path: s.GetPath()})
	}
	size := 0
	for _, f := range req.GetFiles() {
		if err := slotPath(f.GetPath()); err != nil {
			return rec, fmt.Errorf("%w: file %q", errInvalid, f.GetPath())
		}
		if size += len(f.GetData()); size > slotFilesMax {
			return rec, fmt.Errorf("%w: the helper's files are over %d bytes", errInvalid, slotFilesMax)
		}
		rec.Files = append(rec.Files, slotFile{Path: f.GetPath(), Data: f.GetData()})
	}
	for _, dir := range req.GetPrivate() {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" || len(rec.Private) == maxPrivate ||
			strings.HasPrefix(dir+"/", privateDir+"/") || strings.HasPrefix(dir+"/", slotTreesDir+"/") {
			return rec, fmt.Errorf("%w: private directory %q", errInvalid, dir)
		}
		rec.Private = append(rec.Private, dir)
	}
	if err := recordState(&rec, req); err != nil {
		return rec, err
	}
	return rec, t.recordRoot(&rec, req)
}

// slotPath accepts the path of a socket or file of a slot: absolute, clean
// and in a directory under /run, which the slot gets a directory of its own
// over.
func slotPath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !strings.HasPrefix(filepath.Dir(path), "/run/") ||
		strings.HasPrefix(path, privateDir+"/") || strings.HasPrefix(path, slotTreesDir+"/") {
		return errInvalid
	}
	return nil
}

// start places a new slot, or goes on placing the one a repeat names.
func (t *slots) start(ctx context.Context, req *guestpb.StartHelperRequest) error {
	rec, err := t.record(req)
	if err != nil {
		return err
	}
	for {
		s, repeat, claimErr := t.claim(rec)
		if claimErr != nil {
			return claimErr
		}
		if repeat {
			s.op.Lock()
			if s.gone {
				// It went while this call waited: the table says what the
				// run is now.
				s.op.Unlock()
				continue
			}
		}
		err = t.startHeld(ctx, s, repeat)
		s.op.Unlock()
		return err
	}
}

// claim returns the slot a start names. A new one comes with its op held,
// so no other call has it before the start placed it; the caller takes a
// repeat's op itself, once claim let go of the table.
func (t *slots) claim(rec slotRecord) (s *slot, repeat bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if slices.Contains(t.retired, retiredName(rec.Run, rec.Incarnation)) {
		return nil, false, fmt.Errorf("%w: incarnation %s of %s was removed", errStale, rec.Incarnation, rec.Run)
	}
	if s, repeat = t.byRun[rec.Run]; repeat {
		if s.rec.Generation != rec.Generation || s.rec.Incarnation != rec.Incarnation {
			return nil, false, fmt.Errorf("%w: %s runs as generation %d, incarnation %s; remove it first", errStale, s.rec.Run, s.rec.Generation, s.rec.Incarnation)
		}
		// The host counts what leaves under the address it names as the
		// helper's, so a repeat that names another one is not this start.
		// A helper started without one keeps the VM's.
		if s.rec.Source.IsValid() && s.rec.Source != rec.Source {
			return nil, false, fmt.Errorf("%w: helper %s was started with another address", errInvalid, s.rec.Run)
		}
		return s, true, nil
	}
	if rec.Index = t.freeIndex(); rec.Index < 0 {
		return nil, false, fmt.Errorf("%w: the VM already holds %d helpers", errExists, maxSlots)
	}
	for _, other := range t.byRun {
		if rec.Source.IsValid() && other.rec.Source == rec.Source {
			return nil, false, fmt.Errorf("%w: address %s belongs to helper %s", errInvalid, rec.Source, other.rec.Run)
		}
	}
	for _, tree := range rec.Trees {
		for _, other := range t.byRun {
			if slices.ContainsFunc(other.rec.Trees, func(o slotTree) bool { return o.Key == tree.Key }) {
				return nil, false, fmt.Errorf("%w: tree key %q belongs to helper %s", errInvalid, tree.Key, other.rec.Run)
			}
		}
	}
	s = &slot{rec: rec, state: slotActive}
	s.op.Lock()
	t.byRun[rec.Run] = s
	return s, false, nil
}

// startHeld records a new slot and places it. The caller holds s.op.
func (t *slots) startHeld(ctx context.Context, s *slot, repeat bool) error {
	if repeat {
		if s.state != slotActive {
			return fmt.Errorf("%w: helper %s is %s", errPaused, s.rec.Run, s.state)
		}
		if s.ready {
			return nil
		}
	} else {
		err := t.system.check(s.rec)
		if err == nil {
			if err = t.recordNew(s); err != nil {
				err = fmt.Errorf("record helper %s: %w", s.rec.Run, err)
			}
		}
		if err != nil {
			s.gone = true
			t.mu.Lock()
			delete(t.byRun, s.rec.Run)
			t.mu.Unlock()
			return err
		}
	}
	if err := t.place(ctx, s); err != nil {
		return fmt.Errorf("place helper %s: %w", s.rec.Run, err)
	}
	return nil
}

// recordNew writes the record of a life that starts. A call of the git
// service for an earlier life of the run may have ended after that life's
// removal, and what it left of a tree says nothing of this life's; neither
// does what an earlier life's copies left.
func (t *slots) recordNew(s *slot) error {
	left := []string{copiedPath(t.records, s.rec.Run), copyingPath(t.records, s.rec.Run)}
	for _, tree := range s.rec.Trees {
		left = append(left, treeNotes(t.records, s.rec.Run, tree.Key)...)
	}
	for _, note := range left {
		if err := os.Remove(note); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return writeSlotRecord(t.records, s.recorded(slotActive))
}

// freeIndex is the lowest slot number no helper holds, -1 for none. The
// caller holds mu.
func (t *slots) freeIndex() int {
	for i := range maxSlots {
		taken := false
		for _, s := range t.byRun {
			taken = taken || s.rec.Index == i
		}
		if !taken {
			return i
		}
	}
	return -1
}

// admit returns how a process of the helper ref names starts, and the
// release its caller runs once the process started or failed to: until
// then the slot is neither quiesced nor removed. A slot takes processes
// once every tree is cut, so nothing of it writes a tree the git service
// still makes.
func (t *slots) admit(ref *guestpb.HelperRef) (spawnSpec, func(), error) {
	s, err := t.held(ref)
	if err != nil {
		return spawnSpec{}, nil, err
	}
	run := s.rec.Run
	s.op.RLock()
	if s.gone {
		s.op.RUnlock()
		return spawnSpec{}, nil, fmt.Errorf("%w: helper %s was removed", errStale, run)
	}
	if !s.ready || s.frozen || s.state != slotActive {
		s.op.RUnlock()
		return spawnSpec{}, nil, fmt.Errorf("%w: helper %s takes no processes now", errPaused, run)
	}
	for _, tree := range s.rec.Trees {
		if _, err = os.Stat(cutPath(t.records, run, tree.Key)); err != nil {
			s.op.RUnlock()
			return spawnSpec{}, nil, fmt.Errorf("%w: tree %s of helper %s is not cut: %v", errPaused, tree.Key, run, err)
		}
	}
	return spawnSpec{cgroup: s.procs, slot: s.view(), owner: s}, s.op.RUnlock, nil
}

// stopCommand ends the command id of the helper ref names, also in a
// frozen or quiesced helper, which is not thawed for it. It holds the
// slot shared while it waits, so a removal of the helper waits for it and
// clears no cgroup beneath it.
func (t *slots) stopCommand(ctx context.Context, ref *guestpb.HelperRef, id string) error {
	s, err := t.held(ref)
	if err != nil {
		return err
	}
	s.op.RLock()
	defer s.op.RUnlock()
	if s.gone {
		return fmt.Errorf("%w: helper %s was removed", errStale, s.rec.Run)
	}
	return t.procs.stop(ctx, s, id)
}

// remove ends a quiesced slot whose every tree is parked. The record says
// removing before anything goes, so a repeat, also after a boot, ends the
// same removal and never revives the slot.
func (t *slots) remove(ctx context.Context, ref *guestpb.HelperRef) error {
	s, err := t.held(ref)
	if err != nil {
		return err
	}
	s.op.Lock()
	defer s.op.Unlock()
	if s.gone {
		// Another removal ended it while this one waited.
		return nil
	}
	switch s.state {
	case slotActive:
		return fmt.Errorf("%w: quiesce helper %s first", errPaused, s.rec.Run)
	case slotQuiesced:
		for _, tree := range s.rec.Trees {
			// A park that began before the helper last ran, or in an earlier
			// life of it, may end late: what it left stands for another
			// quiesce.
			if parked, readErr := readParked(parkedPath(t.records, s.rec.Run, tree.Key)); readErr != nil || parked.Incarnation != s.rec.Incarnation || parked.Quiesces != s.quiesces {
				return fmt.Errorf("%w: tree %s of helper %s is not parked since the helper was quiesced: %v", errPaused, tree.Key, s.rec.Run, readErr)
			}
		}
		if len(s.rec.Conversations) > 0 {
			if mark, readErr := readCopied(copiedPath(t.records, s.rec.Run)); readErr != nil || mark.Quiesces != s.quiesces {
				return fmt.Errorf("%w: the conversations of helper %s are not copied since the helper was quiesced: %v", errPaused, s.rec.Run, readErr)
			}
		}
		if err = writeSlotRecord(t.records, s.recorded(slotRemoving)); err != nil {
			return err
		}
		s.state = slotRemoving
	}
	return t.finishRemoval(ctx, s)
}

// finishRemoval clears a slot whose record says removing, retires its
// incarnation and forgets it. The caller holds s.op.
func (t *slots) finishRemoval(ctx context.Context, s *slot) error {
	s.ready = false
	s.hangUp()
	if err := t.system.clear(ctx, t, s); err != nil {
		return fmt.Errorf("remove helper %s: %w", s.rec.Run, err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.retired = append(t.retired, retiredName(s.rec.Run, s.rec.Incarnation))
	if len(t.retired) > maxRetired {
		t.retired = t.retired[len(t.retired)-maxRetired:]
	}
	data, err := json.Marshal(t.retired)
	if err == nil {
		err = replaceAtomically(filepath.Join(t.records, retiredFile), data)
	}
	if err != nil {
		return fmt.Errorf("retire helper %s: %w", s.rec.Run, err)
	}
	for _, tree := range s.rec.Trees {
		for _, note := range treeNotes(t.records, s.rec.Run, tree.Key) {
			_ = os.Remove(note)
		}
	}
	_ = os.Remove(copiedPath(t.records, s.rec.Run))
	_ = os.Remove(copyingPath(t.records, s.rec.Run))
	if err = os.Remove(slotRecordPath(t.records, s.rec.Run)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	delete(t.byRun, s.rec.Run)
	s.gone = true
	return nil
}

func (t *slots) samples() []*guestpb.HelperSample {
	t.mu.Lock()
	held := make([]*slot, 0, len(t.byRun))
	for _, s := range t.byRun {
		held = append(held, s)
	}
	t.mu.Unlock()
	slices.SortFunc(held, func(a, b *slot) int { return strings.Compare(a.rec.Run, b.rec.Run) })
	var out []*guestpb.HelperSample
	for _, s := range held {
		s.op.RLock()
		if s.ready {
			sample := &guestpb.HelperSample{
				RunId: s.rec.Run, Incarnation: s.rec.Incarnation, Frozen: s.frozen,
				TreeBytes: s.treeBytes.Load(), TreeUnixNanos: s.treeAt.Load(),
			}
			readSlotCgroup(s.cgroup, sample)
			out = append(out, sample)
		}
		s.op.RUnlock()
	}
	return out
}

// readSlotCgroup fills what the slot's cgroup counts. A counter that
// cannot be read stays 0.
func readSlotCgroup(dir string, sample *guestpb.HelperSample) {
	if cpu, err := readCounters(filepath.Join(dir, "cpu.stat"), 1000); err == nil {
		sample.CpuUsageNanos = cpu["usage_usec"]
	}
	current, _ := readCgroupValue(filepath.Join(dir, "memory.current"))
	if stat, err := readCounters(filepath.Join(dir, "memory.stat"), 1); err == nil {
		current -= min(current, stat["inactive_file"])
	}
	sample.MemoryBytes = current
	sample.Pids, _ = readCgroupValue(filepath.Join(dir, "pids.current"))
}

func readCgroupValue(name string) (uint64, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
}

// measureTrees counts the disk the slot's trees take once now and then
// every slotSampled, until ctx ends.
func (s *slot) measureTrees(ctx context.Context) {
	for {
		total := slotTreeBytes(ctx, disksDir, s.rec.Trees)
		if ctx.Err() != nil {
			return
		}
		s.treeBytes.Store(total)
		s.treeAt.Store(time.Now().UnixNano())
		select {
		case <-ctx.Done():
			return
		case <-time.After(slotSampled):
		}
	}
}

// slotTreeBytes is the disk trees take: each worktree and its repository. The
// objects a tree borrows are its checkout's files under another name, and
// counted there.
func slotTreeBytes(ctx context.Context, disks string, trees []slotTree) uint64 {
	var total uint64
	for _, tree := range trees {
		for _, sub := range []string{treeFiles, treeGit} {
			_ = filepath.WalkDir(filepath.Join(tree.disk(disks), sub), func(_ string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if info, infoErr := d.Info(); infoErr == nil {
					if st, ok := info.Sys().(*syscall.Stat_t); ok {
						total += uint64(st.Blocks) * 512
					}
				}
				return ctx.Err()
			})
		}
	}
	return total
}

// socketDirs are the directories a slot gets one of its own over: those
// of the VM's forwarded sockets, so it reaches none of them, the session
// directory, and those of its own sockets and files.
func (t *slots) socketDirs(rec slotRecord) []string {
	dirs := []string{coordtransport.MountDir}
	for _, s := range t.sockets {
		dirs = append(dirs, filepath.Dir(s.Path))
	}
	for _, s := range rec.Sockets {
		dirs = append(dirs, filepath.Dir(s.Path))
	}
	for _, f := range rec.Files {
		dirs = append(dirs, filepath.Dir(f.Path))
	}
	slices.Sort(dirs)
	return slices.Compact(dirs)
}

// slotView is what a process of a slot mounts in its own mount namespace
// before it runs. Everything it has of the VM turns read-only; then come
// masks, which hide a directory under an empty one and a file under
// /dev/null, and binds, whose sources it takes before the masks hide them
// and which it may write unless they say otherwise.
type slotView struct {
	// Holder is the process whose namespaces the slot's processes join.
	Holder int        `json:"holder"`
	Binds  []viewBind `json:"binds"`
	Masks  []string   `json:"masks"`
}

type viewBind struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// viewOf lists the slot's mounts, each after the one it lies in. exists
// reports whether a path of the VM is there to mount over, and mounts is
// what the VM has mounted.
func (t *slots) viewOf(s *slot, holder int, exists func(string) bool, mounts map[string]bool, isFile func(string) bool) slotView {
	view := slotView{Holder: holder}
	for i, dir := range s.rec.Overlay {
		view.Binds = append(view.Binds, viewBind{Source: s.overlay(i), Target: dir})
	}
	for i, path := range s.rec.Through {
		view.Binds = append(view.Binds, viewBind{Source: s.through(i), Target: path})
	}
	for _, m := range t.checkouts {
		i := slices.IndexFunc(s.rec.Trees, func(tree slotTree) bool { return tree.ParentKey == m.Key })
		if i >= 0 {
			shown := s.rec.Trees[i].shown(slotTreesDir)
			view.Binds = append(view.Binds,
				viewBind{Source: filepath.Join(shown, treeFiles), Target: m.Target},
				viewBind{Source: filepath.Join(shown, treeGit), Target: filepath.Join(shown, treeGit)},
				viewBind{Source: filepath.Join(shown, treeObjects), Target: filepath.Join(shown, treeObjects), ReadOnly: true},
			)
		} else {
			// A checkout the slot has no tree of stays the session's.
			view.Binds = append(view.Binds, viewBind{Source: m.Target, Target: m.Target, ReadOnly: true})
		}
	}
	view.Binds = append(view.Binds,
		viewBind{Source: s.tmp(), Target: "/tmp"},
		viewBind{Source: filepath.Join(s.dir(), "shm"), Target: "/dev/shm"},
	)
	for i, dir := range t.socketDirs(s.rec) {
		source := filepath.Join(s.dir(), "sock", strconv.Itoa(i))
		targets := []string{dir}
		if dir == coordtransport.MountDir {
			targets = append(targets, coordtransport.CloudfieldMountDir)
		}
		for _, target := range targets {
			if target == dir || exists(target) {
				view.Binds = append(view.Binds, viewBind{Source: source, Target: target, ReadOnly: true})
			}
		}
	}
	for i, dir := range s.rec.Private {
		view.Binds = append(view.Binds, viewBind{Source: s.private(i), Target: dir})
	}
	for i, sh := range s.rec.Shown {
		view.Binds = append(view.Binds, viewBind{Source: s.shown(i), Target: sh.At})
	}
	for i, dir := range s.rec.RootPrivate {
		view.Binds = append(view.Binds, viewBind{Source: s.rootPrivate(i), Target: dir})
	}
	// The keeper and its command wrapper name the session's cgroup by
	// path: here that path is the slot's own.
	view.Binds = append(view.Binds, viewBind{Source: s.cgroup, Target: "/sys/fs/cgroup" + sessionCgroupParent})
	view.Binds = append(view.Binds, boundAgain(view.Binds, s.rec.Overlay, mounts, func(point string) string {
		// The copy at a quiesce reads the layer, not a file of the slot's
		// own, so a file in a conversation directory stays the VM's.
		if isFile(point) && !slices.ContainsFunc(s.rec.Conversations, func(dir string) bool { return beneath(point, dir) }) {
			return s.file(point)
		}
		return ""
	})...)
	shallowFirst(view.Binds)
	for _, mask := range []string{privateDir, slotTreesDir, dockerSocket} {
		if exists(mask) {
			view.Masks = append(view.Masks, mask)
		}
	}
	return view
}

func (s *service) helperCall() (*slots, error) {
	if s.helpers == nil {
		return nil, fmt.Errorf("%w: this guest was booted without helpers", errPaused)
	}
	return s.helpers, nil
}

func (s *service) StartHelper(ctx context.Context, req *guestpb.StartHelperRequest) (*guestpb.StartHelperReply, error) {
	t, err := s.helperCall()
	if err == nil {
		// A start runs on its own, as Boot does: a caller that gives up
		// finds it done at its repeat.
		err = t.start(context.WithoutCancel(ctx), req)
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return &guestpb.StartHelperReply{}, nil
}

func (s *service) FreezeHelper(ctx context.Context, req *guestpb.FreezeHelperRequest) (*guestpb.FreezeHelperReply, error) {
	t, err := s.helperCall()
	if err == nil {
		err = t.setFrozen(ctx, req.GetHelper(), req.GetFrozen())
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return &guestpb.FreezeHelperReply{}, nil
}

func (s *service) QuiesceHelper(ctx context.Context, req *guestpb.QuiesceHelperRequest) (*guestpb.QuiesceHelperReply, error) {
	t, err := s.helperCall()
	if err == nil {
		err = t.quiesce(ctx, req.GetHelper())
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return &guestpb.QuiesceHelperReply{}, nil
}

func (s *service) RemoveHelper(ctx context.Context, req *guestpb.RemoveHelperRequest) (*guestpb.RemoveHelperReply, error) {
	t, err := s.helperCall()
	if err == nil {
		err = t.remove(context.WithoutCancel(ctx), req.GetHelper())
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return &guestpb.RemoveHelperReply{}, nil
}

func (s *service) HelperStats(context.Context, *guestpb.HelperStatsRequest) (*guestpb.HelperStatsReply, error) {
	t, err := s.helperCall()
	if err != nil {
		return nil, rpcError(err)
	}
	return &guestpb.HelperStatsReply{Helpers: t.samples()}, nil
}

// treeDir makes the tree's directory on its checkout's disk on first use:
// the worktree and its repository are the slot's user's, the copied
// objects the guest's.
func treeDir(tree slotTree, uid, gid int) (string, error) {
	dir := tree.disk(disksDir)
	for _, sub := range []string{treeFiles, treeGit, treeObjects} {
		path := filepath.Join(dir, sub)
		if _, err := os.Stat(path); err == nil {
			continue
		}
		if err := os.MkdirAll(path, 0o755); err != nil {
			return "", err
		}
		if sub != treeObjects {
			if err := os.Chown(path, uid, gid); err != nil {
				return "", err
			}
		}
	}
	return dir, nil
}
