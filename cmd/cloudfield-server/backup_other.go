//go:build !linux

package main

import (
	"errors"
	"io"
)

func recoveryCommand(string, []string, io.Writer) error {
	return errors.New("backup and restore require Linux")
}
