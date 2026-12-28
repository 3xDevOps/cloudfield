package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/linear"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// coAuthorInstruction tells the agent to credit the people steering it,
// reading the list under dir, the container path of the session directory.
// The list changes while the agent works, so re-reading it is part of the
// instruction.
func coAuthorInstruction(dir string) string {
	return "Before each commit, read " + path.Join(dir, coord.CoAuthorsName) +
		". It holds one Co-authored-by trailer per person other than the session owner who has steered this session," +
		" and it changes while you work. End every commit message you write, and the description of any pull" +
		" request you open, with exactly those lines. If the file is missing or empty, add nothing." +
		" After those lines, end every pull request description with \"Opened from Cloudfield session <session id>\", using the run_id" +
		" cloudfield-internal status reports."
}

// runInstructions are the rules a run's agent follows: its role card, with
// the report rules only while lifecycle reporting is enabled, and the
// co-author rule. A run without a run transport has no mounted directory to
// read the files from and gets none.
func (s *Scheduler) runInstructions(g coordhooks.Guide) string {
	c := s.coordinationSeam()
	if c == nil || c.svc == nil {
		return ""
	}
	if !c.enabled {
		g.Role = ""
	}
	return coordhooks.RoleCard(g) + "\n\n" + coordhooks.Named(coAuthorInstruction(cmp.Or(g.Dir, coordtransport.MountDir)), g.CLI)
}

// briefedInstructions are the run instructions followed by the team memory
// brief of the run's workspace and owner or, where packed, the reading
// of the workspace's knowledge switch taken for this launch or open, by
// pack, the context pack it gives. Only a launch that carries
// instructions carries the brief or the pack.
func (s *Scheduler) briefedInstructions(ctx context.Context, g coordhooks.Guide, run *domain.Run, packed bool, pack *contextPack) (string, error) {
	listed := make([]string, len(run.Extras))
	for i, repo := range run.Extras {
		listed[i] = repo.Name + " at " + repo.Path
	}
	g.Repos = strings.Join(listed, ", ")
	text := s.runInstructions(g)
	if text == "" || s.cfg.Memory == nil {
		return text, nil
	}
	if packed {
		return withPack(text, pack), nil
	}
	brief, err := s.cfg.Memory.LaunchBrief(ctx, run.WorkspaceID, run.MemberID, domain.RunID(g.RunID))
	if err != nil {
		return "", fmt.Errorf("build the team memory brief: %w", err)
	}
	if brief == "" {
		return text, nil
	}
	return text + "\n\n" + brief, nil
}

// runGuide is what a run's role card depends on: background marks a
// headless run, wake a launch that Cloudfield resumes when mail arrives while it
// is idle, cli the command name its container has and dir its path of the
// session directory.
func (s *Scheduler) runGuide(ctx context.Context, run domain.RunID, background, wake bool, cli, dir string) coordhooks.Guide {
	g := coordhooks.Guide{RunID: string(run), Background: background, Wake: wake && !background, CLI: cli, Dir: dir}
	_, budgets := s.cfg.Runtime.(runtime.DiskBudgetRuntime)
	g.DiskLimit = budgets && s.diskLimit() > 0
	var r *domain.Run
	if run != "" {
		r, _ = s.cfg.Store.GetRun(ctx, run)
	}
	if background {
		g.Role = coordhooks.RoleBackground
	} else {
		g.Role = coordhooks.RoleInteractive
	}
	if r != nil {
		// coord refuses ask --owner from a protected run, as mail does not wake it.
		if ws, err := s.cfg.Store.GetWorkspace(ctx, r.WorkspaceID); err == nil {
			g.Questions = ws.Questions && !r.Protected
		}
		g.Parent = string(r.ParentRunID)
		g.BranchFixed, g.ReviewBase = r.BranchSource != "" || r.WorkingBranch != "", r.BaseBranch
		if r.StartPR != nil {
			g.PullRequest = r.StartPR.Number
		}
		g.LinearIssue, g.LinearIssueURL, _ = linear.ParseIssueURL(r.LinearIssueURL)
	}
	return g
}

