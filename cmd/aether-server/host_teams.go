package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
)

// hostCalls is what answers the primary's calls on a host's session VMs,
// kept by team or not.
type hostCalls interface {
	hostpb.HostServer
	Reserve(memoryBytes int64) (release func(), err error)
	Close() error
}

// teamSessionsMayChange refuses a join that would change whether this
// machine keeps teams apart while it holds session VMs kept the other
// way: host serve would refuse to start with them, and nothing would end
// them. apart is the join's --team-sessions, nil when it gave none.
func teamSessionsMayChange(dataDir string, apart *bool) error {
	link, err := hostlink.ReadLink(dataDir)
	if err != nil && !errors.Is(err, hostlink.ErrNotJoined) {
		return err
	}
	if apart == nil || *apart == link.TeamSessions {
		return nil
	}
	if !*apart {
		held, err := teamVMs(dataDir)
		if err != nil {
			return err
		}
		if len(held) != 0 {
			return fmt.Errorf("--team-sessions=false: this machine still holds session VMs of its teams (%s): end them from the server first", strings.Join(held, ", "))
		}
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(dataDir, "vm"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var held []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "run-") {
			held = append(held, e.Name())
		}
	}
	if len(held) != 0 {
		return fmt.Errorf("--team-sessions: this machine still holds session VMs of no team (%s): end them from the server first", strings.Join(held, ", "))
	}
	return nil
}

// hostTeamSessions records a join's --team-sessions, when it gave one,
// and says what this machine does from now on.
func hostTeamSessions(w io.Writer, dataDir string, joined *hostlink.Joined, apart *bool) error {
	on := joined.TeamSessions
	if apart != nil {
		on = *apart
		if err := hostlink.SetTeamSessions(dataDir, on); err != nil {
			return fmt.Errorf("joined, but --team-sessions is not recorded: %w", err)
		}
	}
	switch {
	case on && !joined.Pinned():
		_, _ = fmt.Fprintf(w, "--team-sessions: the server showed no team and placement key, so this machine runs no session VMs for it; %s keeps the choice\n", hostlink.LinkPath(dataDir))
	case on:
		_, _ = fmt.Fprintf(w, "this machine keeps the session VMs of team %s apart from any other team's: their files are in %s and their units in the slice %s\n",
			joined.Team, filepath.Join(dataDir, "teams", joined.Team), "aether-t-"+joined.Team+".slice")
	case joined.TeamSessions:
		_, _ = fmt.Fprintf(w, "--team-sessions=false: this machine no longer keeps teams apart; what it kept of their calls stays in %s\n", filepath.Join(dataDir, "teams"))
	}
	return nil
}

// refuseTeamSessionsLeft is an error while a machine that does not keep
// teams apart holds a team's session VMs: nothing it serves reaches them.
func refuseTeamSessionsLeft(dataDir string) error {
	held, err := teamVMs(dataDir)
	if err != nil {
		return err
	}
	if len(held) != 0 {
		return fmt.Errorf("host serve: this machine does not keep teams apart and holds session VMs of its teams (%s): join again with --team-sessions, end them from the server, then turn it off", strings.Join(held, ", "))
	}
	return nil
}

// teamLayout is where a host that keeps teams apart puts each team's VMs:
// the folder and the slice internal/teamslice names.
func teamLayout(dataDir string) *vm.TeamLayout {
	return &vm.TeamLayout{
		Root: filepath.Join(dataDir, "teams"),
		// The engine asks for a valid key only, the one case Name and Path
		// refuse nothing of.
		Slice: func(team teamkey.Key) string {
			name, _ := teamslice.Name(team)
			return name
		},
		Cgroup: func(cgroupRoot string, team teamkey.Key) string {
			path, _ := teamslice.Path(cgroupRoot, team)
			return path
		},
		SameFilesystem: disk.SameFilesystem,
	}
}

// teamFolders is the folder of each team under dataDir, by its key. A
// folder there that no team key names is no team's.
func teamFolders(dataDir string) (map[string]string, error) {
	entries, err := os.ReadDir(filepath.Join(dataDir, "teams"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	folders := map[string]string{}
	for _, e := range entries {
		if e.IsDir() && teamkey.Key(e.Name()).Valid() {
			folders[e.Name()] = filepath.Join(dataDir, "teams", e.Name())
		}
	}
	return folders, nil
}

// teamVMs is the engine's key of each VM that has a folder under a team's.
func teamVMs(dataDir string) ([]string, error) {
	folders, err := teamFolders(dataDir)
	if err != nil {
		return nil, err
	}
	var keys []string
	for team, folder := range folders {
		entries, err := os.ReadDir(filepath.Join(folder, "vm"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				keys = append(keys, team+"-"+e.Name())
			}
		}
	}
	return keys, nil
}

// callJournals is the journal of the machine's own VM calls and of each
// team's, there or not.
func callJournals(dataDir string) ([]string, error) {
	folders, err := teamFolders(dataDir)
	if err != nil {
		return nil, err
	}
	journals := []string{filepath.Join(dataDir, "host", "journal.jsonl")}
	for _, team := range slices.Sorted(maps.Keys(folders)) {
		journals = append(journals, filepath.Join(folders[team], "host", "journal.jsonl"))
	}
	return journals, nil
}

// pinnedIdentity is whose VMs a call acts on, on a host that joined one
// server: the team that join pinned, for a call that came on a link at an
// epoch the server showed. Nothing a call carries names the team.
func pinnedIdentity(dataDir string, link hostlink.Link) (hostvm.Identity, teamkey.Key, error) {
	if !link.Pinned() {
		return nil, "", fmt.Errorf("host serve: this machine's join turned team sessions on, in %s, and pinned no team and placement key: join a server that shows both", hostlink.LinkPath(dataDir))
	}
	team, err := teamkey.Parse(link.Team)
	if err != nil {
		return nil, "", fmt.Errorf("host serve: %s: %w", hostlink.LinkPath(dataDir), err)
	}
	return func(ctx context.Context) (teamkey.Key, error) {
		if hostlink.CallLink(ctx) == 0 || hostlink.CallEpoch(ctx) < 1 {
			return "", errors.New("the call came on no link of the pinned server at an epoch it showed")
		}
		return team, nil
	}, team, nil
}

// refuseSessionsOfNoTeam is an error while the machine holds a session VM
// made before its join turned team sessions on: no team's calls reach it,
// so nothing would end it.
func refuseSessionsOfNoTeam(ctx context.Context, engine hostvm.Engine, team teamkey.Key) error {
	vms, err := engine.List(ctx)
	if err != nil {
		return err
	}
	var stray []string
	for _, v := range vms {
		if !strings.HasPrefix(v.Key, team.String()+"-") {
			stray = append(stray, v.Key)
		}
	}
	if len(stray) != 0 {
		return fmt.Errorf("host serve: this machine keeps teams apart and holds session VMs of no team (%s): they were made before its join turned team sessions on, or for a team it is not pinned to", strings.Join(stray, ", "))
	}
	return nil
}
