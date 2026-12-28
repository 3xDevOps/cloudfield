package gitengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

const (
	vmWatchRetryMin = time.Second
	vmWatchRetryMax = 30 * time.Second
)

// vmWatch follows the diff watch the git service runs in a VM and records
// each snapshot it reports, as a diffWatch records the snapshots it takes.
// Everything the VM sends is checked before it is recorded.
type vmWatch struct {
	e        *Engine
	run      domain.RunID
	meta     runMeta
	ctx      context.Context
	cancel   context.CancelFunc
	finished chan struct{}
	// lastChange is the server's time of the VM's last file change report.
	lastChange atomic.Int64
	// flushing lifts the rate limit for the last snapshot stop asks for, and
	// holds the loop's retry delay at vmWatchRetryMin.
	flushing atomic.Bool
	// wake ends the loop's retry backoff, as the VM's flush waits for this
	// watch to deliver the last snapshot.
	wake chan struct{}

	// loop-goroutine state
	lastTree   string
	lastBase   string
	historyGap bool
	lastWarn   time.Time
	// notCurrent is the not-current state, kept in the store's
	// notCurrentFile; nil once a recorded tree whose files are listed is
	// acknowledged. kept is true while it is both the last event published
	// and written there. unlisted is true while it is lastTree's count of
	// files too many to list.
	notCurrent *events.DiffNotCurrent
	kept       bool
	unlisted   bool
	// noted is whether the engine's Refusals holds whether notCurrent is a
	// refusal; false from the watch's start until it is noted.
	noted bool
	// leftOut is the files the VM claimed the last published tree left out.
	leftOut []events.DiffLeftOut
	// held answers the VM's held events of one count; the next count's
	// first event starts a new budget of ids. heldIDs and heldAt bound them
	// all to the watch's snapshot rate: one count's ids per snapshot.
	held    guest.Held
	heldIDs float64
	heldAt  time.Time
	// tokens and tokensAt limit the snapshots the VM gets recorded, and
	// headTokens and headTokensAt the HEADs, each to what a diff watch reports
	// at most: one per MinInterval. Apart, the HEAD a watch reports as it
	// starts does not hold back its first snapshots.
	tokens       float64
	tokensAt     time.Time
	headTokens   float64
	headTokensAt time.Time
}

const vmWatchBurst = 2

func (w *vmWatch) allow(tokens *float64, at *time.Time) bool {
	now := time.Now()
	*tokens = min(vmWatchBurst, *tokens+vmWatchBurst*float64(now.Sub(*at))/float64(w.e.cfg.MinInterval))
	*at = now
	if *tokens < 1 && !w.flushing.Load() {
		return false
	}
	*tokens = max(0, *tokens-1)
	return true
}

// earlyAllowed reports whether a diff watch may snapshot before its
// MinInterval floor. In a VM it waits MinInterval/vmWatchBurst after its
// last snapshot, the pace allow refills at, so the server refuses none.
func (w *diffWatch) earlyAllowed(now time.Time) bool {
	return w.e.cfg.Relay == nil || now.Sub(w.lastSnap) >= w.e.cfg.MinInterval/vmWatchBurst
}

// vmWatchedFile, in a VM session's store, records that a diff watch of the
// session started, so its agent may have changed the checkout.
const vmWatchedFile = "watched"

func (e *Engine) startVMWatch(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, meta runMeta) error {
	if e.cfg.VM == nil {
		return fmt.Errorf("gitengine: session %s has its checkout in a VM, and this server runs no VMs", run)
	}
	store, err := e.vmStore(ctx, run, meta)
	if err != nil {
		return err
	}
	// The session runs again, so its last commit no longer stands for its
	// checkout.
	if meta.FinalTree != "" {
		if err = e.recordFinalTree(run, ""); err != nil {
			return err
		}
	}
	lastTree := e.lastSnapshotTree(run)
	if lastTree == "" {
		out, _, treeErr := e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", "refs/cloudfield/base")
		if treeErr != nil {
			return treeErr
		}
		lastTree = strings.TrimSpace(out)
	}
	if err = os.WriteFile(filepath.Join(store, vmWatchedFile), nil, 0o600); err != nil {
		return fmt.Errorf("gitengine: record the diff watch of session %s: %w", run, err)
	}
	if active, regErr := e.registerWatch(workspace, run, meta); regErr != nil || active {
		return regErr
	}
	_, gapErr := os.Stat(filepath.Join(store, "history-gap"))
	watchCtx, cancel := context.WithCancel(context.Background())
	w := &vmWatch{
		e: e, run: run, meta: meta, ctx: watchCtx, cancel: cancel, finished: make(chan struct{}), wake: make(chan struct{}, 1),
		lastTree: lastTree, historyGap: !errors.Is(gapErr, os.ErrNotExist), held: e.vmHeld(meta),
		tokens: vmWatchBurst, tokensAt: time.Now(), heldIDs: vmWatchBurst * maxHeldIDs, heldAt: time.Now(),
		headTokens: vmWatchBurst, headTokensAt: time.Now(),
	}
	if data, readErr := os.ReadFile(filepath.Join(store, notCurrentFile)); readErr == nil {
		w.notCurrent = new(events.DiffNotCurrent)
		_ = json.Unmarshal(data, w.notCurrent)
	}
	e.mu.Lock()
	if e.closed || e.watches[run] != nil {
		e.mu.Unlock()
		cancel()
		return nil
	}
	e.watches[run] = w
	e.mu.Unlock()
	go w.loop()
	return nil
}

