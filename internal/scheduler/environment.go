package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type subpathAPIChecker interface {
	CheckSubpathAPI(context.Context) error
}

type subpathVolumeRemover interface {
	RemoveSubpathVolume(ctx context.Context, hostPath string) error
}

type imageCacheEnvironmentResolver interface {
	ImageCacheEnvironment(context.Context, string) (map[string]string, error)
}

type EnvironmentPurpose string

const (
	EnvironmentPurposeRun      EnvironmentPurpose = "run"
	EnvironmentPurposeTerminal EnvironmentPurpose = "terminal"
	// EnvironmentPurposeLogin is the container a new login signs in in: the
	// member's home with the login mounted over the default one, and no
	// workspace, sudo, signing agent or key from the environment.
	EnvironmentPurposeLogin EnvironmentPurpose = "login"
)

// EnvironmentPlan is the complete, server-assembled container environment.
// Host paths in Mounts are derived only from configured server roots.
type EnvironmentPlan struct {
	Image string
	// ImageNotice says why the container does not start from the member's
	// saved image; empty when it does.
	ImageNotice string
	Env         map[string]string
	SetupScript string
	User        string
	Home        string
	Mounts      []runtime.Mount
	// Worktrees are not Mounts because a mount is chowned wholesale, which a
	// checkout of hard-linked objects must not be.
	Worktrees []runtime.Mount
	// LoginMember is the account owner whose login paths are mounted, empty
	// when the plan mounts nothing from another member's home or logins.
	// LoginID is the added login of theirs mounted, empty for the default.
	LoginMember domain.MemberID
	LoginID     domain.LoginID
	// SecretEnv names the workspace secrets in Env.
	SecretEnv []string
	// Egress is OwnEgress or Confined; OwnEgress is the run's own egress
	// control, from its workspace or an Isolated login.
	Egress    bool
	OwnEgress bool
	Sudo      bool
	// Confined is a carried session's sandbox started with no forge login
	// in its view; Emptied names the variables set empty.
	Confined bool
	Emptied  []string
	// Scoped says the plan gives a home that holds only what it lists of
	// the member home: a scoped home, or a carried one.
	Scoped bool
	// LeftOut names the instruction files a carried home's copy left out.
	LeftOut []string
	// Programs are the agent programs a session VM may load from disks of
	// their own.
	Programs []runtime.Program
}

// unprivilegedUser runs an image whose own user is root. A server that is not
// root can hand files only to itself, so its containers run as its own user.
var unprivilegedUser = func() string {
	if os.Geteuid() == 0 {
		return "1000:1000"
	}
	return fmt.Sprintf("%d:%d", os.Geteuid(), os.Getegid())
}()

// serverUnprivileged is true when the server is not root.
var serverUnprivileged = os.Geteuid() != 0

// sessionUser is the uid:gid a session runs as for an image whose user is
// user: an image's root runs as unprivilegedUser. The home stays at /root,
// so absolute paths saved in it keep working.
func sessionUser(user string) string {
	if uid, _, _ := strings.Cut(user, ":"); uid == "" || uid == "0" {
		return unprivilegedUser
	}
	return user
}

