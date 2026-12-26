package repository

import (
	"context"
	"slices"
	"time"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/logger"
)

// newRepositoryRetryDelays are the waits before each retry of a write that
// GitHub answered with 404 just after the repository was created. Some
// endpoints (Actions permissions, for one) do not know a new repository for
// a few seconds (seen 2026-12). Their sum bounds how long one write waits.
var newRepositoryRetryDelays = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// forNewRepository returns p for changes to a repository this run has just
// created: a write that GitHub answers with 404 is retried, as the
// repository exists and the 404 is GitHub not knowing it yet. Reads are not
// retried, since a 404 there can be an answer (a branch not protected, an
// owner that is a user).
func (p *Processor) forNewRepository() *Processor {
	q := *p
	q.runner = newRepositoryRunner{runner: p.runner, sleep: p.sleep}
	return &q
}

// newRepositoryRunner names the runner instead of embedding it, so that a
// method added to gh.Runner cannot skip the retry unnoticed.
type newRepositoryRunner struct {
	runner gh.Runner
	sleep  func(ctx context.Context, d time.Duration) error
}

func (r newRepositoryRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if !isWriteCommand(args, false) {
		return r.runner.Run(ctx, args...)
	}
	return r.retry(ctx, args, func() ([]byte, error) { return r.runner.Run(ctx, args...) })
}

func (r newRepositoryRunner) RunWithStdin(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	if !isWriteCommand(args, true) {
		return r.runner.RunWithStdin(ctx, body, args...)
	}
	return r.retry(ctx, args, func() ([]byte, error) { return r.runner.RunWithStdin(ctx, body, args...) })
}

// RunOnce retries too: a 404 is GitHub's answer, so the change was not made.
func (r newRepositoryRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.retry(ctx, args, func() ([]byte, error) { return r.runner.RunOnce(ctx, body, args...) })
}

func (r newRepositoryRunner) retry(ctx context.Context, args []string, run func() ([]byte, error)) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		out, err := run()
		// gh repo edit resolves the repository through GraphQL first, which
		// says "Could not resolve to a Repository" rather than 404.
		if err == nil || !gh.IsRepoNotFound(err) || attempt >= len(newRepositoryRetryDelays) {
			return out, err
		}
		logger.Debug("404 from a new repository, retrying", "cmd", gh.CommandString(args), "attempt", attempt+1)
		if err := r.sleep(ctx, newRepositoryRetryDelays[attempt]); err != nil {
			return nil, err
		}
	}
}

// isWriteCommand reports whether a gh command changes something. gh api
// sends GET unless a method is given or it has fields or a body (stdin:
// it is run with --input -); other gh commands write except view and list.
func isWriteCommand(args []string, stdin bool) bool {
	if len(args) == 0 {
		return false
	}
	if args[0] != "api" {
		return len(args) < 2 || !slices.Contains([]string{"view", "list"}, args[1])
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
