package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"shiori/internal/features/grep"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/gitclient"
	"shiori/internal/shared/pathutil"
)

func runGrep(args []string, deps Deps) error {
	fs := flag.NewFlagSet("grep", flag.ContinueOnError)
	fs.Usage = func() {}

	limit := fs.Int("limit", grep.DefaultLimit, "maximum number of matches (1-200)")
	maxCols := fs.Int("max-cols", grep.DefaultMaxCols, "maximum runes per line (20-1000)")
	contextLines := fs.Int("context", 0, "number of surrounding context lines per match (0-10)")
	includeTests := fs.Bool("include-tests", false, "include test files in results")

	positional, err := ParseInterspersed(fs, args, deps.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printGrepUsage(deps.Stdout)
			return nil
		}
		return err
	}
	if len(positional) < 1 || len(positional) > 2 {
		return apperr.InvalidArgs("grep requires 1 or 2 positional arguments: <pattern> [path]")
	}

	targetPath := ""
	if len(positional) == 2 {
		targetPath = positional[1]
	}

	gc := gitclient.New()
	repoRoot, err := pathutil.ResolveRepoRoot(deps.WorkDir, gc)
	if err != nil {
		return err
	}

	repo := grep.NewFSRepository(repoRoot)
	svc := grep.NewService(repo)

	res, err := svc.Grep(context.Background(), grep.GrepOptions{
		Pattern:      positional[0],
		Path:         targetPath,
		Limit:        *limit,
		MaxCols:      *maxCols,
		Context:      *contextLines,
		IncludeTests: *includeTests,
	})
	if err != nil {
		return err
	}

	if len(res.Matches) == 0 && res.ExcludedTests > 0 {
		fmt.Fprintf(deps.Stderr, "shiori: 0 matches for \"%s\" (%d test matches hidden; pass --include-tests to include tests).\n",
			positional[0], res.ExcludedTests)
		return nil
	}

	for i, m := range res.Matches {
		if *contextLines > 0 && i > 0 {
			fmt.Fprintln(deps.Stdout, "--")
		}
		for _, b := range m.Before {
			fmt.Fprintf(deps.Stdout, "%s:%d- %s\n", m.RelPath, b.LineNum, b.Content)
		}
		fmt.Fprintf(deps.Stdout, "%s:%d: %s\n", m.RelPath, m.LineNum, m.Content)
		for _, a := range m.After {
			fmt.Fprintf(deps.Stdout, "%s:%d- %s\n", m.RelPath, a.LineNum, a.Content)
		}
	}
	if res.Truncated {
		fmt.Fprintf(deps.Stderr, "... (truncated: showing %d of %d+ matches. Narrow with path or stricter pattern)\n",
			*limit, *limit)
	}
	return nil
}

func printGrepUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: shiori grep <pattern> [path] [--limit 50] [--max-cols 200] [--context N] [--include-tests]

Search text safely across the repository without external dependencies.
Test files are excluded by default unless --include-tests is set or a test file path is passed directly.
Paths are resolved relative to the repository root.

Options:
  --limit <int>     Maximum number of matches to display (1-200, default 50)
  --max-cols <int>  Maximum runes per output line (20-1000, default 200)
  --context <int>   Include N surrounding context lines per match (0-10, default 0)
  --include-tests   Include test files (*_test.go, *.test.ts, etc.) in results
  -h, --help        Show this help message
`)
}
