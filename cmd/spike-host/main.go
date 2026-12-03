package main

import (
	"fmt"
	"os"

	"github.com/3xDevOps/cloudfield/internal/spike"
)

func main() {
	if err := spike.HostMain(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "spike-host:", err)
		os.Exit(1)
	}
}
