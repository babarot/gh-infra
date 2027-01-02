package gh

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestNewRunner(t *testing.T) {
	t.Run("default values", func(t *testing.T) {
		r := NewRunner(false)
		if r.DryRun {
			t.Error("expected DryRun=false")
		}
		if r.MaxRetries != defaultMaxRetries {
			t.Errorf("MaxRetries: got %d, want %d", r.MaxRetries, defaultMaxRetries)
		}
	})

	t.Run("dry run enabled", func(t *testing.T) {
		r := NewRunner(true)
		if !r.DryRun {
			t.Error("expected DryRun=true")
		}
	})
}

func TestGHRunner_DryRun(t *testing.T) {
	r := NewRunner(true)
	out, err := r.Run(context.Background(), "repo", "list")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != nil {
		t.Errorf("expected nil output in dry-run, got %v", out)
	}
}

func TestIsRetryable(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		expect bool
	}{
		{
			name:   "timeout is retryable",
			err:    &ExitError{Stderr: "connection timeout reached"},
			expect: true,
		},
		{
			name:   "connection reset is retryable",
			err:    &ExitError{Stderr: "connection reset by peer"},
			expect: true,
		},
		{
			name:   "connection refused is retryable",
			err:    &ExitError{Stderr: "dial tcp: connection refused"},
			expect: true,
		},
		{
			name:   "tls handshake is retryable",
			err:    &ExitError{Stderr: "TLS handshake timeout"},
			expect: true,
		},
		{
			// Rate limits are waited for through the gate, not retried
			// with the short network backoff.
			name:   "rate limit is not a network retry",
			err:    &ExitError{Stderr: "API rate limit exceeded"},
			expect: false,
		},
		{
			name:   "no such host is retryable",
			err:    &ExitError{Stderr: "dial tcp: lookup api.github.com: no such host"},
			expect: true,
		},
		{
			name:   "eof is retryable",
			err:    &ExitError{Stderr: "unexpected EOF"},
			expect: true,
		},
		{
			name:   "broken pipe is retryable",
			err:    &ExitError{Stderr: "write: broken pipe"},
			expect: true,
		},
		{
			name:   "not found is not retryable",
			err:    &ExitError{Stderr: `{"message":"Not Found"}`},
			expect: false,
		},
		{
			name:   "validation error is not retryable",
			err:    &ExitError{Stderr: `{"message":"Validation Failed"}`},
			expect: false,
		},
		{
			name:   "generic error is not retryable",
			err:    &ExitError{Stderr: "something went wrong"},
			expect: false,
		},
		{
			name:   "non-ExitError is not retryable",
			err:    ErrNotInstalled,
			expect: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isRetryable(tt.err)
			if got != tt.expect {
				t.Errorf("isRetryable: got %v, want %v", got, tt.expect)
			}
		})
	}
}

func TestTruncate(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		max    int
		expect string
	}{
		{
			name:   "short string unchanged",
			input:  "hello",
			max:    10,
			expect: "hello",
		},
		{
			name:   "exact length unchanged",
			input:  "hello",
			max:    5,
			expect: "hello",
		},
		{
			name:   "long string truncated",
			input:  "hello world",
			max:    5,
			expect: "hello...",
		},
		{
			name:   "empty string",
			input:  "",
			max:    5,
			expect: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncate(tt.input, tt.max)
			if got != tt.expect {
				t.Errorf("truncate(%q, %d): got %q, want %q", tt.input, tt.max, got, tt.expect)
			}
		})
	}
}

func TestMockRunner_Implements_Runner(t *testing.T) {
	var _ Runner = &MockRunner{}
	var _ Runner = &GHRunner{}
}

func TestParseAPIErrorFromStreams(t *testing.T) {
	t.Run("prefers stdout JSON when available", func(t *testing.T) {
		got := parseAPIErrorFromStreams(
			`{"message":"Upgrade required","status":"403"}`,
			"gh: Resource not accessible (Not Found)",
		)
		if got == nil {
			t.Fatal("expected non-nil APIError")
		}
		if got.Status != 403 {
			t.Fatalf("status: got %d, want 403", got.Status)
		}
	})

	t.Run("falls back to stderr when stdout is not parseable", func(t *testing.T) {
		got := parseAPIErrorFromStreams(
			"",
			"gh: Upgrade to GitHub Pro or make this repository public to enable this feature. (HTTP 403)",
		)
		if got == nil {
			t.Fatal("expected non-nil APIError")
		}
		if got.Status != 403 {
			t.Fatalf("status: got %d, want 403", got.Status)
		}
	})

	t.Run("returns nil when neither stream is parseable", func(t *testing.T) {
		got := parseAPIErrorFromStreams("", "request failed")
		if got != nil {
			t.Fatalf("expected nil, got %+v", got)
		}
	})
}

func TestBuildCommandError(t *testing.T) {
	t.Run("forbidden API error becomes unrecoverable forbidden", func(t *testing.T) {
		err := buildCommandError(
			"gh api repos/o/r/rulesets --paginate",
			1,
			`{"message":"Upgrade required","status":"403"}`,
			"gh: Upgrade to GitHub Pro or make this repository public to enable this feature. (HTTP 403)",
		)
		if !errors.Is(err, ErrForbidden) {
			t.Fatalf("expected ErrForbidden, got %v", err)
		}
	})
}

// The messages are what gh 2.103.3 prints.
func TestBuildCommandError_Auth(t *testing.T) {
	const label = "label with name \"gh auth login\" already exists; use `--force` to update its color and description"
	for _, tt := range []struct {
		name   string
		exit   int
		stderr string
		want   error  // nil for a failure of another kind
		text   string // in the error
	}{
		{"no token", 4, "To get started with GitHub CLI, please run:  gh auth login\nAlternatively, populate the GH_TOKEN environment variable with a GitHub API authentication token.", ErrNotAuthed, "or set GH_TOKEN"},
		{"no token in GitHub Actions", 4, "gh: To use GitHub CLI in a GitHub Actions workflow, set the GH_TOKEN environment variable. Example:\n  env:\n    GH_TOKEN: ${{ github.token }}", ErrNotAuthed, "or set GH_TOKEN"},
		{"a token GitHub refuses", 1, "HTTP 401: Bad credentials (https://api.github.com/graphql)\nTry authenticating with:  gh auth login -h github.com", ErrUnauthorized, "Bad credentials (HTTP 401)"},
		{"a token GitHub refuses, through gh api", 1, "gh: Bad credentials (HTTP 401)", ErrUnauthorized, "(HTTP 401)"},
		{"a label named like gh's advice", 1, label, nil, label},
		{"a name in the details of GitHub's answer", 1, "HTTP 422: Validation Failed (https://api.github.com/repos/o/r/labels)\nnot logged in is not valid", ErrValidation, "Validation Failed (HTTP 422)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := buildCommandError("gh x", tt.exit, "", tt.stderr)
			for _, kind := range []error{ErrNotAuthed, ErrUnauthorized, ErrValidation} {
				if errors.Is(err, kind) != errors.Is(tt.want, kind) {
					t.Errorf("err = %v, want %v", err, tt.want)
				}
			}
			if !strings.Contains(err.Error(), tt.text) {
				t.Errorf("err = %v, want it to say %s", err, tt.text)
			}
		})
	}
}

func TestBuildCommandError_Conflict(t *testing.T) {
	err := buildCommandError("gh api repos/o/r/actions/permissions/selected-actions", 1,
		`{"message":"Conflict","status":"409"}`, "gh: Conflict (HTTP 409)")
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
}
