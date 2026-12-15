package scheduler

import (
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

type fakeAssistantEgress struct {
	mu     sync.Mutex
	served []string
	open   int
	err    error
}

func (f *fakeAssistantEgress) ServeAssistant(dir string, member domain.MemberID, agent string) (io.Closer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.served = append(f.served, dir+" "+string(member)+" "+agent)
	f.open++
	return closerFunc(func() error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.open--
		return nil
	}), nil
}

type closerFunc func() error

func (c closerFunc) Close() error { return c() }

func TestAssistantContainerIsOfflineWithTheSandboxOn(t *testing.T) {
	t.Parallel()
	for _, sandbox := range []bool{false, true} {
		assistantDir := filepath.Join(t.TempDir(), "assistant")
		proxy := &fakeAssistantEgress{}
		e := newTestEnv(t, func(c *Config) {
			c.ServerBinary = fakeServerBinary(t, "current build")
			c.AssistantDir = assistantDir
			c.AssistantSandbox = sandbox
			c.AssistantEgress = proxy
		})
		withCoordination(t, e)
		if _, err := e.sched.StartAssistantLogin(t.Context(), e.member.ID, "codex", 100, 30); err != nil {
			t.Fatal(err)
		}
		cid, err := e.rt.FindByCreationKey(t.Context(), assistantCreationKey(e.member.ID))
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.rt.get(cid)
		if err != nil {
			t.Fatal(err)
		}
		spec := c.spec
		if !sandbox {
			if spec.Offline || !slices.Equal(spec.Command, assistantIdle) || spec.Env["HTTPS_PROXY"] != "" || len(proxy.served) != 0 {
				t.Errorf("sandbox off: offline %v command %v proxy %q served %v; want the container as before", spec.Offline, spec.Command, spec.Env["HTTPS_PROXY"], proxy.served)
			}
			continue
		}
		forward := []string{coordtransport.BinaryPath, "egress-forward", "--listen", "127.0.0.1:3128", "--socket", coordtransport.AssistantMountDir + "/egress.sock"}
		if !spec.Offline || spec.Egress || !slices.Equal(spec.Command, forward) {
			t.Errorf("sandbox on: offline %v egress %v command %v; want offline with %v", spec.Offline, spec.Egress, spec.Command, forward)
		}
		for key, want := range map[string]string{
			"HTTPS_PROXY": "http://127.0.0.1:3128", "https_proxy": "http://127.0.0.1:3128",
			"NODE_USE_ENV_PROXY": "1", "NO_PROXY": "localhost,127.0.0.1,::1",
		} {
			if spec.Env[key] != want {
				t.Errorf("sandbox on: %s = %q, want %q", key, spec.Env[key], want)
			}
		}
		want := AssistantSocketDir(assistantDir, e.member.ID) + " " + string(e.member.ID) + " codex"
		if !slices.Equal(proxy.served, []string{want}) || proxy.open != 1 {
			t.Errorf("served %v (%d open), want one listener %q", proxy.served, proxy.open, want)
		}
		if err = e.sched.RemoveAssistant(t.Context(), e.member.ID); err != nil {
			t.Fatal(err)
		}
		if proxy.open != 0 {
			t.Errorf("RemoveAssistant left %d proxy listeners open", proxy.open)
		}
	}
}

func TestAssistantStartRefusedWhenItsNetworkFails(t *testing.T) {
	t.Parallel()
	proxy := &fakeAssistantEgress{err: errors.New("listen: address in use")}
	e := newTestEnv(t, func(c *Config) {
		c.ServerBinary = fakeServerBinary(t, "current build")
		c.AssistantDir = filepath.Join(t.TempDir(), "assistant")
		c.AssistantSandbox = true
		c.AssistantEgress = proxy
	})
	withCoordination(t, e)
	_, err := e.sched.StartAssistantLogin(t.Context(), e.member.ID, "claude", 100, 30)
	if err == nil || !strings.Contains(err.Error(), "scheduler: start the Assistant's network: listen: address in use") {
		t.Fatalf("start with a failing proxy = %v", err)
	}
	if calls := e.rt.execTTYCalls(); len(calls) != 0 {
		t.Errorf("the sign-in ran without its network: %+v", calls)
	}
}
