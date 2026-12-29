//go:build !linux

package main

import (
	"errors"
	"io"
)

func writeTmpImage(string, io.Writer) error { return errors.ErrUnsupported }
