package gh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"time"

	"github.com/babarot/gh-infra/internal/logger"
)

const (
	// maxRateLimitWait caps how long one call waits for rate limits in
	// total. A primary limit that resets later fails at once instead.
	maxRateLimitWait = 15 * time.Minute

	// secondaryRateLimitWait is the first wait after a secondary rate
	// limit; GitHub asks to wait at least a minute. It doubles while the
	// limit keeps being hit.
	secondaryRateLimitWait = time.Minute
)

// ErrRateLimited is returned when a rate limit would need a longer wait than
// maxRateLimitWait allows.
var ErrRateLimited = errors.New("GitHub API rate limit exceeded")

func classifyRateLimit(err error) rateLimitKind {
	exitErr, ok := errors.AsType[*ExitError](err)
	if !ok {
		return notRateLimited
	}
	return rateLimitOf(exitErr.Stdout, exitErr.Stderr)
}

// closeGate closes the gate when err is a rate limit, and reports whether it
// is one.
func (r *GHRunner) closeGate(ctx context.Context, err error, cmdStr string) bool {
	switch classifyRateLimit(err) {
	case secondaryRateLimit:
		until := r.gate.secondary(r.clock())
		logger.Warn("secondary rate limit, waiting", "cmd", cmdStr, "until", until.Format(time.TimeOnly))
	case primaryRateLimit:
		until := r.primaryReset(ctx)
		logger.Warn("rate limit, waiting", "cmd", cmdStr, "until", until.Format(time.TimeOnly))
	default:
		return false
	}
	return true
}

// rateGate makes every call of a runner wait while a rate limit is in
// effect, so concurrent calls do not keep hitting it.
type rateGate struct {
	mu     sync.Mutex
	until  time.Time
	streak int // consecutive secondary rate limits, for the doubling wait
}

func (g *rateGate) deadline() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.until
}

// extend moves the gate to t if that is later.
func (g *rateGate) extend(t time.Time) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	if t.After(g.until) {
		g.until = t
	}
	return g.until
}

// secondary records a secondary rate limit and closes the gate for 1, 2,
// 4, ... minutes. While the gate is closed, no gh process starts, so a call
// that fails then was sent before it closed: it met the same limit, and
// waits with the others instead of doubling the wait.
func (g *rateGate) secondary(now time.Time) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.until.After(now) {
		g.until = now.Add(secondaryRateLimitWait << g.streak)
		g.streak++
	}
	return g.until
}

// succeeded resets the doubling once a call gets through after the gate.
func (g *rateGate) succeeded(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.streak > 0 && !now.Before(g.until) {
		g.streak = 0
	}
}

// SetOnWait sets a function called with the time the runner waits until for
// a rate limit, and with the zero time when the wait is over. The caller
// uses it to show the wait, since the runner must not write to the terminal.
// Calls that wait at the same time are one wait. fn is called with a lock
// held and must not call SetOnWait.
func (r *GHRunner) SetOnWait(fn func(until time.Time)) {
	r.waitMu.Lock()
	defer r.waitMu.Unlock()
	r.onWait = fn
}

// waitStarted and waitEnded report the waits of all calls as one: the calls
// that wait for the same limit are shown once.
func (r *GHRunner) waitStarted(until time.Time) {
	r.waitMu.Lock()
	defer r.waitMu.Unlock()
	r.waiters++
	if until.After(r.shownWait) {
		r.shownWait = until
		if r.onWait != nil {
			r.onWait(until)
		}
	}
}

func (r *GHRunner) waitEnded() {
	r.waitMu.Lock()
	defer r.waitMu.Unlock()
	r.waiters--
	if r.waiters == 0 {
		r.shownWait = time.Time{}
		if r.onWait != nil {
			r.onWait(time.Time{})
		}
	}
}

// waitGate waits while the gate is closed, adding to *waited. It fails at
// once when the wait would take this call past maxRateLimitWait.
func (r *GHRunner) waitGate(ctx context.Context, waited *time.Duration) error {
	until := r.gate.deadline()
	now := r.clock()
	if !until.After(now) {
		return nil
	}
	d := until.Sub(now)
	if *waited+d > maxRateLimitWait {
		return rateLimitedError(until, now)
	}
	r.waitStarted(until)
	r.usage.wait(now, until)
	err := r.sleep(ctx, d)
	r.waitEnded()
	*waited += d
	return err
}

func rateLimitedError(until, now time.Time) error {
	return fmt.Errorf("%w; resets at %s (in %s)", ErrRateLimited,
		until.Local().Format("15:04"), until.Sub(now).Round(time.Minute))
}

// primaryReset returns when the exhausted rate limit resets. It reads
// `gh api rate_limit` outside the slots and the gate (so it cannot deadlock
// on them), and only when the gate is open. Without an exhausted resource,
// it waits like a secondary rate limit.
func (r *GHRunner) primaryReset(ctx context.Context) time.Time {
	now := r.clock()
	if until := r.gate.deadline(); until.After(now) {
		return until
	}
	if reset, ok := r.fetchReset(ctx); ok && reset.After(now) {
		return r.gate.extend(reset.Add(time.Second))
	}
	return r.gate.secondary(now)
}

// fetchRateLimitReset reads the latest reset time among the resources with
// no requests left. `gh api rate_limit` does not count against the limit.
func fetchRateLimitReset(ctx context.Context) (time.Time, bool) {
	ctx, cancel := context.WithTimeout(ctx, rateLimitTimeout)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "gh", "api", "rate_limit")
	cmd.Stdout = &out
	cmd.WaitDelay = outputWaitDelay
	if err := cmd.Run(); err != nil {
		return time.Time{}, false
	}
	var resp struct {
		Resources map[string]struct {
			Remaining int   `json:"remaining"`
			Reset     int64 `json:"reset"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		return time.Time{}, false
	}
	var latest time.Time
	for _, res := range resp.Resources {
		if res.Remaining == 0 && res.Reset > 0 {
			if t := time.Unix(res.Reset, 0); t.After(latest) {
				latest = t
			}
		}
	}
	return latest, !latest.IsZero()
}

// sleepContext waits for d or until ctx ends.
func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
