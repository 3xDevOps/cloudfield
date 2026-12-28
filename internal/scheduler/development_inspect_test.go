package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/browser"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

type companionRuntime struct {
	*fakeRuntime
	info runtime.BrowserInfo
}

func (r *companionRuntime) CreateBrowser(context.Context, runtime.BrowserSpec) (runtime.ID, error) {
	return "", errors.New("unexpected companion creation")
}

func (r *companionRuntime) InspectBrowser(context.Context, runtime.ID) (runtime.BrowserInfo, error) {
	return r.info, nil
}

// companionFixture launches a session whose browser companion, with
// session "session", answers each request with handle.
func companionFixture(t *testing.T, handle func(w http.ResponseWriter, request browser.Request)) (*testEnv, *domain.Run, *http.Server) {
	t.Helper()
	return companionFixtureHTTP(t, func(w http.ResponseWriter, _ *http.Request, request browser.Request) { handle(w, request) })
}

// companionFixtureHTTP is companionFixture whose handle also gets the
// companion's HTTP request.
func companionFixtureHTTP(t *testing.T, handle func(w http.ResponseWriter, r *http.Request, request browser.Request)) (*testEnv, *domain.Run, *http.Server) {
	t.Helper()
	// The companion socket's path must stay under the 108-byte AF_UNIX bound.
	state, err := os.MkdirTemp("", "inspect-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	var rt *companionRuntime
	e := newTestEnv(t, func(c *Config) {
		rt = &companionRuntime{fakeRuntime: c.Runtime.(*fakeRuntime)}
		c.Runtime = rt
		c.BrowserImage = "cloudfield/browser:test"
		c.Control = control.New(control.Config{})
		c.StateDir = state
	})
	run, _ := e.launchFake(t, "inspect")
	live, err := e.sched.ResolveLiveRun(t.Context(), run.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	rt.info = runtime.BrowserInfo{ContainerID: "companion", RunContainer: live.ContainerID, CreationKey: "creation", State: "running"}
	digest := sha256.Sum256([]byte(run.ID))
	dir := filepath.Join(state, "browser", hex.EncodeToString(digest[:16]))
	if err = os.MkdirAll(filepath.Join(dir, "control"), 0o700); err != nil {
		t.Fatal(err)
	}
	journal, err := json.Marshal(browser.Status{RunID: string(run.ID), RunContainer: live.ContainerID, ContainerID: "companion", CreationKey: "creation", SessionID: "session", ProcessID: "process", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "state.json"), journal, 0o600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(dir, "control", "browser.sock"))
	if err != nil {
		t.Fatal(err)
	}
	companion := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_ = json.NewEncoder(w).Encode(browser.Health{CreationKey: "creation", ProcessID: "process", SessionID: "session", ProtocolVersion: 1})
			return
		}
		var request browser.Request
		if decodeErr := json.NewDecoder(r.Body).Decode(&request); decodeErr != nil {
			t.Errorf("companion request: %v", decodeErr)
		}
		handle(w, r, request)
	})}
	go func() { _ = companion.Serve(listener) }()
	t.Cleanup(func() { _ = companion.Close() })
	return e, run, companion
}

