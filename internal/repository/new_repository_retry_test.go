package repository

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/babarot/gh-infra/internal/gh"
)

func TestIsWriteCommand(t *testing.T) {
	for _, tt := range []struct {
		args  []string
		stdin bool
		want  bool
	}{
		{[]string{"api", "repos/o/r/branches/main/protection"}, false, false},
		{[]string{"api", "orgs/o"}, false, false},
		{[]string{"api", "repos/o/r", "--method", "GET", "-f", "x=1"}, false, false},
		{[]string{"api", "repos/o/r/actions/permissions", "--method", "PUT", "--input", "-"}, true, true},
		{[]string{"api", "repos/o/r/labels", "-f", "name=bug"}, false, true},
		{[]string{"api", "repos/o/r/vulnerability-alerts", "-X", "DELETE"}, false, true},
		{[]string{"api", "repos/o/r/rulesets", "--input", "-"}, true, true},
		{[]string{"repo", "edit", "o/r", "--add-topic", "go"}, false, true},
		{[]string{"repo", "view", "o/r", "--json", "name"}, false, false},
		{[]string{"label", "create", "bug", "--repo", "o/r"}, false, true},
		{[]string{"label", "list", "--repo", "o/r"}, false, false},
		{[]string{"secret", "set", "TOKEN", "--repo", "o/r"}, true, true},
	} {
		if got := isWriteCommand(tt.args, tt.stdin); got != tt.want {
			t.Errorf("isWriteCommand(%q, %v) = %v, want %v", tt.args, tt.stdin, got, tt.want)
		}
	}
}

// notFoundRunner answers the first failures commands with 404, or with
// GraphQL's answer for a repository it cannot resolve.
type notFoundRunner struct {
	failures int
	graphQL  bool
	calls    int
}

func (r *notFoundRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	return r.RunWithStdin(ctx, nil, args...)
}

func (r *notFoundRunner) RunWithStdin(context.Context, []byte, ...string) ([]byte, error) {
	r.calls++
	if r.calls <= r.failures {
		if r.graphQL {
			return nil, errors.New("GraphQL: Could not resolve to a Repository with the name 'o/r'. (repository)")
		}
		return nil, fmt.Errorf("%w: Not Found", gh.ErrNotFound)
	}
	return []byte("ok"), nil
}

func (r *notFoundRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.RunWithStdin(ctx, body, args...)
}

// A write that is not sent again after a lost answer is retried after a 404,
// which is GitHub's answer.
func TestNewRepositoryRunnerRetriesRunOnce(t *testing.T) {
	inner := &notFoundRunner{failures: 2}
	p := NewProcessor(inner, nil)
	p.sleep = func(context.Context, time.Duration) error { return nil }
	_, err := p.forNewRepository().runner.RunOnce(context.Background(), nil, "label", "create", "bug", "--repo", "o/r")
	if err != nil || inner.calls != 3 {
		t.Errorf("err = %v after %d calls, want success on the third", err, inner.calls)
	}
}

func TestNewRepositoryRunnerRetries(t *testing.T) {
	write := []string{"api", "repos/o/r/actions/permissions", "--method", "PUT", "--input", "-"}
	read := []string{"api", "repos/o/r/branches/main/protection"}
	n := len(newRepositoryRetryDelays)
	for _, tt := range []struct {
		name      string
		args      []string
		graphQL   bool
		failures  int
		wantCalls int
		wantErr   bool
	}{
		{"write retried until it succeeds", write, false, 2, 3, false},
		{"gh repo edit retried on GraphQL's not found", []string{"repo", "edit", "o/r", "--add-topic", "go"}, true, 2, 3, false},
		{"write gives up after the last delay", write, false, n + 5, n + 1, true},
		{"read not retried", read, false, 1, 1, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			inner := &notFoundRunner{failures: tt.failures, graphQL: tt.graphQL}
			var sleeps []time.Duration
			p := NewProcessor(inner, nil)
			p.sleep = func(_ context.Context, d time.Duration) error {
				sleeps = append(sleeps, d)
				return nil
			}
			_, err := p.forNewRepository().runner.Run(context.Background(), tt.args...)
			if (err != nil) != tt.wantErr || err != nil && !gh.IsRepoNotFound(err) {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if inner.calls != tt.wantCalls {
				t.Errorf("calls = %d, want %d", inner.calls, tt.wantCalls)
			}
			if want := newRepositoryRetryDelays[:tt.wantCalls-1]; !slices.Equal(sleeps, want) {
				t.Errorf("sleeps = %v, want %v", sleeps, want)
			}
		})
	}
}