// launchInstructions are the instructions a non-ACP launch of run carries in
// its system prompt, or none for a profile that has no place for them,
// with the brief or, where packed, pack. A member's own
// developer_instructions, which the launch's setting would replace, come
// first.
func (s *Scheduler) launchInstructions(ctx context.Context, run *domain.Run, profile harness.Profile, native harness.NativeLaunch, cli, dir string, packed bool, pack *contextPack) (string, error) {
	if !profile.CarriesInstructions() {
		return "", nil
	}
	text, err := s.briefedInstructions(ctx, s.runGuide(ctx, run.ID, run.Mode == domain.LaunchHeadless, native.IdleWake, cli, dir), run, packed, pack)
	if err != nil {
		return "", err
	}
	if text == "" || profile.InstructionsConfig == "" || s.cfg.Homes == nil {
		return text, nil
	}
	if s.sandboxConfined(run.ID) {
		return s.carriedLaunchInstructions(ctx, run, profile, dir, text)
	}
	var config memberhome.ConfigRead
	if run.Harness == "codex" && run.AccountLogin.Added() {
		if s.cfg.Logins == nil {
			return "", ErrNoAddedLogins
		}
		config.Content, err = s.cfg.Logins.CodexConfig(run.Account())
	} else {
		config, err = s.cfg.Homes.HomeRead(ctx, run.HomeMember(), profile.InstructionsConfig)
	}
	// Cloudfield refuses to follow a linked config; Codex still reads it, and
	// the launch's setting replaces its value.
	if errors.Is(err, memberhome.ErrConfigNotFound) || errors.Is(err, memberhome.ErrConfigDenied) {
		return text, nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", profile.InstructionsConfig, err)
	}
	kept, err := harness.ConfiguredInstructions(config.Content)
	if err != nil {
		return "", fmt.Errorf("read developer_instructions from %s: %w", profile.InstructionsConfig, err)
	}
	if kept == "" {
		return text, nil
	}
	return kept + "\n\n" + text, nil
}

// carriedLaunchInstructions are launchInstructions for a carried run: the
// developer_instructions its start kept (carriedDeveloperInstructions),
// left out when a Standard launch's argument could not hold them, with a
// note once per start.
func (s *Scheduler) carriedLaunchInstructions(ctx context.Context, run *domain.Run, profile harness.Profile, dir, text string) (string, error) {
	kept, err := s.carriedDeveloperInstructions(run.ID)
	if err != nil || kept == "" {
		return text, err
	}
	joined := kept + "\n\n" + text
	if !run.ACP && slices.ContainsFunc(profile.InstructionLaunchArgs(dir, joined), func(arg string) bool { return len(arg) >= maxArgBytes }) {
		first, noteErr := s.firstCarriedNote(run.ID, carriedArgumentNote)
		if noteErr != nil {
			return "", noteErr
		}
		if first {
			s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote,
				instructionsNote([]string{"developer_instructions in ~/" + profile.InstructionsConfig + " (over the 128 KiB limit of a command-line argument)"}))
		}
		return text, nil
	}
	return joined, nil
}

// withInstructions appends the run instructions to a task prompt, for a
// launch that carries them in no system prompt. A taskless launch remains
// taskless.
func withInstructions(task, instructions string) string {
	if task == "" || instructions == "" {
		return task
	}
	return task + "\n\n" + instructions
}

// coAuthorTrailers renders one Co-authored-by line per member in members
// who is not already credited by the commit itself. A member who set no
// git identity is credited by the fallback domain.GitIdentity gives them.
//
// credited holds the addresses the commit already carries - the address it
// is authored as. That is the whole rule: everyone involved, less whoever
// the commit is already signed by. An owner filter on top of it would be
// wrong for the container's own commits, which keep authoring as whoever
// launched the run however often it changes hands.
func coAuthorTrailers(members []*domain.Member, credited ...string) []string {
	trailers := make([]string, 0, len(members))
	seen := make(map[string]bool, len(members)+len(credited))
	for _, address := range credited {
		if address != "" {
			seen[strings.ToLower(address)] = true
		}
	}
	for _, m := range members {
		id := m.GitIdentity()
		// Two members can stand behind one address - a shared account, or
		// the same person joined from two machines. Git and GitHub credit
		// the address, so a second identical trailer says nothing.
		key := strings.ToLower(id.Email)
		if seen[key] {
			continue
		}
		seen[key] = true
		trailers = append(trailers, id.Trailer())
	}
	return trailers
}

// runCoAuthors is that list for one run, read from the store, less the
// addresses the commit it will ride on already carries.
func (s *Scheduler) runCoAuthors(ctx context.Context, run *domain.Run, credited ...string) ([]string, error) {
	steerers, err := s.cfg.Store.ListRunSteerers(ctx, run.ID)
	if err != nil {
		return nil, fmt.Errorf("scheduler: list session steerers: %w", err)
	}
	return coAuthorTrailers(steerers, credited...), nil
}