// BuildEnvironmentPlan mounts the member's home. A run on another member's
// shared account also mounts the harness's login paths from the owner's home
// and, when the member has no installation, the owner's read-only - nothing
// else of the owner's.
// Callers hold Homes.LockCaches across planning and durable runtime ownership
// publication; planning creates/touches cache metadata, not just an inert spec.
func (s *Scheduler) BuildEnvironmentPlan(ctx context.Context, run *domain.Run, ws *domain.Workspace, member *domain.Member, profile harness.Profile, purpose EnvironmentPurpose) (*EnvironmentPlan, error) {
	switch purpose {
	case EnvironmentPurposeRun, EnvironmentPurposeTerminal, EnvironmentPurposeLogin:
	default:
		return nil, fmt.Errorf("scheduler: invalid environment purpose %q", purpose)
	}
	if member == nil {
		return nil, errors.New("scheduler: member is required")
	}
	if purpose == EnvironmentPurposeRun && ws == nil {
		return nil, errors.New("scheduler: workspace is required for session environment")
	}
	if s.cfg.ScopedSessions && (!s.sessionVMs() || run == nil && purpose != EnvironmentPurposeTerminal) {
		return nil, fmt.Errorf("scheduler: %w need the VM runtime, whose file service serves a session only the paths it is given, and a session to scope", ErrScopedSessions)
	}
	if s.cfg.ScopedSessions && s.vmUnloadAfter() <= 0 && purpose == EnvironmentPurposeRun {
		return nil, fmt.Errorf("scheduler: %w need a stop mark above zero: without one an idle session's memory would be saved to disk", ErrScopedSessions)
	}
	image := member.Image
	if image == "" {
		image = s.cfg.StandardImage
	}
	if image == "" {
		return nil, errors.New("scheduler: standard image is required")
	}
	if member.Image != "" {
		exists, err := s.cfg.Runtime.ImageExists(ctx, image)
		if err != nil {
			return nil, fmt.Errorf("scheduler: check saved environment image %q: %w", image, err)
		}
		if !exists {
			return nil, fmt.Errorf("scheduler: saved environment image %q is missing from the runtime; run cloudfield env reset to return to the standard image", image)
		}
	}
	if purpose == EnvironmentPurposeRun && run != nil {
		if err := s.operatorLogin(member.ID, run.Account(), run.Harness); err != nil {
			return nil, err
		}
	}
	if run != nil && run.AccountLogin.Added() && (run.Harness == "codex" || profile.Name == "codex") {
		if run.Harness != "codex" || profile.Name != "codex" || run.MemberID != member.ID || run.AccountMemberID != member.ID || run.Permission != "" && run.Permission != domain.PermissionRoot && run.Permission != domain.PermissionDefault {
			return nil, errors.New("a named Codex login requires its owner's Default or Root session")
		}
		if err := s.codexLoginRuntime(ctx); err != nil {
			return nil, err
		}
		if purpose != EnvironmentPurposeLogin {
			if err := s.codexAvailable(ctx, run.Account(), run.ID); err != nil {
				return nil, err
			}
		}
	}
	var imageNotice string
	if member.Image != "" {
		saved, notice, err := s.sessionImage(ctx, member)
		if err != nil {
			return nil, err
		}
		image, imageNotice = cmp.Or(saved, s.cfg.StandardImage), notice
	}
	user, err := s.resolveContainerUser(ctx, image)
	if err != nil {
		return nil, fmt.Errorf("scheduler: resolve environment user: %w", err)
	}
	home := harness.HomeDir(user)
	if home == "" {
		home = "/root"
	}
	user = sessionUser(user)
	isolated := purpose == EnvironmentPurposeRun && run != nil && run.Permission == domain.PermissionIsolated
	confined := purpose == EnvironmentPurposeRun && run != nil && s.sandboxConfined(run.ID)
	var setupScript string
	var secrets map[string]string
	if ws != nil {
		if ws, secrets, err = s.workspaceEnvironment(ctx, ws); err != nil {
			return nil, err
		}
		setupScript = ws.Environment.SetupPolicy.Script
	}
	env, err := explicitEnvironment(profile, ws, secrets)
	if err != nil {
		return nil, err
	}
	if purpose == EnvironmentPurposeLogin {
		// Empty, not absent: an image's own ENV would fill an absent one.
		for _, key := range profile.EnvPassthrough {
			env[key] = ""
		}
	}
	if run != nil {
		if err = harness.MergeEnv(env, profile.ModelLaunchEnv(run.Model)); err != nil {
			return nil, fmt.Errorf("scheduler: apply the session's model over the workspace variables: %w", err)
		}
	}
	env["HOME"] = home
	env["TERM"] = "xterm-256color"
	localBin := filepath.Join(home, ".local", "bin")
	pathValue := env["PATH"]
	if pathValue == "" {
		pathValue = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	env["PATH"] = localBin + ":" + pathValue
	plan := &EnvironmentPlan{
		Image: image, ImageNotice: imageNotice, Env: env,
		SetupScript: setupScript,
		SecretEnv:   slices.DeleteFunc(slices.Sorted(maps.Keys(secrets)), ServerSets),
		User:        user, Home: home,
		Sudo: purpose == EnvironmentPurposeTerminal || (run != nil && run.Permission == domain.PermissionRoot),
	}
	plan.OwnEgress = purpose == EnvironmentPurposeRun && (ws.Environment.Egress.On || isolated)
	plan.Egress = plan.OwnEgress || purpose == EnvironmentPurposeRun && confined
	plan.Confined = confined
	var agentLogins []string
	if confined {
		if agentLogins, err = profile.LoginPaths(); err != nil {
			return nil, fmt.Errorf("scheduler: %w", err)
		}
	}
	var nestings map[string]string
	if s.cfg.Homes == nil {
		view, viewErr := carry.HomeView(env, confined)
		if viewErr != nil {
			return nil, fmt.Errorf("scheduler: %w", viewErr)
		}
		plan.Emptied = view.Emptied
		confineGitConfig(env, home, confined)
	} else {
		homePath, pathErr := s.cfg.Homes.Path(member.ID)
		if pathErr != nil {
			return nil, fmt.Errorf("scheduler: resolve member home: %w", pathErr)
		}
		homeMount := runtime.Mount{HostPath: homePath, ContainerPath: home}
		scoped := s.cfg.ScopedSessions && purpose != EnvironmentPurposeTerminal
		if scoped && run.AccountMemberID != "" && run.AccountMemberID != member.ID {
			return nil, fmt.Errorf("scheduler: %w run on the member's own %s login, not on another member's account", ErrScopedSessions, profile.Name)
		}
		// A scoped session or sign-in has a home of its own, and of the
		// member home only what scope lists. A carried start keeps its
		// carried home, which holds less.
		layered := scoped && !confined
		var scope homeScope
		var known map[string][]string
		if s.cfg.ScopedSessions {
			if known, err = s.agentLogins(ctx, member.ID); err != nil {
				return nil, err
			}
		}
		switch {
		case layered:
			if scope, err = scopeFor(profile, purpose == EnvironmentPurposeLogin, run.AccountLogin.Added(), isolated, known); err != nil {
				return nil, err
			}
			if purpose == EnvironmentPurposeRun && !run.AccountLogin.Added() {
				if err = s.scopedOwnerLogin(member.ID, profile); err != nil {
					return nil, err
				}
			}
			if homeMount, err = s.scopedHomeLayer(ctx, run, purpose, home, user); err != nil {
				return nil, err
			}
		case isolated || confined:
			// A carried start never takes the writable layer an ordinary
			// start of the same run wrote.
			layer := "home"
			if confined {
				layer = carriedUpperName
			}
			var overlayErr error
			if homeMount.Overlay, overlayErr = s.ensureOverlay(run.ID, layer, confined); overlayErr != nil {
				return nil, overlayErr
			}
		}
		if confined {
			var emptyErr error
			if homeMount.HostPath, emptyErr = s.carriedEmptyDir(run.ID); emptyErr != nil {
				return nil, emptyErr
			}
		}
		view, viewErr := carry.HomeView(env, confined)
		if viewErr != nil {
			return nil, fmt.Errorf("scheduler: %w", viewErr)
		}
		plan.Emptied = view.Emptied
		confineGitConfig(env, home, confined)
		if s.cfg.ScopedSessions && purpose == EnvironmentPurposeTerminal {
			hidden, hiddenErr := terminalHidden(homePath, home, known)
			if hiddenErr != nil {
				return nil, hiddenErr
			}
			homeMount.Hidden = strings.Join(hidden, "\n")
		}
		plan.Mounts = append(plan.Mounts, homeMount)
		plan.Scoped = scoped
		if layered {
			plan.Emptied = carry.ClearForgeTokens(env)
			confineGitConfig(env, home, true)
			layer := ""
			if purpose == EnvironmentPurposeRun {
				layer = homeMount.HostPath
			}
			exports, exportErr := s.scopedHomeMounts(member.ID, scope, profile, homePath, home, layer)
			if exportErr != nil {
				return nil, exportErr
			}
			plan.Mounts = append(plan.Mounts, exports...)
			if ac := profile.AccountConfig; ac != nil && purpose == EnvironmentPurposeRun && !run.AccountLogin.Added() {
				config, configErr := s.accountConfigMounts(filepath.Join(s.accountConfigRoot(), string(run.ID)), member.ID, profile, home, false, false)
				if configErr != nil {
					return nil, configErr
				}
				plan.Mounts = append(plan.Mounts, config...)
				env[ac.Env] = path.Join(home, ac.Dir)
			}
			if purpose == EnvironmentPurposeRun {
				token, tokenErr := s.repositoryTokenMounts(ctx, run, ws, env)
				if tokenErr != nil {
					return nil, tokenErr
				}
				plan.Mounts = append(plan.Mounts, token...)
			}
		}
		if !confined && purpose == EnvironmentPurposeRun && run != nil && s.carryScoped(run.ID) {
			if removeErr := s.removeCarriedInstalls(run.ID); removeErr != nil {
				return nil, removeErr
			}
		}
		if confined {
			carried, carriedErr := s.carriedHomeMounts(run, member, profile, home, env)
			if carriedErr != nil {
				return nil, carriedErr
			}
			plan.Mounts = append(plan.Mounts, carried...)
			instructions, leftOut, instructionsErr := s.carriedInstructionMounts(ctx, run.ID, homePath, home, profile)
			if instructionsErr != nil {
				return nil, instructionsErr
			}
			plan.Mounts = append(plan.Mounts, instructions...)
			plan.LeftOut = leftOut
		}
		var install []runtime.Mount
		if !layered && (isolated || view.Overlay) && !run.AccountLogin.Added() && (run.AccountMemberID == "" || run.AccountMemberID == member.ID) {
			logins, loginErr := ownLoginFiles(s.cfg.Homes, member.ID, profile, homePath, home)
			if loginErr != nil {
				return nil, loginErr
			}
			for i := range logins {
				logins[i] = s.pinned(logins[i])
			}
			plan.Mounts = append(plan.Mounts, logins...)
		}
		if purpose == EnvironmentPurposeRun && run != nil && run.AccountMemberID != "" && run.AccountMemberID != member.ID {
			// A shared login that is a whole directory would stay writable, and
			// the account owner's later sessions load settings and extensions
			// from it.
			if isolated && !run.AccountLogin.Added() {
				shared, sharedErr := s.accountLogins(ctx, run.AccountMemberID, profile)
				if sharedErr != nil {
					return nil, sharedErr
				}
				for _, login := range shared {
					if login.dir {
						return nil, fmt.Errorf("scheduler: an isolated session cannot use another member's %s login: ~/%s is a whole directory the session could change for their later sessions; launch it at Default, or on your own account", profile.Name, login.rel)
					}
				}
			}
			var logins []runtime.Mount
			if run.AccountLogin.Added() {
				logins, err = s.addedLoginMounts(run, member.ID, profile, home, env, purpose, isolated)
				plan.LoginMember, plan.LoginID = run.AccountMemberID, run.AccountLogin
			} else {
				logins, err = s.loginMounts(ctx, member.ID, run.AccountMemberID, profile, home)
			}
			if err != nil {
				return nil, err
			}
			if run.AccountLogin.Added() {
				if confined {
					logins = withoutAccountConfig(logins, profile, home)
				}
				plan.Mounts = append(plan.Mounts, logins...)
			} else if len(logins) > 0 {
				plan.Mounts = append(plan.Mounts, logins...)
				plan.LoginMember = run.AccountMemberID
				if ac := profile.AccountConfig; ac != nil && !confined {
					config, configErr := s.accountConfigMounts(filepath.Join(s.accountConfigRoot(), string(run.ID)), member.ID, profile, home, false, false)
					if configErr != nil {
						return nil, configErr
					}
					plan.Mounts = append(plan.Mounts, config...)
					env[ac.Env] = path.Join(home, ac.Dir)
				}
			}
			if !confined {
				install, err = s.installMounts(member.ID, run.AccountMemberID, profile, home)
				if err != nil {
					return nil, err
				}
			}
			if len(install) > 0 {
				plan.Mounts = append(plan.Mounts, install...)
				// After the image's directories too: the launcher's own
				// executables win, and the owner's fill the gaps.
				env["PATH"] += ":" + path.Join(home, accountBin)
			}
		}
		if run != nil && run.AccountLogin.Added() && run.AccountMemberID == member.ID {
			logins, loginErr := s.addedLoginMounts(run, member.ID, profile, home, env, purpose, isolated)
			if loginErr != nil {
				return nil, loginErr
			}
			if confined {
				logins = withoutAccountConfig(logins, profile, home)
			}
			plan.Mounts = append(plan.Mounts, logins...)
		}
		if !s.cfg.ScopedSessions {
			pins, pinErr := s.pinnedLogins(ctx, member.ID, homePath, home, plan.Mounts, isolated || view.Overlay)
			if pinErr != nil {
				return nil, pinErr
			}
			if view.Overlay {
				// A confined home writes through only the agent's own logins.
				pins = slices.DeleteFunc(pins, func(m runtime.Mount) bool { return !slices.Contains(agentLogins, m.Subpath) })
			}
			plan.Mounts = append(plan.Mounts, pins...)
		}
		if confined {
			if err = s.carriedLogins(run.ID, profile, home, plan.Mounts); err != nil {
				return nil, err
			}
		}
		if purpose == EnvironmentPurposeRun && run != nil && s.sessionVMs() {
			if !confined {
				if err := s.restoreMissingState(ctx, run); err != nil {
					return nil, err
				}
			}
			state, stateErr := s.vmStateMounts(run.ID, confined, member.ID, profile, home, env)
			if stateErr != nil {
				return nil, stateErr
			}
			plan.Mounts = append(plan.Mounts, state...)
			if !confined {
				plan.Programs = vmPrograms(homePath, home, install, profile, run.ACP)
			}
		}
		// With scoped sessions only omp's own sessions reach the broker,
		// which serves the member's omp logins to whoever holds its socket.
		if s.ompFront != nil && purpose != EnvironmentPurposeLogin && !confined && (!s.cfg.ScopedSessions || purpose == EnvironmentPurposeRun && profile.LoginBroker) {
			broker, brokerErr := s.ompBrokerMount(member.ID, run, profile, home, env)
			if brokerErr != nil {
				return nil, brokerErr
			}
			plan.Mounts = append(plan.Mounts, broker)
			// An isolated session's writes stay in its overlay, so it does not
			// share the home's omp plugins and sessions.
			if !isolated && !view.Overlay && !s.cfg.ScopedSessions {
				shared, sharedErr := s.ompSharedMounts(member.ID, homePath, home)
				if sharedErr != nil {
					return nil, sharedErr
				}
				plan.Mounts = append(plan.Mounts, shared...)
			}
		}
		nestings = make(map[string]string, len(plan.Mounts)-1)
		for _, m := range plan.Mounts[1:] {
			nestings[m.ContainerPath] = home
		}
		if confined {
			for i := range plan.Mounts {
				plan.Mounts[i].NoSymlinks = plan.Mounts[i].Subpath != ""
			}
			if fillErr := fillCarriedLower(homeMount.HostPath, home, plan.Mounts[1:]); fillErr != nil {
				return nil, fillErr
			}
		}
		pool := memberhome.CachePoolTerminal
		if purpose == EnvironmentPurposeRun {
			pool = memberhome.CachePoolRuns
			if confined {
				pool = s.runCachePool(run.ID, ws.ID)
			}
		}
		// A sign-in gets no cache: its container is no cache pool's owner, so
		// collection could remove a pool it mounted.
		if purpose != EnvironmentPurposeLogin {
			cachePath, cacheErr := s.cfg.Homes.CachePath(member.ID, pool)
			if cacheErr != nil {
				return nil, fmt.Errorf("scheduler: resolve member cache: %w", cacheErr)
			}
			cacheMount := runtime.Mount{HostPath: cachePath, ContainerPath: runtime.SessionCache}
			if purpose == EnvironmentPurposeRun {
				cacheMount.Kind = runtime.MountCache
				if s.sessionVMs() {
					for key, dir := range profile.VMCacheEnv {
						if _, set := env[key]; !set {
							env[key] = path.Join(cacheMount.ContainerPath, dir)
						}
					}
				}
			}
			if isolated {
				// A carried start never takes the writable layer an
				// ordinary start of the same run wrote, nor leaves one to it.
				var overlayErr error
				if cacheMount.Overlay, overlayErr = s.ensureOverlay(run.ID, "cache", confined); overlayErr != nil {
					return nil, overlayErr
				}
			}
			plan.Mounts = append(plan.Mounts, cacheMount)
		}
		scratch := ""
		switch {
		case purpose == EnvironmentPurposeLogin:
		case purpose == EnvironmentPurposeTerminal:
			scratch = terminalScratchName(member.ID)
		case confined:
			scratch = filepath.Join(string(run.ID)+carriedScratchSuffix, "tmp")
		case isolated || layered:
			// Beside the home's layers, never over them.
			scratch = filepath.Join(string(run.ID), "tmp")
		case run != nil && run.ID != "":
			scratch = string(run.ID)
		}
		if scratch != "" {
			scratchPath, scratchErr := s.ensureScratch(scratch)
			if scratchErr != nil {
				return nil, scratchErr
			}
			scratchMount := runtime.Mount{HostPath: scratchPath, ContainerPath: runtime.SessionScratch}
			// Docker ignores the kind, but it is in a terminal's fingerprint:
			// setting it there would replace every member's kept container.
			if purpose == EnvironmentPurposeRun || s.sessionVMs() {
				scratchMount.Kind = runtime.MountScratch
			}
			plan.Mounts = append(plan.Mounts, scratchMount)
		}
		claude, claudeErr := s.claudeSettingsMount()
		if claudeErr != nil {
			return nil, claudeErr
		}
		plan.Mounts = append(plan.Mounts, claude)
		if resolver, ok := s.cfg.Runtime.(imageCacheEnvironmentResolver); ok {
			inherited, err := resolver.ImageCacheEnvironment(ctx, image)
			if err != nil {
				return nil, fmt.Errorf("scheduler: resolve image cache settings: %w", err)
			}
			inheritCacheEnvironment(env, inherited)
		}
		if purpose != EnvironmentPurposeLogin {
			if err := s.cfg.Homes.ProtectLegacyCaches(member.ID, explicitHomeCachePaths(env, home)); err != nil {
				return nil, fmt.Errorf("scheduler: protect explicit home caches: %w", err)
			}
		}
		applyCacheEnvironment(env)
		applyInstallEnvironment(env, home)
		if layered {
			if checkErr := scope.check(plan.Mounts, s.cfg.Homes.Root(), homePath); checkErr != nil {
				return nil, checkErr
			}
		}
	}
	var roots []string
	if s.cfg.Homes != nil {
		roots = []string{s.cfg.Homes.Root(), s.cfg.Homes.CacheRoot(), s.scratchRoot(), s.accountConfigRoot(), s.vmDatabasesRoot(), s.claudeSettingsRoot()}
	}
	if s.cfg.Logins != nil {
		roots = append(roots, s.cfg.Logins.Root())
	}
	if s.ompFront != nil {
		roots = append(roots, s.ompBrokerRoot())
	}
	if s.cfg.Signing != nil && purpose != EnvironmentPurposeLogin {
		agentDir, err := s.cfg.Signing.Serve(member.ID)
		if err != nil {
			return nil, fmt.Errorf("scheduler: serve the commit signing agent: %w", err)
		}
		plan.Mounts = append(plan.Mounts, runtime.Mount{HostPath: agentDir, ContainerPath: coordtransport.SigningMountDir, ReadOnly: true})
		roots = append(roots, agentDir)
		// Wins over a workspace variable: the home's git signs through this
		// agent, and commit.gpgsign fails every commit it cannot sign.
		env["SSH_AUTH_SOCK"] = coordtransport.SigningSocketPath
	}
	var worktrees []runtime.Mount
	if run != nil {
		for _, extra := range run.Extras {
			worktrees = append(worktrees, runtime.Mount{HostPath: extra.Worktree, ContainerPath: extra.Path})
			roots = append(roots, filepath.Dir(extra.Worktree))
		}
	}
	mounts := append(slices.Clone(plan.Mounts), worktrees...)
	if validateErr := runtime.ValidateMounts(mounts, runtime.MountPolicy{
		OwnedRoots:        roots,
		WorktreeHostPath:  worktreePath(run),
		WorktreeMountPath: s.cfg.WorktreeMount,
		AllowedNestings:   nestings,
		Hidden:            s.cfg.ScopedSessions && s.sessionVMs(),
	}); validateErr != nil {
		return nil, validateErr
	}
	// Capped, or a later append to plan.Mounts overwrites plan.Worktrees.
	plan.Mounts, plan.Worktrees = mounts[:len(plan.Mounts):len(plan.Mounts)], mounts[len(plan.Mounts):]
	return plan, nil
}

// HandOver gives plan's user the checkout and writable mounts of a container
// the scheduler does not launch itself, as a launch does before it creates
// the run's container.
func (s *Scheduler) HandOver(ws *domain.Workspace, run *domain.Run, member domain.MemberID, plan *EnvironmentPlan) error {
	return s.applyRunOwnership(ws, run, member, plan.Mounts, plan.User)
}

// workspaceEnvironment is ws as it is now, with its secrets. The caller read
// ws some time ago; the row is read again with the secret file, under the
// lock workspace.environment.set writes both under, so a variable changing
// between plain and secret is never missing from both. Without a secret
// store there is no pair to read, and ws stands.
func (s *Scheduler) workspaceEnvironment(ctx context.Context, ws *domain.Workspace) (*domain.Workspace, map[string]string, error) {
	if s.cfg.Secrets == nil {
		return ws, nil, nil
	}
	s.cfg.Secrets.RLock()
	defer s.cfg.Secrets.RUnlock()
	current, err := s.cfg.Store.GetWorkspace(ctx, ws.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("scheduler: read workspace environment: %w", err)
	}
	secrets, err := s.cfg.Secrets.Get(ws.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("scheduler: read workspace environment: %w", err)
	}
	return current, secrets, nil
}

var cacheEnvironmentKeys = [...]string{"npm_config_cache", "PIP_CACHE_DIR", "UV_CACHE_DIR", "GOCACHE", "GOMODCACHE", "BUN_INSTALL_CACHE_DIR", "YARN_CACHE_FOLDER", "npm_config_store_dir"}

// inheritedEnvironmentKeys are the image settings that win over Aether's
// defaults: the cache variables and the global-install prefixes.
var inheritedEnvironmentKeys = append(slices.Clone(cacheEnvironmentKeys[:]), "NPM_CONFIG_PREFIX", "npm_config_prefix", "CARGO_INSTALL_ROOT")

// ServerSets reports whether name is either name of a variable the server
// sets in a session, which a workspace's variables and secrets do not
// reach.
func ServerSets(name string) bool {
	return slices.ContainsFunc(coordtransport.SessionEnv, func(old string) bool {
		return slices.Contains(envname.Names(old), name)
	})
}

func explicitEnvironment(profile harness.Profile, ws *domain.Workspace, secrets map[string]string) (map[string]string, error) {
	env := make(map[string]string)
	for _, key := range profile.EnvPassthrough {
		if value, ok := os.LookupEnv(key); ok && value != "" {
			env[key] = value
		}
	}
	if err := harness.MergeEnv(env, profile.PermissionEnv); err != nil {
		return nil, fmt.Errorf("scheduler: apply %s's permission setting: %w", profile.Name, err)
	}
	if ws != nil {
		if err := harness.MergeEnv(env, ws.Environment.Variables); err != nil {
			return nil, fmt.Errorf("scheduler: apply the workspace variables over %s's permission setting: %w", profile.Name, err)
		}
	}
	if err := harness.MergeEnv(env, secrets); err != nil {
		return nil, fmt.Errorf("scheduler: apply the workspace secrets over %s's permission setting: %w", profile.Name, err)
	}
	maps.DeleteFunc(env, func(name, _ string) bool { return ServerSets(name) })
	maps.Copy(env, profile.Env)
	return env, nil
}

// createContainer creates every container the scheduler starts. It sets the
// CLOUDFIELD_ name of every session variable to that variable's value, and
// empties it for one in coordtransport.NewNameReadEnv the session leaves
// unset, so an image's ENV cannot stand in for it through the new name. It
// runs after a terminal's fingerprint is taken, so the added names do not
// make a kept terminal look changed.
func (s *Scheduler) createContainer(ctx context.Context, spec runtime.Spec) (runtime.ID, error) {
	spec.Env = sessionEnv(spec.Env)
	return s.cfg.Runtime.Create(ctx, spec)
}

// sessionEnv is env as a session's sandbox gets it: with each of the
// session's variables under its new name too.
func sessionEnv(env map[string]string) map[string]string {
	env = maps.Clone(env)
	if env == nil {
		env = map[string]string{}
	}
	for _, name := range coordtransport.SessionEnv {
		if v, ok := env[name]; ok || slices.Contains(coordtransport.NewNameReadEnv[:], name) {
			env[envname.New(name)] = v
		}
	}
	// v0.10.0 clears the role card for a process it starts in the container
	// under the AETHER_ name alone, and readers take a non-empty CLOUDFIELD_
	// name first.
	env[envname.New(coordtransport.RoleCardEnv)] = ""
	return env
}

// harnessEnvironment is the harness configuration a run's container was
// launched with, for the run's current model.
func (s *Scheduler) harnessEnvironment(ctx context.Context, run *domain.Run, profile harness.Profile, model string) (map[string]string, error) {
	ws, err := s.cfg.Store.GetWorkspace(ctx, run.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("scheduler: read workspace environment: %w", err)
	}
	ws, secrets, err := s.workspaceEnvironment(ctx, ws)
	if err != nil {
		return nil, err
	}
	env, err := explicitEnvironment(profile, ws, secrets)
	if err != nil {
		return nil, err
	}
	if err := harness.MergeEnv(env, profile.ModelLaunchEnv(model)); err != nil {
		return nil, fmt.Errorf("scheduler: apply the session's model over the workspace variables: %w", err)
	}
	if _, err := carry.HomeView(env, s.sandboxConfined(run.ID)); err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}
	return env, nil
}

