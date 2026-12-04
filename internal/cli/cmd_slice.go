package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"shiori/internal/features/slice"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/gitclient"
	"shiori/internal/shared/pathutil"
)

func runSlice(args []string, deps Deps) error {
	fs := flag.NewFlagSet("slice", flag.ContinueOnError)
	fs.Usage = func() {}

	contextLines := fs.Int("context", 0, "number of extra lines before and after range (0-20)")
	force := fs.Bool("force", false, "bypass the 250-line and 80-line all limits")

	positional, err := ParseInterspersed(fs, args, deps.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printSliceUsage(deps.Stdout)
			return nil
		}
		return err
	}
	if len(positional) != 2 {
		return apperr.InvalidArgs("slice requires exactly 2 positional arguments: <file> <start>-<end>|all")
	}

	all, startLine, endLine, err := slice.ParseRange(positional[1])
	if err != nil {
		return err
	}

	gc := gitclient.New()
	repoRoot, err := pathutil.ResolveRepoRoot(deps.WorkDir, gc)
	if err != nil {
		return err
	}

	repo := slice.NewFSRepository(repoRoot)
	svc := slice.NewService(repo)

	res, err := svc.Slice(slice.SliceRequest{
		File:      positional[0],
		All:       all,
		StartLine: startLine,
		EndLine:   endLine,
		Context:   *contextLines,
		Force:     *force,
	})
	if err != nil {
		return err
	}

	for _, line := range res.Lines {
		fmt.Fprintf(deps.Stdout, "%d: %s\n", line.LineNum, line.Content)
	}
	return nil
}

func printSliceUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: shiori slice <file> <start>-<end>|all [--context N] [--force]

Extract a line range from a repository file with line numbers.
Paths are resolved relative to the repository root.

Options:
  --context <int>  Include N surrounding context lines (0-20, default 0)
  --force          Bypass the 250-line slice limit and 80-line 'all' limit
  -h, --help       Show this help message
`)
}
