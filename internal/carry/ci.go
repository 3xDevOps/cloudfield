package carry

import (
	"context"
	"errors"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"gopkg.in/yaml.v3"
)

// unknownWorkflowDefault is the mode of a repository whose default GitHub
// does not tell this server, with nothing stated and a clean scan; its
// reason is reason.CIUnknown either way. ModeFallback is the stricter rule.
const unknownWorkflowDefault = ModeConfined

const (
	workflowDir     = ".github/workflows"
	workflowMaxSize = 1 << 20
	ciReadAge       = 24 * time.Hour
)

// CIStore keeps what is known of a repository's GitHub Actions, and reads
// a run's repositories.
type CIStore interface {
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
	CarryRepoCI(ctx context.Context, repository string) (*store.CarryRepoCI, error)
	RecordCarryRepoScan(ctx context.Context, repository, baseCommit string, explicitWrite, unparsed bool) error
	RecordCarryRepoRead(ctx context.Context, repository, workflowDefault string, by domain.MemberID, at time.Time, readErr string) error
	StateCarryRepoCI(ctx context.Context, repository, stated string, by domain.MemberID, at time.Time) error
}

// WorkflowTree reads a workspace repository's files at a commit; it is
// *gitengine.Engine.
type WorkflowTree interface {
	TreeAt(ctx context.Context, ws domain.WorkspaceID, commit, dir string) ([]gitengine.TreeEntry, error)
	ReadAt(ctx context.Context, ws domain.WorkspaceID, commit, name string, maxBytes int) (gitengine.FileRead, error)
}

// WorkflowReader reads a repository's default workflow permission with a
// member's GitHub login; it is *github.Service.
type WorkflowReader interface {
	WorkflowPermission(ctx context.Context, member domain.MemberID, fullName string) (string, error)
}

// CI answers whether GitHub Actions in a repository can write, which keeps
// its carried sessions in fallback mode.
type CI struct {
	store  CIStore
	tree   WorkflowTree
	reader WorkflowReader
	now    func() time.Time

	mu      sync.Mutex
	reading map[string]bool
	reads   sync.WaitGroup
}

func NewCI(st CIStore, tree WorkflowTree, reader WorkflowReader) *CI {
	return &CI{store: st, tree: tree, reader: reader, now: time.Now, reading: map[string]bool{}}
}

// Check runs CheckMode for a start at baseCommit, the commit of the base
// branch the start uses.
func (c *CI) Check(ctx context.Context, repository string, ws domain.WorkspaceID, _, baseCommit string, member domain.MemberID) error {
	_, _, err := c.CheckMode(ctx, repository, ws, baseCommit, member)
	return err
}

// CheckMode runs at a confined start: it scans ws's workflow files at
// commit, records the scan, and returns the mode that scan gives with the
// stored read and statement. When GitHub's default was never read or was
// read over a day ago, it reads it with member's login in the background.
// An empty repository is one with no GitHub origin, which has nothing to
// check.
func (c *CI) CheckMode(ctx context.Context, repository string, ws domain.WorkspaceID, commit string, member domain.MemberID) (Mode, reason.Reason, error) {
	if repository == "" {
		return ModeConfined, "", nil
	}
	explicitWrite, unparsed, err := c.scan(ctx, ws, commit)
	if err != nil {
		return ModeOff, "", err
	}
	if err = c.store.RecordCarryRepoScan(ctx, repository, commit, explicitWrite, unparsed); err != nil {
		return ModeOff, "", err
	}
	ci, err := c.store.CarryRepoCI(ctx, repository)
	if err != nil {
		return ModeOff, "", err
	}
	if ci.ReadAt.IsZero() || c.now().Sub(ci.ReadAt) > ciReadAge {
		c.readInBackground(repository, member)
	}
	mode, why := ciMode(ci.Default, ci.Stated, explicitWrite, unparsed)
	return mode, why, nil
}

// CIMode is the mode and reason the default GitHub reported for repository
// and a workspace admin's statement give its carried sessions. The workflow
// files count only at a start, through CheckMode at that start's commit.
func (c *CI) CIMode(ctx context.Context, repository string) (Mode, reason.Reason, error) {
	if repository == "" {
		return ModeConfined, "", nil
	}
	ci, err := c.store.CarryRepoCI(ctx, repository)
	if errors.Is(err, store.ErrNotFound) {
		ci, err = &store.CarryRepoCI{Default: "unknown"}, nil
	}
	if err != nil {
		return ModeOff, "", err
	}
	mode, why := ciMode(ci.Default, ci.Stated, false, false)
	return mode, why, nil
}

