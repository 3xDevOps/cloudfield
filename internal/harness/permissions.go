package harness

import (
	"maps"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// WithPrompts applies the resolved launch choice to a shipped profile.
func (p Profile) WithPrompts(choice domain.PermissionPrompts) Profile {
	if choice != domain.PermissionPromptsAsk {
		return p
	}

	replace := func(grant string, flags ...string) {
		p.TUIArgs = replaceGrant(p.TUIArgs, grant, flags...)
		p.HeadlessArgs = replaceGrant(p.HeadlessArgs, grant, flags...)
		p.ACPArgs = replaceGrant(p.ACPArgs, grant, flags...)
		p.ResumeArgs = replaceGrant(p.ResumeArgs, grant, flags...)
		p.HeadlessResumeArgs = replaceGrant(p.HeadlessResumeArgs, grant, flags...)
	}
	switch p.Name {
	case "claude":
		replace("--dangerously-skip-permissions", "--permission-mode", "default")
		p.ACPMode = "default"
	case "codex":
		// Only the interactive CLI accepts --ask-for-approval.
		const grant = "--dangerously-bypass-approvals-and-sandbox"
		p.TUIArgs = replaceGrant(p.TUIArgs, grant, "--sandbox", "workspace-write", "--ask-for-approval", "on-request")
		p.HeadlessArgs = replaceGrant(p.HeadlessArgs, grant, "--sandbox", "workspace-write")
		p.ACPMode = "workspace-write"
	case "omp":
		replace("--auto-approve", "--approval-mode", "always-ask")
	case "opencode":
		p.PermissionEnv = map[string]string{"OPENCODE_CONFIG_CONTENT": `{"permission":"ask"}`}
	case "copilot":
		replace("--allow-all")
		p.Env = maps.Clone(p.Env)
		delete(p.Env, "COPILOT_ALLOW_ALL")
	case "gemini":
		replace("--approval-mode=yolo", "--approval-mode=default")
		p.ACPMode = "default"
	case "cursor":
		replace("--force")
	case "antigravity":
		replace("--dangerously-skip-permissions")
	}
	return p
}

func replaceGrant(args []string, grant string, flags ...string) []string {
	i := slices.Index(args, grant)
	if i < 0 {
		return args
	}
	return slices.Concat(args[:i], flags, args[i+1:])
}
