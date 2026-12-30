package workerdisks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// asidePattern is the one path component a quarantine is named by.
var asidePattern = regexp.MustCompile(`^held-[0-9a-f]{32}$`)

// aside says whose disks a quarantine folder holds and which parts of
// them it is to hold, written before the first of them is moved there.
// Done is set once all of them are.
type aside struct {
	Team       string   `json:"team"`
	Run        string   `json:"run"`
	Generation int64    `json:"generation"`
	Create     string   `json:"create"`
	Parts      []string `json:"parts"`
	Done       bool     `json:"done"`
}

// Quarantine moves the disks this machine holds for the create of
// generation of team's session run out of where a VM's disks are looked
// for, into the folder id of the team's quarantine, beside the VM its
// caller put there. It deletes nothing, and leaves the team's repository
// and its branches as they are: the checkout with its disk and the link
// that keeps the disk's base, the checkout's own records, the state
// disk's directory, the binding and the claim are each renamed, the
// binding first, so that no create finds them.
//
// Its caller has put the VM aside under the engine's lock of it and lets
// no create, stage or release of the team run meanwhile. The disks are
// known as that create's by their binding or, where a staging was never
// bound, by their claim: with neither, nothing is moved and nothing is
// said to be aside. Disks bound or claimed for another generation or
// create, disks tied to a removal, a checkout with another beside it, a
// part that is a link or lies behind one, and a part already in the
// folder are an error and are left.
//
// What it is to move is written into the folder first. Asked again after
// a stop it reads from there whose the folder is and goes on from what is
// left: each part must be where it was or in the folder. Once done it
// answers nil and touches nothing, whatever the session holds by then.
func (p *Provider) Quarantine(_ context.Context, team teamkey.Key, run string, generation int64, create, id string) error {
	root, err := p.root(team)
	if err != nil {
		return err
	}
	if !runPattern.MatchString(run) && !draftRun(run) || generation < 1 || create == "" || !asidePattern.MatchString(id) {
		return fmt.Errorf("worker disks: no quarantine %q of session %q generation %d", id, run, generation)
	}
	dst := filepath.Join(filepath.Dir(root), "quarantine", id, folder)
	key := checkoutKey(team, run)
	checkout := checkoutPath(root, key)
	// Each part: where it is, its name in the folder, and whether it is
	// a directory.
	parts := []struct {
		src, name string
		dir       bool
	}{
		{recordPath(root, run), "binding.json", false},
		{checkout + ".json", "checkout.json", false},
		{checkout, "checkout", true},
		{checkout + ".diffsnap", "checkout.diffsnap", true},
		{statePath(root, run, generation), "state", true},
		{claimPath(root, run), "claim.json", false},
	}
	for _, part := range parts {
		if err = plainUnder(p.dataDir, part.src); err != nil {
			return err
		}
	}
	if err = plainUnder(p.dataDir, filepath.Join(dst, "aside.json")); err != nil {
		return err
	}
	// held is whether a part is at path, as the kind of file it is.
	held := func(path string, dir bool) (bool, error) {
		info, statErr := os.Lstat(path)
		switch {
		case errors.Is(statErr, fs.ErrNotExist):
			return false, nil
		case statErr != nil:
			return false, statErr
		case dir != info.IsDir() || !dir && !info.Mode().IsRegular():
			return false, fmt.Errorf("worker disks: %s is not the kind of file a session's disks are kept in", path)
		}
		return true, nil
	}

	want := aside{Team: team.String(), Run: run, Generation: generation, Create: create}
	began, begun, err := readAside(dst)
	switch {
	case err != nil:
		return err
	case begun && (began.Team != want.Team || began.Run != want.Run || began.Generation != want.Generation || began.Create != want.Create):
		return fmt.Errorf("worker disks: quarantine %s holds the disks of another create", id)
	case begun && began.Done:
		return nil
	}
	if err = p.asideOf(root, run, key, want, begun); err != nil {
		return err
	}
	if begun {
		want.Parts = began.Parts
		if err = syncDir(dst); err != nil {
			return err
		}
	} else {
		for _, part := range parts {
			there, heldErr := held(part.src, part.dir)
			if heldErr != nil {
				return heldErr
			}
			if there {
				want.Parts = append(want.Parts, part.name)
			}
		}
		raw, marshalErr := json.Marshal(want)
		if marshalErr != nil {
			return marshalErr
		}
		if err = writeSynced(filepath.Join(dst, "aside.json"), raw); err != nil {
			return err
		}
	}
	for _, part := range parts {
		to := filepath.Join(dst, part.name)
		at, atErr := held(part.src, part.dir)
		moved, movedErr := held(to, part.dir)
		if atErr != nil || movedErr != nil {
			return errors.Join(atErr, movedErr)
		}
		switch expected := slices.Contains(want.Parts, part.name); {
		case at && moved:
			return fmt.Errorf("worker disks: quarantine %s already holds %s, and the session has one again", id, part.name)
		case at && !expected:
			return fmt.Errorf("worker disks: session %s has a %s that was not there when quarantine %s began", run, part.name, id)
		case !at && !moved && expected:
			return fmt.Errorf("worker disks: %s of session %s is neither where it was nor in quarantine %s", part.name, run, id)
		case !at:
			continue
		}
		if err = os.Rename(part.src, to); err != nil {
			return err
		}
		if err = errors.Join(syncDir(filepath.Dir(part.src)), syncDir(dst)); err != nil {
			return err
		}
	}
	want.Done = true
	raw, err := json.Marshal(want)
	if err != nil {
		return err
	}
	return writeSynced(filepath.Join(dst, "aside.json"), raw)
}

