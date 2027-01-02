package infra

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/ui"
)

// followingBranchRunner answers for o/a, whose branch "sync" is at an old
// commit of main, and o/b, which has no such branch. Both have no files.
type followingBranchRunner struct {
	mu    sync.Mutex
	reset []string // repositories whose branch was reset
}

func (r *followingBranchRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	cmd := strings.Join(args, " ")
	inA := strings.Contains(cmd, "o/a")
	switch {
	case strings.Contains(cmd, "--json isArchived"):
		return []byte("false"), nil
	case strings.Contains(cmd, "--json defaultBranchRef"):
		return []byte("main"), nil
	case strings.Contains(cmd, "/contents/"):
		return nil, gh.ErrNotFound
	case strings.Contains(cmd, "/git/ref/heads/main "):
		return []byte("new"), nil
	case strings.Contains(cmd, "/git/ref/heads/sync ") && inA:
		return []byte("old"), nil
	case strings.Contains(cmd, "/git/ref/heads/sync "):
		return nil, gh.ErrNotFound
	case strings.Contains(cmd, "repos/o/a/compare/main...old "):
		return []byte(`{"ahead_by":0,"commits":[],"files":[]}`), nil
	case strings.Contains(cmd, "/git/commits/new "):
		return []byte("tree"), nil
	case strings.Contains(cmd, "/git/trees "):
		return []byte("new-tree"), nil
	case strings.Contains(cmd, "/git/refs --method POST") && inA:
		return nil, fmt.Errorf("%w: Reference already exists (HTTP 422)", gh.ErrValidation)
	case strings.Contains(cmd, "/git/refs/heads/sync --method PATCH"):
		r.mu.Lock()
		defer r.mu.Unlock()
		r.reset = append(r.reset, strings.Split(args[1], "/git/")[0])
		return nil, nil
	case strings.Contains(cmd, "/git/refs --method POST"), strings.HasPrefix(cmd, "api graphql "):
		return []byte(`{}`), nil
	case strings.HasPrefix(cmd, "pr create "):
		return []byte("https://github.com/o/r/pull/1"), nil
	}
	return nil, fmt.Errorf("unexpected gh command: %s", cmd)
}

func (r *followingBranchRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r *followingBranchRunner) RunOnce(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

// The plan says for which repository an existing branch is reset, in every
// form of output, and apply resets that branch and no other.
func TestPlanAndApply_ResetOfAnExistingBranch(t *testing.T) {
	const note = "resets the existing branch sync, whose commits are all merged into main"
	path := writeManifest(t, `apiVersion: gh-infra/v1
kind: FileSet
metadata: {owner: o, name: ci}
spec:
  via: pull_request
  branch: sync
  repositories: [a, b]
  files:
    - {path: ci.yml, content: "new\n"}
    - {path: lint.yml, content: "new\n"}
`)
	runner := &followingBranchRunner{}
	result, err := Plan(context.Background(), PlanOptions{Runner: runner, Paths: []string{path}, Output: OutputJSON})
	if err != nil || len(result.TargetErrors) > 0 {
		t.Fatalf("Plan: %v, %v", err, result.TargetErrors)
	}
	if got, want := result.PlanDocument(false).Warnings, []Message{{Target: "o/a", Message: note}}; !slices.Equal(got, want) {
		t.Errorf("warnings = %+v, want %+v", got, want)
	}
	var buf bytes.Buffer
	printPlan(ui.NewStandardPrinterWith(&buf, &buf), nil, result.FileChanges, false)
	a, b, found := strings.Cut(buf.String(), "o/b")
	if !found || strings.Count(a, note) != 1 || strings.Contains(b, note) {
		t.Errorf("want the note under o/a alone:\n%s", buf.String())
	}

	if outcome, err := Apply(context.Background(), result, ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v (%+v)", err, outcome.FileResults)
	}
	if want := []string{"repos/o/a"}; !slices.Equal(runner.reset, want) {
		t.Errorf("reset branches of %v, want %v", runner.reset, want)
	}
}
