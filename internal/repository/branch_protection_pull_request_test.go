package repository

import (
	"context"
	"slices"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// A branch protection rule that does not require pull requests is not one
// that requires them with 0 approvals: the second takes no direct push.
// These tests run against the fake GitHub, whose response leaves
// required_pull_request_reviews out for the first, as GitHub's does.

// pullRequestRuleState is o/r with main protected with status checks, and
// with reviews as its pull request rule (nil: none).
func pullRequestRuleState(reviews *fakeReviews) fakeState {
	s := propState()
	s.Branches = []string{"main", "develop"}
	s.Protections = map[string]*fakeProtection{"main": {
		StatusChecks: &fakeStatusChecks{Strict: true, Checks: []fakeCheck{{Context: "ci"}}},
		Reviews:      reviews,
	}}
	return s
}

func planBranchProtection(t *testing.T, fake *fakeGitHub, repo *manifest.Repository) ([]Change, []*manifest.Repository, *Processor) {
	t.Helper()
	p := NewProcessor(fake, manifest.NewResolver(fake))
	changes, targets, err := p.Plan(context.Background(), []*manifest.Repository{repo}, PlanOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return changes, targets, p
}

func TestBranchProtection_PullRequestRule(t *testing.T) {
	zero, two := manifest.Ptr(0), manifest.Ptr(2)
	off, on := manifest.Ptr(false), manifest.Ptr(true)
	none := func() *fakeReviews { return nil }
	reviews := func(n int) func() *fakeReviews {
		return func() *fakeReviews { return &fakeReviews{Count: n, LastPushApproval: true} }
	}
	for _, tt := range []struct {
		name    string
		branch  string // default main; develop is not protected
		current func() *fakeReviews
		bp      manifest.BranchProtection
		plan    []string // the fields the plan shows, in order
		want    *fakeReviews
	}{
		{name: "none, left out", current: none, bp: manifest.BranchProtection{EnforceAdmins: on},
			plan: []string{"enforce_admins"}},
		{name: "none, 0 reviews", current: none, bp: manifest.BranchProtection{RequiredReviews: zero},
			plan: []string{"pull_request", "required_reviews"}, want: &fakeReviews{}},
		{name: "none, 2 reviews", current: none, bp: manifest.BranchProtection{RequiredReviews: two, DismissStaleReviews: off},
			plan: []string{"pull_request", "required_reviews", "dismiss_stale_reviews"}, want: &fakeReviews{Count: 2}},
		{name: "none, dismiss on", current: none, bp: manifest.BranchProtection{DismissStaleReviews: on},
			plan: []string{"pull_request", "dismiss_stale_reviews"}, want: &fakeReviews{DismissStale: true}},
		{name: "none, code owners on", current: none, bp: manifest.BranchProtection{RequireCodeOwnerReviews: on},
			plan: []string{"pull_request", "require_code_owner_reviews"}, want: &fakeReviews{CodeOwners: true}},
		{name: "none, settings off", current: none, bp: manifest.BranchProtection{DismissStaleReviews: off, RequireCodeOwnerReviews: off}},
		{name: "none, settings off and another change", current: none, bp: manifest.BranchProtection{DismissStaleReviews: off, RequireCodeOwnerReviews: off, EnforceAdmins: on},
			plan: []string{"enforce_admins"}},
		// What import used to write for a branch without the rule, with
		// one unrelated field edited.
		{name: "none, all three and another change", current: none, bp: manifest.BranchProtection{RequiredReviews: zero, DismissStaleReviews: off, RequireCodeOwnerReviews: off, EnforceAdmins: on},
			plan: []string{"pull_request", "required_reviews", "dismiss_stale_reviews", "require_code_owner_reviews", "enforce_admins"}, want: &fakeReviews{}},
		{name: "0 reviews, 0 reviews", current: reviews(0), bp: manifest.BranchProtection{RequiredReviews: zero},
			want: &fakeReviews{LastPushApproval: true}},
		{name: "0 reviews, left out", current: reviews(0), bp: manifest.BranchProtection{EnforceAdmins: on},
			plan: []string{"enforce_admins"}, want: &fakeReviews{LastPushApproval: true}},
		{name: "2 reviews, 0 reviews", current: reviews(2), bp: manifest.BranchProtection{RequiredReviews: zero},
			plan: []string{"required_reviews"}, want: &fakeReviews{LastPushApproval: true}},
		{name: "2 reviews, settings off and another change", current: reviews(2), bp: manifest.BranchProtection{DismissStaleReviews: off, EnforceAdmins: on},
			plan: []string{"enforce_admins"}, want: &fakeReviews{Count: 2, LastPushApproval: true}},
		{name: "stale reviews dismissed, turned off", current: func() *fakeReviews { return &fakeReviews{Count: 2, DismissStale: true} },
			bp: manifest.BranchProtection{DismissStaleReviews: off}, plan: []string{"dismiss_stale_reviews"}, want: &fakeReviews{Count: 2}},
		{name: "new protection, 0 reviews", branch: "develop", current: none, bp: manifest.BranchProtection{RequiredReviews: zero},
			plan: []string{"pattern", "pull_request", "required_reviews"}, want: &fakeReviews{}},
		{name: "new protection, settings off", branch: "develop", current: none, bp: manifest.BranchProtection{DismissStaleReviews: off, EnforceAdmins: on},
			plan: []string{"pattern", "dismiss_stale_reviews", "enforce_admins"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			branch := tt.branch
			if branch == "" {
				branch = "main"
			}
			tt.bp.Pattern = branch
			repo := &manifest.Repository{
				Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
				Spec:     manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{tt.bp}},
			}
			fake := newFakeGitHub("o", "r", pullRequestRuleState(tt.current()))
			changes, targets, p := planBranchProtection(t, fake, repo)
			var fields []string
			for _, c := range changes {
				for _, d := range c.Details {
					fields = append(fields, d.Field)
				}
			}
			if !slices.Equal(fields, tt.plan) {
				t.Errorf("plan shows %v, want %v", fields, tt.plan)
			}
			for _, r := range p.Apply(context.Background(), changes, targets, nil) {
				if r.Err != nil {
					t.Fatal(r.Err)
				}
			}
			got := fake.state().Protections[branch].Reviews
			if canonicalJSON(got) != canonicalJSON(tt.want) {
				t.Errorf("pull request rule after apply = %s, want %s", canonicalJSON(got), canonicalJSON(tt.want))
			}
			if again, _, _ := planBranchProtection(t, fake, repo); len(again) > 0 {
				t.Errorf("plan after apply still has changes: %s", formatChanges(again))
			}
		})
	}
}

// A manifest import wrote plans no change, and editing another field of it
// leaves the pull request rule as it is.
func TestBranchProtection_ImportKeepsPullRequestRule(t *testing.T) {
	for name, reviews := range map[string]*fakeReviews{
		"no rule":    nil,
		"0 reviews":  {},
		"one review": {Count: 1, DismissStale: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			fake := newFakeGitHub("o", "r", pullRequestRuleState(reviews))
			current, err := NewProcessor(fake, manifest.NewResolver(fake)).FetchRepository(ctx, "o", "r", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			bp := ToManifest(ctx, current, manifest.NewResolver(fake)).Spec.BranchProtection[0]
			for field, set := range map[string]bool{
				"required_reviews":           bp.RequiredReviews != nil,
				"dismiss_stale_reviews":      bp.DismissStaleReviews != nil,
				"require_code_owner_reviews": bp.RequireCodeOwnerReviews != nil,
			} {
				if set != (reviews != nil) {
					t.Errorf("import writes %s: %v, want %v", field, set, reviews != nil)
				}
			}

			repo := &manifest.Repository{
				Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
				Spec:     manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{bp}},
			}
			if changes, _, _ := planBranchProtection(t, fake, repo); len(changes) > 0 {
				t.Errorf("plan of what import wrote has changes: %s", formatChanges(changes))
			}

			before := canonicalJSON(fake.state().Protections["main"].Reviews)
			repo.Spec.BranchProtection[0].EnforceAdmins = manifest.Ptr(true)
			changes, targets, p := planBranchProtection(t, fake, repo)
			for _, r := range p.Apply(ctx, changes, targets, nil) {
				if r.Err != nil {
					t.Fatal(r.Err)
				}
			}
			after := fake.state().Protections["main"]
			if !after.EnforceAdmins {
				t.Error("enforce_admins was not applied")
			}
			if got := canonicalJSON(after.Reviews); got != before {
				t.Errorf("pull request rule = %s, want it left as %s", got, before)
			}
		})
	}
}

