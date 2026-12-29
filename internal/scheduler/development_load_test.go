package scheduler

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/browser"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestALoadingStepLeavesTheBrowserReadable: while an Assistant's navigate
// step waits for its page, the page list and the browser's holder answer
// at once, and a person's takeover lands only after the page has loaded.
func TestALoadingStepLeavesTheBrowserReadable(t *testing.T) {
	loading, loaded := make(chan struct{}), make(chan struct{})
	pageLoaded := make(chan time.Time, 1)
	e, run, _ := companionFixtureHTTP(t, func(w http.ResponseWriter, _ *http.Request, request browser.Request) {
		switch request.Operation {
		case "navigate":
			close(loading)
			<-loaded
			pageLoaded <- time.Now()
			_, _ = w.Write([]byte(`{"page":{"session_id":"session","page_id":"page","page_revision":3,"viewport_id":"viewport","url":"http://127.0.0.1:3000/slow","title":"Slow","width":800,"height":600}}`))
		case "pages":
			_, _ = w.Write([]byte(`{"session_id":"session","selected_page_id":"page","pages":[{"session_id":"session","page_id":"page","page_revision":2,"viewport_id":"viewport","url":"http://127.0.0.1:3000/","title":"Start","width":800,"height":600,"loading":true}]}`))
		default:
			_, _ = w.Write([]byte(`{"session_id":"session","released":true}`))
		}
	})
	call := func(p control.Principal, method string, params any) (any, error) {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		return e.sched.CallDevelopment(t.Context(), run.ID, p, method, raw, func() error { return nil })
	}
	assistant := control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}
	person := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	surface := protocol.DevSurface{Kind: "browser", ID: "browser", Incarnation: "session"}
	runParams := protocol.DevRunParams{RunID: string(run.ID)}
	held, err := call(assistant, protocol.MethodDevControlAcquire, protocol.DevControlAcquireParams{DevControlStatusParams: protocol.DevControlStatusParams{DevRunParams: runParams, Surface: surface}, ControlSessionID: "card"})
	if err != nil {
		t.Fatal(err)
	}
	fence := held.(protocol.DevControlAcquireResult).Controller.DevControlFence
	navigated := make(chan struct{})
	go func() {
		defer close(navigated)
		if _, err := call(assistant, protocol.MethodDevBrowserNavigate, protocol.DevBrowserNavigateParams{
			DevBrowserPageTarget: protocol.DevBrowserPageTarget{DevBrowserTarget: protocol.DevBrowserTarget{DevRunParams: runParams, SessionID: "session"}, PageID: "page", PageRevision: 2},
			DevControlFence:      fence, URL: "http://127.0.0.1:3000/slow", TimeoutMS: 30000,
		}); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-loading:
	case <-time.After(10 * time.Second):
		t.Fatal("the navigate did not reach the browser")
	}

	answers := make(chan error, 2)
	go func() {
		result, err := call(person, protocol.MethodDevBrowserPages, protocol.DevBrowserPagesParams{DevBrowserTarget: protocol.DevBrowserTarget{DevRunParams: runParams, SessionID: "session"}})
		if err == nil && !result.(protocol.DevBrowserPagesResult).Pages[0].Loading {
			err = errors.New("the page does not read as loading")
		}
		answers <- err
	}()
	go func() {
		status, err := call(person, protocol.MethodDevControlStatus, protocol.DevControlStatusParams{DevRunParams: runParams, Surface: surface})
		if err == nil && status.(protocol.DevControlStatusResult).Controller.Kind != "assistant" {
			err = errors.New("the holder is not the Assistant")
		}
		answers <- err
	}()
	for range 2 {
		select {
		case err := <-answers:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			close(loaded)
			t.Fatal("a read waited for the loading step")
		}
	}

	taken := make(chan time.Time, 1)
	go func() {
		if _, err := call(person, protocol.MethodDevControlAcquire, protocol.DevControlAcquireParams{DevControlStatusParams: protocol.DevControlStatusParams{DevRunParams: runParams, Surface: surface},
			ControlSessionID: "tab", Takeover: true, ExpectedGeneration: fence.ControlGeneration}); err != nil {
			t.Error(err)
		}
		taken <- time.Now()
	}()
	select {
	case <-taken:
		t.Fatal("the takeover landed while the page loaded")
	case <-time.After(300 * time.Millisecond):
	}
	close(loaded)
	<-navigated
	if landed := <-taken; landed.Before(<-pageLoaded) {
		t.Fatal("the takeover landed before the page loaded")
	}
}
