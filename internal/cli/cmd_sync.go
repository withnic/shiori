package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/gitclient"
	"shiori/internal/shared/pathutil"
)

func runSync(args []string, deps Deps) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.Usage = func() {}

	full := fs.Bool("full", false, "rebuild the full index")
	staged := fs.Bool("staged", false, "sync only git staged files")

	positional, err := ParseInterspersed(fs, args, deps.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printSyncUsage(deps.Stdout)
			return nil
		}
		return err
	}
	if len(positional) > 0 {
		return apperr.InvalidArgs("sync does not accept positional arguments")
	}
	if *full && *staged {
		return apperr.InvalidArgs("--full and --staged cannot be used together")
	}

	gc := gitclient.New()
	repoRoot, err := pathutil.ResolveRepoRoot(deps.WorkDir, gc)
	if err != nil {
		return err
	}

	repo := index.NewFSRepository(repoRoot, gc, deps.Clock, deps.Sleeper)
	svc := index.NewSyncService(repo, index.NewParserRegistry(), deps.Clock)

	report, err := svc.Sync(context.Background(), index.SyncOptions{
		Full:   *full,
		Staged: *staged,
	})
	if err != nil {
		return err
	}

	for _, w := range report.Warnings {
		fmt.Fprintln(deps.Stderr, w)
	}
	fmt.Fprintf(deps.Stdout, "shiori: synced added=%d updated=%d removed=%d files=%d symbols=%d\n",
		report.Added, report.Updated, report.Removed, report.TotalFiles, report.TotalSymbols)
	return nil
}

func printSyncUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: shiori sync [--full | --staged]

Synchronize the coordinate index (.shiori/index.tsv and .shiori/manifest.json).

Options:
  --full      Rebuild the full index by re-parsing all files
  --staged    Synchronize only Git staged files
  -h, --help  Show this help message
`)
}
