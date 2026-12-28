package fleetsession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/hosttunnel"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// maxSocketPath is the longest path a Unix socket is bound at.
const maxSocketPath = 107

// Listeners is the sockets this machine listens on for the connections
// its teams' VMs make to their controllers. A connection of a VM goes out
// as Residents.Streams sends it: on a link of that VM's own controller,
// at the generation the checks and the machine record, and is closed
// where there is none or the team is held. It opens no network listener:
// each socket is a file in the VM's own team's folder.
type Listeners struct {
	residents *Residents
	root      string

	mu   sync.Mutex
	open map[listening]listened
}

// listening names the VM of one generation of a team's session.
type listening struct {
	team       teamkey.Key
	run        string
	generation int64
}

type listened struct {
	sockets map[uint32]string
	close   io.Closer
}

// Listeners is the sockets of r's machine, whose teams' folders are in
// root, one a team. A machine has one.
func (r *Residents) Listeners(root string) *Listeners {
	return &Listeners{residents: r, root: root, open: map[listening]listened{}}
}

// folder is where the sockets of key's VM are, and the record of them:
// <root>/<team>/streams/<session>/<generation>.
func (ls *Listeners) folder(key listening) string {
	return filepath.Join(ls.root, key.team.String(), "streams", key.run, strconv.FormatInt(key.generation, 10))
}

const socketsFile = "sockets.json"

// listens reports whether run names a VM that may have sockets: a
// session's or a sign-in's.
func listens(run string) bool { return stagedRun.MatchString(run) || vmkind.IsSignIn(run) }

// Listen has each path of sockets, by port, carry the connections of the
// VM of exactly the create b names to its controller. Each path is
// listening when it returns, and is written down so Reattach finds it.
// The same call again changes nothing; other sockets for a generation
// that listens already are refused. The team is b's, which its caller
// took from the create's link.
//
// Each path is <folder>/<port>/<name> in the folder of b's own VM in its
// team's folder, at most 107 bytes, and the only entry of its directory,
// which Listen makes for the machine's own service alone. A path
// anywhere else, one that is longer, and one whose directory holds
// anything else is refused: nothing is cut short and nothing of another's
// is removed.
func (ls *Listeners) Listen(_ context.Context, b hostvm.Binding, sockets map[uint32]string) error {
	key := listening{b.Team, b.Run, b.Generation}
	if !b.Team.Valid() || !listens(b.Run) || b.Generation < 1 {
		return errors.New("fleet sessions: a VM's sockets are of a team, a session and a generation")
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if held, ok := ls.open[key]; ok {
		if maps.Equal(held.sockets, sockets) {
			return nil
		}
		return fmt.Errorf("fleet sessions: session %s generation %d listens on other sockets already", b.Run, b.Generation)
	}
	folder := ls.folder(key)
	for port, path := range sockets {
		if filepath.Dir(filepath.Dir(path)) != folder || filepath.Base(filepath.Dir(path)) != strconv.FormatUint(uint64(port), 10) {
			return fmt.Errorf("fleet sessions: the socket of port %d of session %s is not in its VM's own folder", port, b.Run)
		}
		if err := socketDir(path); err != nil {
			return fmt.Errorf("fleet sessions: the socket of port %d of session %s: %w", port, b.Run, err)
		}
	}
	// Written first: a service that stops after this listens again.
	record, err := json.Marshal(sockets)
	if err == nil {
		err = selfupdate.WriteFileAtomic(filepath.Join(folder, socketsFile), record)
	}
	if err != nil {
		return err
	}
	closer, err := hosttunnel.NewHost(ls.residents.Streams(b.Team)).Listen(b.Run, b.Generation, sockets)
	if err != nil {
		return err
	}
	ls.open[key] = listened{sockets: maps.Clone(sockets), close: closer}
	return nil
}

// socketDir makes the directory of the socket at path, for this service
// alone, and is nil when it holds nothing but that socket.
func socketDir(path string) error {
	if len(path) > maxSocketPath {
		return fmt.Errorf("its path is over %d bytes", maxSocketPath)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() != filepath.Base(path) || e.Type()&os.ModeSocket == 0 {
			return errors.New("its directory holds something else")
		}
	}
	return nil
}

// Unlisten stops listening for the VM of exactly generation of team's
// session, once that VM is gone, and removes the folder of its sockets. A
// generation that never listened is nil.
func (ls *Listeners) Unlisten(_ context.Context, team teamkey.Key, run string, generation int64) error {
	key := listening{team, run, generation}
	if !team.Valid() || !listens(run) || generation < 1 {
		return errors.New("fleet sessions: a VM's sockets are of a team, a session and a generation")
	}
	ls.mu.Lock()
	held, ok := ls.open[key]
	delete(ls.open, key)
	ls.mu.Unlock()
	var err error
	if ok {
		err = held.close.Close()
	}
	return errors.Join(err, os.RemoveAll(ls.folder(key)))
}

// Reattach listens again, after this machine's service started, for every
// VM whose sockets a Listen wrote down and no Unlisten removed. A VM that
// is gone gets no connection, and one of a generation the checks no
// longer record gets none through: each stream is checked when it is
// opened. What cannot be listened on again is reported and stops no
// other.
func (ls *Listeners) Reattach(ctx context.Context) error {
	records, err := filepath.Glob(filepath.Join(ls.root, "*", "streams", "*", "*", socketsFile))
	if err != nil {
		return err
	}
	var failed []error
	for _, record := range records {
		rel, relErr := filepath.Rel(ls.root, record)
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if relErr != nil || len(parts) != 5 {
			continue
		}
		generation, genErr := strconv.ParseInt(parts[3], 10, 64)
		var sockets map[uint32]string
		raw, readErr := os.ReadFile(record)
		if readErr == nil {
			readErr = json.Unmarshal(raw, &sockets)
		}
		if err = errors.Join(genErr, readErr); err == nil {
			err = ls.Listen(ctx, hostvm.Binding{Team: teamkey.Key(parts[0]), Run: parts[2], Generation: generation}, sockets)
		}
		if err != nil {
			slog.Warn("fleet sessions: a VM's sockets do not listen again", "record", record, "error", err)
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}
