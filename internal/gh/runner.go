package gh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	retry "github.com/avast/retry-go/v4"

	"github.com/babarot/gh-infra/internal/logger"
)

const (
	// defaultMaxRetries is how many times a call is tried for transient
	// network errors; the delay doubles from defaultRetryDelay (1s, 2s, 4s,
	// 8s). Rate limits are waited for separately.
	defaultMaxRetries = 5
	defaultRetryDelay = 1 * time.Second

	// outputWaitDelay is how long the output of a gh process that has ended is
	// waited for.
	outputWaitDelay = 2 * time.Second

	// callTimeout is how long one gh process may run, all of its requests
	// included. It is long enough to send the largest file GitHub takes
	// (100 MB) over a slow line; without it, a request that is never answered
	// would hold its slot forever.
	callTimeout = 5 * time.Minute

	// maxTimeoutRetries is how many times a command that callTimeout ended is
	// sent again. It is less than for other lost answers, since each try
	// takes that long.
	maxTimeoutRetries = 1

	// exitNotAuthed is gh's exit code when there is no token to use (gh help
	// exit-codes).
	exitNotAuthed = 4

	// DefaultConcurrency is how many gh processes run at once by default.
	DefaultConcurrency = 8
)

// rateLimitTimeout is callTimeout for gh api rate_limit, which a run can do
// without. A variable for tests.
var rateLimitTimeout = 30 * time.Second

// Runner abstracts gh command execution for testability.
type Runner interface {
	Run(ctx context.Context, args ...string) ([]byte, error)
	// RunWithStdin executes a gh command with body as stdin: for --input -,
	// and for a secret's value, which must not be an argument.
	RunWithStdin(ctx context.Context, body []byte, args ...string) ([]byte, error)
	// RunOnce executes a gh command that must not be sent again once GitHub
	// may have received it: a write whose second answer would not be a
	// success (a create, a delete). body is its stdin, nil for none. When
	// GitHub's answer is lost or is a 5xx, or a signal ends gh, the error is
	// ErrOutcomeUnknown. Run and RunWithStdin send a command again after its
	// answer is lost (ADR-019); a write that never gets one is
	// ErrOutcomeUnknown through a WriteWatch (ADR-028).
	RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error)
}

// GHRunner executes gh commands as subprocesses with automatic retry.
// Use one runner for a whole command run: it limits how many gh processes
// run at once across everything that shares it.
type GHRunner struct {
	DryRun     bool
	MaxRetries uint

	slots   chan struct{} // one token per running gh process
	waiting atomic.Int64  // calls waiting for a slot (Load)
	gate    rateGate      // shared wait while a rate limit is in effect
	usage   usageCounter

	waitMu    sync.Mutex
	onWait    func(until time.Time)
	waiters   int       // calls waiting for a rate limit
	shownWait time.Time // the wait onWait was last called with

	// Replaceable in tests.
	clock      func() time.Time
	sleep      func(ctx context.Context, d time.Duration) error
	fetchReset func(ctx context.Context) (time.Time, bool)
	limit      func(ctx context.Context) (context.Context, context.CancelFunc) // ends one gh process
}

// NewRunner returns a runner that runs at most DefaultConcurrency gh
// processes at once.
func NewRunner(dryRun bool) *GHRunner {
	return NewRunnerWithConcurrency(dryRun, DefaultConcurrency)
}

// NewRunnerWithConcurrency returns a runner that runs at most concurrency gh
// processes at once (DefaultConcurrency when concurrency < 1).
func NewRunnerWithConcurrency(dryRun bool, concurrency int) *GHRunner {
	if concurrency < 1 {
		concurrency = DefaultConcurrency
	}
	return &GHRunner{
		DryRun:     dryRun,
		MaxRetries: defaultMaxRetries,
		slots:      make(chan struct{}, concurrency),
		clock:      time.Now,
		sleep:      sleepContext,
		fetchReset: fetchRateLimitReset,
		limit: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, callTimeout)
		},
	}
}

// Concurrency returns how many gh processes the runner runs at once.
func (r *GHRunner) Concurrency() int { return cap(r.slots) }

// Load returns how many gh processes run now and how many calls wait for a
// slot to start one. Waits for a rate limit and before a retry hold no slot
// and are counted in neither.
func (r *GHRunner) Load() (running, waiting int) {
	if r.slots == nil {
		return 0, 0
	}
	return len(r.slots), int(r.waiting.Load())
}

