package main

import (
	"io"
	"os"
	"sync/atomic"

	"golang.org/x/term"
)

// stdinRead reports that this process consumed standard input, which a
// second run of the command would find empty.
var stdinRead atomic.Bool

// stdin is os.Stdin for every command that reads it: a read sets stdinRead.
var stdin fdReader = stdinReader{}

type fdReader interface {
	io.Reader
	Fd() uintptr
}

type stdinReader struct{}

func (stdinReader) Read(p []byte) (int, error) {
	stdinRead.Store(true)
	return os.Stdin.Read(p)
}

func (stdinReader) Fd() uintptr { return os.Stdin.Fd() }

// readHidden reads a line from the terminal at fd without echo.
var readHidden = func(fd int) ([]byte, error) {
	stdinRead.Store(true)
	return term.ReadPassword(fd)
}
