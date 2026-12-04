package main

import (
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/egress"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
)

func TestAPushedEgressListReachesTheHostsProxy(t *testing.T) {
	pushed := egress.NewPushed()
	pushed.LinkUp()
	e := pushedEgress{pushed}
	version, err := e.Set(&hostpb.EgressRequest{RunId: "run-a", Generation: 2, Version: 5, WorkspaceId: "ws-a", Hosts: []string{"example.com"}})
	if err != nil || version != 5 {
		t.Fatalf("set = %d, %v", version, err)
	}
	run, err := pushed.GetRun(t.Context(), "run-a")
	if err != nil || run.WorkspaceID != "ws-a" || run.Permission == domain.PermissionIsolated {
		t.Fatalf("run = %+v, %v", run, err)
	}
	ws, err := pushed.GetWorkspace(t.Context(), "ws-a")
	if err != nil || !ws.Environment.Egress.On || !slices.Equal(ws.Environment.Egress.Hosts, []string{"example.com"}) {
		t.Fatalf("workspace = %+v, %v", ws, err)
	}
	if _, err = e.Set(&hostpb.EgressRequest{RunId: "run-b", Generation: 1, Version: 1, WorkspaceId: "ws-b", Isolated: true}); err != nil {
		t.Fatal(err)
	}
	if run, err = pushed.GetRun(t.Context(), "run-b"); err != nil || run.Permission != domain.PermissionIsolated {
		t.Fatalf("isolated run = %+v, %v", run, err)
	}
	e.Remove("run-a")
	if _, err = pushed.GetRun(t.Context(), "run-a"); err == nil {
		t.Error("a removed session's list still answers")
	}
}