func inheritCacheEnvironment(env, inherited map[string]string) {
	for _, key := range inheritedEnvironmentKeys {
		if value, present := inherited[key]; present {
			if _, explicit := env[key]; !explicit {
				env[key] = value
			}
		}
	}
}

func explicitHomeCachePaths(env map[string]string, home string) []string {
	var paths []string
	for _, key := range cacheEnvironmentKeys {
		value, explicit := env[key]
		if !explicit {
			continue
		}
		// Relative paths, expansion and traversal depend on tool semantics or
		// links we cannot establish here. Preserve rather than guess.
		if !path.IsAbs(value) || strings.ContainsAny(value, "$~") || slices.Contains(strings.Split(value, "/"), "..") {
			return []string{"."}
		}
		value = path.Clean(value)
		if value == home || value == "/" || strings.HasPrefix(home, value+"/") {
			return []string{"."}
		}
		if strings.HasPrefix(value, home+"/") {
			paths = append(paths, strings.TrimPrefix(value, home+"/"))
		}
	}
	return paths
}

// Re-read durable configuration even for never-launched/pre-upgrade homes and
// edits made while idle. Launch metadata alone cannot cover those choices.
func (s *Scheduler) protectConfiguredLegacyCaches(ctx context.Context, memberID domain.MemberID) error {
	member, err := s.cfg.Store.GetMember(ctx, memberID)
	if err != nil {
		return err
	}
	image := member.Image
	if image == "" {
		image = s.cfg.StandardImage
	}
	resolver, ok := s.cfg.Runtime.(imageCacheEnvironmentResolver)
	if !ok || image == "" {
		return errors.New("scheduler: image cache configuration unavailable")
	}
	inherited, err := resolver.ImageCacheEnvironment(ctx, image)
	if err != nil {
		return err
	}
	workspaces, err := s.cfg.Store.ListWorkspaces(ctx)
	if err != nil {
		return err
	}
	// The blank profile covers terminals and member-defined harnesses, whose
	// definitions cannot override environment settings. Registry profiles use
	// the same configured launch resolution as actual runs.
	profiles := []harness.Profile{{}}
	for _, registered := range harness.Profiles() {
		profile, _, err := s.launchProfile(ctx, memberID, memberID, registered.Name)
		if err != nil {
			return err
		}
		profiles = append(profiles, profile)
	}
	workspaces = append(workspaces, nil)
	var paths []string
	for _, profile := range profiles {
		user, err := s.resolveContainerUser(ctx, image)
		if err != nil {
			return err
		}
		home := harness.HomeDir(user)
		if home == "" {
			home = "/root"
		}
		for _, ws := range workspaces {
			var secrets map[string]string
			if ws != nil {
				if ws, secrets, err = s.workspaceEnvironment(ctx, ws); err != nil {
					return err
				}
			}
			env, err := explicitEnvironment(profile, ws, secrets)
			if err != nil {
				return err
			}
			inheritCacheEnvironment(env, inherited)
			paths = append(paths, explicitHomeCachePaths(env, home)...)
		}
	}
	return s.cfg.Homes.ProtectLegacyCaches(memberID, paths)
}

