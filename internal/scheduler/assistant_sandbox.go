package scheduler

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"path"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/egress"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// AssistantEgress serves a member's assistant sandbox the hosts of the agent
// it runs. Satisfied by *egress.Proxy.
type AssistantEgress interface {
	ServeAssistant(dir string, member domain.MemberID, agent string) (io.Closer, error)
}

// assistantSandboxEnv turns off what Claude Code sends besides its turns.
var assistantSandboxEnv = map[string]string{
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
	"ENABLE_CLAUDEAI_MCP_SERVERS":              "false",
}

// sandboxAssistantSpec gives spec no network but the forwarder to the
// member's proxy socket, which is its main process.
func sandboxAssistantSpec(spec *runtime.Spec) {
	spec.Offline = true
	spec.Command = []string{coordtransport.BinaryPath, egress.ForwardCommand,
		"--listen", egress.AssistantProxyAddr, "--socket", path.Join(coordtransport.AssistantMountDir, egress.AssistantSocket)}
	maps.Copy(spec.Env, egress.Env(netip.MustParseAddrPort(egress.AssistantProxyAddr)))
	maps.Copy(spec.Env, assistantSandboxEnv)
}

// serveAssistantNetwork opens the member's proxy listener for agent in place
// of an earlier one. Callers hold assistantLock.
func (s *Scheduler) serveAssistantNetwork(member domain.MemberID, agent string) error {
	if err := s.closeAssistantNetwork(member); err != nil {
		return fmt.Errorf("scheduler: start the Assistant's network: %w", err)
	}
	if s.cfg.AssistantEgress == nil {
		return errors.New("scheduler: start the Assistant's network: the server has no egress proxy")
	}
	ln, err := s.cfg.AssistantEgress.ServeAssistant(AssistantSocketDir(s.cfg.AssistantDir, member), member, agent)
	if err != nil {
		return fmt.Errorf("scheduler: start the Assistant's network: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.assistantNetworks == nil {
		s.assistantNetworks = make(map[domain.MemberID]io.Closer)
	}
	s.assistantNetworks[member] = ln
	return nil
}

// closeAssistantNetwork closes the member's proxy listener, if open.
// Callers hold assistantLock.
func (s *Scheduler) closeAssistantNetwork(member domain.MemberID) error {
	s.mu.Lock()
	ln := s.assistantNetworks[member]
	delete(s.assistantNetworks, member)
	s.mu.Unlock()
	if ln == nil {
		return nil
	}
	return ln.Close()
}
