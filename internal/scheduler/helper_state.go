package scheduler

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/ompbroker"
)

// helperState is what a helper beside its session gets of its agent's
// state, as guest.HelperSpec takes it (engineering/vm-guest.md#helpers).
type helperState struct {
	Overlay   []string
	Private   []string
	Seed      []string
	Through   []string
	Loopbacks []guest.Loopback
	// Conversations are copied from the helper's layer into the home once
	// the helper is quiesced.
	Conversations []string
}

// errHelperOwnVM is an agent whose helper cannot run beside its session.
var errHelperOwnVM = errors.New("not for a shared VM")

// helperStateOf lists the state of profile's agent for a helper whose home
// is home: the home through a layer of the helper's own, and a directory
// of its own, with the files the session's copy is seeded with, wherever
// the agent keeps databases a session VM has its own of.
//
// The helper's login is one of three. An agent whose logins the auth
// broker serves reaches the broker on the session's port; the caller gives
// the helper the socket the loopback names. A login file in a seeded
// directory is the helper's copy, as it is the session's. Any other login
// file the helper writes as the session does, which the guest allows for a
// file only: the agent's rename over it fails, so the file must be one the
// profile lists in PinnedLogins, which the agent then rewrites in place.
// An agent with a login file that is none of these gets errHelperOwnVM.
func helperStateOf(profile harness.Profile, home string) (helperState, error) {
	state := helperState{Overlay: []string{home}}
	for _, s := range profile.VMState {
		dir := path.Join(home, s.Dir)
		state.Private = append(state.Private, dir)
		for _, f := range s.Seed {
			state.Seed = append(state.Seed, path.Join(dir, f))
		}
	}
	for _, rel := range profile.Conversations {
		dir := path.Join(home, rel)
		if !slices.ContainsFunc(state.Private, func(own string) bool { return dir == own || strings.HasPrefix(dir, own+"/") }) {
			state.Conversations = append(state.Conversations, dir)
		}
	}
	if profile.LoginBroker {
		// In a session VM the agent writes these under its own data
		// directory, which a helper has one of its own of: no copy of the
		// helper's conversations reaches them there.
		for _, shared := range ompShared {
			written := path.Join(home, shared.xdg)
			if slices.Contains(profile.Conversations, shared.home) && slices.ContainsFunc(state.Private, func(own string) bool { return strings.HasPrefix(written, own+"/") }) {
				return helperState{}, fmt.Errorf("%w: %s writes its conversations to %s, in a directory a helper gets its own of, so they do not reach the home", errHelperOwnVM, profile.Name, shared.xdg)
			}
		}
		state.Loopbacks = []guest.Loopback{{Port: ompBrokerPort, Path: path.Join(ompBrokerDir, ompbroker.SocketName)}}
		return state, nil
	}
	logins, err := profile.LoginPaths()
	if err != nil {
		return helperState{}, err
	}
	for _, rel := range logins {
		file := path.Join(home, rel)
		switch {
		case slices.Contains(state.Seed, file):
		case slices.Contains(profile.PinnedLogins, rel):
			state.Through = append(state.Through, file)
		case slices.ContainsFunc(state.Private, func(dir string) bool { return strings.HasPrefix(file, dir+"/") }):
			return helperState{}, fmt.Errorf("%w: %s keeps its login %s in a directory a helper gets an empty one of", errHelperOwnVM, profile.Name, rel)
		default:
			return helperState{}, fmt.Errorf("%w: the %s profile does not say that the agent rewrites its login %s in place when it cannot replace it", errHelperOwnVM, profile.Name, rel)
		}
	}
	return state, nil
}