// Explicit tool settings win; HOME, PATH, XDG and installation paths are not caches.
func applyCacheEnvironment(env map[string]string) {
	env[coordtransport.CacheDirEnv] = runtime.SessionCache
	for _, setting := range [...]struct{ key, value string }{
		{"npm_config_cache", "/aether-cache/npm"},
		{"PIP_CACHE_DIR", "/aether-cache/pip"},
		{"UV_CACHE_DIR", "/aether-cache/uv"},
		{"GOCACHE", "/aether-cache/go-build"},
		{"GOMODCACHE", "/aether-cache/go-mod"},
		{"BUN_INSTALL_CACHE_DIR", "/aether-cache/bun"},
		{"YARN_CACHE_FOLDER", "/aether-cache/yarn"},
		{"npm_config_store_dir", "/aether-cache/pnpm"},
	} {
		if _, set := env[setting.key]; !set {
			env[setting.key] = setting.value
		}
	}
}

// Global npm and cargo installs go to the member home, which persists, rather
// than the image prefix, which vanishes with the container.
func applyInstallEnvironment(env map[string]string, home string) {
	prefix := path.Join(home, ".local")
	_, npmLower := env["npm_config_prefix"]
	if _, npmUpper := env["NPM_CONFIG_PREFIX"]; !npmLower && !npmUpper {
		env["NPM_CONFIG_PREFIX"] = prefix
	}
	if _, set := env["CARGO_INSTALL_ROOT"]; !set {
		env["CARGO_INSTALL_ROOT"] = prefix
	}
}

