package main

import (
	"fmt"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/draftinstall"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

func checkWorkerSandbox(images *vmimage.Store, ref, configID string) error {
	base, err := images.LookupBase(ref)
	if err != nil {
		return fmt.Errorf("host serve: look up the installed sandbox image %q: %w", ref, err)
	}
	if base.ID != configID {
		return fmt.Errorf("host serve: sandbox image %q has config ID %q, expected %q", ref, base.ID, configID)
	}
	user, err := harness.ResolveUser(base.Config.User)
	if err != nil {
		return fmt.Errorf("host serve: sandbox image %q: %w", ref, err)
	}
	if user != draftinstall.User {
		return fmt.Errorf("host serve: sandbox image %q runs as %s, expected %s", ref, user, draftinstall.User)
	}
	info, err := os.Lstat(base.Path)
	if err != nil {
		return fmt.Errorf("host serve: check the base disk of sandbox image %q: %w", ref, err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("host serve: sandbox image %q needs a nonempty regular file at %s", ref, base.Path)
	}
	return nil
}
