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

func runInit(args []string, deps Deps) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.Usage = func() {}

	withAgentRules := fs.Bool("with-agent-rules", false, "create AGENTS.md if it does not exist")

	positional, err := ParseInterspersed(fs, args, deps.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printInitUsage(deps.Stdout)
			return nil
		}
		return err
	}
	if len(positional) > 0 {
		return apperr.InvalidArgs("init does not accept positional arguments")
	}

	gc := gitclient.New()
	repoRoot, err := pathutil.ResolveRepoRoot(deps.WorkDir, gc)
	if err != nil {
		return err
	}

	repo := index.NewFSRepository(repoRoot, gc, deps.Clock, deps.Sleeper)
	syncSvc := index.NewSyncService(repo, index.NewParserRegistry(), deps.Clock)
	initSvc := index.NewInitService(repo, syncSvc)

	report, err := initSvc.Init(context.Background(), index.InitOptions{
		WithAgentRules: *withAgentRules,
	})
	if err != nil {
		return err
	}

	if report.GitignoreManualNotice != "" {
		fmt.Fprintln(deps.Stderr, report.GitignoreManualNotice)
	}
	if report.HookManualNotice != "" {
		fmt.Fprintln(deps.Stderr, report.HookManualNotice)
	}

	gitignoreState := "already registered"
	if report.GitignoreSkipped {
		gitignoreState = "skipped (existing .gitignore is a symlink)"
	} else if report.GitignoreUpdated {
		gitignoreState = "updated"
	}

	fmt.Fprintf(deps.Stdout, "shiori: initialized files=%d symbols=%d\n", report.TotalFiles, report.TotalSymbols)
	fmt.Fprintf(deps.Stdout, "  .gitignore: %s\n", gitignoreState)
	fmt.Fprintf(deps.Stdout, "  pre-commit hook: %s\n", report.HookMessage)
	if *withAgentRules {
		if report.AgentRulesCreated {
			fmt.Fprintln(deps.Stdout, "  AGENTS.md: created")
		} else if report.AgentRulesExisted {
			fmt.Fprintln(deps.Stdout, "  AGENTS.md: already exists (unchanged)")
		}
	}
	fmt.Fprintln(deps.Stdout)
	fmt.Fprint(deps.Stdout, report.AgentRulesSnippet)
	fmt.Fprintln(deps.Stdout)
	fmt.Fprint(deps.Stdout, report.HookGuide)
	return nil
}

func printInitUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: shiori init [--with-agent-rules]

Initialize .shiori/ index, register .shiori/ in .gitignore, and configure the Git pre-commit hook.

Options:
  --with-agent-rules  Create AGENTS.md with shiori rules if it does not already exist
  -h, --help          Show this help message
`)
}