func (s *Scheduler) loginMounts(ctx context.Context, launcher, account domain.MemberID, profile harness.Profile, home string) ([]runtime.Mount, error) {
	if profile.LoginBroker && s.ompFront != nil {
		return nil, nil
	}
	// A sandbox claimed after a save's final in-use check must wait for
	// publication before preparing the mount over the launcher's file.
	if profile.Name == "codex" {
		defer s.LockLogins(launcher)()
	}
	logins, err := s.accountLogins(ctx, account, profile)
	if err != nil || len(logins) == 0 {
		return nil, err
	}
	ownerHome, err := s.cfg.Homes.Path(account)
	if err != nil {
		return nil, fmt.Errorf("scheduler: resolve account home: %w", err)
	}
	mounts := make([]runtime.Mount, 0, len(logins))
	for _, login := range logins {
		if prepareErr := s.cfg.Homes.PrepareLoginMountpoint(launcher, login.rel, login.dir); prepareErr != nil {
			return nil, fmt.Errorf("scheduler: %w", prepareErr)
		}
		m := runtime.Mount{HostPath: ownerHome, Subpath: login.rel, ContainerPath: path.Join(home, login.rel)}
		if !login.dir {
			m = s.pinned(m)
		}
		mounts = append(mounts, m)
	}
	return mounts, nil
}

