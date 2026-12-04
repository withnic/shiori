package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
)

// Version is the CLI version string, overridable via -ldflags.
var Version = "dev"

// Deps holds injectable runtime dependencies for CLI execution.
type Deps struct {
	WorkDir string
	Stdout  io.Writer
	Stderr  io.Writer
	Clock   clock.Clock
	Sleeper clock.Sleeper
}

func (d Deps) withDefaults() Deps {
	if d.Stdout == nil {
		d.Stdout = io.Discard
	}
	if d.Stderr == nil {
		d.Stderr = io.Discard
	}
	if d.Clock == nil {
		d.Clock = clock.RealClock{}
	}
	if d.Sleeper == nil {
		d.Sleeper = clock.RealSleeper{}
	}
	return d
}

// Run executes the shiori CLI with the given arguments and dependencies,
// returning the process exit code.
func Run(args []string, deps Deps) int {
	deps = deps.withDefaults()

	if len(args) == 0 {
		printUsage(deps.Stderr)
		return writeError(deps.Stderr, apperr.InvalidArgs("missing subcommand"))
	}

	first := args[0]
	switch first {
	case "-h", "--help", "help":
		printUsage(deps.Stdout)
		return apperr.ExitOK
	case "--version":
		fmt.Fprintf(deps.Stdout, "shiori %s\n", Version)
		return apperr.ExitOK
	}

	if strings.HasPrefix(first, "-") {
		return writeError(deps.Stderr, apperr.InvalidArgs("unknown flag: "+first))
	}

	subArgs := args[1:]
	var err error
	switch first {
	case "init":
		err = runInit(subArgs, deps)
	case "sync":
		err = runSync(subArgs, deps)
	case "find":
		err = runFind(subArgs, deps)
	case "slice":
		err = runSlice(subArgs, deps)
	case "grep", "doctor":
		err = runStub(first, subArgs, deps)
	default:
		err = apperr.InvalidArgs("unknown subcommand: " + first)
	}
	return writeError(deps.Stderr, err)
}

func runStub(name string, args []string, deps Deps) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Usage = func() {}
	if _, err := ParseInterspersed(fs, args, deps.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(deps.Stdout)
			return nil
		}
		return err
	}
	return apperr.InvalidArgs(name + " is not implemented yet")
}

// ParseInterspersed parses flags and positional arguments in any order using
// the standard flag.FlagSet. Arguments after "--" are always treated as
// positional arguments. Unknown flags or invalid values return E_INVALID_ARGS.
func ParseInterspersed(fs *flag.FlagSet, args []string, stderr io.Writer) ([]string, error) {
	if stderr != nil {
		fs.SetOutput(stderr)
	} else {
		fs.SetOutput(io.Discard)
	}

	var positional []string
	remaining := args
	for len(remaining) > 0 {
		if remaining[0] == "--" {
			positional = append(positional, remaining[1:]...)
			break
		}
		if err := fs.Parse(remaining); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, flag.ErrHelp
			}
			return nil, apperr.InvalidArgs(err.Error())
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		consumed := len(remaining) - len(rest)
		if consumed > 0 && terminatedByDoubleDash(fs, remaining[:consumed]) {
			positional = append(positional, rest...)
			break
		}
		positional = append(positional, rest[0])
		remaining = rest[1:]
	}
	return positional, nil
}

type boolFlag interface {
	IsBoolFlag() bool
}

func terminatedByDoubleDash(fs *flag.FlagSet, consumed []string) bool {
	for i := 0; i < len(consumed); i++ {
		arg := consumed[i]
		if arg == "--" {
			return true
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			continue
		}
		name := strings.TrimPrefix(arg, "--")
		if name == arg {
			name = strings.TrimPrefix(arg, "-")
		}
		if strings.ContainsRune(name, '=') {
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			continue
		}
		if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
			continue
		}
		// Non-bool flag without '=' consumes the next argument as its value.
		i++
	}
	return false
}

func writeError(stderr io.Writer, err error) int {
	if err == nil {
		return apperr.ExitOK
	}
	var appErr *apperr.AppError
	if errors.As(err, &appErr) {
		fmt.Fprintln(stderr, appErr.Error())
		return appErr.ExitCode()
	}
	fmt.Fprintf(stderr, "%s: %v\n", apperr.CodeIOFailure, err)
	return apperr.ExitIOFailure
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: shiori <command> [arguments]

Commands:
  init      Initialize .shiori index and optional hooks
  sync      Synchronize coordinate index
  find      Search symbols in the coordinate index
  slice     Extract a line range from a file
  grep      Search text safely across the repository
  doctor    Diagnose repository and index health

Options:
  -h, --help     Show this help message
  --version      Show shiori version
`)
}
