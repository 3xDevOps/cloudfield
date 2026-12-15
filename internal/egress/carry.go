package egress

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ReservedGitHost is served by the proxy itself, for a confined sandbox only.
const ReservedGitHost = carry.GitHost

// helloTimeout bounds how long a confined sandbox's tunnel waits for its
// TLS ClientHello.
const helloTimeout = 10 * time.Second

// forgeAddrNames are names whose addresses a confined sandbox never reaches,
// whatever name it asks for.
var forgeAddrNames = []string{"github.com", "api.github.com"}

// Carry is what the proxy asks about confined sandboxes.
type Carry interface {
	// Sandbox returns the confinement of run's newest sandbox; ok false is unconfined.
	Sandbox(ctx context.Context, run domain.RunID) (c carry.Confinement, ok bool, err error)
	ServeGit(w http.ResponseWriter, r *http.Request, run *domain.Run, ws *domain.Workspace)
}

func (p *Proxy) SetCarry(c Carry) {
	p.mu.Lock()
	p.carry = c
	p.mu.Unlock()
}

func (p *Proxy) carried() Carry {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.carry
}

// confinement is run's newest sandbox's; ok is false without Carry.
func (p *Proxy) confinement(ctx context.Context, run domain.RunID) (carry.Confinement, bool, error) {
	c := p.carried()
	if c == nil {
		return carry.Confinement{}, false, nil
	}
	return c.Sandbox(ctx, run)
}

func carriedLine(host string) string {
	return fmt.Sprintf("cloudfield: egress to %s denied; a carried session reaches GitHub only through Cloudfield: git push origin HEAD:<branch>, cloudfield-internal pr create, cloudfield-internal pr view", host)
}

// carriedAllowed is the host check of a confined sandbox: the run's list
// without the forge set.
func carriedAllowed(run *domain.Run, ws *domain.Workspace, c carry.Confinement, host string) bool {
	return allowed(runHosts(run, ws), host) && !allowed(c.Forge, host)
}

// sharesForgeAddr reports whether any of addrs is an address a forge name
// resolves to now.
func (p *Proxy) sharesForgeAddr(ctx context.Context, c carry.Confinement, addrs []netip.Addr) (bool, error) {
	names := slices.Clone(forgeAddrNames)
	for _, entry := range c.Forge {
		if !strings.HasPrefix(entry, "*") && !slices.Contains(names, entry) {
			names = append(names, entry)
		}
	}
	for _, name := range names {
		resolved, _, err := p.lookup(ctx, name)
		if err != nil {
			return false, err
		}
		for _, a := range resolved {
			if slices.ContainsFunc(addrs, func(b netip.Addr) bool { return a.Unmap() == b.Unmap() }) {
				return true, nil
			}
		}
	}
	return false, nil
}
