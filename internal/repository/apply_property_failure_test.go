package repository

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// changeCounter counts the changes a repository's apply has reported, so the
// fake can refuse the writes of one of them.
type changeCounter struct {
	noopProgressReporter
	n int
}

func (c *changeCounter) Step(string, StepOutcome) { c.n++ }

// wholeApply is a repository in one of the states apply starts from, and a
// manifest that changes nearly everything in it.
type wholeApply struct {
	name string
	fake func() *fakeGitHub
	spec manifest.RepositorySpec
}

func wholeApplies() (applies []wholeApply, recon *manifest.RepositoryReconcile) {
	ptr, bptr := manifest.Ptr[string], manifest.Ptr[bool]
	authoritative := manifest.Ptr(manifest.CollectionReconcileAuthoritative)
	recon = &manifest.RepositoryReconcile{Labels: authoritative, BranchProtection: authoritative, Rulesets: authoritative}
	everything := manifest.RepositorySpec{
		Description: ptr("new"), Homepage: ptr("https://new.example.com"), Topics: []string{"go", "tool"}, Visibility: ptr("private"),
		ReleaseImmutability: bptr(false),
		Features:            &manifest.Features{Wiki: bptr(false), PullRequests: &manifest.PullRequests{Enabled: bptr(false)}},
		MergeStrategy:       &manifest.MergeStrategy{AllowRebaseMerge: bptr(false), SquashMergeCommitTitle: ptr("PR_TITLE")},
		Security:            &manifest.Security{VulnerabilityAlerts: bptr(true), AutomatedSecurityFixes: bptr(true), PrivateVulnerabilityReporting: bptr(true)},
		Labels:              []manifest.Label{{Name: "bug", Color: "ff0000"}, {Name: "new", Color: "00ff00"}},
		Milestones:          []manifest.Milestone{{Title: "v3"}},
		Autolinks:           []manifest.Autolink{{KeyPrefix: "JIRA-", URLTemplate: "https://jira.example/<num>"}},
		Secrets:             []manifest.Secret{{Name: "NEW", Value: "s3cret"}},
		Variables:           []manifest.Variable{{Name: "ENV", Value: "dev"}},
		Actions:             &manifest.Actions{Enabled: bptr(true), AllowedActions: ptr("all")},
		BranchProtection:    []manifest.BranchProtection{{Pattern: "main", RequiredReviews: manifest.Ptr(2)}},
		Rulesets: []manifest.Ruleset{{Name: "tags", Enforcement: ptr("evaluate")}, {Name: "new", Target: ptr("branch"), Enforcement: ptr("active"),
			Rules: manifest.RulesetRules{Deletion: bptr(true)}, Conditions: &manifest.RulesetConditions{RefName: &manifest.RulesetRefCondition{Include: []string{"refs/heads/x"}}}}},
	}
	archived := everything
	archived.Archived = bptr(false)
	pages := everything
	pages.Pages = &manifest.Pages{BuildType: ptr("legacy"), Source: &manifest.PagesSource{Branch: "main"}}

	return []wholeApply{
		{"a repository that exists", func() *fakeGitHub { return newFakeGitHub("o", "r", propRulesState()) }, everything},
		{"an archived repository", func() *fakeGitHub {
			s := propRulesState()
			s.Repo.Archived = true
			return newFakeGitHub("o", "r", s)
		}, archived},
		{"a new repository", func() *fakeGitHub {
			f := newMissingFakeGitHub("o", "r", githubDefaultLabels)
			f.s.Org = propRulesState().Org
			f.s.Org.Plan = "pro"
			return f
		}, pages},
	}, recon
}

// Whichever change of a repository fails, the changes before it are applied,
// the changes after it are not tried and say so, and once the cause is gone
// one more apply reaches what the manifest declares. refuseAfter is how many
// writes of the change GitHub accepts before it refuses the rest.
func TestApplyPropertiesAfterAFailure(t *testing.T) {
	applies, recon := wholeApplies()
	for _, tt := range applies {
		t.Run(tt.name, func(t *testing.T) {
			failures := 0
			for _, refuseAfter := range []int{0, 1} {
				for k, total := 0, 1; k < total; k++ {
					ctx := context.Background()
					fake := tt.fake()
					p := NewProcessor(fake, manifest.NewResolver(fake))
					p.sleep = func(context.Context, time.Duration) error { return nil }
					repos := []*manifest.Repository{{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Reconcile: recon, Spec: tt.spec}}
					changes, targets, err := p.Plan(ctx, repos, PlanOptions{}, nil)
					if err != nil {
						t.Fatal(err)
					}
					total = len(changes)

					counter := &changeCounter{}
					accepted := 0
					fake.refuse = func(string) bool {
						if counter.n != k {
							return false
						}
						accepted++
						return accepted > refuseAfter
					}
					writesAtFailure := -1
					fake.onRefuse = func() { writesAtFailure = len(fake.writes) }
					results := p.Apply(ctx, changes, targets, counter)
					fake.refuse = nil
					if writesAtFailure < 0 {
						continue // the change makes no more than refuseAfter writes
					}
					failures++
					failed := changes[k].Resource + " " + changes[k].Field
					if len(results) != len(changes) {
						t.Fatalf("%s failed: %d results for %d changes", failed, len(results), len(changes))
					}
					for i, r := range results {
						held := r.Err != nil && strings.HasPrefix(r.Err.Error(), "not applied: ")
						switch {
						case i < k && r.Err != nil:
							t.Errorf("%s failed: %s before it: %v", failed, r.Change.Field, r.Err)
						case i == k && (r.Err == nil || held):
							t.Errorf("%s: err = %v, want its own failure", failed, r.Err)
						case i > k && !held:
							t.Errorf("%s failed: %s %s after it: err = %v, want not applied", failed, r.Change.Resource, r.Change.Field, r.Err)
						}
					}
					// Deleting default labels goes on after one it could not delete.
					if !IsDefaultLabelsDeletion(changes[k]) && len(fake.writes) != writesAtFailure {
						t.Errorf("%s failed: written after it: %q", failed, fake.writes[writesAtFailure:])
					}

					applyAll := func() int {
						changes, targets, err := p.Plan(ctx, repos, PlanOptions{}, nil)
						if err != nil {
							t.Fatalf("%s failed: the next plan: %v", failed, err)
						}
						for _, r := range p.Apply(ctx, changes, targets, nil) {
							if r.Err != nil {
								t.Errorf("%s failed: the next apply: %s %s: %v", failed, r.Change.Resource, r.Change.Field, r.Err)
							}
						}
						return len(changes)
					}
					applyAll()
					if fake.created {
						// What needs a branch waits for a commit.
						fake.s.Repo.DefaultBranch, fake.s.Branches = "main", []string{"main"}
						if applyAll() == 0 {
							t.Errorf("%s failed: branch protection and Pages are not planned once the branch exists", failed)
						}
					}
					if again, _, err := p.Plan(ctx, repos, PlanOptions{}, nil); err != nil || len(again) > 0 {
						t.Errorf("%s failed: the last plan still has changes: %s, %v", failed, formatChanges(again), err)
					}
				}
			}
			if failures < 5 {
				t.Errorf("only %d failures were tried", failures)
			}
		})
	}
}

