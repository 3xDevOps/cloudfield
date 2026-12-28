package main

import (
	"reflect"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/testhome"
)

func TestUnlinkOneSavedServer(t *testing.T) {
	testhome.Isolate(t)
	cfg := cli.Config{
		Addr: "home:2222", GUIServer: "lab", Repo: "/src/home",
		Links: []cli.NamedLink{{Name: "lab", Addr: "lab:2222"}, {Name: "dev", Addr: "dev:2222"}},
		Repos: []cli.LinkedRepo{{WorkspaceID: "project", Path: "/src/project"}},
	}
	if err := cli.Save(cfg); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"unlink"}, {"unlink", "missing"}, {"unlink", "dev", "lab"}} {
		if err := dispatch(args); err == nil {
			t.Fatalf("%v succeeded", args)
		}
	}
	out, err := captureStdout(t, func() error { return dispatch([]string{"unlink", "lab"}) })
	if err != nil || out != "Removed saved link \"lab\" from this computer.\n" {
		t.Fatalf("unlink = %q, %v", out, err)
	}
	cfg.GUIServer, cfg.Links = "", cfg.Links[1:]
	if saved, loadErr := cli.Load(); loadErr != nil || !reflect.DeepEqual(saved, cfg) {
		t.Fatalf("saved = %+v, %v, want %+v", saved, loadErr, cfg)
	}
}