// confineGitConfig points a confined sandbox's git at the home's own
// .gitconfig, which holds the member's identity and signing settings: an
// empty GIT_CONFIG_GLOBAL would leave git no global configuration at all.
func confineGitConfig(env map[string]string, home string, confined bool) {
	if confined {
		env["GIT_CONFIG_GLOBAL"] = path.Join(home, ".gitconfig")
	}
}

// sandboxConfined is the confinement decided for run's sandbox now
// starting; a run the scheduler does not supervise is unconfined.
func (s *Scheduler) sandboxConfined(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && entry.confined.Confined
}

// pinned marks a login file mounted over its own path as MountPinned when
// sessions, and with them every container that mounts it, run in VMs.
func (s *Scheduler) pinned(m runtime.Mount) runtime.Mount {
	if s.sessionVMs() {
		m.Kind = runtime.MountPinned
	}
	return m
}

// accountConfigMounts writes a copy of the launcher's account config,
// without the account the launcher is signed in to and with the profile's
// BorrowedState, in dir: a run's own directory under the server's state
// directory, which no container mounts, or a new login's directory, whose
// sign-in fills the copy. The copy is made from the Legacy file when the launcher
// has one, as their own CLI reads that, and an empty read-only file masks
// the Legacy file so the CLI reads the copy. With maskLegacy the mask goes
// over an empty mountpoint where the launcher has no Legacy file, so one
// another session writes later is masked too; Claude Code ignores an empty
// Legacy file. The copy is mounted where the
// profile's Env points the CLI: mounted over the launcher's file instead, it
// would be detached by the launcher's other containers replacing that file
// by rename. With fresh the copy holds BorrowedState and nothing of the
// launcher's. Each plan writes the copy afresh, so a run moved to another
// account starts with none of the previous account cached.
func (s *Scheduler) accountConfigMounts(dir string, launcher domain.MemberID, profile harness.Profile, home string, maskLegacy, fresh bool) ([]runtime.Mount, error) {
	ac := profile.AccountConfig
	set := profile.BorrowedState[ac.File]
	var data []byte
	var legacy bool
	var err error
	if fresh {
		if set == nil {
			set = map[string]any{}
		}
		if data, err = json.Marshal(set); err != nil {
			return nil, fmt.Errorf("scheduler: %w", err)
		}
	} else if data, legacy, err = s.cfg.Homes.StateWithout(launcher, ac.Legacy, ac.Keys, set); err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	} else if !legacy {
		if data, _, err = s.cfg.Homes.StateWithout(launcher, ac.File, ac.Keys, set); err != nil {
			return nil, fmt.Errorf("scheduler: %w", err)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("scheduler: create the session's account config directory: %w", err)
	}
	name := path.Base(ac.File)
	if err := writeFileIn(dir, name, data); err != nil {
		return nil, fmt.Errorf("scheduler: write the session's ~/%s: %w", path.Join(ac.Dir, name), err)
	}
	target := path.Join(ac.Dir, name)
	if err := s.cfg.Homes.PrepareLoginMountpoint(launcher, target, false); err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}
	mounts := []runtime.Mount{{HostPath: filepath.Join(dir, name), ContainerPath: path.Join(home, target)}}
	if !legacy && maskLegacy {
		if err := s.cfg.Homes.PrepareLoginMountpoint(launcher, ac.Legacy, false); err != nil {
			return nil, fmt.Errorf("scheduler: %w", err)
		}
	}
	if legacy || maskLegacy {
		mask := filepath.Join(dir, "legacy-mask")
		// An earlier plan of this run left it read-only.
		if err := os.Remove(mask); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("scheduler: mask the session's ~/%s: %w", ac.Legacy, err)
		}
		if err := writeFileIn(dir, path.Base(mask), nil); err != nil {
			return nil, fmt.Errorf("scheduler: mask the session's ~/%s: %w", ac.Legacy, err)
		}
		if err := os.Chmod(mask, 0o444); err != nil {
			return nil, fmt.Errorf("scheduler: mask the session's ~/%s: %w", ac.Legacy, err)
		}
		mounts = append(mounts, runtime.Mount{HostPath: mask, ContainerPath: path.Join(home, ac.Legacy), ReadOnly: true})
	}
	return mounts, nil
}

