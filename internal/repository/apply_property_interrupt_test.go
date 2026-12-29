package repository

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// How the command an interrupt falls on ends.
const (
	notStarted  = "the command was not started"
	killed      = "killed before GitHub made the change"
	killedAfter = "killed after GitHub made the change"
	finished    = "the command had just finished"
)

// interruptingRunner cancels the run at its at'th command, which ends as how
// says, and starts no command after it, as GHRunner does.
type interruptingRunner struct {
	fake   *fakeGitHub
	at     int
	how    string
	cancel context.CancelFunc
	change func() int // the change being applied

	n       int
	sent    map[int]bool // changes with a write that was sent, refused ones too
	changed map[int]bool // changes with a write that may have reached GitHub
}

func (r *interruptingRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	return r.run(ctx, gh.IsWrite(args, false), false, func() ([]byte, error) { return r.fake.Run(ctx, args...) })
}

func (r *interruptingRunner) RunWithStdin(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.run(ctx, gh.IsWrite(args, true), false, func() ([]byte, error) { return r.fake.RunWithStdin(ctx, body, args...) })
}

func (r *interruptingRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.run(ctx, true, true, func() ([]byte, error) { return r.fake.RunOnce(ctx, body, args...) })
}

func (r *interruptingRunner) run(ctx context.Context, write, once bool, call func() ([]byte, error)) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.n++
	hit := r.n == r.at
	if hit {
		r.cancel()
		if r.how == notStarted {
			return nil, fmt.Errorf("start gh: %w", context.Canceled)
		}
	}
	if write {
		r.sent[r.change()] = true
	}
	var out []byte
	var err error
	if !hit || r.how != killed {
		out, err = call()
	}
	if write && err == nil {
		r.changed[r.change()] = true
	}
	if hit && r.how != finished {
		var end error = &gh.ExitError{ExitCode: -1}
		if once {
			end = &gh.OutcomeUnknownError{Err: end}
		}
		return nil, end
	}
	return out, err
}

// Wherever an interrupt falls in an apply, every planned change has a result,
// and it is true: a change is reported as not applied only when nothing of it
// can have reached GitHub, and as unknown when something may have. Applying
// again then reaches what the manifest declares.
func TestApplyPropertiesInterrupted(t *testing.T) {
	applies, recon := wholeApplies()
	for _, tt := range applies {
		for _, how := range []string{notStarted, killed, killedAfter, finished} {
			t.Run(tt.name+"/"+how, func(t *testing.T) {
				t.Parallel()
				seen := map[string]int{}
				for at := 1; ; at++ {
					fake := tt.fake()
					repos := []*manifest.Repository{{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Reconcile: recon, Spec: tt.spec}}
					planner := NewProcessor(fake, manifest.NewResolver(fake))
					planner.sleep = func(context.Context, time.Duration) error { return nil }
					changes, targets, err := planner.Plan(context.Background(), repos, PlanOptions{}, nil)
					if err != nil {
						t.Fatal(err)
					}

					ctx, cancel := context.WithCancel(context.Background())
					counter := &changeCounter{}
					runner := &interruptingRunner{fake: fake, at: at, how: how, cancel: cancel, change: func() int { return counter.n }, sent: map[int]bool{}, changed: map[int]bool{}}
					p := NewProcessor(runner, manifest.NewResolver(fake))
					p.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
					results := p.Apply(ctx, changes, targets, counter)
					interrupted := ctx.Err() != nil
					cancel()
					if !interrupted {
						break
					}

					if len(results) != len(changes) || counter.n != len(changes) {
						t.Fatalf("command %d: %d results and %d steps for %d changes", at, len(results), counter.n, len(changes))
					}
					for i, r := range results {
						what := fmt.Sprintf("command %d: %s %s", at, r.Change.Resource, r.Change.Field)
						switch {
						case r.Err == nil:
							seen["applied"]++
						case r.NotApplied():
							seen["not applied"]++
							if runner.changed[i] {
								t.Errorf("%s: not applied, but a write may have reached GitHub", what)
							}
							if r.Err.Error() != "not applied: interrupted" {
								t.Errorf("%s: %v", what, r.Err)
							}
						case errors.Is(r.Err, gh.ErrOutcomeUnknown):
							seen["unknown"]++
							if !runner.sent[i] {
								t.Errorf("%s: unknown, but nothing was sent", what)
							}
						default:
							t.Errorf("%s: %v, want applied, not applied or unknown", what, r.Err)
						}
					}

					applyAll := func() {
						changes, targets, err := planner.Plan(context.Background(), repos, PlanOptions{}, nil)
						if err != nil {
							t.Fatalf("command %d: the next plan: %v", at, err)
						}
						for _, r := range planner.Apply(context.Background(), changes, targets, nil) {
							if r.Err != nil {
								t.Errorf("command %d: the next apply: %s %s: %v", at, r.Change.Resource, r.Change.Field, r.Err)
							}
						}
					}
					applyAll()
					if fake.created {
						fake.s.Repo.DefaultBranch, fake.s.Branches = "main", []string{"main"}
						applyAll()
					}
					if again, _, err := planner.Plan(context.Background(), repos, PlanOptions{}, nil); err != nil || len(again) > 0 {
						t.Errorf("command %d: the last plan still has changes: %s, %v", at, formatChanges(again), err)
					}
				}
				for _, state := range []string{"applied", "not applied", "unknown"} {
					if seen[state] == 0 {
						t.Errorf("no change was %s", state)
					}
				}
			})
		}
	}
}

