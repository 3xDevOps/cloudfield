package scheduler

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"os"
	"path"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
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
// of an earlier one, and refuses once Close began, which drains the
// listeners. Callers hold assistantLock.
func (s *Scheduler) serveAssistantNetwork(member domain.MemberID, agent string) error {
	if err := s.closeAssistantNetwork(member); err != nil {
		return fmt.Errorf("scheduler: start the Assistant's network: %w", err)
	}
	if s.cfg.AssistantEgress == nil {
		return errors.New("scheduler: start the Assistant's network: the server has no egress proxy")
	}
	dir := AssistantSocketDir(s.cfg.AssistantDir, member)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("scheduler: start the Assistant's network: create the socket directory: %w", err)
	}
	ln, err := s.cfg.AssistantEgress.ServeAssistant(dir, member, agent)
	if err != nil {
		return fmt.Errorf("scheduler: start the Assistant's network: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.superCtx.Err() != nil {
		return errors.Join(errors.New("scheduler: start the Assistant's network: the scheduler is closing"), ln.Close())
	}
	if s.assistantNetworks == nil {
		s.assistantNetworks = make(map[domain.MemberID]io.Closer)
	}
	s.assistantNetworks[member] = ln
	return nil
}

// closeAssistantNetworks closes every member's proxy listener.
func (s *Scheduler) closeAssistantNetworks() error {
	s.mu.Lock()
	networks := s.assistantNetworks
	s.assistantNetworks = nil
	s.mu.Unlock()
	var errs []error
	for _, ln := range networks {
		errs = append(errs, ln.Close())
	}
	return errors.Join(errs...)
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
