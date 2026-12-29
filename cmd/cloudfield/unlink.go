package main

import (
	"errors"
	"fmt"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
)

func init() {
	register(command{
		name:    "unlink",
		short:   "remove a named server link from this computer",
		usage:   "cloudfield unlink <name>",
		example: "cloudfield unlink lab",
		run:     runUnlink,
	})
}

func runUnlink(args []string) error {
	if len(args) != 1 || args[0] == "" {
		return errors.New(named("usage: cloudfield unlink <name>"))
	}
	cfg, err := cli.Saved()
	if err != nil {
		return err
	}
	name := args[0]
	i := slices.IndexFunc(cfg.Links, func(link cli.NamedLink) bool { return link.Name == name })
	if i < 0 {
		return fmt.Errorf("no saved server named %q. Check the name and try again", name)
	}
	cfg.Links = slices.Delete(cfg.Links, i, i+1)
	if cfg.GUIServer == name {
		cfg.GUIServer = ""
	}
	if err = cli.Save(cfg); err != nil {
		return err
	}
	fmt.Printf("Removed saved link %q from this computer.\n", name)
	return nil
}
