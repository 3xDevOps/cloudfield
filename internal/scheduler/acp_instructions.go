package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const acpInstructionsFile = "enhanced.instructions.md"

// Unlike --append-system-prompt, before_agent_start keeps OMP's own
// APPEND_SYSTEM.md. The extension is loaded before initialize; the file
// belongs to the conversation, not the process (which may be a spare).
const ompInstructions = `import { readFileSync, existsSync } from 'node:fs';
export default function (pi) {
  pi.on('before_agent_start', ({ systemPrompt }) => {
    const file = '` + coordtransport.MountDir + `/` + acpInstructionsFile + `';
    if (!existsSync(file)) return;
    const text = readFileSync(file, 'utf8');
    return { systemPrompt: Array.isArray(systemPrompt) ? [...systemPrompt, text] : systemPrompt + '\n' + text };
  });
}`

func (d *acpDriver) nativeFile(entry *supervised, p harness.Profile) bool {
	if !p.CarriesInstructions() || (p.Name != "omp" && p.InstructionsFile == "") {
		return false
	}
	// A helper sees an asynchronously copied directory, not a live mount.
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	return entry.coordDir != "" && entry.helper == nil
}

func (d *acpDriver) sessionChannel(entry *supervised, p harness.Profile, info acphost.AgentInfo) string {
	if info.SystemPrompt || p.ACPSystemPrompt {
		return channelSystemPrompt
	}
	if d.nativeFile(entry, p) {
		return channelFile
	}
	return channelFirstMessage
}

func (d *acpDriver) adapterLaunch(ctx context.Context, entry *supervised, a *agentCommand, switched bool) ([]string, error) {
	p := a.profile
	var env []string
	if switched {
		var err error
		if env, err = d.s.adapterEnvironment(ctx, a.run, p); err != nil {
			return nil, err
		}
	}
	if !d.nativeFile(entry, p) {
		return env, nil
	}
	if p.Name == "omp" {
		const extension = "instructions.ts"
		if err := d.s.coordinationSeam().writeFiles(entry.runID, map[string][]byte{extension: []byte(ompInstructions)}); err != nil {
			return nil, fmt.Errorf("write OMP instructions extension: %w", err)
		}
		a.command = append(slices.Clone(a.command), "-e", coordtransport.MountDir+"/"+extension)
		return env, nil
	}
	// Only overlay the affected keys, retaining the member's own
	// OpenCode instructions or Copilot instruction directories.
	base, err := d.s.harnessEnvironment(ctx, a.run, p, a.run.Model)
	if err != nil {
		return nil, err
	}
	overlay := p.InstructionLaunchEnv(coordtransport.MountDir)
	for key, value := range overlay {
		overlay[key] = strings.ReplaceAll(value, p.InstructionsFile, acpInstructionsFile)
	}
	maps.DeleteFunc(base, func(k, _ string) bool { _, ok := overlay[k]; return !ok })
	if err := harness.MergeEnv(base, overlay); err != nil {
		return nil, err
	}
	return append(env, runtime.EnvList(base)...), nil
}

func (s *Scheduler) writeACPInstructions(ctx context.Context, run *domain.Run, text string, pack *contextPack) error {
	unlock := s.lockPackFiles(run.ID)
	defer unlock()
	write := func(*contextPack) error {
		return s.coordinationSeam().writeFiles(run.ID, map[string][]byte{acpInstructionsFile: []byte(text + "\n")})
	}
	if pack != nil {
		write = s.whileStanding(ctx, run, write)
	}
	return write(pack)
}

// The caller holds the pack files. A newer adapter may have negotiated
// a system prompt instead, in which case there is no file to refresh.
func (s *Scheduler) withdrawACPInstructions(ctx context.Context, entry *supervised, run *domain.Run, packed bool) error {
	s.mu.Lock()
	dir := entry.coordDir
	s.mu.Unlock()
	if _, err := os.Stat(filepath.Join(dir, acpInstructionsFile)); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	guide := s.runGuide(ctx, run.ID, run.Mode == domain.LaunchHeadless, true)
	text, err := s.briefedInstructions(ctx, guide, run, packed, nil)
	if err == nil {
		err = s.coordinationSeam().writeFiles(run.ID, map[string][]byte{acpInstructionsFile: []byte(text + "\n")})
	}
	if err != nil {
		return s.dropInstructionsFile(run.ID, harness.Profile{InstructionsFile: acpInstructionsFile}, err)
	}
	return nil
}

func acpServers(dir string) []acp.McpServer {
	if dir == "" {
		return nil
	}
	// Even on the fallback route, the first prompt already carries the card.
	return []acp.McpServer{{Stdio: &acp.McpServerStdio{
		Name: "cloudfield", Command: coordtransport.BinaryPath, Args: []string{"mcp"},
		Env: []acp.EnvVariable{{Name: coordtransport.RoleCardEnv, Value: "1"}},
	}}}
}
