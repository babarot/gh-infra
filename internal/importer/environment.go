package importer

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/babarot/gh-infra/internal/manifest"
)

// importedEnvironments returns the environments to import: the manifest's
// when GitHub's could not be read (export leaves them unset), so they are
// not read as none; otherwise GitHub's, with the secrets the manifest
// declares for each of them, as for the repository's, since GitHub does not
// return secret values. An environment that is not on GitHub goes with its
// secrets, as any item import does not find there.
func importedEnvironments(local, imported manifest.RepositorySpec) ([]manifest.Environment, bool) {
	if !imported.EnvironmentsSet && len(imported.Environments) == 0 {
		return local.Environments, local.EnvironmentsSet
	}
	return preserveEnvironmentSecrets(local.Environments, imported.Environments), imported.EnvironmentsSet
}

func preserveEnvironmentSecrets(local, imported []manifest.Environment) []manifest.Environment {
	if len(imported) == 0 {
		return imported
	}
	out := make([]manifest.Environment, len(imported))
	copy(out, imported)
	for i := range out {
		for _, l := range local {
			if strings.EqualFold(l.Name, out[i].Name) {
				out[i].Secrets, out[i].SecretsSet = l.Secrets, l.SecretsSet
			}
		}
	}
	return out
}

func formatEnvironmentReviewers(rvs []manifest.EnvironmentReviewer) string {
	if len(rvs) == 0 {
		return "(none)"
	}
	names := make([]string, 0, len(rvs))
	for _, rv := range rvs {
		if rv.Team != "" {
			names = append(names, "team:"+rv.Team)
		} else {
			names = append(names, rv.User)
		}
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// formatBranchPolicy shows a policy as one value: all, protected, or the
// patterns of a custom policy.
func formatBranchPolicy(p *manifest.DeploymentBranchPolicy) string {
	if p == nil {
		return ""
	}
	switch p.Mode() {
	case manifest.DeploymentBranchesCustom:
		rules := make([]string, 0, len(p.CustomBranchPolicies))
		for _, r := range p.CustomBranchPolicies {
			if r.RuleType() == manifest.DeploymentBranchTypeTag {
				rules = append(rules, "tag:"+r.Name)
			} else {
				rules = append(rules, r.Name)
			}
		}
		slices.Sort(rules)
		return "custom: [" + strings.Join(rules, ", ") + "]"
	default:
		return p.Mode()
	}
}

// reviewersOf returns the reviewers as compared: unset when the manifest
// does not set them.
func reviewersOf(e manifest.Environment) *string {
	if !e.HasReviewers() {
		return nil
	}
	s := formatEnvironmentReviewers(e.Reviewers)
	return &s
}

func policyOf(e manifest.Environment) *string {
	if e.DeploymentBranchPolicy == nil {
		return nil
	}
	s := formatBranchPolicy(e.DeploymentBranchPolicy)
	return &s
}

// compareEnvironments compares environments by name, ignoring case as
// GitHub does. Secrets are not compared: the imported ones are the
// manifest's (preserveEnvironmentSecrets).
func compareEnvironments(local, imported []manifest.Environment) []FieldDiff {
	if len(local) == 0 && len(imported) == 0 {
		return nil
	}
	find := func(envs []manifest.Environment, name string) *manifest.Environment {
		for i := range envs {
			if strings.EqualFold(envs[i].Name, name) {
				return &envs[i]
			}
		}
		return nil
	}

	var diffs []FieldDiff
	for _, ie := range imported {
		prefix := fmt.Sprintf("environments.%s.", ie.Name)
		le := find(local, ie.Name)
		if le == nil {
			appendFieldCreate(&diffs, prefix+"wait_timer", ie.WaitTimer)
			appendFieldCreate(&diffs, prefix+"can_admins_bypass", ie.CanAdminsBypass)
			appendFieldCreate(&diffs, prefix+"prevent_self_review", ie.PreventSelfReview)
			appendFieldCreate(&diffs, prefix+"reviewers", reviewersOf(ie))
			appendFieldCreate(&diffs, prefix+"deployment_branch_policy", policyOf(ie))
			diffs = append(diffs, compareEnvironmentVariables(prefix, nil, ie.Variables)...)
			continue
		}
		appendFieldUpdate(&diffs, prefix+"wait_timer", le.WaitTimer, ie.WaitTimer)
		appendFieldUpdate(&diffs, prefix+"can_admins_bypass", le.CanAdminsBypass, ie.CanAdminsBypass)
		appendFieldUpdate(&diffs, prefix+"prevent_self_review", le.PreventSelfReview, ie.PreventSelfReview)
		appendFieldUpdate(&diffs, prefix+"reviewers", reviewersOf(*le), reviewersOf(ie))
		appendFieldUpdate(&diffs, prefix+"deployment_branch_policy", policyOf(*le), policyOf(ie))
		if le.Name != ie.Name {
			diffs = append(diffs, FieldDiff{Field: prefix + "name", Old: le.Name, New: ie.Name})
		}
		diffs = append(diffs, compareEnvironmentVariables(prefix, le.Variables, ie.Variables)...)
	}
	for _, le := range local {
		if find(imported, le.Name) == nil {
			diffs = append(diffs, FieldDiff{Field: fmt.Sprintf("environments.%s.settings", le.Name), Old: "declared", New: nil})
		}
	}
	return diffs
}

func compareEnvironmentVariables(prefix string, local, imported []manifest.Variable) []FieldDiff {
	var diffs []FieldDiff
	for _, d := range compareVariables(local, imported) {
		d.Field = prefix + d.Field
		diffs = append(diffs, d)
	}
	return diffs
}

// minimalEnvironments returns the imported environments as an entry writes
// them over the defaults: an environment the defaults lack is written
// whole, one they have only with the fields that differ.
func minimalEnvironments(defaults, entry, imported []manifest.Environment) []manifest.Environment {
	find := func(envs []manifest.Environment, name string) *manifest.Environment {
		for i := range envs {
			if strings.EqualFold(envs[i].Name, name) {
				return &envs[i]
			}
		}
		return nil
	}
	var result []manifest.Environment
	for _, ie := range imported {
		de, ee := find(defaults, ie.Name), find(entry, ie.Name)
		if de == nil {
			result = append(result, ie)
			continue
		}
		if e, ok := minimalEnvironment(*de, ee, ie); ok {
			result = append(result, e)
		}
	}
	return result
}

// A field neither the defaults nor the entry has is unmanaged after the
// merge, so it differs from any value GitHub has. own is the entry's
// environment, nil when it has none.
func minimalEnvironment(d manifest.Environment, own *manifest.Environment, i manifest.Environment) (manifest.Environment, bool) {
	e := manifest.Environment{Name: i.Name}
	merged, o := d, manifest.Environment{}
	if own != nil {
		o = *own
		merged = manifest.MergeEnvironment(d, o)
	}
	e.WaitTimer = overrideValue(d.WaitTimer, o.WaitTimer, merged.WaitTimer, i.WaitTimer)
	e.CanAdminsBypass = overrideValue(d.CanAdminsBypass, o.CanAdminsBypass, merged.CanAdminsBypass, i.CanAdminsBypass)
	e.PreventSelfReview = overrideValue(d.PreventSelfReview, o.PreventSelfReview, merged.PreventSelfReview, i.PreventSelfReview)
	switch reviewers := reviewersOf(i); {
	case ptrEqualValue(reviewersOf(merged), reviewers):
		e.Reviewers, e.ReviewersSet = o.Reviewers, o.ReviewersSet
	case ptrEqualValue(reviewersOf(d), reviewers):
	case selfReviewWithoutReviewers(d, i):
		// With the defaults' prevent_self_review, which an entry cannot
		// drop, reviewers: [] is invalid: the reviewers are left to the
		// defaults, and missingDefaultsWarnings says so.
	default:
		e.Reviewers, e.ReviewersSet = i.Reviewers, i.HasReviewers()
	}
	switch policy := policyOf(i); {
	case ptrEqualValue(policyOf(merged), policy):
		e.DeploymentBranchPolicy = o.DeploymentBranchPolicy
	case !ptrEqualValue(policyOf(d), policy):
		e.DeploymentBranchPolicy = i.DeploymentBranchPolicy
	}
	switch {
	case len(compareVariables(merged.Variables, i.Variables)) == 0:
		e.Variables, e.VariablesSet = o.Variables, o.VariablesSet
	case len(compareVariables(d.Variables, i.Variables)) == 0:
	case len(i.Variables) == 0:
		// None on GitHub: [] so the entry does not inherit the defaults'.
		e.Variables, e.VariablesSet = []manifest.Variable{}, true
	default:
		e.Variables, e.VariablesSet = i.Variables, true
	}
	if !secretsEqual(d.Secrets, i.Secrets) {
		e.Secrets, e.SecretsSet = i.Secrets, true
	}
	return e, d.Name != i.Name || !reflect.DeepEqual(e, manifest.Environment{Name: i.Name}) || own != nil && reflect.DeepEqual(e, *own)
}

// selfReviewWithoutReviewers reports whether the defaults set
// prevent_self_review while GitHub has no reviewers to keep it.
func selfReviewWithoutReviewers(d, i manifest.Environment) bool {
	return d.PreventSelfReview != nil && i.HasReviewers() && len(i.Reviewers) == 0
}

func secretsEqual(a, b []manifest.Secret) bool {
	return slices.Equal(a, b)
}