func TestBrowserInspectReadsWithoutControlAndNamesAnOlderCompanion(t *testing.T) {
	var older atomic.Bool
	e, run, _ := companionFixture(t, func(w http.ResponseWriter, request browser.Request) {
		if request.Operation != "inspect" || request.ViewportID != "viewport" || request.X != 45 || request.Y != 34 {
			t.Errorf("companion request = %+v", request)
		}
		if older.Load() {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"invalid_request","message":"Unknown browser operation"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"page":{"session_id":"session","page_id":"page","page_revision":1,"viewport_id":"viewport","url":"http://127.0.0.1:3000/","title":"","width":800,"height":600},"element":{"tag":"button","role":"button","name":"Save changes","text":"Save","selector":"button#save","attributes":{"id":"save"},"bounds":{"x":40,"y":30,"width":120,"height":36},"html":"<button id=\"save\">Save</button>","styles":{"display":"block"},"component":"App > SaveButton","source":"src/SaveButton.tsx:12:5","frame_url":""}}`))
	})

	agent := control.Principal{Kind: control.PrincipalRunAgent, RunID: run.ID}
	if _, _, err := e.sched.cfg.Control.AcquireSurface(string(run.ID), browserSurface("session"), agent, "agent-controller", false, 0, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(protocol.DevBrowserInspectParams{
		DevBrowserPageTarget: protocol.DevBrowserPageTarget{DevBrowserTarget: protocol.DevBrowserTarget{SessionID: "session"}, PageID: "page", PageRevision: 1},
		ViewportID:           "viewport", X: 45, Y: 34,
	})
	if err != nil {
		t.Fatal(err)
	}
	watcher := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	result, err := e.sched.CallDevelopment(t.Context(), run.ID, watcher, protocol.MethodDevBrowserInspect, raw, func() error { return nil })
	if err != nil {
		t.Fatalf("inspect while the agent holds the browser: %v", err)
	}
	element := result.(protocol.DevBrowserInspectResult).Element
	if element == nil || element.Selector != "button#save" || element.Source != "src/SaveButton.tsx:12:5" || element.Bounds != (protocol.DevBrowserRect{X: 40, Y: 30, Width: 120, Height: 36}) || element.Attributes["id"] != "save" {
		t.Fatalf("element = %+v", element)
	}

	older.Store(true)
	_, err = e.sched.CallDevelopment(t.Context(), run.ID, watcher, protocol.MethodDevBrowserInspect, raw, func() error { return nil })
	if !errors.Is(err, ErrBrowserInspectUnsupported) || DevelopmentErrorCode(err) != protocol.CodeMethodNotFound || !strings.Contains(err.Error(), "Unknown browser operation") {
		t.Fatalf("older companion: %v", err)
	}
}

// TestBrowserResetCarriesItsPage: a reset that names its page, revision
// and host reaches the companion with them, and a companion that cannot be
// TestBrowserResetCarriesItsPage: a reset bound to a page is its own
// operation, which a companion that knows only the plain reset refuses
// rather than reset unchecked; a companion that cannot be reached is not
// restarted for it.
func TestBrowserResetCarriesItsPage(t *testing.T) {
	got := make(chan browser.Request, 1)
	// older answers as a companion that knows only the plain reset does.
	older := func(w http.ResponseWriter, request browser.Request) {
		if request.Operation != "reset" && request.Operation != "pages" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"invalid_request","message":"Unknown browser operation"}}`))
			return
		}
		if request.Operation == "reset" {
			got <- request
		}
		_, _ = w.Write([]byte(`{"session_id":"session-2","pages":[]}`))
	}
	reset := func(e *testEnv, run *domain.Run) error {
		agent := control.Principal{Kind: control.PrincipalRunAgent, RunID: run.ID}
		held, _, err := e.sched.cfg.Control.AcquireSurface(string(run.ID), browserSurface("session"), agent, "agent-controller", false, 0, func() error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(protocol.DevBrowserResetParams{DevBrowserTarget: protocol.DevBrowserTarget{SessionID: "session"},
			DevControlFence: protocol.DevControlFence{ControlSessionID: "agent-controller", ControlGeneration: held.Generation},
			PageID:          "page", PageRevision: 4, Host: "localhost:3000"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.sched.CallDevelopment(t.Context(), run.ID, agent, protocol.MethodDevBrowserReset, raw, func() error { return nil })
		return err
	}
	e, run, companion := companionFixture(t, older)
	if err := companion.Close(); err != nil {
		t.Fatal(err)
	}
	if err := reset(e, run); !errors.Is(err, browser.ErrUnavailable) {
		t.Fatalf("bound reset of a companion that cannot be reached = %v, want it unavailable and not restarted", err)
	}
	e, run, _ = companionFixture(t, older)
	var refused *browser.Error
	if err := reset(e, run); !errors.As(err, &refused) || refused.Message != "Unknown browser operation" {
		t.Fatalf("bound reset of an older companion = %v, want it refused", err)
	}
	select {
	case r := <-got:
		t.Fatalf("an older companion was sent a plain reset %+v", r)
	default:
	}
	e, run, _ = companionFixture(t, func(w http.ResponseWriter, request browser.Request) {
		if request.Operation == "reset_page" {
			got <- request
		}
		_, _ = w.Write([]byte(`{"session_id":"session-2","pages":[]}`))
	})
	if err := reset(e, run); err != nil {
		t.Fatal(err)
	}
	if r := <-got; r.Operation != "reset_page" || r.PageID != "page" || r.PageRevision != 4 || r.Host != "localhost:3000" {
		t.Fatalf("companion request = %+v, want the reset bound to its page", r)
	}
}

// TestBrowserResetWithPartOfItsPageIsRefused: a reset that names a host or
// revision but no page is refused before anything is reset or restarted.
func TestBrowserResetWithPartOfItsPageIsRefused(t *testing.T) {
	for name, reachable := range map[string]bool{"reachable": true, "unreachable": false} {
		t.Run(name, func(t *testing.T) {
			resets := make(chan browser.Request, 1)
			e, run, companion := companionFixture(t, func(w http.ResponseWriter, request browser.Request) {
				if request.Operation == "reset" || request.Operation == "reset_page" {
					resets <- request
				}
				_, _ = w.Write([]byte(`{"session_id":"session-2","pages":[]}`))
			})
			if !reachable {
				if err := companion.Close(); err != nil {
					t.Fatal(err)
				}
			}
			agent := control.Principal{Kind: control.PrincipalRunAgent, RunID: run.ID}
			held, _, err := e.sched.cfg.Control.AcquireSurface(string(run.ID), browserSurface("session"), agent, "agent-controller", false, 0, func() error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(protocol.DevBrowserResetParams{DevBrowserTarget: protocol.DevBrowserTarget{SessionID: "session"},
				DevControlFence: protocol.DevControlFence{ControlSessionID: "agent-controller", ControlGeneration: held.Generation},
				PageRevision:    4, Host: "localhost:3000"})
			if err != nil {
				t.Fatal(err)
			}
			_, err = e.sched.CallDevelopment(t.Context(), run.ID, agent, protocol.MethodDevBrowserReset, raw, func() error { return nil })
			var refused *browser.Error
			if !errors.As(err, &refused) || refused.Code != "invalid_request" {
				t.Fatalf("reset with a host and revision but no page = %v, want it refused", err)
			}
			select {
			case r := <-resets:
				t.Fatalf("the companion was sent %+v", r)
			default:
			}
			if journals, err := e.sched.developmentState().manager.Journals(); err != nil || len(journals) != 1 || journals[0].SessionID != "session" {
				t.Fatalf("browsers after the refused reset = %+v, %v; want the same browser", journals, err)
			}
		})
	}
}

// TestBrowserFirstOpenReleasesItsLeaseOnAPanic: a first open whose
// admission panics after it took the browser's lease gives the lease up.
func TestBrowserFirstOpenReleasesItsLeaseOnAPanic(t *testing.T) {
	var listed atomic.Bool
	e, run, _ := companionFixture(t, func(w http.ResponseWriter, request browser.Request) {
		if request.Operation == "pages" {
			listed.Store(true)
		}
		_, _ = w.Write([]byte(`{"session_id":"session","pages":[],"released":true}`))
	})
	after := 0
	raw, err := json.Marshal(protocol.DevBrowserOpenParams{DevControlFence: protocol.DevControlFence{ControlSessionID: "agent-controller"}, URL: "http://localhost:3000/"})
	if err != nil {
		t.Fatal(err)
	}
	agent := control.Principal{Kind: control.PrincipalRunAgent, RunID: run.ID}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("open did not reach its admission")
			}
		}()
		_, _ = e.sched.CallDevelopment(t.Context(), run.ID, agent, protocol.MethodDevBrowserOpen, raw, func() error {
			// The first check after the page list is the lease's own; the
			// next is the open's admission.
			if listed.Load() {
				if after++; after == 2 {
					panic("admission")
				}
			}
			return nil
		})
	}()
	if held, ok := e.sched.cfg.Control.SurfaceStatus(string(run.ID), browserSurface("session")); ok {
		t.Fatalf("lease %+v held after the open panicked", held)
	}
}