func (w *vmWatch) changedAt() (time.Time, bool) {
	nanos := w.lastChange.Load()
	if nanos == 0 {
		return time.Time{}, false
	}
	return time.Unix(0, nanos), true
}

// snapshotNow has the VM's watch snapshot the changes it has seen, which
// follow records before the VM's call returns. A VM that does not run is
// not woken. A failure only costs the snapshot and is not logged: the VM
// writes its text, once per message.
func (w *vmWatch) snapshotNow(ctx context.Context) {
	if g, err := w.e.vmGit(ctx, w.run); err == nil {
		_ = g.SnapshotNow(ctx, string(w.run))
	}
}

// stop with final asks the VM for one last snapshot first, which this
// watch records before the VM's flush returns.
func (w *vmWatch) stop(final bool) {
	if final {
		w.flushing.Store(true)
		select {
		case w.wake <- struct{}{}:
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*snapshotTimeout)
		g, err := w.e.vmGit(ctx, w.run)
		if err == nil {
			err = g.Flush(ctx, string(w.run))
		}
		cancel()
		if err != nil {
			slog.Warn("gitengine: last diff snapshot of a session VM failed", "run", string(w.run), "error", err)
		}
	}
	w.cancel()
	<-w.finished
}

func (w *vmWatch) loop() {
	defer close(w.finished)
	// The last event may say current if the server stopped before
	// publishing the state it kept.
	if w.notCurrent != nil {
		if err := w.markNotCurrent(w.notCurrent.Error, "", w.notCurrent.Reported, w.notCurrent.Refused, ""); err != nil {
			slog.Warn("gitengine: publish the kept not-current diff of a session VM", "run", string(w.run), "error", err)
		}
	}
	delay := vmWatchRetryMin
	for {
		heard, err := w.follow()
		if w.ctx.Err() != nil {
			return
		}
		if heard || w.flushing.Load() {
			delay = vmWatchRetryMin
		}
		if now := time.Now(); now.Sub(w.lastWarn) >= diffWarnInterval {
			w.lastWarn = now
			slog.Warn("gitengine: diff watch of a session VM interrupted; retrying", "run", string(w.run), "error", err)
		}
		select {
		case <-w.ctx.Done():
			return
		case <-w.wake:
		case <-time.After(delay):
		}
		delay = min(2*delay, vmWatchRetryMax)
	}
}

// follow reads the VM's watch until it breaks, reporting whether any event
// arrived.
func (w *vmWatch) follow() (bool, error) {
	g, err := w.e.vmGit(w.ctx, w.run)
	if err != nil {
		return false, err
	}
	watch, err := g.Watch(w.ctx, string(w.run))
	if err != nil {
		return false, err
	}
	heard := false
	for {
		ev, err := watch.Next()
		if err != nil {
			return heard, err
		}
		heard = true
		var failure error
		switch {
		case ev.Changed:
			w.lastChange.Store(time.Now().UnixNano())
			continue
		case ev.Held != nil:
			missing, heldErr := w.answerHeld(ev.Held, ev.HeldStart)
			if heldErr == nil {
				heldErr = watch.Answer(ev.Seq, missing)
			} else {
				heldErr = watch.Ack(ev.Seq, heldErr, GitReason(heldErr))
			}
			if heldErr != nil {
				return heard, heldErr
			}
			continue
		case ev.Diff != nil && !w.allow(&w.tokens, &w.tokensAt), ev.Diff == nil && !w.allow(&w.headTokens, &w.headTokensAt):
			failure = errors.New("gitengine: the session VM reports faster than its diff watch snapshots")
		case ev.Diff != nil:
			failure = w.record(ev.Diff)
		default:
			_, failure = w.e.publishVMHead(w.ctx, w.run, w.run, w.meta, ev.Head)
		}
		if failure != nil {
			if now := time.Now(); now.Sub(w.lastWarn) >= diffWarnInterval {
				w.lastWarn = now
				slog.Warn("gitengine: refused what a session VM reported", "run", string(w.run), "error", failure)
			}
		}
		if err := watch.Ack(ev.Seq, failure, GitReason(failure)); err != nil {
			return heard, err
		}
	}
}