// The plan that deletes a protection lists the pull request fields only when
// it requires pull requests.
func TestBranchProtection_DeleteShowsPullRequestRule(t *testing.T) {
	for name, reviews := range map[string]*fakeReviews{"no rule": nil, "0 reviews": {}} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeGitHub("o", "r", pullRequestRuleState(reviews))
			changes, _, _ := planBranchProtection(t, fake, &manifest.Repository{
				Metadata:  manifest.RepositoryMetadata{Owner: "o", Name: "r"},
				Reconcile: &manifest.RepositoryReconcile{BranchProtection: manifest.Ptr(manifest.CollectionReconcileAuthoritative)},
				Spec:      manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{}, BranchProtectionSet: true},
			})
			if len(changes) != 1 {
				t.Fatalf("changes = %s, want one deletion", formatChanges(changes))
			}
			var fields []string
			for _, d := range changes[0].Details {
				fields = append(fields, d.Field)
			}
			for _, f := range []string{"required_reviews", "dismiss_stale_reviews", "require_code_owner_reviews"} {
				if slices.Contains(fields, f) != (reviews != nil) {
					t.Errorf("deletion shows %v; want %s: %v", fields, f, reviews != nil)
				}
			}
		})
	}
}

func TestFetchBranchProtectionRule_PullRequest(t *testing.T) {
	for body, want := range map[string]*CurrentPullRequestRule{
		`{}`:                                     nil,
		`{"required_pull_request_reviews":null}`: nil,
		`{"required_pull_request_reviews":{"required_approving_review_count":0}}`:                              {},
		`{"required_pull_request_reviews":{"required_approving_review_count":2,"dismiss_stale_reviews":true}}`: {RequiredReviews: 2, DismissStaleReviews: true},
	} {
		p := NewProcessor(&gh.MockRunner{Responses: map[string][]byte{"api repos/o/r/branches/main/protection": []byte(body)}}, nil)
		bp, err := p.fetchBranchProtectionRule(context.Background(), "o", "r", "main")
		if err != nil {
			t.Fatal(err)
		}
		if got := bp.PullRequest; (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Errorf("%s: pull request rule = %+v, want %+v", body, got, want)
		}
	}
}
