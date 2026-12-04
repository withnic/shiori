package cli

import (
	"bytes"
	"errors"
	"flag"
	"reflect"
	"strings"
	"testing"

	"shiori/internal/shared/apperr"
)

func TestParseInterspersedOrderIndependence(t *testing.T) {
	parse := func(args []string) (lang string, limit int, noSync bool, pos []string, err error) {
		fs := flag.NewFlagSet("find", flag.ContinueOnError)
		fs.StringVar(&lang, "lang", "", "language")
		fs.IntVar(&limit, "limit", 30, "limit")
		fs.BoolVar(&noSync, "no-sync", false, "no sync")
		var stderr bytes.Buffer
		pos, err = ParseInterspersed(fs, args, &stderr)
		return
	}

	l1, lim1, ns1, pos1, err1 := parse([]string{"--lang", "go", "--limit=10", "--no-sync", "VerifySession"})
	if err1 != nil {
		t.Fatalf("flags before positional failed: %v", err1)
	}
	l2, lim2, ns2, pos2, err2 := parse([]string{"VerifySession", "--lang", "go", "--limit", "10", "--no-sync"})
	if err2 != nil {
		t.Fatalf("flags after positional failed: %v", err2)
	}
	l3, lim3, ns3, pos3, err3 := parse([]string{"Verify", "--lang=go", "Session", "--no-sync", "--limit", "10"})
	if err3 != nil {
		t.Fatalf("interspersed flags failed: %v", err3)
	}

	if l1 != l2 || lim1 != lim2 || ns1 != ns2 || !reflect.DeepEqual(pos1, pos2) {
		t.Errorf("before vs after mismatch: (%q,%d,%v,%v) vs (%q,%d,%v,%v)",
			l1, lim1, ns1, pos1, l2, lim2, ns2, pos2)
	}
	if l3 != "go" || lim3 != 10 || !ns3 || !reflect.DeepEqual(pos3, []string{"Verify", "Session"}) {
		t.Errorf("interspersed unexpected: (%q,%d,%v,%v)", l3, lim3, ns3, pos3)
	}
}

func TestParseInterspersedDoubleDash(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantPos []string
		wantFlg string
		wantLim int
	}{
		{
			name:    "leading double dash",
			args:    []string{"--", "-x", "--unknown"},
			wantPos: []string{"-x", "--unknown"},
			wantFlg: "",
		},
		{
			name:    "flag then double dash then positional and dash arg",
			args:    []string{"--lang", "go", "--", "pos", "-x"},
			wantPos: []string{"pos", "-x"},
			wantFlg: "go",
		},
		{
			name:    "positional then double dash then dash arg",
			args:    []string{"first", "--", "-x", "second"},
			wantPos: []string{"first", "-x", "second"},
			wantFlg: "",
		},
		{
			name:    "double dash used as string flag value",
			args:    []string{"--lang", "--", "x", "--limit", "5"},
			wantPos: []string{"x"},
			wantFlg: "--",
			wantLim: 5,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			var lang string
			var limit int
			fs.StringVar(&lang, "lang", "", "")
			fs.IntVar(&limit, "limit", 0, "")
			var stderr bytes.Buffer
			pos, err := ParseInterspersed(fs, tc.args, &stderr)
			if err != nil {
				t.Fatalf("ParseInterspersed(%v) error: %v", tc.args, err)
			}
			if lang != tc.wantFlg {
				t.Errorf("lang = %q, want %q", lang, tc.wantFlg)
			}
			if limit != tc.wantLim {
				t.Errorf("limit = %d, want %d", limit, tc.wantLim)
			}
			if !reflect.DeepEqual(pos, tc.wantPos) {
				t.Errorf("pos = %v, want %v", pos, tc.wantPos)
			}
		})
	}
}