// answerHeld answers one held event, within the budget of the count start
// begins and the watch's rate.
func (w *vmWatch) answerHeld(ids []string, start bool) ([]string, error) {
	now := time.Now()
	w.heldIDs = min(vmWatchBurst*maxHeldIDs, w.heldIDs+vmWatchBurst*maxHeldIDs*float64(now.Sub(w.heldAt))/float64(w.e.cfg.MinInterval))
	w.heldAt = now
	if w.heldIDs < float64(len(ids)) && !w.flushing.Load() {
		return nil, fmt.Errorf("%w: the session VM asks about held content faster than its diff watch snapshots", ErrSnapshotStorageLimit)
	}
	w.heldIDs = max(0, w.heldIDs-float64(len(ids)))
	if start {
		w.held = w.e.vmHeld(w.meta)
	}
	next, end := recordSteps(w.ctx, w.e.vmRecordStep)
	defer end()
	return w.held(next(), ids)
}

// record checks one snapshot the VM reports, copies its objects and records
// it as an interval of the run's history. A snapshot the VM could not take,
// or one the server could not record, leaves the last recorded interval's
// server-verified files as they were and marks the diff not current.
func (w *vmWatch) record(data []byte) error {
	payload, reported, refused, err := decodeVMDiff(data)
	if err == nil && payload.Tree == "" {
		w.historyGap = true
		return w.markNotCurrent(vmSnapshotFailed, "", reported, refused, payload.WorkingBranch)
	}
	if err == nil {
		err = w.recordTree(payload)
	}
	if err != nil {
		// err can quote the VM's git service, so the person is shown one of
		// the server's own sentences and err goes only to the log.
		shown := vmRecordFailed
		if errors.Is(err, ErrSnapshotStorageLimit) {
			shown = "The snapshot exceeds 128 MiB or the server's free disk headroom."
		}
		return errors.Join(err, w.markNotCurrent(shown, err.Error(), "", false, ""))
	}
	return nil
}

// What the server shows for a snapshot the VM could not take and one the
// server could not record.
const (
	vmSnapshotFailed = "The session's VM could not take a snapshot of its checkout."
	vmRecordFailed   = "The server could not record the session VM's snapshot."
)

// errVMTooManyFiles is a recorded snapshot whose list of changed files, by
// the server's count, is too large to show.
type errVMTooManyFiles int

func (n errVMTooManyFiles) Error() string {
	return fmt.Sprintf("gitengine: the session VM's snapshot changes %d files, a list too large to show", int(n))
}

// markNotCurrent publishes that the diff stopped being current, as
// publishNotCurrent does for a checkout on the server's disk: since is the
// server's time of the first failure, which a restarted watch reads back.
// shown is the server's own sentence; detail, the failure as it happened,
// is only logged; reported, the VM's own error, is only shown and logged;
// refused is the VM's mark of a refusal of the checkout's objects, which it
// notes first. A state the watch read back is a refusal since that state's
// time. An acknowledged snapshot must also deliver any checkout switch,
// even when the same failure was already reported.
func (w *vmWatch) markNotCurrent(shown, detail, reported string, refused bool, branch string) error {
	state := &events.DiffNotCurrent{Since: time.Now().UTC(), Error: shown, Reported: reported, Refused: refused}
	refusedAt := state.Since
	if w.notCurrent != nil {
		same := w.notCurrent.Error == state.Error && w.notCurrent.Reported == reported
		if branch == "" && w.kept && w.noted && same && w.notCurrent.Refused == refused {
			return nil
		}
		if !w.notCurrent.Since.IsZero() {
			state.Since = w.notCurrent.Since
		}
		if !w.noted && same {
			refusedAt = state.Since
		}
	}
	noteErr := w.e.noteRefusal(w.run, state, refusedAt)
	if w.noted = noteErr == nil; noteErr != nil {
		slog.Warn("gitengine: record whether a session VM's diff is refused", "run", string(w.run), "error", noteErr)
	}
	slog.Warn("gitengine: diff of a session VM is not current", "run", string(w.run), "error", shown, "detail", fmt.Sprintf("%q", detail), "reported", fmt.Sprintf("%q", reported))
	w.notCurrent, w.kept = state, false
	// Written before it is published, so a restart keeps the first failure
	// time and publishes it again.
	store, writeErr := w.e.snapshotStorePath(w.run)
	var data []byte
	if writeErr == nil {
		data, writeErr = json.Marshal(state)
	}
	if writeErr == nil {
		writeErr = os.WriteFile(filepath.Join(store, notCurrentFile), data, 0o600)
	}
	// Not under the watch's context: the record that failed may have ended
	// with the watch.
	ctx, cancel := context.WithTimeout(context.Background(), w.e.vmRecordStep)
	defer cancel()
	if err := w.e.publishRunDiff(ctx, w.run, events.RunDiffPayload{NotCurrent: state, WorkingBranch: branch}); err != nil {
		return errors.Join(err, writeErr)
	}
	w.kept = writeErr == nil
	return writeErr
}

