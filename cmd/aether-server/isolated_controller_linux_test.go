//go:build isolatedworker

package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/server"
)

func TestIsolatedControllerStartup(t *testing.T) {
	for _, c := range [][2]string{{"", ""}, {"1", ""}, {"", "1"}} {
		t.Setenv(workerPreviewEnv, c[0])
		t.Setenv(workerSessionsEnv, c[1])
		_, err := startIsolatedController(t.Context(), server.Config{}, fleetlink.Endpoint{}, server.WorkerSessions{})
		if err == nil || !strings.Contains(err.Error(), "disabled") {
			t.Fatalf("switches %q: %v", c, err)
		}
	}
	t.Setenv(workerPreviewEnv, "1")
	t.Setenv(workerSessionsEnv, "1")
	for _, addr := range []string{"", ":2222", "0.0.0.0:2222", "203.0.113.1:2222"} {
		_, err := startIsolatedController(t.Context(), server.Config{Addr: addr}, fleetlink.Endpoint{}, server.WorkerSessions{})
		if err == nil || !strings.Contains(err.Error(), "private IPv4") {
			t.Fatalf("address %q: %v", addr, err)
		}
	}
}

func TestIsolatedControllerEvidence(t *testing.T) {
	sum, err := fleetlink.BinarySHA256()
	if err != nil {
		t.Fatal(err)
	}
	endpoint := func(port, pin string) fleetlink.Endpoint {
		return fleetlink.Endpoint{URL: "https://10.0.0.1:" + port, Pin: "sha256:" + strings.Repeat(pin, 42) + "A"}
	}
	fleet := endpoint("8443", "A")
	missing := errors.New("missing report")
	var secondErr error
	s := server.WorkerSessions{
		Reader: endpoint("8444", "B"), Service: endpoint("8445", "C"),
		HoldPath: "/hold", FinalizePath: "/finalize", Mark: func(context.Context) error { return errors.New("held") },
		StateDir: "data", StateTarget: "/data",
		Build: &server.WorkerBuild{
			Artifact: sum, Eligible: []string{"one", "two"},
			Fleet: func(context.Context) (string, error) { return sum, nil },
			Worker: func(_ context.Context, worker string) (server.WorkerEvidence, error) {
				if worker == "two" && secondErr != nil {
					return server.WorkerEvidence{}, secondErr
				}
				return server.WorkerEvidence{Build: sum, StateDir: "data", StateTarget: "/data"}, nil
			},
		},
	}
	if err := checkControllerWorkers(t.Context(), fleet, s); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*server.WorkerSessions){
		"fleet placement":  func(c *server.WorkerSessions) { c.Service.URL = fleet.URL },
		"shared pin":       func(c *server.WorkerSessions) { c.Reader.Pin = c.Service.Pin },
		"release":          func(c *server.WorkerSessions) { c.Mark = nil },
		"replacement":      func(c *server.WorkerSessions) { c.Replace = &server.WorkerReplace{} },
		"one step":         func(c *server.WorkerSessions) { c.HoldPath = "" },
		"build":            func(c *server.WorkerSessions) { c.Build = nil },
		"root":             func(c *server.WorkerSessions) { c.StateTarget = "/" },
		"missing worker":   func(c *server.WorkerSessions) { b := *c.Build; b.Eligible = nil; c.Build = &b },
		"duplicate worker": func(c *server.WorkerSessions) { b := *c.Build; b.Eligible = []string{"one", "one"}; c.Build = &b },
		"layout":           func(c *server.WorkerSessions) { c.StateTarget = "/other" },
	} {
		c := s
		change(&c)
		if err := checkControllerWorkers(t.Context(), fleet, c); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	secondErr = missing
	if err := checkControllerWorkers(t.Context(), fleet, s); !errors.Is(err, missing) {
		t.Fatalf("second worker: %v", err)
	}
}

func TestIsolatedControllerLimits(t *testing.T) {
	const team = "taaaaaaaaaaaa"
	status := operator.Status{Snapshot: operator.Snapshot{TeamID: team}, SignedSeq: 1}
	if !currentTeamLimits(status, team) {
		t.Fatal("current signed limits refused")
	}
	for name, edit := range map[string]func(*operator.Status){
		"missing":     func(s *operator.Status) { s.SignedSeq = 0 },
		"paused":      func(s *operator.Status) { s.Compute = "paused" },
		"stale":       func(s *operator.Status) { s.Stale = true },
		"unsupported": func(s *operator.Status) { s.Unsupported = true },
		"other team":  func(s *operator.Status) { s.TeamID = "tbbbbbbbbbbbb" },
	} {
		s := status
		edit(&s)
		if currentTeamLimits(s, team) {
			t.Errorf("accepted %s", name)
		}
	}
}
