package main

import (
	"os"

	"github.com/3xDevOps/cloudfield/internal/carry/endpoint"
	"github.com/3xDevOps/cloudfield/internal/envname"
)

// carryHook is the pre-receive hook of a carried session's repository on
// this server: git runs it, and it hands the push to the serving process.
func carryHook() int {
	return endpoint.RunHook(os.Stdin, os.Stderr, envname.Getenv)
}
