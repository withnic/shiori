package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"shiori/internal/features/find"
	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/gitclient"
	"shiori/internal/shared/pathutil"
)

func runOutline(args []string, deps Deps) error {
	fs := flag.NewFlagSet("outline", flag.ContinueOnError)
	fs.Usage = func() {}

	noSync := fs.Bool("no-sync", false, "skip lazy sync before reading the index")

	positional, err := ParseInterspersed(fs, args, deps.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printOutlineUsage(deps.Stdout)
			return nil
		}
		return err
	}
	if len(positional) != 1 {
		return apperr.InvalidArgs("outline requires exactly 1 positional argument: <file>")
	}

	gc := gitclient.New()
	repoRoot, err := pathutil.ResolveRepoRoot(deps.WorkDir, gc)
	if err != nil {
		return err
	}

	repo := index.NewFSRepository(repoRoot, gc, deps.Clock, deps.Sleeper)
	syncSvc := index.NewSyncService(repo, index.NewParserRegistry(), deps.Clock)
	findSvc := find.NewService(indexSourceAdapter{svc: syncSvc, stderr: deps.Stderr})

	res, err := findSvc.Outline(context.Background(), positional[0], *noSync)
	if err != nil {
		return err
	}

	for _, w := range res.Warnings {
		fmt.Fprintln(deps.Stderr, w)
	}

	fmt.Fprintf(deps.Stdout, "%s (%dL, %d symbols)\n", res.RelPath, res.TotalLines, len(res.Entries))
	for _, e := range res.Entries {
		fmt.Fprintf(deps.Stdout, "  %d-%d\t%s\t%s\n", e.StartLine, e.EndLine, e.Kind, e.Signature)
	}
	return nil
}

func printOutlineUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: shiori outline <file> [--no-sync]

List all indexed symbols (line ranges, kinds, and signatures) in a single file
without reading the file contents. Ideal for navigating large files before slicing.

Options:
  --no-sync    Skip lazy sync and read the existing index directly
  -h, --help   Show this help message
`)
}
