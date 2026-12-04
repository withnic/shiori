package main

import (
	"fmt"
	"os"

	"shiori/internal/cli"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
)

func main() {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: get working directory: %v\n", apperr.CodeIOFailure, err)
		os.Exit(apperr.ExitIOFailure)
	}
	code := cli.Run(os.Args[1:], cli.Deps{
		WorkDir: wd,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Clock:   clock.RealClock{},
		Sleeper: clock.RealSleeper{},
	})
	os.Exit(code)
}