// writeFileIn replaces the content of the regular file name in dir, mode
// 0600 when created, and opens nothing else for writing: no link, FIFO or
// device node, and nothing outside dir.
func writeFileIn(dir, name string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	switch {
	case err != nil:
	case !info.Mode().IsRegular():
		err = fmt.Errorf("%s is not a regular file", name)
	default:
		if err = f.Truncate(0); err == nil {
			_, err = f.Write(data)
		}
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// accountBin and accountLib are where a launch that borrows the account
// owner's installation mounts the owner's ~/.local/bin and ~/.local/lib in
// the launcher's home: beside each other, so a launcher linked by relative
// path into ../lib resolves, and apart from the launcher's own ~/.local.
const (
	accountBin = ".aether/account/bin"
	accountLib = ".aether/account/lib"
)

// installMounts borrows account's installation read-only, only when
// launcher's home has none of its own.
func (s *Scheduler) installMounts(launcher, account domain.MemberID, profile harness.Profile, home string) ([]runtime.Mount, error) {
	if len(profile.TUIArgs) == 0 {
		return nil, nil
	}
	installation, err := s.cfg.Homes.Installation(launcher, account, profile.TUIArgs[0], profile.InstallPaths)
	if err != nil {
		return nil, fmt.Errorf("scheduler: find %s: %w", profile.TUIArgs[0], err)
	}
	if installation != account {
		return nil, nil
	}
	ownerHome, err := s.cfg.Homes.Path(account)
	if err != nil {
		return nil, fmt.Errorf("scheduler: resolve account home: %w", err)
	}
	targets := map[string]string{".local/bin": accountBin, ".local/lib": accountLib}
	var mounts []runtime.Mount
	for _, rel := range profile.BorrowRoots() {
		dir, pathErr := s.cfg.Homes.LoginPathIsDir(account, rel)
		if errors.Is(pathErr, fs.ErrNotExist) {
			continue
		}
		if pathErr != nil {
			return nil, fmt.Errorf("scheduler: borrow the account's %s installation: %w", profile.Name, pathErr)
		}
		if !dir {
			return nil, fmt.Errorf("scheduler: borrow the account's %s installation: ~/%s in %q is not a directory", profile.Name, rel, account)
		}
		target, ok := targets[rel]
		if !ok {
			target = rel
		}
		if prepareErr := s.cfg.Homes.PrepareLoginMountpoint(launcher, target, true); prepareErr != nil {
			return nil, fmt.Errorf("scheduler: %w", prepareErr)
		}
		mounts = append(mounts, runtime.Mount{
			HostPath:      ownerHome,
			Subpath:       rel,
			ContainerPath: path.Join(home, target),
			ReadOnly:      true,
		})
	}
	return mounts, nil
}

// accountLogin is one of a profile's login paths that holds a login in an
// account owner's home: a directory or a non-empty file.
type accountLogin struct {
	rel string
	dir bool
}

var errNotLoggedIn = errors.New("not logged in")

type unshareableLoginError struct{ error }

// ownLoginFiles mounts the agent's login files from the member's own home
// over an isolated run's throwaway copy: agents replace their refresh token
// on every refresh, so a refresh kept in the copy would revoke the real
// login. A login that is a whole directory stays in the copy, since writing
// it through would let the run change what later runs load.
func ownLoginFiles(homes *memberhome.Manager, member domain.MemberID, profile harness.Profile, homePath, home string) ([]runtime.Mount, error) {
	paths, err := profile.LoginPaths()
	if err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}
	var mounts []runtime.Mount
	for _, rel := range paths {
		dir, pathErr := homes.LoginPathIsDir(member, rel)
		if errors.Is(pathErr, fs.ErrNotExist) || (pathErr == nil && dir) {
			continue
		}
		if pathErr != nil {
			return nil, fmt.Errorf("scheduler: %w", pathErr)
		}
		mounts = append(mounts, runtime.Mount{HostPath: homePath, Subpath: rel, ContainerPath: path.Join(home, rel)})
	}
	return mounts, nil
}

// accountLogins returns only logins that a session in another home can use.
func (s *Scheduler) accountLogins(ctx context.Context, account domain.MemberID, profile harness.Profile) ([]accountLogin, error) {
	paths, err := profile.LoginPaths()
	if err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}
	var logins []accountLogin
	for _, rel := range paths {
		dir, pathErr := s.cfg.Homes.LoginPathIsDir(account, rel)
		if errors.Is(pathErr, fs.ErrNotExist) {
			continue
		}
		if pathErr != nil {
			return nil, unshareableLoginError{fmt.Errorf("scheduler: %w", pathErr)}
		}
		if profile.Name == "claude" && profile.AccountConfig != nil {
			found, loginErr := s.cfg.Homes.ClaudeSubscriptionFound(account)
			if loginErr != nil {
				return nil, unshareableLoginError{fmt.Errorf("scheduler: check shared Claude Code login: %w", loginErr)}
			}
			if !found {
				continue
			}
		}
		logins = append(logins, accountLogin{rel: rel, dir: dir})
	}
	if len(logins) > 0 || len(paths) == 0 {
		return logins, nil
	}
	owner, err := s.cfg.Store.GetMember(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("scheduler: get account owner: %w", err)
	}
	shown := make([]string, len(paths))
	for i, rel := range paths {
		shown[i] = "~/" + rel
	}
	if own, ownErr := s.cfg.Homes.OwnerLogin(account, profile.Name); ownErr == nil && own != nil {
		return nil, fmt.Errorf("scheduler: %s is %w to %s with a login Cloudfield shares: ~/%s holds an Anthropic Console sign-in, which stays in %s's own sessions; sharing needs a subscription login at %s",
			owner.DisplayName, errNotLoggedIn, profile.Name, own.File, owner.DisplayName, strings.Join(shown, ", "))
	}
	return nil, fmt.Errorf("scheduler: %s is %w to %s: no login at %s in their home; %s logs in to %s in their own environment terminal",
		owner.DisplayName, errNotLoggedIn, profile.Name, strings.Join(shown, ", "), owner.DisplayName, profile.Name)
}

// SharedLaunch is whether a launch on another member's shared account would
// start, and if not, why.
type SharedLaunch int

const (
	SharedLaunchable SharedLaunch = iota
	// SharedLoginMissing: the account owner has no login for the harness at
	// any declared path.
	SharedLoginMissing
	// SharedLoginUnavailable: the owner's login exists but cannot be shared.
	SharedLoginUnavailable
	// SharedOwnDefinitionOnly: the harness resolves to member's own
	// definition, which runs only on member's own account.
	SharedOwnDefinitionOnly
)