// containerCoAuthors is the list the run's own agent is told to append:
// everyone the run involves - its owner and everyone who has steered it -
// less the address the container already authors as.
//
// The owner belongs on it because the container's author is frozen when it
// is created. After a handoff the agent still commits as whoever launched
// the run, so the member now directing it is credited on none of those
// commits unless a trailer says so. Before a handoff the owner is that
// frozen address and drops right back out.
func (s *Scheduler) containerCoAuthors(ctx context.Context, run *domain.Run, author string) ([]string, error) {
	steerers, err := s.cfg.Store.ListRunSteerers(ctx, run.ID)
	if err != nil {
		return nil, fmt.Errorf("scheduler: list session steerers: %w", err)
	}
	members := steerers
	if owner, oerr := s.cfg.Store.GetMember(ctx, run.MemberID); oerr != nil {
		slog.Warn("scheduler: resolve run owner for co-authors", "run", run.ID, "error", oerr)
	} else {
		members = append([]*domain.Member{owner}, steerers...)
	}
	return coAuthorTrailers(members, author), nil
}

// commitAll commits the run's outstanding work: authored as the run's
// owner, committed as Cloudfield, and crediting every member who steered it.
// A run or member the store cannot answer for still gets its work
// committed - losing the commit would be worse than losing the byline.
func (s *Scheduler) commitAll(ctx context.Context, run domain.RunID, message string) (string, error) {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		slog.Warn("scheduler: resolve run for commit author", "run", run, "error", err)
		return s.cfg.Git.CommitAll(ctx, run, message, domain.GitIdentity{}, nil)
	}
	message, author, signingKey := s.commitIdentity(ctx, r, message)
	return s.cfg.Git.CommitAll(ctx, run, message, author, signingKey)
}

// commitIdentity is message with r's co-author trailers, and the author
// and signing key of r's final commit.
func (s *Scheduler) commitIdentity(ctx context.Context, r *domain.Run, message string) (string, domain.GitIdentity, []byte) {
	var author domain.GitIdentity
	var signingKey []byte
	run := r.ID
	// The run's owner is both who the commit is authored as and whose
	// key signs it, so an owner the store cannot answer for, or a key
	// the server cannot read, costs the signature, not the commit.
	if owner, oerr := s.cfg.Store.GetMember(ctx, r.MemberID); oerr != nil {
		slog.Warn("scheduler: resolve commit author", "run", run, "error", oerr)
	} else {
		author = owner.GitIdentity()
		if s.cfg.Signing != nil {
			key, kerr := s.cfg.Signing.Key(r.MemberID)
			if kerr != nil {
				slog.Warn("scheduler: read commit signing key", "run", run, "error", kerr)
			} else {
				signingKey = key
			}
		}
	}
	trailers, terr := s.runCoAuthors(ctx, r, author.Email)
	if terr != nil {
		slog.Warn("scheduler: resolve commit co-authors", "run", run, "error", terr)
	}
	if len(trailers) > 0 {
		message += "\n\n" + strings.Join(trailers, "\n")
	}
	return message, author, signingKey
}

// RecordSteer notes that a member other than the run's owner steered it -
// injected a message, or typed into its terminal. The first time for a
// given member it stamps the workspace timeline and refreshes the list the
// container reads; later calls are no-ops.
func (s *Scheduler) RecordSteer(ctx context.Context, run domain.RunID, actor domain.MemberID) {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		slog.Warn("scheduler: resolve run for steer record", "run", run, "error", err)
		return
	}
	if s.addSteerer(ctx, r, actor) {
		s.refreshCoAuthors(ctx, r.ID)
	}
}

// RecordHandoffOperation applies the co-author phase of one durable handoff.
// Ownership is what separates the author from the co-authors, so a transfer
// swaps two lines at once: the member who just gave the run away joins the
// steerers, and the one who took it stops being credited as their own
// co-author. A member who already steered the run, such as one it is
// handed back to, gets no second timeline entry. The entry is published
// before the row is added, under an ID fixed by the operation, so a retry
// after either write publishes it once.
func (s *Scheduler) RecordHandoffOperation(ctx context.Context, run domain.RunID, from domain.MemberID, operationID string, at time.Time) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return fmt.Errorf("scheduler: resolve session after handoff: %w", err)
	}
	if operationID == "" {
		return fmt.Errorf("scheduler: handoff operation ID is required")
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	credit := from != "" && from != r.MemberID
	if credit {
		// A member removed since the handoff has no row to credit, and
		// would otherwise fail every retry of this phase.
		_, err := s.cfg.Store.GetMember(ctx, from)
		if errors.Is(err, store.ErrNotFound) {
			credit = false
		} else if err != nil {
			return fmt.Errorf("scheduler: resolve outgoing handoff owner: %w", err)
		}
	}
	if credit {
		steerers, err := s.cfg.Store.ListRunSteerers(ctx, run)
		if err != nil {
			return fmt.Errorf("scheduler: read session steerers after handoff: %w", err)
		}
		if !slices.ContainsFunc(steerers, func(m *domain.Member) bool { return m.ID == from }) {
			if _, err := s.cfg.Bus.Publish(ctx, events.Event{
				ID: "handoff:" + operationID + ":coauthor", Time: at,
				WorkspaceID: r.WorkspaceID, RunID: run, ActorID: from,
				Payload: events.TimelinePayload{Kind: events.TimelineCoAuthor},
			}); err != nil {
				return fmt.Errorf("scheduler: publish handoff co-author: %w", err)
			}
			if _, err := s.cfg.Store.AddRunSteerer(ctx, run, from); err != nil {
				return fmt.Errorf("scheduler: record outgoing handoff owner: %w", err)
			}
		}
	}
	if err := s.refreshCoAuthorsErr(ctx, run); err != nil {
		return err
	}
	return nil
}

