package scheduler

import (
	"path"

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
	Loopbacks []guest.Loopback
}

// helperStateOf lists the state of profile's agent for a helper whose home
// is home: the home through a layer of the helper's own, and a directory
// of its own, with the files the session's copy is seeded with, wherever
// the agent keeps databases a session VM has its own of. An agent whose
// logins the auth broker serves reaches it on the session's port; the
// caller gives the helper the socket the loopback names.
func helperStateOf(profile harness.Profile, home string) helperState {
	state := helperState{Overlay: []string{home}}
	for _, s := range profile.VMState {
		dir := path.Join(home, s.Dir)
		state.Private = append(state.Private, dir)
		for _, f := range s.Seed {
			state.Seed = append(state.Seed, path.Join(dir, f))
		}
	}
	if profile.LoginBroker {
		state.Loopbacks = []guest.Loopback{{Port: ompBrokerPort, Path: path.Join(ompBrokerDir, ompbroker.SocketName)}}
	}
	return state
}
