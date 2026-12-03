package main

import (
	"fmt"
	"os"

	"github.com/3xDevOps/cloudfield/internal/spike"
)

func main() {
	if err := spike.PrimaryMain(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "spike-primary:", err)
		os.Exit(1)
	}
}
