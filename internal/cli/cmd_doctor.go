package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"shiori/internal/features/doctor"
	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/gitclient"
	"shiori/internal/shared/pathutil"
)

func runDoctor(args []string, deps Deps) (int, error) {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.Usage = func() {}

	positional, err := ParseInterspersed(fs, args, deps.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printDoctorUsage(deps.Stdout)
			return apperr.ExitOK, nil
		}
		return apperr.ExitInvalidArgs, err
	}
	if len(positional) > 0 {
		return apperr.ExitInvalidArgs, apperr.InvalidArgs("doctor does not accept positional arguments")
	}

	gc := gitclient.New()
	repoRoot, err := pathutil.ResolveRepoRoot(deps.WorkDir, gc)
	if err != nil {
		return apperr.ExitIOFailure, err
	}

	docRepo := doctor.NewFSRepository(repoRoot, gc)
	idxRepo := index.NewFSRepository(repoRoot, gc, deps.Clock, deps.Sleeper)
	syncSvc := index.NewSyncService(idxRepo, index.NewParserRegistry(), deps.Clock)
	svc := doctor.NewService(docRepo, syncSvc)

	report, err := svc.Diagnose(context.Background())
	if err != nil {
		return apperr.ExitIOFailure, err
	}

	for _, item := range report.Items {
		fmt.Fprintf(deps.Stdout, "[%s] %s: %s\n", item.Status, item.Name, item.Detail)
	}
	return report.ExitCode, nil
}

func printDoctorUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: shiori doctor

Diagnose repository root, Git hook, .shiori/ index integrity, lock status,
and unsynced file count without modifying any files on disk.

Options:
  -h, --help  Show this help message
`)
}
