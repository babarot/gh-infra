package repository

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

func actorOf(a manifest.RulesetBypassActor) manifest.Ruleset {
	a.BypassMode = "always"
	return manifest.Ruleset{BypassActors: []manifest.RulesetBypassActor{a}}
}

func checkOf(checks ...manifest.RulesetStatusCheck) manifest.Ruleset {
	return manifest.Ruleset{Rules: manifest.RulesetRules{RequiredStatusChecks: &manifest.RulesetStatusChecks{Contexts: checks}}}
}

// A name in a ruleset that GitHub does not have stops the plan, whether the
// ruleset or the repository exists or not.
func TestPlan_RulesetNameNotFound(t *testing.T) {
	for name, tt := range map[string]struct {
		rs   manifest.Ruleset
		want string
	}{
		"team":             {actorOf(manifest.RulesetBypassActor{Team: "nope"}), `bypass_actors: resolve team "nope": not found in o (no such team, or the token cannot see it)`},
		"app":              {actorOf(manifest.RulesetBypassActor{App: "nope"}), `write id:<App ID>`},
		"custom role":      {actorOf(manifest.RulesetBypassActor{CustomRole: "nope"}), `not found in o`},
		"status check app": {checkOf(manifest.RulesetStatusCheck{Context: "ci", App: "nope"}), `rules.required_status_checks: `},
	} {
		for _, where := range []string{"new", "protect-main", "new repository"} {
			t.Run(name+"/"+where, func(t *testing.T) {
				fake := newFakeGitHub("o", "r", propRulesState())
				fake.missing = where == "new repository"
				rs := tt.rs
				rs.Name = where
				p := NewProcessor(fake, manifest.NewResolver(fake))
				changes, _, err := p.Plan(context.Background(), rulesetRepo(rs), PlanOptions{}, nil)
				if !errors.Is(err, manifest.ErrNameNotFound) || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), `ruleset "`+where+`": `) {
					t.Errorf("err = %v, want ErrNameNotFound with %q", err, tt.want)
				}
				if len(changes) > 0 {
					t.Errorf("changes = %s", formatChanges(changes))
				}
			})
		}
	}
}

// A name that could not be looked up leaves its repository out and says so.
// The others are planned.
func TestPlan_RulesetNameUnreadable(t *testing.T) {
	for name, tt := range map[string]struct {
		cmd string
		rs  manifest.Ruleset
		err error
	}{
		"team 403":         {"api orgs/o/teams/platform", actorOf(manifest.RulesetBypassActor{Team: "platform"}), gh.ErrForbidden},
		"team 503":         {"api orgs/o/teams/platform", actorOf(manifest.RulesetBypassActor{Team: "platform"}), errors.New("HTTP 503")},
		"custom roles 404": {"api orgs/o/custom-repository-roles", actorOf(manifest.RulesetBypassActor{CustomRole: "triage-plus"}), gh.ErrNotFound},
		"status check app": {"api apps/ci", checkOf(manifest.RulesetStatusCheck{Context: "ci", App: "ci"}), gh.ErrForbidden},
	} {
		for _, rsName := range []string{"protect-main", "new"} {
			t.Run(name+"/"+rsName, func(t *testing.T) {
				fake := newFakeGitHub("o", "r", propRulesState())
				runner := &unreadableRunner{Runner: fake, cmd: tt.cmd, err: tt.err}
				rs := tt.rs
				rs.Name = rsName
				// The second one is the same repository without a name to resolve.
				repos := append(rulesetRepo(rs), rulesetRepo(manifest.Ruleset{Name: "tags", Enforcement: manifest.Ptr("evaluate")})...)
				tracker := &errTracker{}
				changes, targets, err := NewProcessor(runner, manifest.NewResolver(runner)).Plan(context.Background(), repos, PlanOptions{}, tracker)
				if err != nil {
					t.Fatalf("plan stopped: %v", err)
				}
				if errs := tracker.errors["o/r"]; len(errs) != 1 || !errors.Is(errs[0], tt.err) {
					t.Errorf("reported %v, want one %v", errs, tt.err)
				}
				if len(targets) != 1 || targets[0] != repos[1] || len(changes) != 1 {
					t.Errorf("planned %d repositories: %s", len(targets), formatChanges(changes))
				}
			})
		}
	}
}