// RefreshMemberCoAuthors rewrites the co-author list of every live run
// that credits member, after their git identity changed. It reaches the
// trailers only: a container's own GIT_AUTHOR_* is fixed when it is
// created, so the agent's author line keeps the identity the run started
// with (docs/teams.md).
//
// A run credits its current owner as well as its steerers, because the
// container goes on authoring as whoever launched it. The owner of a run
// they took over in a handoff is on its list without being one of its
// steerers, so matching on the steerers alone would leave their old
// address in the container.
func (s *Scheduler) RefreshMemberCoAuthors(ctx context.Context, member domain.MemberID) {
	if s.coordinationSeam() == nil {
		return
	}
	runs, err := s.cfg.Store.ListActiveRuns(ctx)
	if err != nil {
		slog.Warn("scheduler: list runs for co-author refresh", "member", member, "error", err)
		return
	}
	for _, r := range runs {
		if r.MemberID == member {
			s.refreshCoAuthors(ctx, r.ID)
			continue
		}
		steerers, lerr := s.cfg.Store.ListRunSteerers(ctx, r.ID)
		if lerr != nil {
			slog.Warn("scheduler: list run steerers", "run", r.ID, "error", lerr)
			continue
		}
		if slices.ContainsFunc(steerers, func(m *domain.Member) bool { return m.ID == member }) {
			s.refreshCoAuthors(ctx, r.ID)
		}
	}
}

// addSteerer records member as a steerer of run and stamps the timeline
// the first time. It reports whether this call was the one that added
// them. The owner is the author, so recording them would be noise.
func (s *Scheduler) addSteerer(ctx context.Context, run *domain.Run, member domain.MemberID) bool {
	if member == "" || member == run.MemberID {
		return false
	}
	added, err := s.cfg.Store.AddRunSteerer(ctx, run.ID, member)
	if err != nil {
		slog.Warn("scheduler: record run steerer", "run", run.ID, "member", member, "error", err)
		return false
	}
	if added {
		s.publishTimeline(ctx, run.WorkspaceID, run.ID, member, events.TimelineCoAuthor, "")
	}
	return added
}

// refreshCoAuthors rewrites the run container's co-author list from the
// store. Only a run holding a provisioned coordination directory has one to
// rewrite; for any other run the trailers still reach the branch through
// commitAll.
//
// The list is everyone the run involves less the address the container's
// own commits are authored as. That address is frozen when the container
// is created, so telling the agent to append a trailer for itself would
// credit the author twice, while the member who took the run over after a
// handoff is credited nowhere else on those commits.
func (s *Scheduler) refreshCoAuthors(ctx context.Context, run domain.RunID) {
	if err := s.refreshCoAuthorsErr(ctx, run); err != nil {
		slog.Warn("scheduler: refresh co-authors", "run", run, "error", err)
	}
}

func (s *Scheduler) refreshCoAuthorsErr(ctx context.Context, run domain.RunID) error {
	c := s.coordinationSeam()
	s.mu.Lock()
	entry := s.runs[run]
	var dir, author string
	if entry != nil {
		dir, author = entry.coordDir, entry.gitAuthorEmail
	}
	s.mu.Unlock()
	if c == nil || dir == "" {
		return nil
	}
	// The run is read under the lock, so a handoff committed after the read
	// refreshes after this write and the list ends on the current owner.
	entry.coAuthorMu.Lock()
	defer entry.coAuthorMu.Unlock()
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return fmt.Errorf("scheduler: resolve session for co-authors: %w", err)
	}
	trailers, err := s.containerCoAuthors(ctx, r, author)
	if err != nil {
		return fmt.Errorf("scheduler: resolve co-authors: %w", err)
	}
	if err := c.writeCoAuthors(run, trailers); err != nil {
		return fmt.Errorf("scheduler: write run co-authors: %w", err)
	}
	return nil
}

// taskLine reduces a task to its commit-message form: first line only,
// truncated to 72 characters.
func taskLine(task string) string {
	if i := strings.IndexAny(task, "\r\n"); i >= 0 {
		task = task[:i]
	}
	if r := []rune(task); len(r) > 72 {
		task = string(r[:72])
	}
	return task
}