// The reason names the change that failed, and tells a failure from an
// outcome that is not known.
func TestNotAppliedReason(t *testing.T) {
	label := []Change{
		{Type: ChangeCreate, Resource: manifest.ResourceLabel, Name: "o/r", Field: "bug"},
		{Type: ChangeCreate, Resource: manifest.ResourceVariable, Name: "o/r", Field: "ENV", NewValue: "dev"},
	}
	repo, created := newRepoChanges()
	labelsDeletion := append(slices.Clone(created[:1]), DefaultLabelsDeletion("o/r"), created[2])
	for _, tt := range []struct {
		name    string
		changes []Change
		fail    string
		lost    bool
		want    string
	}{
		{"a label", label, "label create", false, `not applied: label "bug" failed`},
		{"a label, lost", label, "label create", true, `not applied: it is not known whether label "bug" was applied`},
		{"the create", created, "repo create", false, "not applied: the repository was not created"},
		{"the create, lost", created, "repo create", true, "not applied: it is not known whether the repository was created"},
		{"a setting after the create", created, "api repos/o/r/topics", false, "not applied: a setting of the new repository failed"},
		{"a setting after the create, lost", created, "api repos/o/r/topics", true, "not applied: it is not known whether a setting of the new repository was applied"},
		{"the default labels", labelsDeletion, "api repos/o/r/labels", false, "not applied: the deletion of GitHub's default labels failed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &failRunner{fail: []string{tt.fail}, msg: "boom"}
			if tt.lost {
				runner.err = &gh.OutcomeUnknownError{Err: errors.New("EOF")}
			}
			results := NewProcessor(runner, nil).Apply(context.Background(), tt.changes, []*manifest.Repository{repo}, nil)
			last := results[len(results)-1]
			if last.Err == nil || last.Err.Error() != tt.want {
				t.Errorf("err = %v, want %s", last.Err, tt.want)
			}
		})
	}
}

// A repository that exists without a commit gets what needs a branch from a
// later plan, as a new one does: GitHub would refuse it, and the failure would
// keep back the files that make the branch.
func TestPlan_ARepositoryWithoutCommits(t *testing.T) {
	ptr := manifest.Ptr[string]
	for name, pages := range map[string]*manifest.Pages{
		"legacy":   {BuildType: ptr("legacy"), Source: &manifest.PagesSource{Branch: "main"}},
		"workflow": {BuildType: ptr("workflow")},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeGitHub("o", "r", propState())
			fake.s.Repo.DefaultBranch, fake.s.Branches = "", nil
			p := NewProcessor(fake, manifest.NewResolver(fake))
			repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Spec: manifest.RepositorySpec{
				Description:      ptr("new"),
				BranchProtection: []manifest.BranchProtection{{Pattern: "main", RequiredReviews: manifest.Ptr(1)}},
				Pages:            pages,
			}}
			changes, targets, err := p.Plan(context.Background(), []*manifest.Repository{repo}, PlanOptions{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(changes) != 1 || changes[0].Field != "description" {
				t.Errorf("plan = %s, want the description only", formatChanges(changes))
			}
			want := []string{
				"branch protection for main is applied by a later plan, once the branch exists",
				"pages is enabled by a later plan, once the repository has commits",
			}
			if notes := p.DeferredNotes("o/r"); !slices.Equal(notes, want) {
				t.Errorf("notes = %q, want %q", notes, want)
			}
			for _, r := range p.Apply(context.Background(), changes, targets, nil) {
				if r.Err != nil {
					t.Error(r.Err)
				}
			}

			fake.s.Repo.DefaultBranch, fake.s.Branches = "main", []string{"main"}
			checkApplyProperties(t, fake.state(), repo, false)
			if _, _, err := p.Plan(context.Background(), []*manifest.Repository{repo}, PlanOptions{}, nil); err != nil {
				t.Fatal(err)
			}
			if notes := p.DeferredNotes("o/r"); len(notes) != 0 {
				t.Errorf("notes once the branch exists = %q, want none", notes)
			}
		})
	}
}