// Fallback reports whether a GitHub repository of run, its own or an
// extra's, keeps it in fallback mode, and why.
func (c *CI) Fallback(ctx context.Context, run domain.RunID) (reason.Reason, bool, error) {
	r, err := c.store.GetRun(ctx, run)
	if err != nil {
		return "", false, err
	}
	workspaces := []domain.WorkspaceID{r.WorkspaceID}
	for _, extra := range r.Extras {
		workspaces = append(workspaces, extra.WorkspaceID)
	}
	for _, ws := range workspaces {
		workspace, err := c.store.GetWorkspace(ctx, ws)
		if err != nil {
			return "", false, err
		}
		mode, why, err := c.CIMode(ctx, strings.ToLower(protocol.GitHubRemoteRepository(workspace.Origin)))
		if err != nil {
			return "", false, err
		}
		if mode == ModeFallback {
			return why, true, nil
		}
	}
	return "", false, nil
}

// State records a workspace admin's statement of repository's default.
func (c *CI) State(ctx context.Context, repository, stated string, by domain.MemberID) error {
	return c.store.StateCarryRepoCI(ctx, repository, stated, by, c.now())
}

func ciMode(read, stated string, explicitWrite, unparsed bool) (Mode, reason.Reason) {
	switch {
	case unparsed:
		return ModeFallback, reason.CIUnparsed
	case explicitWrite, read == "write", read != "read" && stated == "write":
		return ModeFallback, reason.CIWrite
	case read == "read", stated == "read":
		return ModeConfined, ""
	}
	return unknownWorkflowDefault, reason.CIUnknown
}

func (c *CI) readInBackground(repository string, member domain.MemberID) {
	c.mu.Lock()
	if c.reading[repository] {
		c.mu.Unlock()
		return
	}
	c.reading[repository] = true
	c.mu.Unlock()
	c.reads.Add(1)
	go func() {
		defer c.reads.Done()
		defer func() {
			c.mu.Lock()
			delete(c.reading, repository)
			c.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		workflowDefault, err := c.reader.WorkflowPermission(ctx, member, repository)
		readErr := ""
		switch {
		case err != nil:
			workflowDefault, readErr = "unknown", err.Error()
		case workflowDefault != "read" && workflowDefault != "write":
			workflowDefault, readErr = "unknown", "github.com did not tell this login the default workflow permission"
		}
		if err := c.store.RecordCarryRepoRead(ctx, repository, workflowDefault, member, c.now(), readErr); err != nil {
			slog.Warn("carry: record the workflow permission read", "repository", repository, "error", err)
		}
	}()
}

// scan reports whether a workflow file at commit asks for a write
// permission and runs on push, pull_request or pull_request_target, and
// whether any workflow file could not be read.
func (c *CI) scan(ctx context.Context, ws domain.WorkspaceID, commit string) (explicitWrite, unparsed bool, err error) {
	entries, err := c.tree.TreeAt(ctx, ws, commit, workflowDir)
	if err != nil {
		return false, false, err
	}
	for _, entry := range entries {
		if ext := path.Ext(entry.Name); ext != ".yml" && ext != ".yaml" {
			continue
		}
		if entry.Kind != "file" {
			unparsed = true
			continue
		}
		file, err := c.tree.ReadAt(ctx, ws, commit, workflowDir+"/"+entry.Name, workflowMaxSize)
		if err != nil {
			return false, false, err
		}
		write, ok := workflowWrites(file.Content)
		if !ok || file.Truncated || file.Binary {
			unparsed = true
		}
		explicitWrite = explicitWrite || write
	}
	return explicitWrite, unparsed, nil
}

// workflowWrites reports whether a workflow runs on push, pull_request or
// pull_request_target and asks, for itself or a job, for write-all or a
// scope's write; ok is false when it does not parse.
func workflowWrites(data []byte) (write, ok bool) {
	var workflow struct {
		On          yaml.Node `yaml:"on"`
		Permissions yaml.Node `yaml:"permissions"`
		Jobs        map[string]struct {
			Permissions yaml.Node `yaml:"permissions"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		return false, false
	}
	var triggers []string
	switch workflow.On.Kind {
	case yaml.ScalarNode:
		triggers = []string{workflow.On.Value}
	case yaml.SequenceNode:
		for _, item := range workflow.On.Content {
			triggers = append(triggers, item.Value)
		}
	case yaml.MappingNode:
		for i := 0; i < len(workflow.On.Content); i += 2 {
			triggers = append(triggers, workflow.On.Content[i].Value)
		}
	case 0:
	default:
		return false, false
	}
	runs := false
	for _, trigger := range triggers {
		switch strings.TrimSpace(trigger) {
		case "push", "pull_request", "pull_request_target":
			runs = true
		}
	}
	asks := writes(workflow.Permissions)
	for _, job := range workflow.Jobs {
		asks = asks || writes(job.Permissions)
	}
	return runs && asks, true
}

func writes(permissions yaml.Node) bool {
	switch permissions.Kind {
	case yaml.ScalarNode:
		return permissions.Value == "write-all"
	case yaml.MappingNode:
		for i := 1; i < len(permissions.Content); i += 2 {
			if permissions.Content[i].Value == "write" {
				return true
			}
		}
	}
	return false
}
