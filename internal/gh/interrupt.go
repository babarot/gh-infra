package gh

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
)

// Interrupted reports whether err, of a run whose context has ended, is of a
// command that the interrupt ended or kept from running, and not of one that
// failed on its own. A killed gh prints nothing; its exit code is negative,
// but not on Windows.
func Interrupted(err error) bool {
	if errors.Is(err, context.Canceled) {
		return true
	}
	e, ok := errors.AsType[*ExitError](err)
	return ok && !e.TimedOut && (e.ExitCode < 0 || e.Stderr == "" && e.Stdout == "")
}

// WriteWatch is a Runner that notes whether a write may have reached GitHub
// through it, so that a change an interrupt ended can be told from one that
// had not begun to write. A write that Run or RunWithStdin sent again, and
// that GitHub never answered, fails as ErrOutcomeUnknown through it.
type WriteWatch struct {
	runner  Runner
	isWrite func(args []string, stdin bool) bool
	wrote   atomic.Bool
}

// WatchWrites returns a WriteWatch over runner. isWrite says which commands
// given to Run and RunWithStdin are writes; one given to RunOnce always is.
func WatchWrites(runner Runner, isWrite func(args []string, stdin bool) bool) *WriteWatch {
	return &WriteWatch{runner: runner, isWrite: isWrite}
}

// Wrote reports whether a write may have reached GitHub.
func (w *WriteWatch) Wrote() bool { return w.wrote.Load() }

func (w *WriteWatch) Run(ctx context.Context, args ...string) ([]byte, error) {
	out, err := w.runner.Run(ctx, args...)
	return out, w.sent(w.isWrite(args, false), err)
}

func (w *WriteWatch) RunWithStdin(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	out, err := w.runner.RunWithStdin(ctx, body, args...)
	return out, w.sent(w.isWrite(args, true), err)
}

func (w *WriteWatch) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	out, err := w.runner.RunOnce(ctx, body, args...)
	return out, w.sent(true, err)
}

// sent notes a command that ended with err, and returns its error.
func (w *WriteWatch) sent(write bool, err error) error {
	if !write {
		return err
	}
	if !neverSent(err) {
		w.wrote.Store(true)
	}
	if u, ok := errors.AsType[unansweredError](err); ok {
		return &OutcomeUnknownError{Err: u.error}
	}
	return err
}

// neverSent reports whether err says that the command changed nothing: an
// interrupt came before gh ran, the runner refused to run it, or GitHub refused
// the request.
func neverSent(err error) bool {
	if err == nil {
		return false
	}
	if e, ok := errors.AsType[*ExitError](err); ok {
		status := answeredStatus(e)
		return status >= 400 && status < 500
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, ErrUnescapedPath)
}

// IsWrite reports whether a gh command changes something. gh api
// sends GET unless a method is given or it has fields or a body (stdin:
// it is run with --input -), and a GraphQL query, given as a field, only
// reads; other gh commands write except view and list.
func IsWrite(args []string, stdin bool) bool {
	if len(args) == 0 {
		return false
	}
	if args[0] != "api" {
		return len(args) < 2 || !slices.Contains([]string{"view", "list"}, args[1])
	}
	if len(args) > 1 && args[1] == "graphql" && slices.ContainsFunc(args, func(a string) bool {
		return strings.HasPrefix(a, "query=query") || strings.HasPrefix(a, "query={")
	}) {
		return false
	}
	for i, a := range args {
		if (a == "--method" || a == "-X") && i+1 < len(args) {
			return args[i+1] != "GET"
		}
	}
	if stdin {
		return true
	}
	return slices.ContainsFunc(args, func(a string) bool {
		return slices.Contains([]string{"-f", "-F", "--field", "--raw-field", "--input"}, a)
	})
}