// plainUnder is nil while every part of path below base that is there,
// but for its last, is a directory and no link: through a link a move
// would reach another place.
func plainUnder(base, path string) error {
	rel, err := filepath.Rel(base, filepath.Dir(path))
	if err != nil {
		return err
	}
	at := base
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		at = filepath.Join(at, part)
		info, statErr := os.Lstat(at)
		if errors.Is(statErr, fs.ErrNotExist) {
			return nil
		}
		if statErr != nil {
			return statErr
		}
		if !info.IsDir() {
			return fmt.Errorf("worker disks: %s is not a directory, and nothing is moved through it", at)
		}
	}
	return nil
}

func readAside(dst string) (aside, bool, error) {
	raw, err := os.ReadFile(filepath.Join(dst, "aside.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return aside{}, false, nil
	}
	var a aside
	if err == nil {
		err = json.Unmarshal(raw, &a)
	}
	if err != nil {
		return aside{}, false, fmt.Errorf("worker disks: whose disks a quarantine holds: %w", err)
	}
	return a, true, nil
}

// asideOf is nil while what the machine holds under root for session run
// is the disks of exactly want's create, by its binding or its claim, and
// nothing a quarantine would leave behind or take from another. With
// begun, a quarantine of want wrote down that what is left is its own, so
// a binding or a claim need not be left to say so, and only one of
// another create refuses.
func (p *Provider) asideOf(root, run, key string, want aside, begun bool) error {
	known := false
	for _, read := range []func() (record, bool, error){
		func() (record, bool, error) {
			rec, _, bound, err := p.binding(teamkey.Key(want.Team), run)
			return rec, bound, err
		},
		func() (record, bool, error) { return readClaim(root, run) },
	} {
		rec, held, err := read()
		if err != nil {
			return err
		}
		if !held {
			continue
		}
		if rec.Generation != want.Generation || rec.Create != want.Create {
			return fmt.Errorf("worker disks: the disks of session %s are of generation %d and another create than the one to put aside", run, rec.Generation)
		}
		known = true
	}
	known = known || begun
	if _, tiedTo, err := readTie(root, run); err != nil {
		return err
	} else if tiedTo {
		return fmt.Errorf("worker disks: the disks of session %s are tied to a removal", run)
	}
	if !known {
		return fmt.Errorf("worker disks: neither a binding nor a claim says that session %s has disks of generation %d and that create", run, want.Generation)
	}
	entries, err := os.ReadDir(filepath.Dir(checkoutPath(root, key)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), key+"-r") {
			return fmt.Errorf("worker disks: session %s has a checkout beside its own, which is not put aside", run)
		}
	}
	return nil
}