// acquire waits for a free slot, or for ctx to end. A slot is held only
// while a gh process runs, never across retry delays.
func (r *GHRunner) acquire(ctx context.Context) error {
	if r.slots == nil {
		return nil
	}
	r.waiting.Add(1)
	defer r.waiting.Add(-1)
	select {
	case r.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// acquireOpen waits for a free slot while no rate limit is in effect. No
// slot is held while waiting for a limit, and a limit hit while this call
// waited for its slot is waited for too.
func (r *GHRunner) acquireOpen(ctx context.Context, waited *time.Duration) error {
	for {
		if err := r.waitGate(ctx, waited); err != nil {
			return err
		}
		if err := r.acquire(ctx); err != nil {
			return err
		}
		if !r.gate.deadline().After(r.clock()) {
			return nil
		}
		r.release()
	}
}

func (r *GHRunner) release() {
	if r.slots != nil {
		<-r.slots
	}
}

func (r *GHRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	return r.runInternal(ctx, nil, args, false)
}

func (r *GHRunner) RunWithStdin(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.runInternal(ctx, body, args, false)
}

func (r *GHRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.runInternal(ctx, body, args, true)
}

// runInternal runs a gh command, again after a transient error; with once,
// only when GitHub cannot have made the change.
func (r *GHRunner) runInternal(ctx context.Context, body []byte, args []string, once bool) ([]byte, error) {
	if err := checkPath(args); err != nil {
		return nil, err
	}
	cmdStr := CommandString(args)

	if r.DryRun {
		logger.Info("dry-run", "cmd", cmdStr)
		return nil, nil
	}

	var waited time.Duration // rate limit waits of this call
	attempt := 1             // tries that did not end in a rate limit
	var lost error           // the last try whose answer was lost
	timeouts := 0            // tries that callTimeout ended
	for {
		if err := r.acquireOpen(ctx, &waited); err != nil {
			err = endedAfter(lost, err)
			if lost != nil {
				err = unansweredError{err}
			}
			return nil, err
		}
		r.usage.call()
		out, err := r.exec(ctx, body, args, cmdStr)
		unknown := once && outcomeUnknown(err)
		limited := false
		if err != nil && !unknown && ctx.Err() == nil {
			// Before the slot is free, so that the next call finds the gate
			// closed.
			limited = r.closeGate(ctx, err, cmdStr)
		}
		r.release()
		if err == nil {
			r.gate.succeeded(r.clock())
			return out, nil
		}
		if unknown {
			logger.Warn("outcome unknown, not sending again", "cmd", cmdStr, "err", err)
			return nil, &OutcomeUnknownError{Err: withoutAnswer(err)}
		}
		if ctx.Err() != nil {
			if _, ran := errors.AsType[*ExitError](err); !ran {
				return nil, endedAfter(lost, err)
			}
			return nil, unansweredAfter(lost, unwrapUnrecoverable(err))
		}

		if limited {
			continue
		}

		if e, ok := errors.AsType[*ExitError](err); ok && e.TimedOut {
			timeouts++
		}
		if timeouts > maxTimeoutRetries || once && !notSent(err) || !retry.IsRecoverable(err) || !isRetryable(err) || attempt >= int(r.MaxRetries) {
			return nil, unansweredAfter(lost, unwrapUnrecoverable(err))
		}
		delay := defaultRetryDelay << (attempt - 1)
		logger.Warn("retrying", "attempt", attempt+1, "cmd", cmdStr, "err", err, "delay", delay)
		if !notSent(err) {
			lost = err
		}
		if err := r.sleep(ctx, delay); err != nil {
			return nil, endedAfter(lost, err)
		}
		attempt++
	}
}

// endedAfter is the error of a command that ctx ended, with ctxErr, before its
// next try. It keeps the earlier try whose answer was lost, if any: that one
// may have reached GitHub.
func endedAfter(lost, ctxErr error) error {
	if lost == nil {
		return ctxErr
	}
	return fmt.Errorf("%w (%w)", ctxErr, lost)
}

// unwrapUnrecoverable removes the retry.Unrecoverable marker that
// buildCommandError puts on errors that must not be retried.
func unwrapUnrecoverable(err error) error {
	if !retry.IsRecoverable(err) {
		if inner := errors.Unwrap(err); inner != nil {
			return inner
		}
	}
	return err
}

func (r *GHRunner) exec(ctx context.Context, body []byte, args []string, cmdStr string) ([]byte, error) {
	logger.Debug("exec", "cmd", cmdStr)

	callCtx, cancel := r.limit(ctx)
	defer cancel()
	cmd := exec.CommandContext(callCtx, "gh", args...)
	timedOut := false
	cmd.Cancel = func() error {
		err := cmd.Process.Kill()
		timedOut = err == nil && ctx.Err() == nil
		return err
	}
	if body != nil {
		cmd.Stdin = bytes.NewReader(body)
	}

	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	// A process gh started can hold its output open after gh has ended, and
	// would keep an interrupted run from ending.
	cmd.WaitDelay = outputWaitDelay

	runErr := cmd.Run()
	if cmd.ProcessState != nil && cmd.ProcessState.Success() {
		// gh succeeded and wrote all of its output. The error left is of
		// WaitDelay, or of ctx when it ended just as gh did.
		runErr = nil
	}

	// Trace: log full request/response
	if logger.IsTrace() {
		stdout := strings.TrimSpace(outBuf.String())
		stderr := strings.TrimSpace(errBuf.String())
		if stdout != "" {
			logger.Trace("stdout", "cmd", cmdStr, "output", truncate(stdout, 2000))
		}
		if stderr != "" {
			logger.Trace("stderr", "cmd", cmdStr, "output", truncate(stderr, 1000))
		}
	}

	if runErr == nil {
		logger.Debug("ok", "cmd", cmdStr, "bytes", outBuf.Len())
		return outBuf.Bytes(), nil
	}

	// Non-retryable: gh not installed
	if errors.Is(runErr, exec.ErrNotFound) {
		return nil, retry.Unrecoverable(ErrNotInstalled)
	}
	// Not started, for example because ctx had ended.
	if cmd.Process == nil {
		return nil, fmt.Errorf("start gh: %w", runErr)
	}

	stdout := strings.TrimSpace(outBuf.String())
	stderr := strings.TrimSpace(errBuf.String())
	exitCode := cmd.ProcessState.ExitCode()

	logger.Warn("command failed", "cmd", cmdStr, "exit", exitCode, "stderr", truncate(stderr, 500))

	if timedOut {
		return nil, &ExitError{Cmd: cmdStr, ExitCode: exitCode, TimedOut: true}
	}

	return nil, buildCommandError(cmdStr, exitCode, stdout, stderr)
}

func buildCommandError(cmdStr string, exitCode int, stdout, stderr string) error {
	// Nothing was sent. A token GitHub refuses is a 401 instead.
	if exitCode == exitNotAuthed {
		return retry.Unrecoverable(ErrNotAuthed)
	}

	apiErr := parseAPIErrorFromStreams(stdout, stderr)
	if a, _ := parseAnswer(stderr); apiErr != nil && a.status > 0 {
		// The body may have no status, or one inferred from its words.
		apiErr.Status = a.status
	}

	exitErr := &ExitError{
		Cmd:      cmdStr,
		ExitCode: exitCode,
		Stderr:   stderr,
		Stdout:   truncate(stdout, 2000),
		APIError: apiErr,
	}

	if apiErr == nil {
		// Other errors (network timeout, TLS handshake, etc.) remain retryable.
		return exitErr
	}

	logger.Debug("api error", "status", apiErr.Status, "message", apiErr.Message)
	switch apiErr.Status {
	case 404:
		return retry.Unrecoverable(fmt.Errorf("%w: %w", ErrNotFound, exitErr))
	case 401:
		return retry.Unrecoverable(fmt.Errorf("%w: %w", ErrUnauthorized, exitErr))
	case 403:
		// Rate limits are waited for and retried; other 403s are not.
		if rateLimitOf(stdout, stderr) != notRateLimited {
			return exitErr
		}
		return retry.Unrecoverable(fmt.Errorf("%w: %w", ErrForbidden, exitErr))
	case 409:
		return retry.Unrecoverable(fmt.Errorf("%w: %w", ErrConflict, exitErr))
	case 422:
		return retry.Unrecoverable(fmt.Errorf("%w: %w", ErrValidation, exitErr))
	default:
		return exitErr
	}
}

func parseAPIErrorFromStreams(stdout, stderr string) *APIError {
	// `gh api` emits the raw JSON response body on stdout and a derived
	// human-readable summary on stderr.  Prefer stdout because it carries
	// structured fields (message, status, errors) that can be parsed
	// without heuristics, then fall back to stderr for plain `gh` commands
	// that only report errors there.
	if apiErr := tryParseAPIErrorJSON(stdout); apiErr != nil {
		return apiErr
	}
	return tryParseAPIError(stderr)
}

// isRetryable reports whether the same command may succeed a moment later:
// GitHub answered with a 5xx, or the request got no answer that gh could read.
func isRetryable(err error) bool {
	e, ok := errors.AsType[*ExitError](err)
	if !ok {
		return false
	}
	if e.TimedOut {
		return true
	}
	if status := answeredStatus(e); status > 0 {
		return status >= 500
	}
	if unreadable(e.Stderr) || graphQLTimeout.MatchString(e.Stderr) {
		return true
	}
	text := names.ReplaceAllString(e.Stderr, "")
	_, answered := parseAnswer(e.Stderr)
	return !answered && (notConnected.MatchString(text) || lostAnswer.MatchString(text))
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