// apply sends the ID plan compared, even when the name means another team by
// then, and looks nothing up again. If GitHub refuses the ID of a team that is
// gone, as the fake does (not observed in an organization), the change fails.
func TestApply_RulesetNamesOfPlan(t *testing.T) {
	for name, tt := range map[string]struct {
		teams map[string]int
		want  string
	}{
		"another team of the name": {map[string]int{"platform": 11, "sre": 13, "old": 12}, ""},
		"team deleted":             {map[string]int{"platform": 11}, "must be part of the ruleset source"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			fake := newFakeGitHub("o", "r", propRulesState())
			lookups := map[string]int{}
			runner := &lookupCounter{fakeGitHub: fake, lookups: lookups}
			rs := actorOf(manifest.RulesetBypassActor{Team: "sre"})
			rs.BypassActors = append(rs.BypassActors, manifest.RulesetBypassActor{CustomRole: "triage-plus", BypassMode: "always"})
			rs.Name, rs.Rules = "protect-main", checkOf(manifest.RulesetStatusCheck{Context: "ci", App: "bot"}).Rules
			p := NewProcessor(runner, manifest.NewResolver(runner))
			changes, targets, err := p.Plan(ctx, rulesetRepo(rs), PlanOptions{}, nil)
			if err != nil || len(changes) != 1 {
				t.Fatalf("plan = %s, %v", formatChanges(changes), err)
			}
			fake.s.Org.Teams = tt.teams
			results := p.Apply(ctx, changes, targets, nil)
			if len(results) != 1 {
				t.Fatalf("%d results", len(results))
			}
			if err := results[0].Err; tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
			if got := fake.s.Rulesets[0].BypassActors[0]["actor_id"]; tt.want == "" && got != float64(12) {
				t.Errorf("sent team %v, want 12, the one plan resolved", got)
			}
			want := map[string]int{"api orgs/o/teams/sre": 1, "api orgs/o/custom-repository-roles": 1, "api apps/bot": 1}
			if !reflect.DeepEqual(lookups, want) {
				t.Errorf("lookups = %v, want %v", lookups, want)
			}
		})
	}
}

// lookupCounter counts the lookups of names.
type lookupCounter struct {
	*fakeGitHub
	lookups map[string]int
}

func (r *lookupCounter) Run(ctx context.Context, args ...string) ([]byte, error) {
	if cmd := strings.Join(args, " "); strings.HasPrefix(cmd, "api orgs/") || strings.HasPrefix(cmd, "api apps/") {
		r.lookups[cmd]++
	}
	return r.fakeGitHub.Run(ctx, args...)
}

// validate rejects conditions without ref_name; Diff must not crash on them
// or plan a change that apply does not make.
func TestDiff_RulesetConditionsWithoutRefName(t *testing.T) {
	for _, name := range []string{"new", "main"} {
		rs := manifest.Ruleset{Name: name, Conditions: &manifest.RulesetConditions{}}
		current := baseState()
		current.Rulesets["main"] = &CurrentRuleset{Name: "main", Target: "branch",
			Conditions: &CurrentRulesetConditions{RefName: &CurrentRulesetRefCondition{Include: []string{"~ALL"}}}}
		desired := baseDesired()
		desired.Spec.Rulesets = []manifest.Ruleset{rs}
		if fields := collectChildFields(Diff(context.Background(), desired, current, DiffOptions{})); fields["conditions"] {
			t.Errorf("%s: conditions are planned", name)
		}
	}
}

