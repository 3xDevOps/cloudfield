package main

import (
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/carry/endpoint"
)

// carryHook is the pre-receive hook of a carried session's repository on
// this server: git runs it, and it hands the push to the serving process.
func carryHook() int {
	return endpoint.RunHook(os.Stdin, os.Stderr, os.Getenv)
}
