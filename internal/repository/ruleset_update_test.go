package repository

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

func rulesetRepo(rs manifest.Ruleset) []*manifest.Repository {
	return []*manifest.Repository{{
		Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec:     manifest.RepositorySpec{Rulesets: []manifest.Ruleset{rs}},
	}}
}

// An update changes the ruleset the plan read. When that one is gone or has
// another name by the time of apply, apply writes nothing, says why, and the
// next plan and apply converge.
func TestApplyRulesetUpdate_ChangedAfterPlan(t *testing.T) {
	index := func(s *fakeState) int {
		return slices.IndexFunc(s.Rulesets, func(rs *fakeRuleset) bool { return rs.Name == "protect-main" })
	}
	for _, tt := range []struct {
		name     string
		change   func(*fakeState)
		want     string
		notFound bool
	}{
		{"deleted", func(s *fakeState) {
			s.Rulesets = slices.Delete(s.Rulesets, index(s), index(s)+1)
		}, `ruleset "protect-main" (ID 1) not found: it was deleted or created again after the plan read it; run plan again`, true},
		{"created again", func(s *fakeState) {
			s.Rulesets[index(s)].ID = 50
		}, `ruleset "protect-main" (ID 1) not found: it was deleted or created again after the plan read it; run plan again`, true},
		{"renamed", func(s *fakeState) {
			s.Rulesets[index(s)].Name = "main"
		}, `ruleset "protect-main" (ID 1) was renamed to "main" after the plan read it; run plan again`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			fake := newFakeGitHub("o", "r", propRulesState())
			p := NewProcessor(fake, manifest.NewResolver(fake))
			repos := rulesetRepo(manifest.Ruleset{Name: "protect-main", Target: manifest.Ptr("branch"), Enforcement: manifest.Ptr("evaluate")})
			changes, targets, err := p.Plan(ctx, repos, PlanOptions{}, nil)
			if err != nil || len(changes) != 1 {
				t.Fatalf("plan = %s, %v", formatChanges(changes), err)
			}
			tt.change(&fake.s)
			results := p.Apply(ctx, changes, targets, nil)
			if len(results) != 1 || results[0].Err == nil || !strings.Contains(results[0].Err.Error(), tt.want) {
				t.Fatalf("results = %+v, want an error with %s", results, tt.want)
			}
			if got := errors.Is(results[0].Err, gh.ErrNotFound); got != tt.notFound {
				t.Errorf("is ErrNotFound = %v, want %v", got, tt.notFound)
			}
			if len(fake.writes) > 0 {
				t.Errorf("wrote %q", fake.writes)
			}
			checkApplyProperties(t, fake.state(), repos[0], false)
		})
	}
}

// rulesetRunner changes the answers about ruleset 1.
type rulesetRunner struct {
	*fakeGitHub
	get, put func(map[string]any)
	sent     map[string]any
}

func (r *rulesetRunner) answer(out []byte, err error, edit func(map[string]any)) ([]byte, error) {
	if err != nil || edit == nil {
		return out, err
	}
	m := mustJSONMap(json.RawMessage(out))
	edit(m)
	return mustJSON(m), nil
}

func (r *rulesetRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	out, err := r.fakeGitHub.Run(ctx, args...)
	if len(args) == 2 && args[1] == "repos/o/r/rulesets/1" {
		return r.answer(out, err, r.get)
	}
	return out, err
}

func (r *rulesetRunner) RunWithStdin(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	out, err := r.fakeGitHub.RunWithStdin(ctx, body, args...)
	r.sent = mustJSONMap(json.RawMessage(body))
	return r.answer(out, err, r.put)
}

// GitHub keeps the bypass actors a PUT leaves out and removes them for an
// empty list, so actors that are not in the answer are left out too. A token
// that can write a ruleset but does not see its actors was not observed; the
// test makes one up.
func TestApplyRulesetUpdate_BypassActorsNotReturned(t *testing.T) {
	for name, get := range map[string]func(map[string]any){
		"left out": func(m map[string]any) { delete(m, "bypass_actors") },
		"null":     func(m map[string]any) { m["bypass_actors"] = nil },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := &rulesetRunner{fakeGitHub: newFakeGitHub("o", "r", propRulesState()), get: get}
			p := NewProcessor(r, manifest.NewResolver(r))
			changes, targets, err := p.Plan(ctx, rulesetRepo(manifest.Ruleset{Name: "protect-main", Enforcement: manifest.Ptr("evaluate")}), PlanOptions{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, res := range p.Apply(ctx, changes, targets, nil) {
				if res.Err != nil {
					t.Fatal(res.Err)
				}
			}
			if v, ok := r.sent["bypass_actors"]; ok || r.sent["enforcement"] != "evaluate" {
				t.Errorf("sent bypass_actors %v, enforcement %v; want them left out, and evaluate", v, r.sent["enforcement"])
			}
			if got := len(r.s.Rulesets[0].BypassActors); got != 1 {
				t.Errorf("the ruleset has %d bypass actors after the update, want the one it had", got)
			}
		})
	}
}

// A target GitHub answers with success but does not save is a failure.
func TestApplyRulesetUpdate_TargetNotSaved(t *testing.T) {
	for _, tt := range []struct {
		name string
		put  func(map[string]any)
		want string
	}{
		{"kept", func(m map[string]any) { m["target"] = "branch" }, "applied target=tag but GitHub reports target=branch"},
		{"not in the answer", func(m map[string]any) { delete(m, "target") }, ""},
		{"saved", nil, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			r := &rulesetRunner{fakeGitHub: newFakeGitHub("o", "r", propRulesState()), put: tt.put}
			p := NewProcessor(r, manifest.NewResolver(r))
			changes, targets, err := p.Plan(ctx, rulesetRepo(manifest.Ruleset{
				Name: "protect-main", Target: manifest.Ptr("tag"),
				Conditions: &manifest.RulesetConditions{RefName: &manifest.RulesetRefCondition{Include: []string{"refs/tags/v*"}}},
				Rules:      manifest.RulesetRules{PullRequest: &manifest.RulesetPullRequest{Disabled: true}},
			}), PlanOptions{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			results := p.Apply(ctx, changes, targets, nil)
			if len(results) != 1 {
				t.Fatalf("%d results", len(results))
			}
			switch err := results[0].Err; {
			case tt.want == "" && err != nil:
				t.Error(err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("err = %v, want one with %s", err, tt.want)
			}
		})
	}
}
