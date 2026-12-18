//go:build !linux

package scheduler

import "errors"

var errInstallUnlinkable = errors.New("the install cannot be linked")

type linkFunc func(oldDirFD int, oldName string, newDirFD int, newName string, flags int) error

func (s *Scheduler) link() linkFunc { return s.linkat }

func linkTree(string, string, []string, linkFunc) error {
	return errors.New("linking an agent's install needs a Linux host")
}
