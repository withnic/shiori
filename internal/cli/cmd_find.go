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

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	query := strings.Join(positional, " ")
	opts := find.FindOptions{
		Query:      query,
		Langs:      splitCSVFlag(*langCSV, visited["lang"]),
		Kinds:      splitCSVFlag(*kindCSV, visited["kind"]),
		PathPrefix: *pathPrefix,
		Limit:      *limit,
		NoSync:     *noSync,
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
		fmt.Fprintf(deps.Stderr, "shiori: 0 matches for \"%s\". Try broader keywords or 'shiori grep %s'.\n", query, query)
		return nil
	}

	for _, entry := range res.Entries {
		fmt.Fprintln(deps.Stdout, index.FormatSymbolLine(entry))
	}

	if res.Truncated {
		fmt.Fprintf(deps.Stderr, "... (truncated: showing %d of %d matches. Narrow with --path, --lang, or --kind)\n",
			len(res.Entries), res.TotalMatches)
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
	fmt.Fprint(w, `Usage: shiori find <query...> [--lang <csv>] [--kind <csv>] [--path <prefix>] [--limit 30] [--no-sync]

Search symbols in the coordinate index (.shiori/index.tsv).
Runs Lazy Sync before searching unless --no-sync is specified.

Options:
  --lang <csv>      Filter by language (go, ts, js, rs)
  --kind <csv>      Filter by symbol kind (func, method, struct, ...)
  --path <prefix>   Filter by repository-relative path prefix
  --limit <int>     Maximum number of results to display (1-100, default 30)
  --no-sync         Skip lazy sync and search the existing index directly
  -h, --help        Show this help message
`)
}