// recordTree records a snapshot with a tree. Each step has its own limit;
// the copy of the objects ends once they stop arriving.
func (w *vmWatch) recordTree(payload events.RunDiffPayload) error {
	step := w.e.vmRecordStep
	next, end := recordSteps(w.ctx, step)
	defer end()
	store, err := w.e.snapshotStorePath(w.run)
	if err != nil {
		return err
	}
	base, err := w.e.checkVMSnapshot(w.ctx, step, w.run, w.meta, store, payload, w.lastTree)
	if err != nil {
		return err
	}
	var earlierHead bool
	tree, err := w.e.recordWatchSnapshot(w.ctx, step, w.run, base, payload.Head, func() (string, bool, error) {
		fresh, retainErr := w.e.retainSnapshot(next(), store, payload.Tree)
		if retainErr != nil {
			return "", false, retainErr
		}
		return payload.Tree, fresh, nil
	}, func(tree, observed string) error {
		earlierHead = observed != payload.Head
		leftOut := payload.LeftOut
		if tree != payload.Tree {
			leftOut = nil
		}
		if payload.WorkingBranch == "" && tree == w.lastTree && base == w.lastBase && !w.historyGap && (w.notCurrent == nil || w.unlisted) && slices.Equal(leftOut, w.leftOut) {
			return nil
		}
		files, filesErr := w.e.vmSnapshotFiles(next(), store, base, tree)
		var tooMany errVMTooManyFiles
		if errors.As(filesErr, &tooMany) {
			if markErr := w.markNotCurrent(fmt.Sprintf("%d files changed: too many to list.", int(tooMany)), filesErr.Error(), "", false, payload.WorkingBranch); markErr != nil {
				return markErr
			}
			w.unlisted = true
			return nil
		}
		if filesErr != nil {
			return filesErr
		}
		w.unlisted = false
		if w.notCurrent != nil {
			// Forgotten first, so a restart never reads back a state the last
			// event denies.
			if rmErr := os.Remove(filepath.Join(store, notCurrentFile)); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return rmErr
			}
			w.kept = false
		}
		if w.notCurrent != nil || !w.noted {
			noteErr := w.e.noteRefusal(w.run, nil, time.Time{})
			if w.noted = noteErr == nil; noteErr != nil {
				slog.Warn("gitengine: record that a session VM's diff is current", "run", string(w.run), "error", noteErr)
			}
		}
		shown := payload
		if earlierHead {
			shown.Head, shown.HeadSubject = observed, ""
		}
		shown.Base, shown.Tree, shown.ParentTree, shown.HistoryGap = base, tree, w.lastTree, w.historyGap
		shown.Files, shown.Truncated, shown.LeftOut = files, false, leftOut
		if publishErr := w.e.publishRunDiff(next(), w.run, shown); publishErr != nil {
			return publishErr
		}
		w.leftOut = leftOut
		return nil
	})
	if tree != "" {
		w.lastTree = tree
	}
	if err != nil {
		w.historyGap = true
		return err
	}
	w.lastBase, w.historyGap = base, false
	if tree != payload.Tree || earlierHead {
		return errors.New("gitengine: an earlier interval was recorded instead; send the snapshot again")
	}
	// Only now, so a failure before keeps the first one's time.
	if !w.unlisted {
		w.notCurrent = nil
	}
	return nil
}

