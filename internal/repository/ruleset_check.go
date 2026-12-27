package repository

import (
	"context"
	"fmt"

	"github.com/babarot/gh-infra/internal/manifest"
)

// checkRulesetNames resolves the names in the rulesets of the manifest, for
// rulesets to create too. It runs before the diff, so that a name GitHub does
// not have (manifest.ErrNameNotFound) or that could not be looked up fails
// plan instead of showing as a change that apply cannot make. The resolver
// keeps the IDs, so the diff and apply use the ones resolved here.
func checkRulesetNames(ctx context.Context, desired *manifest.Repository, resolver *manifest.Resolver) error {
	if resolver == nil {
		return nil
	}
	for _, rs := range desired.Spec.Rulesets {
		if _, err := resolver.ResolveBypassActors(ctx, rs.BypassActors); err != nil {
			return fmt.Errorf("ruleset %q: bypass_actors: %w", rs.Name, err)
		}
		if rs.Rules.StatusChecksEnabled() {
			if _, err := resolver.ResolveStatusChecks(ctx, rs.Rules.RequiredStatusChecks.Contexts); err != nil {
				return fmt.Errorf("ruleset %q: rules.required_status_checks: %w", rs.Name, err)
			}
		}
	}
	return nil
}

// validateRulesetTargets fails when a ruleset would have something its target
// does not take. validate checks what the manifest sets against the target
// the manifest sets; the rest needs the ruleset on GitHub: the target when
// the manifest leaves it out, and what an update keeps when it changes it.
func validateRulesetTargets(desired *manifest.Repository, current *CurrentState) error {
	for _, rs := range desired.Spec.Rulesets {
		cur := current.Rulesets[rs.Name]
		target := manifest.RulesetTargetBranch // GitHub's default on create
		switch {
		case rs.Target != nil:
			target = *rs.Target
		case cur != nil:
			target = cur.Target
		}
		if err := rs.CheckTarget(target); err != nil {
			return fmt.Errorf("ruleset %q: %w", rs.Name, err)
		}
		if cur == nil || cur.Target == target {
			continue
		}
		if err := checkKeptWithTarget(rs, cur, target); err != nil {
			return fmt.Errorf("ruleset %q: target cannot change from %s to %s: %w", rs.Name, cur.Target, target, err)
		}
	}
	return nil
}

// checkKeptWithTarget checks what an update keeps of cur, because the
// manifest leaves it out, against a new target.
func checkKeptWithTarget(rs manifest.Ruleset, cur *CurrentRuleset, target string) error {
	if cur.Target == manifest.RulesetTargetPush {
		return fmt.Errorf("a push ruleset has rules of its own, which gh-infra does not manage; use another name, or delete the ruleset on GitHub first")
	}
	if rs.Conditions == nil && cur.Conditions != nil && cur.Conditions.RefName != nil {
		ref := cur.Conditions.RefName
		for _, patterns := range [][]string{ref.Include, ref.Exclude} {
			if err := manifest.CheckRefPatterns(target, patterns); err != nil {
				return fmt.Errorf("the conditions on GitHub are kept, and %w; set conditions", err)
			}
		}
	}
	if target != manifest.RulesetTargetTag {
		return nil
	}
	if rs.Rules.PullRequest == nil && cur.Rules.PullRequest != nil {
		return fmt.Errorf("the pull_request rule on GitHub is kept, and it is only supported for branch rulesets; set rules.pull_request: false")
	}
	if !rs.HasBypassActors() {
		for _, a := range cur.BypassActors {
			if a.BypassMode == manifest.BypassModePullRequest {
				return fmt.Errorf("the bypass actors on GitHub are kept, and bypass_mode: pull_request is only supported for branch rulesets; set bypass_actors")
			}
		}
	}
	return nil
}

// currentStatusChecks and desiredStatusChecks list required checks as plan
// shows them, with the app a check is bound to as the manifest writes it. An
// app that the manifest does not name is shown by its ID.
func currentStatusChecks(ctx context.Context, checks []CurrentRulesetStatusCheck, desired []manifest.RulesetStatusCheck, resolver *manifest.Resolver) []string {
	apps := make(map[int]string)
	if resolver != nil {
		// checkRulesetNames has reported an error.
		resolved, _ := resolver.ResolveStatusChecks(ctx, desired)
		for i, r := range resolved {
			apps[r.IntegrationID] = desired[i].App
		}
	}
	names := make([]string, len(checks))
	for i, c := range checks {
		app := apps[c.IntegrationID]
		if app == "" && c.IntegrationID != 0 {
			app = fmt.Sprintf("id:%d", c.IntegrationID)
		}
		names[i] = formatStatusCheck(c.Context, app)
	}
	return names
}

func desiredStatusChecks(checks []manifest.RulesetStatusCheck) []string {
	names := make([]string, len(checks))
	for i, c := range checks {
		names[i] = formatStatusCheck(c.Context, c.App)
	}
	return names
}

func formatStatusCheck(context, app string) string {
	if app == "" {
		return context
	}
	return fmt.Sprintf("%s (app: %s)", context, app)
}
