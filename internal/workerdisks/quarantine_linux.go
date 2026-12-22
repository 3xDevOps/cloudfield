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
	"strings"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// asidePattern is the one path component a quarantine is named by.
var asidePattern = regexp.MustCompile(`^held-[0-9a-f]{32}$`)

// aside says whose disks a quarantine folder holds, written before the
// first of them is moved there. Done is set once all of them are.
type aside struct {
	Team       string `json:"team"`
	Run        string `json:"run"`
	Generation int64  `json:"generation"`
	Create     string `json:"create"`
	Done       bool   `json:"done"`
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
// bound, by their claim. Disks bound or claimed for another generation or
// create, disks tied to a removal, and a checkout with more than its own
// disk are an error and are left. Asked again after a stop it reads whose
// the folder is from what it wrote there first and goes on from what is
// left; once done it answers nil and touches nothing, whatever the
// session holds by then.
func (p *Provider) Quarantine(_ context.Context, team teamkey.Key, run string, generation int64, create, id string) error {
	root, err := p.root(team)
	if err != nil {
		return err
	}
	if !runPattern.MatchString(run) || generation < 1 || create == "" || !asidePattern.MatchString(id) {
		return fmt.Errorf("worker disks: no quarantine %q of session %q generation %d", id, run, generation)
	}
	dst := filepath.Join(filepath.Dir(root), "quarantine", id, folder)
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

	key := checkoutKey(team, run)
	checkout := checkoutPath(root, key)
	moves := [][2]string{
		{recordPath(root, run), "binding.json"},
		{checkout + ".json", "checkout.json"},
		{checkout, "checkout"},
		{checkout + ".diffsnap", "checkout.diffsnap"},
		{statePath(root, run, generation), "state"},
		{claimPath(root, run), "claim.json"},
	}
	if err = p.asideOf(root, run, key, want, begun); err != nil {
		return err
	}
	if !begun {
		raw, marshalErr := json.Marshal(want)
		if marshalErr != nil {
			return marshalErr
		}
		if err = writeSynced(filepath.Join(dst, "aside.json"), raw); err != nil {
			return err
		}
	}
	for _, move := range moves {
		src, to := move[0], filepath.Join(dst, move[1])
		if _, err = os.Lstat(src); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if _, err = os.Lstat(to); err == nil {
			return fmt.Errorf("worker disks: quarantine %s already holds %s, and the session has one again", id, move[1])
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err = os.Rename(src, to); err != nil {
			return err
		}
		if err = errors.Join(syncDir(filepath.Dir(src)), syncDir(dst)); err != nil {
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
// is the disks of exactly want's create, by its binding or its claim, or
// nothing at all, and nothing a quarantine would leave behind or take
// from another. With begun, a quarantine of want wrote down that what is
// left is its own, so only a binding or a claim of another create
// refuses.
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
	entries, err := os.ReadDir(filepath.Dir(checkoutPath(root, key)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, key+"-r") {
			return fmt.Errorf("worker disks: session %s has a checkout beside its own, which is not put aside", run)
		}
		if !known && (name == key || name == key+".json" || name == key+".diffsnap") {
			return fmt.Errorf("worker disks: session %s has a checkout and neither a binding nor a claim that says whose it is", run)
		}
	}
	if !known {
		if _, err = os.Lstat(statePath(root, run, want.Generation)); !errors.Is(err, fs.ErrNotExist) {
			return errors.Join(err, fmt.Errorf("worker disks: session %s has a state disk and neither a binding nor a claim that says whose it is", run))
		}
	}
	return nil
}
