package apperr

import (
	"errors"
	"fmt"
	"testing"
)

func TestAppErrorCodesAndExitCodes(t *testing.T) {
	cases := []struct {
		name     string
		err      *AppError
		wantCode Code
		wantExit int
		wantText string
	}{
		{
			name:     "invalid args",
			err:      InvalidArgs("bad flag"),
			wantCode: CodeInvalidArgs,
			wantExit: ExitInvalidArgs,
			wantText: "E_INVALID_ARGS: bad flag",
		},
		{
			name:     "not found",
			err:      NotFound("missing file"),
			wantCode: CodeNotFound,
			wantExit: ExitNotFound,
			wantText: "E_NOT_FOUND: missing file",
		},
		{
			name:     "slice too large",
			err:      SliceTooLarge("exceeds 250 lines"),
			wantCode: CodeSliceTooLarge,
			wantExit: ExitSliceTooLarge,
			wantText: "E_SLICE_TOO_LARGE: exceeds 250 lines",
		},
		{
			name:     "lock timeout",
			err:      LockTimeout("timed out waiting for lock"),
			wantCode: CodeLockTimeout,
			wantExit: ExitLockTimeout,
			wantText: "E_LOCK_TIMEOUT: timed out waiting for lock",
		},
		{
			name:     "io failure",
			err:      IOFailure("cannot read", errors.New("permission denied")),
			wantCode: CodeIOFailure,
			wantExit: ExitIOFailure,
			wantText: "E_IO_FAILURE: cannot read: permission denied",
		},
		{
			name:     "unknown code falls back to io failure exit code",
			err:      New(Code("E_UNKNOWN"), "unexpected"),
			wantCode: Code("E_UNKNOWN"),
			wantExit: ExitIOFailure,
			wantText: "E_UNKNOWN: unexpected",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err.Code != tc.wantCode {
				t.Errorf("Code = %q, want %q", tc.err.Code, tc.wantCode)
			}
			if tc.err.ExitCode() != tc.wantExit {
				t.Errorf("ExitCode() = %d, want %d", tc.err.ExitCode(), tc.wantExit)
			}
			if tc.err.Error() != tc.wantText {
				t.Errorf("Error() = %q, want %q", tc.err.Error(), tc.wantText)
			}
		})
	}
}

func TestAppErrorUnwrapAndErrorsAs(t *testing.T) {
	sentinel := errors.New("disk full")
	wrapped := fmt.Errorf("outer: %w", IOFailure("write failed", sentinel))

	var appErr *AppError
	if !errors.As(wrapped, &appErr) {
		t.Fatalf("errors.As failed to extract *AppError")
	}
	if appErr.Code != CodeIOFailure {
		t.Errorf("Code = %q, want %q", appErr.Code, CodeIOFailure)
	}
	if appErr.ExitCode() != ExitIOFailure {
		t.Errorf("ExitCode() = %d, want %d", appErr.ExitCode(), ExitIOFailure)
	}
	if !errors.Is(wrapped, sentinel) {
		t.Errorf("errors.Is failed to match wrapped sentinel error")
	}
}
