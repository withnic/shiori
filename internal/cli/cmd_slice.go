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
	if len(positional) == 0 {
		return apperr.InvalidArgs("slice requires <file> <start>-<end>|all or one or more <file>:<start>-<end>|all specs")
	}

	type sliceTarget struct {
		file      string
		all       bool
		startLine int
		endLine   int
	}

	var targets []sliceTarget
	batchMode := false

	// Classic two-argument form: shiori slice <file> <start>-<end>|all
	if len(positional) == 2 {
		if all, startLine, endLine, rangeErr := slice.ParseRange(positional[1]); rangeErr == nil {
			if _, _, _, _, specErr := slice.ParseSpec(positional[0]); specErr != nil {
				targets = append(targets, sliceTarget{
					file:      positional[0],
					all:       all,
					startLine: startLine,
					endLine:   endLine,
				})
			}
		}
	}

	// Batch form: shiori slice <file>:<range> [<file2>:<range2> ...]
	if len(targets) == 0 {
		batchMode = true
		for _, arg := range positional {
			file, all, startLine, endLine, specErr := slice.ParseSpec(arg)
			if specErr != nil {
				if len(positional) == 2 {
					// Preserve clear range error message when user tried classic 2-arg form.
					if _, _, _, rangeErr := slice.ParseRange(positional[1]); rangeErr != nil {
						return rangeErr
					}
				}
				return specErr
			}
			targets = append(targets, sliceTarget{
				file:      file,
				all:       all,
				startLine: startLine,
				endLine:   endLine,
			})
		}
	}

	gc := gitclient.New()
	repoRoot, err := pathutil.ResolveRepoRoot(deps.WorkDir, gc)
	if err != nil {
		return err
	}

	repo := slice.NewFSRepository(repoRoot)
	svc := slice.NewService(repo)

	for i, t := range targets {
		res, err := svc.Slice(slice.SliceRequest{
			File:      t.file,
			All:       t.all,
			StartLine: t.startLine,
			EndLine:   t.endLine,
			Context:   *contextLines,
			Force:     *force,
		})
		if err != nil {
			return err
		}

		if batchMode {
			if i > 0 {
				fmt.Fprintln(deps.Stdout)
			}
			if len(res.Lines) > 0 {
				fmt.Fprintf(deps.Stdout, "=== %s:%d-%d (%dL) ===\n",
					res.RelPath, res.Lines[0].LineNum, res.Lines[len(res.Lines)-1].LineNum, res.TotalLines)
			} else {
				fmt.Fprintf(deps.Stdout, "=== %s (%dL) ===\n", res.RelPath, res.TotalLines)
			}
		}
		for _, line := range res.Lines {
			fmt.Fprintf(deps.Stdout, "%d: %s\n", line.LineNum, line.Content)
		}
	}
	return nil
}

func printSliceUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: shiori slice <file> <start>-<end>|all [--context N] [--force]
       shiori slice <file>:<start>-<end>|all [...] [--context N] [--force]

Extract one or more line ranges from repository files with line numbers.
Paths are resolved relative to the repository root.

Options:
  --context <int>  Include N surrounding context lines (0-20, default 0)
  --force          Bypass the 250-line slice limit and 80-line 'all' limit
  -h, --help       Show this help message
`)
}
