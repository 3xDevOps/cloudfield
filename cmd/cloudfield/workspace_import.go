package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/localops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

const workspaceImportUsage = "usage: cloudfield workspace import <path|url> [--name <name>]"

func workspaceImport(args []string) error {
	fs := newFlagSet("workspace import")
	name := fs.String("name", "", "workspace name (default: the clone's directory, or the repository's name)")
	source, err := parseLeadingArg(fs, args)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, named(workspaceImportUsage))
	}
	if source == "" {
		return errors.New(named(workspaceImportUsage))
	}
	if owner, repo, ok := githubRepository(source); ok {
		return importGitHub(owner, repo, *name)
	}
	if strings.Contains(source, "://") || strings.HasPrefix(source, "git@") {
		return fmt.Errorf(named("workspace import: %s is not a GitHub repository; from another Git host, run cloudfield workspace add <name> --base <branch>, "+
			"then cloudfield workspace mirror configure --workspace <name> --source <https or ssh URL> --auth public|deploy-key"), source)
	}
	info, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("workspace import: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("workspace import: %s is not a directory", source)
	}
	return importClone(source, *name)
}

func importClone(path, name string) error {
	root, branch, err := localops.CloneHead(path)
	if err != nil {
		return fmt.Errorf("workspace import: %w", err)
	}
	if name == "" {
		name = filepath.Base(root)
	}
	cfg, err := cli.Load()
	if err != nil {
		return err
	}
	remoteWorkspace, err := localops.RemoteWorkspace(cfg, root)
	if err != nil {
		return fmt.Errorf("workspace import: %w", err)
	}
	origin, err := localops.OriginURL(root)
	if err != nil {
		return fmt.Errorf("workspace import: %w", err)
	}
	return withControl(func(c *protocol.Client) error {
		var list protocol.WorkspaceListResult
		if err := c.Call(protocol.MethodWorkspaceList, struct{}{}, &list); err != nil {
			return err
		}
		matched := workspacesWithOrigin(list.Workspaces, origin)
		if ws, ok := workspaceByID(list.Workspaces, remoteWorkspace); ok {
			matched = []protocol.Workspace{ws}
		}
		switch len(matched) {
		case 0:
		case 1:
			ws := matched[0]
			fmt.Printf("already added as workspace %s %s\n", ws.ID, ws.Name)
			remote, err := linkClone(cfg, ws.ID, root)
			if err != nil {
				return err
			}
			if err = recordWorkspaceOrigin(c, list.Workspaces, ws.ID, root); err != nil {
				return err
			}
			var mirror protocol.WorkspaceMirrorResult
			if err = c.Call(protocol.MethodWorkspaceMirrorStatus, protocol.WorkspaceMirrorParams{WorkspaceID: ws.ID}, &mirror); err != nil {
				return err
			}
			if mirror.Enabled {
				printAdoptStep(os.Stdout, ws, mirror)
				return nil
			}
			tip, err := localops.WorkspaceTip(root, remote, ws.BaseBranch)
			if err != nil {
				return fmt.Errorf("workspace import: %w; %s", err, pushBaseStep(root, remote, ws))
			}
			if tip != "" {
				return nil
			}
			return pushBase(cfg, root, ws, remote)
		default:
			return fmt.Errorf("workspace import: workspaces %s all push to %s; link this clone to one of them: %s",
				workspaceIDs(matched), origin, linkRepoCommand(cli.SelfCommand(), cfg, "<id>", root))
		}
		if ws, ok := workspaceNamed(list.Workspaces, name); ok {
			return fmt.Errorf("workspace import: workspace %q already exists as %s; link this clone to it: %s, or import it under another name with --name <name>",
				name, ws.ID, linkRepoCommand(cli.SelfCommand(), cfg, ws.ID, root))
		}
		var res protocol.WorkspaceAddResult
		if err := c.Call(protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{Name: name, BaseBranch: branch}, &res); err != nil {
			return adminRefusal(err, "; then run this again to link your clone")
		}
		ws := res.Workspace
		fmt.Printf("workspace %s %s\n", ws.ID, ws.Name)
		remote, err := linkClone(cfg, ws.ID, root)
		if err != nil {
			return err
		}
		if err := recordWorkspaceOrigin(c, []protocol.Workspace{ws}, ws.ID, root); err != nil {
			return err
		}
		return pushBase(cfg, root, ws, remote)
	})
}

// A mirrored workspace never gets here: its upstream owns the base.
func pushBase(cfg cli.Config, root string, ws protocol.Workspace, remote localops.Remote) error {
	// Linking sets the remote's fetch URL; a push URL set on the clone by hand
	// would send the base to another repository.
	pushURLs, err := localops.PushURLs(root, remote.Name)
	if err != nil {
		return fmt.Errorf("workspace import: %w; %s", err, pushBaseStep(root, remote, ws))
	}
	for _, pushURL := range pushURLs {
		if pushURL != remote.URL {
			return fmt.Errorf("workspace import: the %s remote of %s pushes to %s, which is not workspace %s (%s); remove its push URLs with: git -C %s config --unset-all remote.%s.pushurl, then run this again",
				remote.Name, root, pushURL, ws.ID, remote.URL, shellquote.Quote(root), remote.Name)
		}
	}
	if _, err := localops.Push(cfg, root, ws.BaseBranch); err != nil {
		return fmt.Errorf("workspace import: %w; %s", err, pushBaseStep(root, remote, ws))
	}
	fmt.Printf("pushed %s to workspace %s\n", ws.BaseBranch, ws.Name)
	return nil
}