// CheckSharedLaunch reports whether member's launch of harnessName on
// account would be refused over the harness or the owner's login, resolving
// the harness exactly as a launch does. For SharedLoginUnavailable, refusal
// is the error that launch returns. It changes no file in either home;
// reading the owner's home creates it, empty, if it does not exist yet. On
// member's own account a launch is always SharedLaunchable here.
func (s *Scheduler) CheckSharedLaunch(ctx context.Context, member, account domain.MemberID, harnessName string) (state SharedLaunch, refusal string, err error) {
	if account == member || s.cfg.Homes == nil {
		return SharedLaunchable, "", nil
	}
	profile, _, err := s.launchProfile(ctx, member, account, harnessName)
	if errors.Is(err, errMemberDefinitionOnly) {
		return SharedOwnDefinitionOnly, "", nil
	}
	if err != nil {
		return SharedLaunchable, "", err
	}
	_, err = s.accountLogins(ctx, account, profile)
	var unshareable unshareableLoginError
	switch {
	case err == nil:
		return SharedLaunchable, "", nil
	case errors.Is(err, errNotLoggedIn):
		return SharedLoginMissing, "", nil
	case errors.As(err, &unshareable):
		return SharedLoginUnavailable, err.Error(), nil
	}
	return SharedLaunchable, "", err
}

// DefaultMode implements sshd.RunController.
func (s *Scheduler) DefaultMode(ctx context.Context, member, account domain.MemberID, harnessName string) (domain.LaunchMode, error) {
	profile, argvs, err := s.launchProfile(ctx, member, account, harnessName)
	if err != nil {
		return "", err
	}
	installed := len(argvs[domain.LaunchACP]) > 0
	if s.cfg.Homes != nil {
		if installed, err = s.adapterInstalled(member, account, profile, argvs); err != nil {
			return "", err
		}
	}
	if installed {
		return domain.LaunchACP, nil
	}
	return domain.LaunchTUI, nil
}

// FallbackLaunchable reports whether a launch in member's home of harnessName
// in mode on account can stand in for one on requested as a usage fallback:
// the owner's login is there to share, an enhanced launch finds its ACP
// server, and the agent runs from member's own installation, or from the
// image when the launch on requested would too. It never borrows another
// owner's installation, whose executables only a launcher who picked that
// account has agreed to run, though a launcher who picked requested runs
// its installation on requested's other logins too. It never moves a launch
// that relied on requested's installation to an account where the agent is
// missing, nor onto a login a live container holds under another uid:gid. An added login is judged by
// its own file, never its owner's default login. Once member, requested or
// the login's owner keeps an added login, a default login that cannot sign
// in is never a fallback: its usage reads as unknown, which is no sign of a
// login. It reads member homes,
// login directories and the scheduler's own state only, never the runtime or
// the vendor.
func (s *Scheduler) FallbackLaunchable(ctx context.Context, member, requested domain.MemberID, login domain.Account, harnessName string, mode domain.LaunchMode, permission domain.Permission) (bool, error) {
	account := login.Member
	// A default login whose files cannot be read stays a fallback, as
	// before logins existed; only a launch that names none passes it over.
	if refusal, err := s.loginRefusal(ctx, member, login, harnessName, permission == domain.PermissionIsolated); (err != nil && !errors.Is(err, errLoginUnread)) || refusal != "" || s.cfg.Homes == nil {
		return err == nil && refusal == "", err
	}
	profile, argvs, err := s.launchProfile(ctx, member, account, harnessName)
	if err != nil {
		return false, err
	}
	if !login.Login.Added() {
		added, err := s.keepsAddedLogin(ctx, harnessName, member, requested)
		if err != nil {
			return false, err
		}
		if added {
			if problem, _ := s.defaultSignInProblem(account, harnessName, profile); problem != "" {
				return false, nil
			}
		}
	}
	if mode == domain.LaunchACP {
		installed, adapterErr := s.adapterInstalled(member, account, profile, argvs)
		if adapterErr != nil || !installed {
			return false, adapterErr
		}
	}
	if len(profile.TUIArgs) > 0 {
		installation, installErr := s.cfg.Homes.Installation(member, account, profile.TUIArgs[0], profile.InstallPaths)
		if installErr != nil || (installation != "" && installation != member && installation != requested) {
			return false, installErr
		}
		if installation == "" {
			asked, askedErr := s.cfg.Homes.Installation(member, requested, profile.TUIArgs[0], profile.InstallPaths)
			if askedErr != nil || asked != "" {
				return false, askedErr
			}
		}
	}
	// A live container that holds the login under another uid:gid would
	// refuse the launch once its run exists. The launch's user is known
	// without asking the runtime only from member's live containers, which
	// share one mapping; with none, the launch itself finds any conflict.
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncRunUserReservationsLocked()
	for reservation := range s.credentialUsers {
		if reservation.home == member && reservation.user != "" && reservation.user != unknownRecoveryRunUser {
			return s.reservationConflictLocked(member, account, reservation.user, "") == nil, nil
		}
	}
	return true, nil
}

// pinnedLogins mounts each harness's PinnedLogins in member's own home over
// itself, except where the plan mounts another member's login there. A
// rename over a pinned login fails, so the CLI rewrites it in place: no
// container replaces the file a run on a shared account mounts over (the
// kernel would detach that mount), nor the login member shares. A login path
// that is a directory or cannot be shared is left unpinned rather than
// refused: it cannot be shared either, and refusing would keep the member
// from the terminal that fixes it. Outside an isolated run, whose renames
// stay in its overlay, the paths each AccountConfig copy and Legacy mask are
// mounted at are pinned the same way.
func (s *Scheduler) pinnedLogins(ctx context.Context, member domain.MemberID, homePath, home string, planned []runtime.Mount, isolated bool) ([]runtime.Mount, error) {
	// An engine that cannot mount a subpath cannot mount a shared login
	// either, so there is nothing to keep mounted.
	if checker, ok := s.cfg.Runtime.(subpathAPIChecker); ok {
		err := checker.CheckSubpathAPI(ctx)
		if errors.Is(err, runtime.ErrSubpathAPI) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("scheduler: %w", err)
		}
	}
	var pins []runtime.Mount
	for _, profile := range harness.Profiles() {
		rels := profile.PinnedLogins
		var legacy string
		if ac := profile.AccountConfig; ac != nil && !isolated {
			legacy = ac.Legacy
			rels = append(slices.Clip(rels), path.Join(ac.Dir, path.Base(ac.File)), legacy)
		}
		for _, rel := range rels {
			target := path.Join(home, rel)
			if slices.ContainsFunc(planned, func(m runtime.Mount) bool { return m.ContainerPath == target }) {
				continue
			}
			dir, pathErr := s.cfg.Homes.LoginPathIsDir(member, rel)
			// A Legacy file Aether created would be read in place of the
			// CLI's config, so only one already there is pinned.
			if errors.Is(pathErr, fs.ErrNotExist) && rel != legacy {
				pathErr = s.cfg.Homes.PrepareLoginMountpoint(member, rel, false)
			}
			if pathErr != nil || dir {
				continue
			}
			pins = append(pins, s.pinned(runtime.Mount{HostPath: homePath, Subpath: rel, ContainerPath: target}))
		}
	}
	return pins, nil
}

func worktreePath(run *domain.Run) string {
	if run == nil {
		return ""
	}
	return run.Worktree
}