// TestDevelopmentCallRefusedAfterItRanSaysSo: a call whose authorization
// fails after the call reached the browser fails as one that ran.
func TestDevelopmentCallRefusedAfterItRanSaysSo(t *testing.T) {
	var reached atomic.Bool
	e, run, _ := companionFixture(t, func(w http.ResponseWriter, request browser.Request) {
		if request.Operation == "pages" {
			reached.Store(true)
		}
		_, _ = w.Write([]byte(`{"session_id":"session","pages":[],"released":true}`))
	})
	refused := errors.New("steer was handed on")
	auth := func() error {
		if reached.Load() {
			return refused
		}
		return nil
	}
	raw, err := json.Marshal(protocol.DevBrowserPagesParams{DevBrowserTarget: protocol.DevBrowserTarget{SessionID: "session"}})
	if err != nil {
		t.Fatal(err)
	}
	agent := control.Principal{Kind: control.PrincipalRunAgent, RunID: run.ID}
	_, err = e.sched.CallDevelopment(t.Context(), run.ID, agent, protocol.MethodDevBrowserPages, raw, auth)
	var ran *CallRanError
	if !errors.As(err, &ran) || !errors.Is(err, refused) {
		t.Fatalf("call refused after it ran = %v, want it marked as run", err)
	}
}

// TestBrowserPagesSayWhichPageIsLoading: a page the companion reports as
// loading reads as loading in the page list.
func TestBrowserPagesSayWhichPageIsLoading(t *testing.T) {
	e, run, _ := companionFixture(t, func(w http.ResponseWriter, request browser.Request) {
		if request.Operation != "pages" {
			t.Errorf("companion request = %+v", request)
		}
		_, _ = w.Write([]byte(`{"session_id":"session","selected_page_id":"page","pages":[{"session_id":"session","page_id":"page","page_revision":2,"viewport_id":"viewport","url":"http://127.0.0.1:3000/","title":"","width":800,"height":600,"loading":true}]}`))
	})
	raw, err := json.Marshal(protocol.DevBrowserPagesParams{DevBrowserTarget: protocol.DevBrowserTarget{SessionID: "session"}})
	if err != nil {
		t.Fatal(err)
	}
	watcher := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	result, err := e.sched.CallDevelopment(t.Context(), run.ID, watcher, protocol.MethodDevBrowserPages, raw, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if pages := result.(protocol.DevBrowserPagesResult).Pages; len(pages) != 1 || !pages[0].Loading {
		t.Fatalf("pages = %+v, want the page loading", pages)
	}
}
