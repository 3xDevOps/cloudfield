package scheduler

import (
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
}

// helperStateOf lists the state of profile's agent for a helper whose home
// is home: the home through a layer of the helper's own, and a directory
// of its own, with the files the session's copy is seeded with, wherever
// the agent keeps databases a session VM has its own of. The helper
// writes the agent's login and conversations as the session does, but for
// one in a directory of its own, which it has a copy of. An agent whose
// logins the auth broker serves reaches it on the session's port instead;
// the caller gives the helper the socket the loopback names.
func helperStateOf(profile harness.Profile, home string) (helperState, error) {
	state := helperState{Overlay: []string{home}}
	for _, s := range profile.VMState {
		dir := path.Join(home, s.Dir)
		state.Private = append(state.Private, dir)
		for _, f := range s.Seed {
			state.Seed = append(state.Seed, path.Join(dir, f))
		}
	}
	shared := slices.Clone(profile.Conversations)
	if profile.LoginBroker {
		state.Loopbacks = []guest.Loopback{{Port: ompBrokerPort, Path: path.Join(ompBrokerDir, ompbroker.SocketName)}}
	} else {
		logins, err := profile.LoginPaths()
		if err != nil {
			return helperState{}, err
		}
		shared = append(logins, shared...)
	}
	for _, rel := range shared {
		through := path.Join(home, rel)
		if !slices.ContainsFunc(state.Private, func(dir string) bool { return through == dir || strings.HasPrefix(through, dir+"/") }) {
			state.Through = append(state.Through, through)
		}
	}
	return state, nil
}
