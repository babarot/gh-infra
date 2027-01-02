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

// A change is sent to the object the plan read. When that one is gone or has
// another name by the time of apply, apply writes nothing, not even to one
// that took its name, says why, and the next plan and apply converge.
// TestApplyRulesetUpdate_ChangedAfterPlan does the same for rulesets.
func TestApply_ObjectChangedAfterPlan(t *testing.T) {
	authoritative := manifest.Ptr(manifest.CollectionReconcileAuthoritative)
	policyUpdate := manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{Name: "main", Enforcement: "evaluate"}}}
	policyDelete := manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{Name: "main", Enforcement: "active"}}}
	policyRecon := &manifest.RepositoryReconcile{ActionsPolicies: authoritative}
	milestone := manifest.RepositorySpec{Milestones: []manifest.Milestone{{Title: "v1", Description: manifest.Ptr("new")}}}
	autolinkUpdate := manifest.RepositorySpec{AutolinksSet: true, Autolinks: []manifest.Autolink{{KeyPrefix: "JIRA-", URLTemplate: "https://new.example/<num>"}}}
	autolinkDelete := manifest.RepositorySpec{AutolinksSet: true}
	autolinkRecon := &manifest.RepositoryReconcile{Autolinks: authoritative}

	const again = "it was deleted or created again after the plan read it; run plan again"
	const policyGone = `actions policy "main" (ID 1) no longer exists on o/r: ` + again
	const milestoneGone = `milestone "v1" (number 1) no longer exists on o/r: ` + again
	const autolinkGone = `autolink "JIRA-" (ID 1) is no longer on GitHub: ` + again

	for _, tt := range []struct {
		name     string
		spec     manifest.RepositorySpec
		recon    *manifest.RepositoryReconcile
		change   func(*fakeState)
		want     string
		notFound bool // the error is GitHub's 404
	}{
		{"policy update, deleted", policyUpdate, nil, func(s *fakeState) {
			s.ActionsPolicies = slices.Delete(s.ActionsPolicies, 0, 1)
		}, policyGone, true},
		{"policy update, created again", policyUpdate, nil, func(s *fakeState) {
			s.ActionsPolicies[0].ID = 50
		}, policyGone, true},
		{"policy update, renamed", policyUpdate, nil, func(s *fakeState) {
			s.ActionsPolicies[0].Name = "ci"
		}, `actions policy "main" (ID 1) was renamed to "ci" after the plan read it; run plan again`, false},
		{"policy delete, deleted", policyDelete, policyRecon, func(s *fakeState) {
			s.ActionsPolicies = slices.Delete(s.ActionsPolicies, 1, 2)
		}, "actions_policy:deploy", true},
		{"policy delete, created again", policyDelete, policyRecon, func(s *fakeState) {
			s.ActionsPolicies[1].ID = 50
		}, "actions_policy:deploy", true},
		{"milestone update, deleted", milestone, nil, func(s *fakeState) {
			s.Milestones = slices.Delete(s.Milestones, 0, 1)
		}, milestoneGone, false},
		{"milestone update, created again", milestone, nil, func(s *fakeState) {
			s.Milestones[0].Number = 50
		}, milestoneGone, false},
		{"milestone update, renamed", milestone, nil, func(s *fakeState) {
			s.Milestones[0].Title = "v1.0"
		}, `milestone "v1" (number 1) was renamed to "v1.0" after the plan read it; run plan again`, false},
		{"autolink update, deleted", autolinkUpdate, nil, func(s *fakeState) {
			s.Autolinks = slices.Delete(s.Autolinks, 0, 1)
		}, autolinkGone, false},
		{"autolink update, created again", autolinkUpdate, nil, func(s *fakeState) {
			s.Autolinks[0].ID, s.Autolinks[0].URLTemplate = 50, "https://other.example/<num>"
		}, autolinkGone, false},
		{"autolink delete, deleted", autolinkDelete, autolinkRecon, func(s *fakeState) {
			s.Autolinks = slices.Delete(s.Autolinks, 0, 1)
		}, autolinkGone, false},
		{"autolink delete, created again", autolinkDelete, autolinkRecon, func(s *fakeState) {
			s.Autolinks[0].ID, s.Autolinks[0].URLTemplate = 50, "https://other.example/<num>"
		}, autolinkGone, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			s := propPoliciesState()
			s.Autolinks = propAutolinks()
			fake := newFakeGitHub("o", "r", s)
			p := NewProcessor(fake, manifest.NewResolver(fake))
			repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Reconcile: tt.recon, Spec: tt.spec}
			changes, targets, err := p.Plan(ctx, []*manifest.Repository{repo}, PlanOptions{}, nil)
			if err != nil || len(changes) == 0 {
				t.Fatalf("plan = %s, %v", formatChanges(changes), err)
			}
			tt.change(&fake.s)
			results := p.Apply(ctx, changes, targets, nil)
			if len(results) == 0 || results[0].Err == nil || !strings.Contains(results[0].Err.Error(), tt.want) {
				t.Fatalf("results = %+v, want an error with %s\nwrites: %q", results, tt.want, fake.writes)
			}
			if got := errors.Is(results[0].Err, gh.ErrNotFound); got != tt.notFound {
				t.Errorf("is ErrNotFound = %v, want %v", got, tt.notFound)
			}
			if len(fake.writes) > 0 {
				t.Errorf("wrote %q", fake.writes)
			}
			checkApplyProperties(t, fake.state(), repo, false)
		})
	}
}

// A policy is updated from what it is at apply, not at plan: what the
// manifest leaves out keeps a value set on GitHub in between. Another policy
// that cannot be read does not stop the update.
func TestApplyActionsPolicyUpdate_KeepsWhatChangedAfterPlan(t *testing.T) {
	ctx := context.Background()
	fake := newFakeGitHub("o", "r", propPoliciesState())
	runner := &unreadableRunner{Runner: fake}
	p := NewProcessor(runner, manifest.NewResolver(fake))
	repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{Name: "deploy", Enforcement: "active",
			WorkflowPath: &manifest.ActionsPolicyWorkflowPath{Include: []string{".github/workflows/release.yml"}}}}}}
	changes, targets, err := p.Plan(ctx, []*manifest.Repository{repo}, PlanOptions{}, nil)
	if err != nil || len(changes) != 1 {
		t.Fatalf("plan = %s, %v", formatChanges(changes), err)
	}

	deploy := fake.findPolicy(2)
	actors := map[string]any{"type": "restrict_actions_actors", "parameters": map[string]any{"allowed_actors": []any{map[string]any{"id": 1.0, "type": "User"}}}}
	deploy.Rules = append(deploy.Rules, actors)
	deploy.Conditions = map[string]any{"workflow_path": map[string]any{"include": []any{".github/workflows/deploy.yml"}, "exclude": []any{".github/workflows/new.yml"}}}
	runner.cmd, runner.err = "api repos/o/r/actions/policies/1", forbidden("no")

	for _, r := range p.Apply(ctx, changes, targets, nil) {
		if r.Err != nil {
			t.Fatal(r.Err)
		}
	}
	if deploy.Enforcement != "active" || len(deploy.Rules) != 2 || canonicalJSON(deploy.Rules[1]) != canonicalJSON(actors) {
		t.Errorf("deploy = %+v, want it active with the actors rule kept", deploy)
	}
	want := `{"exclude":[".github/workflows/new.yml"],"include":[".github/workflows/release.yml"]}`
	if got := canonicalJSON(deploy.Conditions["workflow_path"]); got != want {
		t.Errorf("workflow_path = %s, want %s", got, want)
	}
}
