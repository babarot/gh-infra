package manifest

import (
	"fmt"
	"strings"
)

// RulesetTargetPush is the target of a push ruleset, which GitHub can have
// but a manifest cannot declare.
const RulesetTargetPush = "push"

// refPrefixes is how the refs of a target start. GitHub refuses a pattern of
// another kind of ref, or a bare name ("Invalid target patterns").
var refPrefixes = map[string]string{
	RulesetTargetBranch: "refs/heads/",
	RulesetTargetTag:    "refs/tags/",
}

// CheckTarget checks what the manifest sets in the ruleset against its
// target, for what GitHub refuses (observed, 2026-12; for a push ruleset,
// documented). An empty target is one that is not known: only what no target
// takes is an error then. Messages start with the field.
func (r Ruleset) CheckTarget(target string) error {
	if target == RulesetTargetPush {
		return r.checkPushTarget()
	}
	if r.Conditions != nil && r.Conditions.RefName != nil {
		ref := r.Conditions.RefName
		if err := CheckRefPatterns(target, ref.Include); err != nil {
			return fmt.Errorf("conditions.ref_name.include: %w", err)
		}
		if err := CheckRefPatterns(target, ref.Exclude); err != nil {
			return fmt.Errorf("conditions.ref_name.exclude: %w", err)
		}
	}
	if target != RulesetTargetTag {
		return nil
	}
	if r.Rules.PullRequestEnabled() {
		return fmt.Errorf("rules.pull_request is only supported for branch rulesets")
	}
	for i, a := range r.BypassActors {
		if a.BypassMode == BypassModePullRequest {
			return fmt.Errorf("bypass_actors[%d].bypass_mode: pull_request is only supported for branch rulesets", i)
		}
	}
	return nil
}

// checkPushTarget rejects what only refs have. A push ruleset applies to
// every push, whatever the ref.
func (r Ruleset) checkPushTarget() error {
	const push = "is not supported for a push ruleset, which this one is on GitHub"
	if r.Conditions != nil {
		return fmt.Errorf("conditions %s", push)
	}
	t := r.Rules
	on := func(b *bool) bool { return b != nil && *b }
	if t.PullRequestEnabled() || t.StatusChecksEnabled() || on(t.Update.IsEnabled()) || on(t.NonFastForward) ||
		on(t.Deletion) || on(t.Creation) || on(t.RequiredLinearHistory) || on(t.RequiredSignatures) {
		return fmt.Errorf("rules: a branch or tag rule %s", push)
	}
	return nil
}

// CheckRefPatterns checks that the patterns name refs of the target, or of a
// branch or a tag when the target is empty. Patterns such as ~ALL are not
// checked.
func CheckRefPatterns(target string, patterns []string) error {
	for _, p := range patterns {
		if strings.HasPrefix(p, "~") {
			continue
		}
		isBranch, isTag := strings.HasPrefix(p, refPrefixes[RulesetTargetBranch]), strings.HasPrefix(p, refPrefixes[RulesetTargetTag])
		switch {
		case !isBranch && !isTag && target == "":
			return fmt.Errorf("%q must start with refs/heads/ or refs/tags/, or be ~DEFAULT_BRANCH or ~ALL", p)
		case !isBranch && !isTag:
			return fmt.Errorf("%q must be a full ref; write %q", p, refPrefixes[target]+strings.TrimPrefix(p, "/"))
		case isBranch && target == RulesetTargetTag, isTag && target == RulesetTargetBranch:
			return fmt.Errorf("%q does not start with %s, as the refs of a %s ruleset do", p, refPrefixes[target], target)
		}
	}
	return nil
}
