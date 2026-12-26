package gh

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/logger"
)

func TestCommandString(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"repo", "view", "o/r"}, "gh repo view o/r"},
		{[]string{"variable", "set", "A", "--body", "v", "--repo", "o/r"}, "gh variable set A --body *** --repo o/r"},
		{[]string{"variable", "set", "A", "--body", "--body", "--repo", "o/r"}, "gh variable set A --body *** --repo o/r"},
		{[]string{"variable", "set", "A", "--body=v w"}, "gh variable set A --body=***"},
		{[]string{"variable", "set", "A", "-b", "v"}, "gh variable set A -b ***"},
		{[]string{"variable", "set", "A", "--body"}, "gh variable set A --body"},
		{nil, "gh "},
	} {
		if got := CommandString(tt.args); got != tt.want {
			t.Errorf("CommandString(%q) = %q, want %q", tt.args, got, tt.want)
		}
	}
	args := []string{"--body", "v"}
	_ = CommandString(args)
	if args[1] != "v" {
		t.Error("CommandString changed the arguments")
	}
}

// Every line the runner logs about a command, and the error it returns,
// leave out the value of --body.
func TestRunner_LogsNoBody(t *testing.T) {
	for _, tt := range []struct {
		name   string
		fails  int
		stderr string
		dryRun bool
		logged string
	}{
		{name: "success", logged: "ok"},
		{name: "retry", fails: 1, stderr: "connection reset", logged: "retrying"},
		{name: "secondary rate limit", fails: 1, stderr: "gh: You have exceeded a secondary rate limit (HTTP 403)", logged: "secondary rate limit, waiting"},
		{name: "primary rate limit", fails: 1, stderr: "gh: API rate limit exceeded (HTTP 403)", logged: "rate limit, waiting"},
		{name: "failure", fails: 1, stderr: "gh: HTTP 422: Validation Failed", logged: "command failed"},
		{name: "dry run", dryRun: true, logged: "dry-run"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			failingGH(t, tt.fails, tt.stderr)
			var buf bytes.Buffer
			level := logger.Default.GetLevel()
			logger.Init("trace")
			logger.Default.SetOutput(&buf)
			t.Cleanup(func() {
				logger.Default.SetOutput(os.Stderr)
				logger.Default.SetLevel(level)
			})
			r := NewRunner(tt.dryRun)
			(&fakeTime{}).install(r)
			_, err := r.Run(context.Background(), "variable", "set", "REGION", "--body", "s3cret")
			var exitErr *ExitError
			if errors.As(err, &exitErr) && strings.Contains(exitErr.Cmd, "s3cret") {
				t.Errorf("ExitError.Cmd = %q", exitErr.Cmd)
			}
			if out := buf.String(); !strings.Contains(out, tt.logged) || !strings.Contains(out, "variable set REGION") || strings.Contains(out, "s3cret") {
				t.Errorf("log = %s, want %q and the command without the value", out, tt.logged)
			}
		})
	}
}
