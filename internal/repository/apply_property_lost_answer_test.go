package repository

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// GitHub makes a change and its answer is lost. A write whose second answer
// would be a failure is made once and reported as outcome unknown, whatever
// kind of change it is, and the next plan shows that it was made. The changes
// after it are not tried, so each apply goes on to the next one. The same holds
// for a write that is sent again and never answered (resent). The other writes
// sent again are covered by every other property test: the fake makes each of
// them twice (handleResent).
func TestApplyPropertiesLostAnswer(t *testing.T) {
	ptr, bptr := manifest.Ptr[string], manifest.Ptr[bool]
	authoritative := manifest.Ptr(manifest.CollectionReconcileAuthoritative)
	for _, tt := range []struct {
		name  string
		state func() fakeState
		spec  manifest.RepositorySpec
		recon *manifest.RepositoryReconcile
		lost  int // changes made whose answer is lost
		// resent loses the answers to the writes that are sent again too.
		resent bool
	}{
		{name: "labels created, renamed and deleted", lost: 3, recon: &manifest.RepositoryReconcile{Labels: authoritative},
			spec: manifest.RepositorySpec{Labels: []manifest.Label{
				{Name: "BUG", Color: "d73a4a"}, {Name: "new", Color: "00ff00"},
			}}},
		{name: "milestone created", lost: 1, spec: manifest.RepositorySpec{Milestones: []manifest.Milestone{{Title: "v3"}}}},
		{name: "visibility", lost: 1, spec: manifest.RepositorySpec{Visibility: ptr("private")}},
		{name: "settings turned off", lost: 2, spec: manifest.RepositorySpec{
			ReleaseImmutability: bptr(false), Security: &manifest.Security{AutomatedSecurityFixes: bptr(false)},
		}},
		{name: "pages enabled", lost: 1, spec: manifest.RepositorySpec{Pages: &manifest.Pages{BuildType: ptr("workflow")}}},
		{name: "autolinks created and deleted", lost: 3, recon: &manifest.RepositoryReconcile{Autolinks: authoritative},
			state: func() fakeState { s := propState(); s.Autolinks = propAutolinks(); return s },
			spec:  manifest.RepositorySpec{Autolinks: []manifest.Autolink{{KeyPrefix: "OPS-", URLTemplate: "https://ops.example/<num>"}}}},
		{name: "rulesets created and deleted", lost: 2, recon: &manifest.RepositoryReconcile{Rulesets: authoritative},
			state: propRulesState,
			spec: manifest.RepositorySpec{Rulesets: []manifest.Ruleset{
				{Name: "protect-main", Enforcement: ptr("active")},
				{Name: "new", Target: ptr("branch"), Enforcement: ptr("active"), Rules: manifest.RulesetRules{Deletion: bptr(true)},
					Conditions: &manifest.RulesetConditions{RefName: &manifest.RulesetRefCondition{Include: []string{"refs/heads/x"}}}},
			}}},
		{name: "branch protection deleted", lost: 1, recon: &manifest.RepositoryReconcile{BranchProtection: authoritative},
			state: propRulesState,
			spec:  manifest.RepositorySpec{BranchProtection: []manifest.BranchProtection{{Pattern: "main"}}}},
		{name: "actions policies created and deleted", lost: 4, recon: &manifest.RepositoryReconcile{ActionsPolicies: authoritative},
			state: propPoliciesState,
			spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{
				Name: "new", Enforcement: "active",
				Rules: manifest.ActionsPolicyRules{RestrictActionEvents: &manifest.ActionsPolicyEvents{AllowedEvents: []string{"push"}}},
			}}}},
		{name: "settings sent again", lost: 3, resent: true, spec: manifest.RepositorySpec{
			Description: ptr("new"), Topics: []string{"new"}, Features: &manifest.Features{Wiki: bptr(false)},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := propState()
			if tt.state != nil {
				s = tt.state()
			}
			ctx := context.Background()
			fake := newFakeGitHub("o", "r", s)
			fake.loseAnswers, fake.loseResent = true, tt.resent
			p := NewProcessor(fake, manifest.NewResolver(fake))
			repos := []*manifest.Repository{{
				Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Reconcile: tt.recon, Spec: tt.spec,
			}}
			unknown := 0
			for run := 0; run <= tt.lost; run++ {
				changes, targets, err := p.Plan(ctx, repos, PlanOptions{}, nil)
				if err != nil {
					t.Fatal(err)
				}
				before := unknown
				for _, r := range p.Apply(ctx, changes, targets, nil) {
					switch {
					case r.NotApplied():
						if unknown == before || !strings.Contains(r.Err.Error(), "it is not known whether") {
							t.Errorf("%s %s: %v, want it only after an unknown outcome, and saying so", r.Change.Resource, r.Change.Field, r.Err)
						}
					case unknown > before:
						t.Errorf("%s %s was tried after an unknown outcome", r.Change.Resource, r.Change.Field)
					case errors.Is(r.Err, gh.ErrOutcomeUnknown):
						unknown++
					case r.Err != nil:
						t.Errorf("%s %s: %v, want applied or outcome unknown", r.Change.Resource, r.Change.Field, r.Err)
					}
				}
			}
			if unknown != tt.lost || len(fake.lost) != tt.lost {
				t.Errorf("%d changes with an unknown outcome, %d answers lost, want %d\nlost: %q", unknown, len(fake.lost), tt.lost, fake.lost)
			}
			slices.Sort(fake.lost)
			if n := len(fake.lost); len(slices.Compact(fake.lost)) != n {
				t.Errorf("a write was sent again: %q", fake.lost)
			}
			again, _, err := p.Plan(ctx, repos, PlanOptions{}, nil)
			if err != nil || len(again) > 0 {
				t.Errorf("plan after apply: %s, %v; want no changes, as GitHub made them", formatChanges(again), err)
			}
		})
	}
}

// A repository whose create has an unknown outcome may exist: the rest is not
// applied, and the reason does not say that the repository is missing.
func TestApplyLostAnswerOfACreate(t *testing.T) {
	repo, changes := newRepoChanges()
	fake := newMissingFakeGitHub("o", "r", nil)
	fake.loseAnswers = true
	results := NewProcessor(fake, nil).Apply(context.Background(), changes, []*manifest.Repository{repo}, nil)
	if len(results) != 3 || !errors.Is(results[0].Err, gh.ErrOutcomeUnknown) {
		t.Fatalf("results = %+v", results)
	}
	for _, r := range results[1:] {
		if want := "not applied: it is not known whether the repository was created"; !r.NotApplied() || r.Err.Error() != want {
			t.Errorf("%s: err = %v, want %s", r.Change.Field, r.Err, want)
		}
	}
	if len(fake.writes) != 1 {
		t.Errorf("writes = %q, want only the create", fake.writes)
	}
}
