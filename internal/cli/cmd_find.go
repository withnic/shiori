package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"shiori/internal/features/find"
	"shiori/internal/features/index"
	"shiori/internal/features/slice"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/gitclient"
	"shiori/internal/shared/pathutil"
)

type indexSourceAdapter struct {
	svc    *index.SyncService
	stderr io.Writer
}

func (a indexSourceAdapter) Sync(ctx context.Context) error {
	report, err := a.svc.Sync(ctx, index.SyncOptions{Lazy: true})
	if err != nil {
		return err
	}
	if report.LockTimedOut {
		return apperr.LockTimeout("index is locked by another process")
	}
	for _, w := range report.Warnings {
		fmt.Fprintln(a.stderr, w)
	}
	return nil
}

func (a indexSourceAdapter) Load(ctx context.Context) ([]index.SymbolEntry, error) {
	return a.svc.Load(ctx)
}

func runFind(args []string, deps Deps) error {
	fs := flag.NewFlagSet("find", flag.ContinueOnError)
	fs.Usage = func() {}

	langCSV := fs.String("lang", "", "comma-separated languages (go,ts,js,rs)")
	kindCSV := fs.String("kind", "", "comma-separated symbol kinds")
	pathPrefix := fs.String("path", "", "repository-relative path prefix")
	limit := fs.Int("limit", find.DefaultLimit, "maximum number of results (1-100)")
	noSync := fs.Bool("no-sync", false, "skip lazy sync before searching")
	includeTests := fs.Bool("include-tests", false, "include test files in results")
	readCount := fs.Int("read", 0, "inline-expand code for top N matched symbols (0-10)")
	maxLines := fs.Int("max-lines", find.DefaultReadMaxLines, "maximum lines expanded per symbol with --read (1-250)")

	positional, err := ParseInterspersed(fs, args, deps.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printFindUsage(deps.Stdout)
			return nil
		}
		return err
	}
	if len(positional) == 0 {
		return apperr.InvalidArgs("find requires a query argument")
	}
	if *readCount < 0 || *readCount > find.MaxRead {
		return apperr.InvalidArgs(fmt.Sprintf("--read must be between 0 and %d, got %d", find.MaxRead, *readCount))
	}
	if *maxLines < 1 || *maxLines > find.MaxReadMaxLines {
		return apperr.InvalidArgs(fmt.Sprintf("--max-lines must be between 1 and %d, got %d", find.MaxReadMaxLines, *maxLines))
	}

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	query := strings.Join(positional, " ")
	opts := find.FindOptions{
		Query:        query,
		Langs:        splitCSVFlag(*langCSV, visited["lang"]),
		Kinds:        splitCSVFlag(*kindCSV, visited["kind"]),
		PathPrefix:   *pathPrefix,
		Limit:        *limit,
		NoSync:       *noSync,
		IncludeTests: *includeTests,
	}

	gc := gitclient.New()
	repoRoot, err := pathutil.ResolveRepoRoot(deps.WorkDir, gc)
	if err != nil {
		return err
	}

	repo := index.NewFSRepository(repoRoot, gc, deps.Clock, deps.Sleeper)
	syncSvc := index.NewSyncService(repo, index.NewParserRegistry(), deps.Clock)
	findSvc := find.NewService(indexSourceAdapter{svc: syncSvc, stderr: deps.Stderr})

	res, err := findSvc.Find(context.Background(), opts)
	if err != nil {
		return err
	}

	for _, w := range res.Warnings {
		fmt.Fprintln(deps.Stderr, w)
	}

	if res.TotalMatches == 0 {
		if res.ExcludedTests > 0 {
			fmt.Fprintf(deps.Stderr, "shiori: 0 matches for \"%s\" (%d test matches hidden; pass --include-tests to include tests).\n", query, res.ExcludedTests)
		} else {
			fmt.Fprintf(deps.Stderr, "shiori: 0 matches for \"%s\". Try broader keywords or 'shiori grep %s'.\n", query, query)
		}
		return nil
	}

	for _, entry := range res.Entries {
		fmt.Fprintln(deps.Stdout, index.FormatSymbolLine(entry))
	}

	if res.Truncated {
		fmt.Fprintf(deps.Stderr, "... (truncated: showing %d of %d matches. Narrow with --path, --lang, or --kind)\n",
			len(res.Entries), res.TotalMatches)
	}

	if *readCount > 0 {
		sliceSvc := slice.NewService(slice.NewFSRepository(repoRoot))
		n := min(*readCount, len(res.Entries))
		for i := 0; i < n; i++ {
			e := res.Entries[i]
			reqEnd := e.EndLine
			capped := false
			if reqEnd-e.StartLine+1 > *maxLines {
				reqEnd = e.StartLine + *maxLines - 1
				capped = true
			}
			fmt.Fprintln(deps.Stdout)
			fmt.Fprintf(deps.Stdout, "=== %s:%d-%d (%dL) ===\n", e.RelPath, e.StartLine, reqEnd, e.TotalLines)
			sr, sliceErr := sliceSvc.Slice(slice.SliceRequest{
				File:      e.RelPath,
				StartLine: e.StartLine,
				EndLine:   reqEnd,
			})
			if sliceErr != nil {
				fmt.Fprintf(deps.Stdout, "(skipped: %v)\n", sliceErr)
				continue
			}
			for _, line := range sr.Lines {
				fmt.Fprintf(deps.Stdout, "%d: %s\n", line.LineNum, line.Content)
			}
			if capped {
				remaining := e.EndLine - reqEnd
				fmt.Fprintf(deps.Stdout, "... (%d more lines; run 'shiori slice %s %d-%d')\n",
					remaining, e.RelPath, reqEnd+1, e.EndLine)
			}
		}
	}
	return nil
}

func splitCSVFlag(raw string, wasSet bool) []string {
	if !wasSet {
		return nil
	}
	if raw == "" {
		return []string{""}
	}
	return strings.Split(raw, ",")
}

func printFindUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: shiori find <query...> [--lang <csv>] [--kind <csv>] [--path <prefix>] [--limit 30] [--read N] [--max-lines 60] [--include-tests] [--no-sync]

Search symbols in the coordinate index (.shiori/index.tsv).
Test files are excluded by default; pass --include-tests to include them.
Runs Lazy Sync before searching unless --no-sync is specified.

Options:
  --lang <csv>      Filter by language (go, ts, js, rs)
  --kind <csv>      Filter by symbol kind (func, method, struct, ...)
  --path <prefix>   Filter by repository-relative path prefix
  --limit <int>     Maximum number of results to display (1-100, default 30)
  --read <int>      Inline-expand code for top N matched symbols (0-10, default 0)
  --max-lines <int> Maximum lines expanded per symbol with --read (1-250, default 60)
  --include-tests   Include test files (*_test.go, *.test.ts, etc.) in results
  --no-sync         Skip lazy sync and search the existing index directly
  -h, --help        Show this help message
`)
}
