package server

import (
	"errors"
	"path"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
)

func (s *workerSessions) NativeScheduler(sched *scheduler.Scheduler) { s.native = sched }

// Resolve the actual writable shares while the guest mount targets are
// available. Scoped homes can mount each conversation directory separately.
func workerProfile(agent string, spec *hostpb.HostSpec, files *home.Config, state string) *workerNativeHome {
	p, ok := harness.Lookup(agent)
	if !ok || len(p.Conversations) == 0 || files == nil || len(files.Shares) != len(spec.Home) {
		return nil
	}
	layout := workerNativeHome{Harness: agent, CWD: spec.WorkingDir}
	for _, pair := range spec.Env {
		if v, ok := strings.CutPrefix(pair, "HOME="); ok {
			layout.Guest = v
		}
	}
	guest := layout.Guest
	if !path.IsAbs(guest) || path.Clean(guest) != guest || !path.IsAbs(layout.CWD) || path.Clean(layout.CWD) != layout.CWD {
		return nil
	}
	hasSQLite := false
	for _, pair := range spec.Env {
		key, value, _ := strings.Cut(pair, "=")
		if value == "" {
			continue
		}
		switch {
		case agent == "codex" && key == "CODEX_HOME", agent == "claude" && key == "CLAUDE_CONFIG_DIR":
			if value != path.Join(guest, p.LocalRoot) {
				return nil
			}
		case agent == "codex" && key == "CODEX_SQLITE_HOME":
			if value != state {
				return nil
			}
			hasSQLite = true
		case agent == "pi" && key == "PI_CODING_AGENT_DIR":
			if value != path.Join(guest, p.LocalRoot, "agent") {
				return nil
			}
		}
	}
	if agent == "codex" {
		if !hasSQLite || !spec.StateDisk || state != path.Join(guest, p.VMState[0].Dir) {
			return nil
		}
		if dirs := spec.StateDirs; len(dirs) != 0 && (len(dirs) != 1 || dirs[0].GetName() != "0" || dirs[0].GetTarget() != state) {
			return nil
		}
	}
	for _, rel := range p.Conversations {
		target := path.Join(guest, rel)
		selected := -1
		for j, m := range spec.Home {
			at := m.GetTarget()
			if at == "" || strings.HasPrefix(at, target+"/") {
				return nil
			}
			if target == at || strings.HasPrefix(target, at+"/") {
				selected = j
			}
		}
		if selected < 0 {
			return nil
		}
		m, share := spec.Home[selected], files.Shares[selected]
		if m.GetReadOnly() || m.GetOverlay() || share.ReadOnly || share.Hidden != "" || !path.IsAbs(share.Source) ||
			path.Join(share.Subpath, strings.TrimPrefix(strings.TrimPrefix(target, m.GetTarget()), "/")) != rel || layout.Source != "" && layout.Source != share.Source {
			return nil
		}
		layout.Source = share.Source
	}
	return &layout
}

func (s *workerSessions) NativeLaunch(run domain.RunID, worker string, generation int64) (scheduler.NativeLaunch, error) {
	var out scheduler.NativeLaunch
	r, ok, err := s.placer.Reservation(string(run), generation)
	if errors.Is(err, workerplacement.ErrSuperseded) {
		r, ok, err = s.placer.Superseded(string(run), generation)
	}
	if err != nil {
		return out, err
	}
	create, err := madeCreate(r, ok, s.placing, run, generation, worker)
	if err != nil {
		return out, err
	}
	s.routes.mu.Lock()
	route := s.routes.routes[string(run)]
	s.routes.mu.Unlock()
	if route.Native == nil || route.Files == nil || route.Held != nil || route.Worker != worker || route.Generation != generation || route.Spec == "" || route.Spec != r.Spec {
		return out, store.ErrConflict
	}
	if err = out.Image.UnmarshalText([]byte(r.ImageDigest)); err != nil {
		return out, err
	}
	n := route.Native
	out.Harness, out.Guest, out.Source, out.CWD, out.CreateID = n.Harness, n.Guest, n.Source, n.CWD, create
	out.UID, out.GID = int(route.Files.UID), int(route.Files.GID)
	return out, nil
}