// vmSnapshotFiles computes the authoritative changed-file stats of a VM
// snapshot from the base-to-tree diff in the run's store. The overlap index
// and the peer-messaging waiver read these paths, so the server derives them
// from the tree it checked rather than trusting the list the guest claimed.
// A diff over the output bound is errVMTooManyFiles, never a cut listing
// whose final record would be a fabricated path prefix.
func (e *Engine) vmSnapshotFiles(ctx context.Context, store, base, tree string) ([]events.FileDiffStat, error) {
	out, over, err := e.gitBareBounded(ctx, store, guest.MaxDiffEventBytes,
		"diff", "--raw", "--numstat", "--no-renames", "-z", base, tree, "--")
	if err != nil {
		return nil, err
	}
	if over {
		stat, _, statErr := e.gitBareBounded(ctx, store, 256, "diff", "--shortstat", "--no-renames", base, tree, "--")
		count, _, _ := strings.Cut(strings.TrimSpace(stat), " ")
		n, countErr := strconv.Atoi(count)
		if err = errors.Join(statErr, countErr); err != nil {
			return nil, fmt.Errorf("gitengine: count the changed files of a session VM's snapshot: %w", err)
		}
		return nil, errVMTooManyFiles(n)
	}
	files := parseDiffRawNumstat(out)
	slices.SortFunc(files, func(a, b events.FileDiffStat) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

// checkVMSnapshot copies a reported snapshot's objects and returns the base
// its stats count from, once the tree is a tree within the snapshot bound,
// the head a commit, and the base a commit between the fork point and the
// head. The objects stay in quarantine until the tree and head pass. The
// copy runs under ctx, and each check within step.
func (e *Engine) checkVMSnapshot(ctx context.Context, step time.Duration, run domain.RunID, meta runMeta, store string, p events.RunDiffPayload, lastTree string) (string, error) {
	wants := []string{p.Tree}
	if p.Head != "" {
		wants = append(wants, p.Head)
	}
	next, end := recordSteps(ctx, step)
	defer end()
	err := e.receiveVMCounted(ctx, step, run, meta, store, wants, []string{meta.Base, lastTree}, MaxSnapshotInputBytes, ErrSnapshotStorageLimit, func(env []string, _ *sentPack, held heldContent) error {
		checkCtx := next()
		if kind := e.objectTypeIn(checkCtx, store, env, p.Tree); kind != "tree" {
			return fmt.Errorf("%w: session %s reported a %s as its snapshot tree", ErrInvalidObjectID, run, kind)
		}
		if p.Head != "" && e.objectTypeIn(checkCtx, store, env, p.Head) != "commit" {
			return fmt.Errorf("%w: session %s reported %s as its HEAD commit", ErrInvalidObjectID, run, p.Head)
		}
		return e.checkTreeBounds(checkCtx, store, env, held, p.Tree, MaxSnapshotInputBytes, ErrSnapshotStorageLimit)
	})
	if err != nil {
		return "", err
	}
	if p.Base == "" || p.Base == meta.Base {
		return meta.Base, nil
	}
	ctx = next()
	if p.Head == "" || !e.isAncestor(ctx, store, meta.Base, p.Base) || !e.isAncestor(ctx, store, p.Base, p.Head) {
		return "", fmt.Errorf("%w: session %s reported base %s, which is not between its fork point and HEAD", ErrInvalidObjectID, run, p.Base)
	}
	return p.Base, nil
}

func (e *Engine) isAncestor(ctx context.Context, store, ancestor, commit string) bool {
	_, _, err := e.gitBareBounded(ctx, store, 0, "-c", "core.commitGraph=false", "-c", "core.multiPackIndex=false", "merge-base", "--is-ancestor", ancestor, commit)
	return err == nil
}

var vmSnapshotErrors = map[string]bool{
	"Snapshot history unavailable; current change statistics remain live.":               true,
	"Snapshot history unavailable: visible input exceeds 128 MiB or free disk headroom.": true,
}

// decodeVMDiff reads the run.diff payload a VM sent, refusing anything a
// diffWatch could not have produced, the error it reports for a failed
// snapshot as sessionText, and whether it marks that failure a refusal.
func decodeVMDiff(data []byte) (events.RunDiffPayload, string, bool, error) {
	var p events.RunDiffPayload
	if len(data) > guest.MaxDiffEventBytes {
		return p, "", false, fmt.Errorf("gitengine: diff snapshot of %d bytes exceeds %d", len(data), guest.MaxDiffEventBytes)
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, "", false, fmt.Errorf("gitengine: decode diff snapshot: %w", err)
	}
	for _, id := range []string{p.Base, p.Head, p.Tree} {
		if id != "" && !validObjectID(id) {
			return p, "", false, fmt.Errorf("%w: %q", ErrInvalidObjectID, id)
		}
	}
	if p.SnapshotError != "" && !vmSnapshotErrors[p.SnapshotError] {
		p.SnapshotError = "Snapshot history unavailable; current change statistics remain live."
	}
	reported, refused := p.SnapshotError, false
	if p.NotCurrent != nil {
		reported, refused = p.NotCurrent.Error, p.NotCurrent.Refused
	}
	// The server computes the file set itself from the snapshot tree, so the
	// guest's claimed list is dropped rather than validated and trusted.
	p.Files, p.NotCurrent = nil, nil
	p.HeadSubject = strings.ToValidUTF8(p.HeadSubject, "")
	if len(p.HeadSubject) > maxHeadSubjectBytes {
		cut := maxHeadSubjectBytes
		for cut > 0 && !utf8.RuneStart(p.HeadSubject[cut]) {
			cut--
		}
		p.HeadSubject = p.HeadSubject[:cut]
	}
	// json.Unmarshal has already made each path valid UTF-8.
	claimed := p.LeftOut
	p.LeftOut = nil
	for _, file := range claimed {
		if file.Path != "" && len(file.Path) <= maxLeftOutPathBytes && file.Size >= 0 && len(p.LeftOut) < largestNewFiles {
			p.LeftOut = append(p.LeftOut, file)
		}
	}
	if !validWorkingBranch(p.WorkingBranch) {
		p.WorkingBranch = ""
	}
	p.Repo = ""
	return p, sessionText(reported), refused, nil
}

// maxLeftOutPathBytes bounds a path the server takes from a VM's left-out
// files: Linux's PATH_MAX.
const maxLeftOutPathBytes = 4096

// maxSessionTextBytes bounds what sessionText keeps.
const maxSessionTextBytes = 1024

// sessionText is text a session reports, or git says of its checkout's
// objects, made plain: valid UTF-8 with no
// control, format (invisible and direction), private-use or other
// default-ignorable characters, each run of white space one space, cut to
// maxSessionTextBytes at a character boundary.
func sessionText(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToValidUTF8(s, "") {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point):
			continue
		}
		n := utf8.RuneLen(r)
		if space {
			n++
		}
		if b.Len()+n > maxSessionTextBytes {
			break
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// publishVMHead publishes the run branch at head, a commit the VM reports
// its checkout's HEAD moved to: the server copies the commit's objects from
// the VM and imports them into the workspace repo, as publishRunBranch does
// from a checkout on its own disk.
func (e *Engine) publishVMHead(ctx context.Context, run, from domain.RunID, meta runMeta, head string) (string, error) {
	if !validObjectID(head) {
		return "", fmt.Errorf("%w: %q", ErrInvalidObjectID, head)
	}
	if err := e.checkBranchName(ctx, meta.Branch); err != nil {
		return "", err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return "", err
	}
	store, err := e.vmStore(ctx, run, meta)
	if err != nil {
		return "", err
	}
	staged, ref, err := publishRefs(run, meta)
	if err != nil {
		return "", err
	}
	if err = recordVMHead(run, store, head); err != nil {
		return "", err
	}
	have, err := e.refTip(ctx, repo, ref)
	if err != nil {
		return "", err
	}
	last, err := e.refTip(ctx, store, staged)
	if err != nil {
		return "", err
	}
	// A session that staged nothing yet has its branch where it was made,
	// at the fork point: that is what it published.
	unstaged := last == ""
	if unstaged {
		last = meta.Base
	}
	published, err := e.refTip(ctx, store, publishedTipRef)
	if err != nil {
		return "", err
	}
	// A git service that starts again reports the HEAD it last reported, and
	// a session may reset a refused HEAD back to the tip it published; once
	// published, neither is published again over a branch a member deleted
	// or pushed past.
	if (head == last || head == published) && head != have && (have == "" || e.isAncestor(ctx, repo, head, have)) {
		if unstaged && head == last {
			// Nothing of the session is on the VM's disk alone.
			if err = os.Remove(filepath.Join(store, vmReportedFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("gitengine: forget the HEAD session %s reported: %w", run, err)
			}
		}
		if head != last {
			// The refused HEAD staged is no longer the session's: cleanup must
			// not publish it.
			lock := e.snapshotLock(run)
			lock.Lock()
			_, err = e.git(ctx, store, "update-ref", staged, head)
			lock.Unlock()
			if err != nil {
				return "", fmt.Errorf("gitengine: stage checkout HEAD %s: %w", head, err)
			}
		}
		return have, nil
	}
	// The receive reaches into the guest, so it runs before the run's snapshot
	// lock, which the run's own Close and evidence capture wait on; its own
	// idle timeout bounds a stalled VM.
	if head == have {
		e.forgetRefusal(run)
		// The store borrows this HEAD from the workspace repository, with no
		// copy from the VM that would pin it; once staged, it is the head
		// later receives leave unpinned.
		if err = e.pinBorrowed(ctx, repo, run, meta, []string{head}, nil); err != nil {
			return "", err
		}
		// A HEAD refused earlier may still be staged; once the VM stops, a
		// publish of what it staged would undo this move back.
		lock := e.snapshotLock(run)
		lock.Lock()
		_, err = e.git(ctx, store, "update-ref", staged, head)
		lock.Unlock()
		if err != nil {
			return "", fmt.Errorf("gitengine: stage checkout HEAD %s: %w", head, err)
		}
		return head, nil
	}
	bound, err := e.publishBound(ctx, run, repo, head)
	if err != nil {
		return "", err
	}
	// The VM also leaves out the HEAD the store last staged, such as one the
	// bound refused, which the store holds already.
	haves := []string{meta.Base, have}
	if validObjectID(last) {
		haves = append(haves, last)
	}
	// The copy into the session's store is bounded by what one copy may
	// bring, not by the workspace's bound, so a HEAD that bound refuses is
	// staged in the store, which a stopped VM's later publish reads.
	if err = e.fetchVMObjects(ctx, run, from, meta, store, []string{head}, haves, maxVMHistoryBytes); err != nil {
		if errors.Is(err, errPackTooLarge) {
			// No copy can bring this HEAD: a publish of what is staged does
			// not wait for it, and cleanup keeps the disk for it.
			err = fmt.Errorf("gitengine: session %s: %w: its new commits are over the %d bytes one copy from a VM may bring: %v", run, ErrSnapshotStorageLimit, maxVMHistoryBytes, err)
			if markErr := os.WriteFile(filepath.Join(store, vmCopyRefusedFile), []byte(ReasonText(err)), 0o600); markErr != nil {
				return "", errors.Join(err, fmt.Errorf("gitengine: record the refused copy of session %s: %w", run, markErr))
			}
			if rmErr := os.Remove(filepath.Join(store, vmReportedFile)); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return "", fmt.Errorf("gitengine: forget the HEAD session %s reported: %w", run, rmErr)
			}
			return "", err
		}
		return "", err
	}
	if kind := e.objectType(ctx, store, head); kind != "commit" {
		return "", fmt.Errorf("%w: session %s reported a %s as its HEAD", ErrInvalidObjectID, run, kind)
	}
	return e.importVMHead(ctx, run, meta, repo, store, head, have, bound)
}

// importVMHead stages head, already in the session's store, and imports it
// into the workspace repo as the run branch, which read have before.
func (e *Engine) importVMHead(ctx context.Context, run domain.RunID, meta runMeta, repo, store, head, have string, bound int64) (string, error) {
	staged, ref, err := publishRefs(run, meta)
	if err != nil {
		return "", err
	}
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	now, err := e.refTip(ctx, repo, ref)
	if err != nil {
		return "", err
	}
	if now != have && now != head && e.isAncestor(ctx, store, head, now) {
		// The branch advanced to a descendant of this head while we fetched,
		// so a publish that started later has already landed; do not move it
		// back. A branch still at the tip we read (now == have) is an
		// intentional move to publish, an older-commit reset included.
		return now, nil
	}
	if _, err = e.git(ctx, store, "update-ref", staged, head); err != nil {
		return "", fmt.Errorf("gitengine: stage checkout HEAD %s: %w", head, err)
	}
	after, err := e.publishReservedPack(ctx, run, meta, repo, store, ref, head, have, bound, packFromVM)
	if err != nil {
		return "", e.refusePublish(ctx, run, meta, repo, head, have, bound, err)
	}
	e.forgetRefusal(run)
	// As for a checkout on the server's disk, cleanup may later rewrite the
	// branch from this tip, which the session published itself.
	if after == head {
		if _, err = e.git(ctx, store, "update-ref", publishedTipRef, head); err != nil {
			return "", fmt.Errorf("gitengine: record the tip session %s published: %w", run, err)
		}
	}
	if after != have {
		e.publishBranch(ctx, run, have, after)
	}
	return after, nil
}

func (e *Engine) publishReservedPack(ctx context.Context, run domain.RunID, meta runMeta, repo, store, ref, head, have string, bound int64, kind packSource) (string, error) {
	// The import copies the commit's objects a second time, into the workspace
	// repo, so it reserves its share of the free disk as the store receive
	// does: a stopped VM's import follows no receive. The store may hold
	// objects no receive bounded, such as a commit built on a snapshot tree,
	// so the import is bounded too.
	// The reservation is what this import writes, not its limit: a lifted
	// bound must not hold the rest of the disk from every other receive.
	need, err := e.importSize(ctx, repo, store, head)
	if err != nil {
		return "", fmt.Errorf("gitengine: publish session branch %s: size its import: %w", run, err)
	}
	// The import writes no more than its limit: past it the bound refuses
	// it, so a refusal is not mistaken for a disk the import could not use.
	limit := bound
	if kind == packFromVM || meta.VM {
		limit = min(limit, maxVMHistoryBytes)
	}
	want := min(need, limit)
	grant, err := e.reserveVMReceive(repo, want)
	if err != nil {
		return "", fmt.Errorf("gitengine: publish session branch %s: %w", run, err)
	}
	defer func() { e.releaseVMReceive(grant) }()
	if grant < want {
		return "", fmt.Errorf("gitengine: publish session branch %s: %w: its import needs about %d bytes, more than the server's free disk leaves", run, ErrSnapshotStorageLimit, want)
	}
	// The branch moves only from the tip the caller checked: a push that
	// landed since, other than one past this head, fails the move. The pack
	// writes no more than the import holds.
	forward := kind == packFromCapture || !e.publishedBySession(ctx, run, meta, store, have)
	after, err := e.publishPack(ctx, run, meta.Workspace, repo, store, ref, head, have, grant, forward, kind)
	if grant < limit && errors.Is(err, errPackTooLarge) {
		// The pack writes whole an object the store keeps as a delta on a
		// base the repository gained since, past what the import was sized
		// for: it holds the rest of its limit and packs again.
		var more int64
		if more, err = e.reserveVMReceive(repo, limit-grant); err != nil {
			return "", fmt.Errorf("gitengine: publish session branch %s: %w", run, err)
		}
		if grant += more; grant < limit {
			return "", fmt.Errorf("gitengine: publish session branch %s: %w: its import needs up to %d bytes, more than the server's free disk leaves", run, ErrSnapshotStorageLimit, limit)
		}
		after, err = e.publishPack(ctx, run, meta.Workspace, repo, store, ref, head, have, limit, forward, kind)
	}
	if kind == packFromCapture && errors.Is(err, errPackTooLarge) {
		return "", fmt.Errorf("%w of %d bytes: %w", ErrCapturePublishBound, limit, err)
	}
	if limit < bound && errors.Is(err, errPackTooLarge) {
		return "", fmt.Errorf("gitengine: publish session branch %s: %w: its new commits are over the %d bytes one copy from a VM may write: %v", run, ErrSnapshotStorageLimit, limit, err)
	}
	return after, err
}

// importSize is about what importing head from store writes into repo: the
// size store keeps the objects repo lacks in, an index entry for each, and a
// MiB for the pack's own overhead.
func (e *Engine) importSize(ctx context.Context, repo, store, head string) (int64, error) {
	tips, err := e.git(ctx, repo, "for-each-ref", "--format=%(objectname)")
	if err != nil {
		return 0, err
	}
	// An alternates file, not GIT_ALTERNATE_OBJECT_DIRECTORIES, which git
	// splits on ':', a character a data directory may hold.
	objects := make([]string, 2)
	for i, dir := range []string{repo, store} {
		if objects[i], err = filepath.Abs(filepath.Join(dir, "objects")); err != nil {
			return 0, err
		}
	}
	scratch, err := os.MkdirTemp("", "cloudfield-import-size-")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	if err = os.Mkdir(filepath.Join(scratch, "info"), 0o700); err != nil {
		return 0, err
	}
	if err = os.WriteFile(filepath.Join(scratch, "info", "alternates"), []byte(strings.Join(objects, "\n")+"\n"), 0o600); err != nil {
		return 0, err
	}
	var revs strings.Builder
	revs.WriteString(head + "\n")
	for _, tip := range strings.Fields(tips) {
		revs.WriteString("^" + tip + "\n")
	}
	env := append(e.gitEnv(), "GIT_OBJECT_DIRECTORY="+scratch)
	var sizes [2]int64
	for i, arg := range []string{"--disk-usage", "--count"} {
		out, listErr := e.gitInput(ctx, repo, env, []byte(revs.String()), "-c", "core.commitGraph=false", "-c", "core.multiPackIndex=false", "rev-list", "--objects", arg, "--stdin")
		if listErr != nil {
			return 0, listErr
		}
		if sizes[i], err = strconv.ParseInt(out, 10, 64); err != nil {
			return 0, fmt.Errorf("gitengine: rev-list %s printed %q", arg, out)
		}
	}
	return sizes[0] + 64*sizes[1] + 1<<20, nil
}

// vmPatch renders a checkout in a VM: recorded ranges from the server's
// history, the live diff from the VM, and the last recorded snapshot while
// the VM is not running.
func (e *Engine) vmPatch(ctx context.Context, run domain.RunID, checkout string, req PatchRequest, maxBytes int) (Patch, error) {
	switch {
	case req.To != "" && req.From == "":
		return Patch{}, fmt.Errorf("%w: a snapshot range needs a from tree", ErrInvalidObjectID)
	case req.To != "":
		return e.rangePatch(ctx, run, checkout, req.From, req.To, maxBytes)
	}
	if req.From != "" && !validObjectID(req.From) {
		return Patch{}, fmt.Errorf("%w: %q", ErrInvalidObjectID, req.From)
	}
	g, err := e.vmGit(ctx, run)
	if errors.Is(err, guest.ErrVMNotRunning) {
		return e.recordedPatch(ctx, run, req.From, maxBytes)
	}
	if err != nil {
		return Patch{}, err
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return Patch{}, err
	}
	p, err := g.CountedPatch(ctx, string(run), req.From, maxBytes, e.vmHeld(meta))
	if errors.Is(err, guest.ErrGuestOutdated) {
		p, err = g.Patch(ctx, string(run), req.From, maxBytes)
		err = outdatedGuest(vmErr(err))
	}
	if err = vmErr(err); req.From != "" && errors.Is(err, ErrSnapshotTreeMissing) {
		// A VM's history starts with the VM: one recorded before it, as by
		// the session's sandbox before a resume, is the server's.
		return e.recordedPatch(ctx, run, req.From, maxBytes)
	}
	if err != nil {
		return Patch{}, err
	}
	if !validObjectID(p.Base) || p.ForkTree != "" && !validObjectID(p.ForkTree) {
		return Patch{}, fmt.Errorf("gitengine: session %s rendered a diff against %q", run, p.Base)
	}
	return Patch{Base: p.Base, Text: p.Text, Truncated: p.Truncated, ForkTree: p.ForkTree}, nil
}

var vmReasons = []struct {
	reason guest.GitReason
	err    error
}{
	{guest.ReasonSnapshotTreeMissing, ErrSnapshotTreeMissing},
	{guest.ReasonInvalidObjectID, ErrInvalidObjectID},
	{guest.ReasonSnapshotStorageLimit, ErrSnapshotStorageLimit},
	{guest.ReasonEvidenceStorageLimit, ErrEvidenceStorageLimit},
	{guest.ReasonCheckoutNotFound, ErrCheckoutNotFound},
	{guest.ReasonInvalidPath, ErrInvalidPath},
	{guest.ReasonRevisionConflict, ErrRevisionConflict},
	{guest.ReasonPathExists, ErrPathExists},
	{guest.ReasonPathNotFound, ErrPathNotFound},
	{guest.ReasonFileNotFound, fs.ErrNotExist},
	{guest.ReasonInvalidQuery, ErrInvalidQuery},
	{guest.ReasonSearchTimeout, ErrSearchTimeout},
}

// vmErr gives a git service failure the engine's own error for its reason.
func vmErr(err error) error {
	var failure *guest.GitError
	if errors.As(err, &failure) {
		for _, r := range vmReasons {
			if r.reason == failure.Reason {
				return fmt.Errorf("%w: %w", r.err, err)
			}
		}
	}
	return err
}

// GitReason is the reason the git service reports err under, empty for a
// failure the server has no error for.
func GitReason(err error) guest.GitReason {
	for _, r := range vmReasons {
		if errors.Is(err, r.err) {
			return r.reason
		}
	}
	return ""
}