func TestParseInterspersedUnknownFlagAndInvalidValue(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.Int("limit", 30, "")
	var stderr bytes.Buffer

	_, err := ParseInterspersed(fs, []string{"query", "--unknown"}, &stderr)
	var ae *apperr.AppError
	if !errors.As(err, &ae) || ae.Code != apperr.CodeInvalidArgs {
		t.Errorf("unknown flag err = %v, want E_INVALID_ARGS", err)
	}

	fs2 := flag.NewFlagSet("test", flag.ContinueOnError)
	fs2.Int("limit", 30, "")
	stderr.Reset()
	_, err = ParseInterspersed(fs2, []string{"--limit", "abc"}, &stderr)
	if !errors.As(err, &ae) || ae.Code != apperr.CodeInvalidArgs {
		t.Errorf("invalid value err = %v, want E_INVALID_ARGS", err)
	}
	if stderr.Len() == 0 {
		t.Errorf("expected flag usage/error to be written to deps stderr")
	}
}

func TestRunHelpVersionAndErrors(t *testing.T) {
	t.Run("help flag", func(t *testing.T) {
		for _, arg := range []string{"--help", "-h"} {
			var stdout, stderr bytes.Buffer
			code := Run([]string{arg}, Deps{Stdout: &stdout, Stderr: &stderr})
			if code != apperr.ExitOK {
				t.Errorf("Run(%q) = %d, want 0", arg, code)
			}
			if !strings.Contains(stdout.String(), "Usage: shiori") {
				t.Errorf("stdout missing usage: %q", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Errorf("expected empty stderr, got %q", stderr.String())
			}
		}
	})

	t.Run("version flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"--version"}, Deps{Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitOK {
			t.Errorf("Run(--version) = %d, want 0", code)
		}
		if got, want := stdout.String(), "shiori "+Version+"\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
	})

	t.Run("no args", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run(nil, Deps{Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitInvalidArgs {
			t.Errorf("Run(nil) = %d, want %d", code, apperr.ExitInvalidArgs)
		}
		if !strings.Contains(stderr.String(), "Usage: shiori") || !strings.Contains(stderr.String(), "E_INVALID_ARGS:") {
			t.Errorf("stderr = %q, want usage and E_INVALID_ARGS", stderr.String())
		}
	})

	t.Run("unknown subcommand", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"bogus"}, Deps{Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitInvalidArgs {
			t.Errorf("Run(bogus) = %d, want %d", code, apperr.ExitInvalidArgs)
		}
		if !strings.Contains(stderr.String(), "E_INVALID_ARGS:") {
			t.Errorf("stderr = %q, want E_INVALID_ARGS", stderr.String())
		}
	})

	t.Run("unknown top-level flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"--bogus"}, Deps{Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitInvalidArgs {
			t.Errorf("Run(--bogus) = %d, want %d", code, apperr.ExitInvalidArgs)
		}
		if !strings.Contains(stderr.String(), "E_INVALID_ARGS:") {
			t.Errorf("stderr = %q, want E_INVALID_ARGS", stderr.String())
		}
	})

	t.Run("unknown subcommand flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"find", "--bogus"}, Deps{Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitInvalidArgs {
			t.Errorf("Run(find --bogus) = %d, want %d", code, apperr.ExitInvalidArgs)
		}
		if !strings.Contains(stderr.String(), "E_INVALID_ARGS:") {
			t.Errorf("stderr = %q, want E_INVALID_ARGS", stderr.String())
		}
	})

	t.Run("subcommand help writes only to stdout", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"find", "-h"}, Deps{Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitOK {
			t.Errorf("Run(find -h) = %d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "Usage: shiori") {
			t.Errorf("stdout missing usage: %q", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("expected empty stderr on subcommand -h, got %q", stderr.String())
		}
	})

	t.Run("unimplemented subcommand stubs", func(t *testing.T) {
		for _, sub := range []string{"init", "sync", "find", "slice", "grep", "doctor"} {
			var stdout, stderr bytes.Buffer
			code := Run([]string{sub}, Deps{Stdout: &stdout, Stderr: &stderr})
			if code != apperr.ExitInvalidArgs {
				t.Errorf("Run(%s) = %d, want %d", sub, code, apperr.ExitInvalidArgs)
			}
			want := "E_INVALID_ARGS: " + sub + " is not implemented yet"
			if !strings.Contains(stderr.String(), want) {
				t.Errorf("stderr = %q, want substring %q", stderr.String(), want)
			}
		}
	})
}