func TestValidateDependencies_RulesetTarget(t *testing.T) {
	refs := func(include ...string) *manifest.RulesetConditions {
		return &manifest.RulesetConditions{RefName: &manifest.RulesetRefCondition{Include: include}}
	}
	cur := func(target string, include, exclude []string) *CurrentRuleset {
		return &CurrentRuleset{Name: "x", Target: target, Conditions: &CurrentRulesetConditions{RefName: &CurrentRulesetRefCondition{Include: include, Exclude: exclude}}}
	}
	all := []string{"~ALL"}
	withPR := cur("branch", all, nil)
	withPR.Rules.PullRequest = &CurrentRulesetPullRequest{}
	byPR := cur("branch", all, nil)
	byPR.BypassActors = []CurrentRulesetBypassActor{{ActorID: 5, ActorType: "RepositoryRole", BypassMode: "pull_request"}}
	push := &CurrentRuleset{Name: "x", Target: "push"}
	tag, branch := manifest.Ptr("tag"), manifest.Ptr("branch")
	pr := manifest.RulesetRules{PullRequest: &manifest.RulesetPullRequest{}}

	for _, tt := range []struct {
		name string
		rs   manifest.Ruleset
		cur  *CurrentRuleset
		want string
	}{
		{"new, a branch one by default", manifest.Ruleset{Conditions: refs("refs/heads/main"), Rules: pr}, nil, ""},
		{"new, tag refs without a target", manifest.Ruleset{Conditions: refs("refs/tags/v*")}, nil, "conditions.ref_name.include"},
		{"the target of GitHub, fitting", manifest.Ruleset{Conditions: refs("refs/tags/v*")}, cur("tag", all, nil), ""},
		{"the target of GitHub, refs", manifest.Ruleset{Conditions: refs("refs/heads/main")}, cur("tag", all, nil), "as the refs of a tag ruleset do"},
		{"the target of GitHub, rule", manifest.Ruleset{Rules: pr}, cur("tag", all, nil), "rules.pull_request is only supported"},
		{"the target of GitHub, bypass_mode", manifest.Ruleset{BypassActors: []manifest.RulesetBypassActor{{Role: "admin", BypassMode: "pull_request"}}}, cur("tag", all, nil), "bypass_actors[0].bypass_mode"},
		{"to a tag, refs of both", manifest.Ruleset{Target: tag}, cur("branch", all, nil), ""},
		{"to a tag, kept include", manifest.Ruleset{Target: tag}, cur("branch", []string{"refs/heads/main"}, nil), "target cannot change from branch to tag: the conditions on GitHub are kept"},
		{"to a tag, kept exclude", manifest.Ruleset{Target: tag}, cur("branch", all, []string{"refs/heads/main"}), "the conditions on GitHub are kept"},
		{"to a tag, new refs", manifest.Ruleset{Target: tag, Conditions: refs("refs/tags/v*")}, cur("branch", []string{"refs/heads/main"}, nil), ""},
		{"to a branch, kept refs", manifest.Ruleset{Target: branch}, cur("tag", []string{"refs/tags/v*"}, nil), "set conditions"},
		{"to a tag, kept rule", manifest.Ruleset{Target: tag}, withPR, "set rules.pull_request: false"},
		{"to a tag, rule removed", manifest.Ruleset{Target: tag, Rules: manifest.RulesetRules{PullRequest: &manifest.RulesetPullRequest{Disabled: true}}}, withPR, ""},
		{"to a tag, kept bypass_mode", manifest.Ruleset{Target: tag}, byPR, "set bypass_actors"},
		{"to a tag, bypass actors removed", manifest.Ruleset{Target: tag, BypassActorsSet: true}, byPR, ""},
		{"target unchanged", manifest.Ruleset{Target: branch}, withPR, ""},
		{"push, enforcement", manifest.Ruleset{Enforcement: manifest.Ptr("disabled")}, push, ""},
		{"push, conditions", manifest.Ruleset{Conditions: refs("~ALL")}, push, "conditions is not supported for a push ruleset"},
		{"push, rule", manifest.Ruleset{Rules: manifest.RulesetRules{Deletion: manifest.Ptr(true)}}, push, "a branch or tag rule is not supported for a push ruleset"},
		{"push, rule off", manifest.Ruleset{Rules: manifest.RulesetRules{Deletion: manifest.Ptr(false)}}, push, ""},
		{"push to a branch", manifest.Ruleset{Target: branch}, push, "target cannot change from push to branch"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			current := baseState()
			if tt.cur != nil {
				current.Rulesets["x"] = tt.cur
			}
			desired := baseDesired()
			tt.rs.Name = "x"
			desired.Spec.Rulesets = []manifest.Ruleset{tt.rs}
			err := ValidateDependencies(desired, current)
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

// The app of a required check is part of what plan shows, or a change of the
// app alone would read as [ci] → [ci].
func TestDiff_RulesetStatusCheckApps(t *testing.T) {
	check := func(app string) manifest.RulesetStatusCheck {
		return manifest.RulesetStatusCheck{Context: "ci", App: app}
	}
	for name, tt := range map[string]struct {
		current  []CurrentRulesetStatusCheck
		desired  []manifest.RulesetStatusCheck
		old, new []string
	}{
		"any to app":        {[]CurrentRulesetStatusCheck{{Context: "ci"}}, []manifest.RulesetStatusCheck{check("bot")}, []string{"ci"}, []string{"ci (app: bot)"}},
		"app to any":        {[]CurrentRulesetStatusCheck{{Context: "ci", IntegrationID: 7}}, []manifest.RulesetStatusCheck{check("")}, []string{"ci (app: id:7)"}, []string{"ci"}},
		"app to app":        {[]CurrentRulesetStatusCheck{{Context: "ci", IntegrationID: 7}}, []manifest.RulesetStatusCheck{check("bot")}, []string{"ci (app: id:7)"}, []string{"ci (app: bot)"}},
		"app by ID":         {[]CurrentRulesetStatusCheck{{Context: "ci"}}, []manifest.RulesetStatusCheck{check("id:7")}, []string{"ci"}, []string{"ci (app: id:7)"}},
		"check of the same": {[]CurrentRulesetStatusCheck{{Context: "ci", IntegrationID: 8}}, []manifest.RulesetStatusCheck{check("bot"), {Context: "lint"}}, []string{"ci (app: bot)"}, []string{"ci (app: bot)", "lint"}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeGitHub("o", "r", propRulesState())
			current := baseState()
			current.Rulesets["x"] = &CurrentRuleset{Name: "x", Target: "branch", Rules: CurrentRulesetRules{RequiredStatusChecks: &CurrentRulesetStatusChecks{Contexts: tt.current}}}
			desired := baseDesired()
			rs := checkOf(tt.desired...)
			rs.Name = "x"
			desired.Spec.Rulesets = []manifest.Ruleset{rs}
			changes := Diff(context.Background(), desired, current, DiffOptions{Resolver: manifest.NewResolver(fake).For("o")})
			if len(changes) != 1 || len(changes[0].Details) != 1 {
				t.Fatalf("changes = %s", formatChanges(changes))
			}
			if c := changes[0].Details[0]; !reflect.DeepEqual(c.OldValue, tt.old) || !reflect.DeepEqual(c.NewValue, tt.new) {
				t.Errorf("shown as %v → %v, want %v → %v", c.OldValue, c.NewValue, tt.old, tt.new)
			}
		})
	}
}