func pushBaseStep(root string, remote localops.Remote, ws protocol.Workspace) string {
	return fmt.Sprintf("push the base branch with: git -C %s push -u %s %s, or run this again",
		shellquote.Quote(root), remote.Name, shellquote.Quote(ws.BaseBranch))
}

func importGitHub(owner, repo, name string) error {
	source := "https://github.com/" + owner + "/" + repo + ".git"
	if name == "" {
		name = repo
	}
	return withControl(func(c *protocol.Client) error {
		var list protocol.WorkspaceListResult
		if err := c.Call(protocol.MethodWorkspaceList, struct{}{}, &list); err != nil {
			return err
		}
		if matched := workspacesWithOrigin(list.Workspaces, source); len(matched) > 0 {
			return resumeGitHubImport(c, os.Stdout, matched)
		}
		if ws, ok := workspaceNamed(list.Workspaces, name); ok {
			return fmt.Errorf("workspace import: workspace %q already exists as %s; import under another name with --name <name>", name, ws.ID)
		}
		var res protocol.WorkspaceImportResult
		if err := c.Call(protocol.MethodWorkspaceImport, protocol.WorkspaceImportParams{
			Name: name, SourceURL: source, Origin: source, Auth: string(domain.MirrorAuthGitHub),
		}, &res); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "github") {
				return fmt.Errorf(named("%w; if your GitHub connection is not set up, run cloudfield github connect, then import again"), err)
			}
			return adminRefusal(err, "")
		}
		fmt.Printf("workspace %s %s\n", res.Workspace.ID, res.Workspace.Name)
		if res.Error != "" {
			return fmt.Errorf(named("workspace import: the workspace exists, but fetching %s failed: %s; fix that, then run: cloudfield workspace mirror refresh --workspace %s"),
				source, res.Error, res.Workspace.ID)
		}
		printAdoptStep(os.Stdout, res.Workspace, res.Mirror)
		return nil
	})
}

// An import whose first fetch failed leaves the workspace without a fetched
// commit, so running the import again fetches it.
func resumeGitHubImport(c *protocol.Client, w io.Writer, matched []protocol.Workspace) error {
	for _, ws := range matched {
		_, _ = fmt.Fprintf(w, "already added as workspace %s %s\n", ws.ID, ws.Name)
		params := protocol.WorkspaceMirrorParams{WorkspaceID: ws.ID}
		var mirror protocol.WorkspaceMirrorResult
		if err := c.Call(protocol.MethodWorkspaceMirrorStatus, params, &mirror); err != nil {
			return err
		}
		if !mirror.Enabled {
			_, _ = fmt.Fprintf(w, named("workspace %s %s came from a local clone and does not follow GitHub; to follow it: cloudfield workspace mirror configure --workspace %s --source <url> --auth github\n"), ws.ID, ws.Name, ws.ID)
			continue
		}
		if mirror.ObservedCommit == "" {
			if err := c.Call(protocol.MethodWorkspaceMirrorRefresh, params, &mirror); err != nil {
				return fmt.Errorf(named("workspace import: fetching workspace %s again failed: %w; fix that, then run: cloudfield workspace mirror refresh --workspace %s"), ws.ID, err, ws.ID)
			}
			if mirror.ObservedCommit == "" {
				return fmt.Errorf(named("workspace import: fetching workspace %s again failed: %s; fix that, then run: cloudfield workspace mirror refresh --workspace %s"),
					ws.ID, cmp.Or(mirror.LastError, "status "+mirror.Status), ws.ID)
			}
		}
		printAdoptStep(w, ws, mirror)
	}
	return nil
}

func printAdoptStep(w io.Writer, ws protocol.Workspace, m protocol.WorkspaceMirrorResult) {
	if m.Generation <= 0 || m.ObservedCommit == "" || m.ObservedCommit == m.AcceptedCommit {
		return
	}
	_, _ = fmt.Fprintf(w, named("fetched %s at %s; review it, then make it the base with:\n  cloudfield workspace mirror adopt --workspace %s --generation %d --commit %s --yes\n"),
		m.Branch, m.ObservedCommit, ws.ID, m.Generation, m.ObservedCommit)
}

func adminRefusal(err error, then string) error {
	var perr *protocol.Error
	if errors.As(err, &perr) && perr.Code == protocol.CodeDenied {
		return fmt.Errorf("%w; an admin must add the workspace: cloudfield workspace import <path|url>%s", err, then)
	}
	return err
}

func workspacesWithOrigin(list []protocol.Workspace, origin string) []protocol.Workspace {
	if origin == "" {
		return nil
	}
	key := func(o string) string { return strings.TrimSuffix(domain.NormalizeOrigin(o), ".git") }
	var matched []protocol.Workspace
	for _, ws := range list {
		if ws.Origin != "" && key(ws.Origin) == key(origin) {
			matched = append(matched, ws)
		}
	}
	return matched
}

func workspaceIDs(list []protocol.Workspace) string {
	ids := make([]string, len(list))
	for i, ws := range list {
		ids[i] = ws.ID
	}
	return strings.Join(ids, ", ")
}