// exitRunner fails every command as err, after calling before.
type exitRunner struct {
	before func()
	err    error
}

func (r exitRunner) Run(context.Context, ...string) ([]byte, error) {
	r.before()
	return nil, r.err
}

func (r exitRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r exitRunner) RunOnce(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

// Only an interrupted run reads a failure as an interrupt, and then only one
// GitHub did not answer.
func TestApply_FailuresAndInterrupts(t *testing.T) {
	refused := &gh.ExitError{ExitCode: 1, Stderr: "gh: Validation Failed (HTTP 422)", APIError: &gh.APIError{Status: 422, Message: "Validation Failed"}}
	for _, tt := range []struct {
		name        string
		err         error
		interrupted bool
		want        string // the start of the error
	}{
		{"killed, not interrupted", &gh.ExitError{ExitCode: -1}, false, "update o/r variable:A: gh exited with code -1"},
		{"no output, not interrupted", &gh.ExitError{ExitCode: 1}, false, "update o/r variable:A: gh exited with code 1"},
		{"killed", &gh.ExitError{ExitCode: -1}, true, "outcome unknown: "},
		{"killed on Windows", &gh.ExitError{ExitCode: 1}, true, "outcome unknown: "},
		{"refused as the interrupt came", refused, true, "update o/r variable:A: Validation Failed (HTTP 422)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			runner := exitRunner{err: tt.err, before: func() {
				if tt.interrupted {
					cancel()
				}
			}}
			repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
				Spec: manifest.RepositorySpec{Variables: []manifest.Variable{{Name: "A", Value: "1"}, {Name: "B", Value: "2"}}}}
			var changes []Change
			for _, v := range repo.Spec.Variables {
				changes = append(changes, Change{Type: ChangeCreate, Resource: manifest.ResourceVariable, Name: "o/r", Field: v.Name, NewValue: v.Value})
			}
			results := NewProcessor(runner, nil).Apply(ctx, changes, []*manifest.Repository{repo}, nil)
			if len(results) != 2 || results[0].Err == nil || len(results[0].Err.Error()) < len(tt.want) || results[0].Err.Error()[:len(tt.want)] != tt.want {
				t.Fatalf("results = %+v, want the first to fail with %q", results, tt.want)
			}
			rest := `not applied: variable "A" failed`
			if tt.interrupted {
				rest = "not applied: interrupted"
			}
			if got := fmt.Sprint(results[1].Err); got != rest {
				t.Errorf("the change after it: %q, want %q", got, rest)
			}
		})
	}
}
