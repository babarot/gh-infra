package importer

import (
	"context"
	"reflect"
	"slices"
	"strings"

	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
)

// What a RepositorySet entry has to say so that, merged over the defaults,
// it is what GitHub has. Three rules hold for every setting:
//
//   - an entry that already says so is left as it is;
//   - what the defaults give is not repeated;
//   - a value GitHub has off or empty is written when the defaults or the
//     entry set the setting, and left out when neither does, since plan does
//     not compare it then.
//
// What an entry cannot say (missingDefaultsWarnings, manifest.CheckRepositories)
// is left out with a warning.

// overrideValue is the entry's value of a setting that GitHub has as
// imported, where merged is the entry's own over the defaults'. A setting
// neither of them has is written whatever GitHub has.
func overrideValue[T comparable](defaults, own, merged, imported *T) *T {
	switch {
	case imported == nil:
		return nil // GitHub does not have the setting here
	case ptrEqualValue(merged, imported):
		return own
	case ptrEqualValue(defaults, imported):
		return nil
	}
	return imported
}

// overrideSetting is overrideValue for a setting that is off or empty unless
// it is set: one that neither the defaults nor the entry has and GitHub has
// off is left out.
func overrideSetting[T comparable](defaults, own, merged, imported *T) *T {
	var off T
	if merged == nil && imported != nil && *imported == off {
		return nil
	}
	return overrideValue(defaults, own, merged, imported)
}

// overrideItems returns the items of an entry's collection for the imported
// ones, where an item replaces the one of the defaults with the same key.
// leaves reports whether plan would leave GitHub's as it is for an item. That
// is enough to leave the entry alone, but not to drop an item it has: the
// defaults may not declare all that the item does, so they have to be equal
// to GitHub's then.
func overrideItems[T any](defaults, entry, imported []T, key func(T) string, equal func(a, b T) bool, leaves func(T) bool) []T {
	find := func(items []T, k string) (T, bool) {
		if i := slices.IndexFunc(items, func(x T) bool { return key(x) == k }); i >= 0 {
			return items[i], true
		}
		var none T
		return none, false
	}
	var result []T
	for _, item := range imported {
		own, declared := find(entry, key(item))
		def, inherited := find(defaults, key(item))
		switch {
		case declared && leaves(own):
			result = append(result, own)
		case inherited && (equal(def, item) || !declared && leaves(def)):
		default:
			result = append(result, item)
		}
	}
	return result
}

// rulesetsEqual compares all of two rulesets, whether they declare bypass
// actors included. Import leaves the Set flag of the bypass actors out, and
// GitHub fills in an empty exclude list.
func rulesetsEqual(a, b manifest.Ruleset) bool {
	if a.HasBypassActors() != b.HasBypassActors() {
		return false
	}
	normal := func(r manifest.Ruleset) manifest.Ruleset {
		r.BypassActorsSet = false
		if len(r.BypassActors) == 0 {
			r.BypassActors = nil
		}
		if r.Conditions != nil && r.Conditions.RefName != nil && len(r.Conditions.RefName.Exclude) == 0 {
			ref := *r.Conditions.RefName
			ref.Exclude = nil
			r.Conditions = &manifest.RulesetConditions{RefName: &ref}
		}
		return r
	}
	return reflect.DeepEqual(normal(a), normal(b))
}

// minimalOverride returns the spec of an entry that has entry now, for a
// repository GitHub has as imported. leaves is DiffInput.PlanLeaves.
func minimalOverride(defaults, entry, imported manifest.RepositorySpec, leaves func(manifest.RepositorySpec) bool) manifest.RepositorySpec {
	merged := (&manifest.RepositorySetDefaults{Spec: defaults}).Merge(entry)
	d, e, m, i := defaults, entry, merged, imported
	var o manifest.RepositorySpec

	o.Description = overrideSetting(d.Description, e.Description, m.Description, i.Description)
	o.Homepage = overrideSetting(d.Homepage, e.Homepage, m.Homepage, orEmpty(i.Homepage))
	o.Visibility = overrideSetting(d.Visibility, e.Visibility, m.Visibility, i.Visibility)
	o.Archived = overrideSetting(d.Archived, e.Archived, m.Archived, i.Archived)
	o.ReleaseImmutability = overrideSetting(d.ReleaseImmutability, e.ReleaseImmutability, m.ReleaseImmutability, i.ReleaseImmutability)
	o.Security = minimalSecurity(d.Security, e.Security, m.Security, i.Security)
	o.Pages = minimalPages(d.Pages, e.Pages, m.Pages, i.Pages)
	o.Features = minimalFeatures(d.Features, e.Features, m.Features, i.Features)
	o.MergeStrategy = minimalMergeStrategy(d.MergeStrategy, e.MergeStrategy, m.MergeStrategy, i.MergeStrategy)
	o.Actions = minimalActions(d.Actions, e.Actions, m.Actions, i.Actions)

	// Lists that replace the defaults' as a whole.
	switch {
	case stringSliceEqual(m.Topics, i.Topics):
		o.Topics, o.TopicsSet = e.Topics, e.TopicsSet
	case !stringSliceEqual(d.Topics, i.Topics):
		o.Topics = i.Topics
	}
	switch {
	case len(compareMilestones(m.Milestones, i.Milestones)) == 0:
		o.Milestones, o.MilestonesSet = e.Milestones, e.MilestonesSet
	case len(compareMilestones(d.Milestones, i.Milestones)) > 0:
		o.Milestones = i.Milestones
	}

	// Lists merged with the defaults' by key.
	o.BranchProtection = minimalBranchProtection(d.BranchProtection, e.BranchProtection, i.BranchProtection)
	o.Rulesets = overrideItems(d.Rulesets, e.Rulesets, i.Rulesets,
		func(r manifest.Ruleset) string { return r.Name }, rulesetsEqual,
		func(r manifest.Ruleset) bool {
			return leaves(manifest.RepositorySpec{Rulesets: []manifest.Ruleset{r}})
		})
	o.ActionsPolicies = overrideItems(d.ActionsPolicies, e.ActionsPolicies, i.ActionsPolicies,
		func(p manifest.ActionsPolicy) string { return p.Name },
		func(a, b manifest.ActionsPolicy) bool { return reflect.DeepEqual(a, b) },
		func(p manifest.ActionsPolicy) bool {
			return leaves(manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{p}})
		})
	// Label names and autolink prefixes are merged ignoring case, but
	// GitHub's casing is written.
	o.Labels = overrideItems(d.Labels, e.Labels, i.Labels,
		func(l manifest.Label) string { return strings.ToLower(l.Name) }, labelsEqual,
		func(l manifest.Label) bool {
			return slices.ContainsFunc(i.Labels, func(g manifest.Label) bool {
				if l.Description == nil {
					g.Description = nil // left out, plan does not compare it
				}
				return labelsEqual(l, g)
			})
		})
	sameAutolink := func(a, b manifest.Autolink) bool { return toAutolinkVal(a) == toAutolinkVal(b) }
	o.Autolinks = overrideItems(d.Autolinks, e.Autolinks, i.Autolinks,
		func(a manifest.Autolink) string { return strings.ToLower(a.KeyPrefix) }, sameAutolink,
		func(a manifest.Autolink) bool {
			return slices.ContainsFunc(i.Autolinks, func(g manifest.Autolink) bool { return sameAutolink(a, g) })
		})
	o.Environments = minimalEnvironments(d.Environments, e.Environments, i.Environments)
	switch {
	case len(compareVariables(m.Variables, i.Variables)) == 0:
		o.Variables, o.VariablesSet = e.Variables, e.VariablesSet
	case len(compareVariables(d.Variables, i.Variables)) > 0:
		o.Variables = i.Variables
	}

	// Not from import: the caller set these to the merged ones.
	if !reflect.DeepEqual(d.Secrets, i.Secrets) {
		o.Secrets = i.Secrets
	}
	if !ptrEqual(d.LabelSync, i.LabelSync) {
		o.LabelSync = i.LabelSync
	}

	// A collection GitHub has none of, while the defaults have some, is
	// written as [] so the entry does not inherit the defaults.
	if len(d.Topics) > 0 && len(i.Topics) == 0 {
		o.Topics, o.TopicsSet = []string{}, true
	}
	if len(d.BranchProtection) > 0 && len(i.BranchProtection) == 0 {
		o.BranchProtection, o.BranchProtectionSet = []manifest.BranchProtection{}, true
	}
	if len(d.Rulesets) > 0 && len(i.Rulesets) == 0 {
		o.Rulesets, o.RulesetsSet = []manifest.Ruleset{}, true
	}
	if len(d.ActionsPolicies) > 0 && len(i.ActionsPolicies) == 0 {
		o.ActionsPolicies, o.ActionsPoliciesSet = []manifest.ActionsPolicy{}, true
	}
	if len(d.Variables) > 0 && len(i.Variables) == 0 {
		o.Variables, o.VariablesSet = []manifest.Variable{}, true
	}
	if len(d.Labels) > 0 && len(i.Labels) == 0 {
		o.Labels, o.LabelsSet = []manifest.Label{}, true
	}
	if len(d.Autolinks) > 0 && len(i.Autolinks) == 0 {
		o.Autolinks, o.AutolinksSet = []manifest.Autolink{}, true
	}
	if len(d.Milestones) > 0 && len(i.Milestones) == 0 {
		o.Milestones, o.MilestonesSet = []manifest.Milestone{}, true
	}
	if len(d.Environments) > 0 && len(i.Environments) == 0 {
		o.Environments, o.EnvironmentsSet = []manifest.Environment{}, true
	}
	return o
}

func orEmpty(s *string) *string {
	if s == nil {
		return manifest.Ptr("")
	}
	return s
}

// setCollection is a collection of a spec that [] in an entry empties.
type setCollection struct {
	key string
	len func(manifest.RepositorySpec) int
	set func(manifest.RepositorySpec) bool
	// keep sets the collection of dst to src's.
	keep func(dst *manifest.RepositorySpec, src manifest.RepositorySpec)
	// replaced collections of an entry replace the defaults' as a whole;
	// the others are merged with them by key.
	replaced bool
}

var setCollections = []setCollection{
	{key: "topics", replaced: true,
		len: func(s manifest.RepositorySpec) int { return len(s.Topics) },
		set: func(s manifest.RepositorySpec) bool { return s.TopicsSet },
		keep: func(d *manifest.RepositorySpec, s manifest.RepositorySpec) {
			d.Topics, d.TopicsSet = s.Topics, s.TopicsSet
		}},
	{key: "branch_protection",
		len: func(s manifest.RepositorySpec) int { return len(s.BranchProtection) },
		set: func(s manifest.RepositorySpec) bool { return s.BranchProtectionSet },
		keep: func(d *manifest.RepositorySpec, s manifest.RepositorySpec) {
			d.BranchProtection, d.BranchProtectionSet = s.BranchProtection, s.BranchProtectionSet
		}},
	{key: "rulesets",
		len: func(s manifest.RepositorySpec) int { return len(s.Rulesets) },
		set: func(s manifest.RepositorySpec) bool { return s.RulesetsSet },
		keep: func(d *manifest.RepositorySpec, s manifest.RepositorySpec) {
			d.Rulesets, d.RulesetsSet = s.Rulesets, s.RulesetsSet
		}},
	{key: "actions_policies",
		len: func(s manifest.RepositorySpec) int { return len(s.ActionsPolicies) },
		set: func(s manifest.RepositorySpec) bool { return s.ActionsPoliciesSet },
		keep: func(d *manifest.RepositorySpec, s manifest.RepositorySpec) {
			d.ActionsPolicies, d.ActionsPoliciesSet = s.ActionsPolicies, s.ActionsPoliciesSet
		}},
	{key: "variables",
		len: func(s manifest.RepositorySpec) int { return len(s.Variables) },
		set: func(s manifest.RepositorySpec) bool { return s.VariablesSet },
		keep: func(d *manifest.RepositorySpec, s manifest.RepositorySpec) {
			d.Variables, d.VariablesSet = s.Variables, s.VariablesSet
		}},
	{key: "labels",
		len: func(s manifest.RepositorySpec) int { return len(s.Labels) },
		set: func(s manifest.RepositorySpec) bool { return s.LabelsSet },
		keep: func(d *manifest.RepositorySpec, s manifest.RepositorySpec) {
			d.Labels, d.LabelsSet = s.Labels, s.LabelsSet
		}},
	{key: "autolinks",
		len: func(s manifest.RepositorySpec) int { return len(s.Autolinks) },
		set: func(s manifest.RepositorySpec) bool { return s.AutolinksSet },
		keep: func(d *manifest.RepositorySpec, s manifest.RepositorySpec) {
			d.Autolinks, d.AutolinksSet = s.Autolinks, s.AutolinksSet
		}},
	{key: "milestones", replaced: true,
		len: func(s manifest.RepositorySpec) int { return len(s.Milestones) },
		set: func(s manifest.RepositorySpec) bool { return s.MilestonesSet },
		keep: func(d *manifest.RepositorySpec, s manifest.RepositorySpec) {
			d.Milestones, d.MilestonesSet = s.Milestones, s.MilestonesSet
		}},
	{key: "environments",
		len: func(s manifest.RepositorySpec) int { return len(s.Environments) },
		set: func(s manifest.RepositorySpec) bool { return s.EnvironmentsSet },
		keep: func(d *manifest.RepositorySpec, s manifest.RepositorySpec) {
			d.Environments, d.EnvironmentsSet = s.Environments, s.EnvironmentsSet
		}},
}

// keepOptOuts leaves the entry's [] of a collection when a list in its place
// would bring back a default item, or part of one, that GitHub does not
// have. missing is missingDefaultsWarnings; the result has one warning in
// place of those of such a collection, which plan does not create after all.
func keepOptOuts(override *manifest.RepositorySpec, entry, defaults, imported manifest.RepositorySpec, missing []RepoWarning) []RepoWarning {
	for _, c := range setCollections {
		if c.replaced || !c.set(entry) || c.len(entry) > 0 || c.len(imported) == 0 {
			continue
		}
		rest := slices.DeleteFunc(slices.Clone(missing), func(w RepoWarning) bool {
			return settingOf(FieldDiff{Field: w.Field}) == c.key
		})
		if len(rest) == len(missing) {
			continue
		}
		c.keep(override, entry)
		missing = append(rest, RepoWarning{
			Field:   c.key,
			Message: "GitHub has some, but the entry drops the defaults with [], and a list would bring back what GitHub does not have; left as in the manifest",
		})
	}
	return missing
}

// compareOverrides returns what changes when an entry has override instead
// of entry. A setting is shown as it is with the defaults, before and after.
func compareOverrides(defaults, entry, override manifest.RepositorySpec) []FieldDiff {
	set := &manifest.RepositorySetDefaults{Spec: defaults}
	before, after := set.Merge(entry), set.Merge(override)
	before.Topics, after.Topics = entry.Topics, override.Topics // a list, below
	diffs := compareSettings(before, after)

	// Off and left out look the same in the comparison above: a value the
	// entry had for a setting GitHub does not have here, and one it needs next
	// to another (actions.enabled).
	for _, desc := range repositoryFieldDescriptors {
		if desc.kind != fieldBool || slices.ContainsFunc(diffs, func(d FieldDiff) bool { return d.Field == desc.diffField }) {
			continue
		}
		change := FieldDiff{Field: desc.diffField}
		switch had, has := desc.boolVal(entry), desc.boolVal(override); {
		case had != nil && has == nil && desc.boolVal(after) == nil:
			change.Old = *had
		case had == nil && has != nil && desc.boolVal(before) == nil:
			change.New = *has
		default:
			continue
		}
		at := len(diffs)
		if i := slices.IndexFunc(diffs, func(d FieldDiff) bool { return settingOf(d) == settingOf(change) }); i >= 0 {
			at = i
		}
		diffs = slices.Insert(diffs, at, change)
	}
	diffs = append(diffs, compareCollections(entry, override)...)

	// [] and a list left out look the same to the comparisons above.
	for _, c := range setCollections {
		if c.len(entry) > 0 || c.len(override) > 0 {
			continue
		}
		switch {
		case c.set(override) && !c.set(entry):
			diffs = append(diffs, FieldDiff{Field: c.key, Old: "(defaults)", New: "[]"})
		case c.set(entry) && !c.set(override) && c.len(defaults) > 0:
			diffs = append(diffs, FieldDiff{Field: c.key, Old: "[]", New: "(defaults)"})
		}
	}
	return diffs
}

func minimalFeatures(defaults, entry, merged, imported *manifest.Features) *manifest.Features {
	if imported == nil {
		return nil
	}
	d, e, m, i := derefFeatures(defaults), derefFeatures(entry), derefFeatures(merged), *imported
	return nilIfZero(manifest.Features{
		Issues:       overrideSetting(d.Issues, e.Issues, m.Issues, i.Issues),
		Projects:     overrideSetting(d.Projects, e.Projects, m.Projects, i.Projects),
		Wiki:         overrideSetting(d.Wiki, e.Wiki, m.Wiki, i.Wiki),
		Discussions:  overrideSetting(d.Discussions, e.Discussions, m.Discussions, i.Discussions),
		PullRequests: minimalPullRequests(d.PullRequests, e.PullRequests, m.PullRequests, i.PullRequests),
	})
}

// minimalPullRequests treats pull requests as one setting. Import leaves out
// the creation policy "all", which an entry has to say when the defaults
// have another one.
func minimalPullRequests(defaults, entry, merged, imported *manifest.PullRequests) *manifest.PullRequests {
	creation := func(p *manifest.PullRequests) string {
		if c := derefStr(p.GetCreation()); c != "" {
			return c
		}
		return manifest.PullRequestCreationAll
	}
	same := func(p *manifest.PullRequests) bool {
		if p == nil || imported == nil {
			return p == nil && imported == nil
		}
		on := derefBool(imported.Enabled)
		return derefBool(p.Enabled) == on && (!on || creation(p) == creation(imported))
	}
	switch {
	case same(merged), merged == nil && !derefBool(imported.IsEnabled()):
		return entry
	case same(defaults), imported == nil:
		return nil
	case derefBool(imported.Enabled) && derefStr(defaults.GetCreation()) != "":
		return &manifest.PullRequests{Enabled: manifest.Ptr(true), Creation: manifest.Ptr(creation(imported))}
	}
	return imported
}

func minimalMergeStrategy(defaults, entry, merged, imported *manifest.MergeStrategy) *manifest.MergeStrategy {
	if imported == nil {
		return nil
	}
	d, e, m, i := derefMergeStrategy(defaults), derefMergeStrategy(entry), derefMergeStrategy(merged), *imported
	return nilIfZero(manifest.MergeStrategy{
		AllowMergeCommit:         overrideSetting(d.AllowMergeCommit, e.AllowMergeCommit, m.AllowMergeCommit, i.AllowMergeCommit),
		AllowSquashMerge:         overrideSetting(d.AllowSquashMerge, e.AllowSquashMerge, m.AllowSquashMerge, i.AllowSquashMerge),
		AllowRebaseMerge:         overrideSetting(d.AllowRebaseMerge, e.AllowRebaseMerge, m.AllowRebaseMerge, i.AllowRebaseMerge),
		AllowAutoMerge:           overrideSetting(d.AllowAutoMerge, e.AllowAutoMerge, m.AllowAutoMerge, i.AllowAutoMerge),
		AllowUpdateBranch:        overrideSetting(d.AllowUpdateBranch, e.AllowUpdateBranch, m.AllowUpdateBranch, i.AllowUpdateBranch),
		AutoDeleteHeadBranches:   overrideSetting(d.AutoDeleteHeadBranches, e.AutoDeleteHeadBranches, m.AutoDeleteHeadBranches, i.AutoDeleteHeadBranches),
		SquashMergeCommitTitle:   overrideSetting(d.SquashMergeCommitTitle, e.SquashMergeCommitTitle, m.SquashMergeCommitTitle, i.SquashMergeCommitTitle),
		SquashMergeCommitMessage: overrideSetting(d.SquashMergeCommitMessage, e.SquashMergeCommitMessage, m.SquashMergeCommitMessage, i.SquashMergeCommitMessage),
		MergeCommitTitle:         overrideSetting(d.MergeCommitTitle, e.MergeCommitTitle, m.MergeCommitTitle, i.MergeCommitTitle),
		MergeCommitMessage:       overrideSetting(d.MergeCommitMessage, e.MergeCommitMessage, m.MergeCommitMessage, i.MergeCommitMessage),
	})
}

func minimalSecurity(defaults, entry, merged, imported *manifest.Security) *manifest.Security {
	if imported == nil {
		return nil
	}
	d, e, m, i := derefSecurity(defaults), derefSecurity(entry), derefSecurity(merged), *imported
	// GitHub does not offer secret scanning or code scanning on every
	// repository (nil): that is off for a set that manages it.
	offeredOrOff := func(b *bool) *bool {
		if b == nil {
			return manifest.Ptr(false)
		}
		return b
	}
	return nilIfZero(manifest.Security{
		VulnerabilityAlerts:           overrideSetting(d.VulnerabilityAlerts, e.VulnerabilityAlerts, m.VulnerabilityAlerts, i.VulnerabilityAlerts),
		AutomatedSecurityFixes:        overrideSetting(d.AutomatedSecurityFixes, e.AutomatedSecurityFixes, m.AutomatedSecurityFixes, i.AutomatedSecurityFixes),
		PrivateVulnerabilityReporting: overrideSetting(d.PrivateVulnerabilityReporting, e.PrivateVulnerabilityReporting, m.PrivateVulnerabilityReporting, i.PrivateVulnerabilityReporting),
		SecretScanning:                overrideSetting(d.SecretScanning, e.SecretScanning, m.SecretScanning, offeredOrOff(i.SecretScanning)),
		SecretScanningPushProtection:  overrideSetting(d.SecretScanningPushProtection, e.SecretScanningPushProtection, m.SecretScanningPushProtection, offeredOrOff(i.SecretScanningPushProtection)),
		CodeScanningDefaultSetup:      overrideSetting(d.CodeScanningDefaultSetup, e.CodeScanningDefaultSetup, m.CodeScanningDefaultSetup, offeredOrOff(i.CodeScanningDefaultSetup)),
	})
}

// minimalActions returns the Actions settings of the entry.
func minimalActions(defaults, entry, merged, imported *manifest.Actions) *manifest.Actions {
	if imported == nil {
		return entry // what GitHub has is not known
	}
	d, e, m, i := derefActions(defaults), derefActions(entry), derefActions(merged), *imported
	a := manifest.Actions{
		Enabled:                overrideSetting(d.Enabled, e.Enabled, m.Enabled, i.Enabled),
		WorkflowPermissions:    overrideSetting(d.WorkflowPermissions, e.WorkflowPermissions, m.WorkflowPermissions, i.WorkflowPermissions),
		CanApprovePullRequests: overrideSetting(d.CanApprovePullRequests, e.CanApprovePullRequests, m.CanApprovePullRequests, i.CanApprovePullRequests),
		// GitHub has the first on a repository that is not private, and the
		// second on one that is not public.
		ForkPRApproval:  overrideSetting(d.ForkPRApproval, e.ForkPRApproval, m.ForkPRApproval, i.ForkPRApproval),
		ForkPRWorkflows: minimalForkPRWorkflows(d.ForkPRWorkflows, e.ForkPRWorkflows, m.ForkPRWorkflows, i.ForkPRWorkflows),
	}
	if i.Disabled() {
		// GitHub does not report these then, and plan does not compare them.
		a.AllowedActions, a.SHAPinningRequired, a.SelectedActions = e.AllowedActions, e.SHAPinningRequired, e.SelectedActions
	} else {
		a.AllowedActions = overrideSetting(d.AllowedActions, e.AllowedActions, m.AllowedActions, i.AllowedActions)
		a.SHAPinningRequired = overrideSetting(d.SHAPinningRequired, e.SHAPinningRequired, m.SHAPinningRequired, i.SHAPinningRequired)
		a.SelectedActions = minimalSelectedActions(d.SelectedActions, e.SelectedActions, m.SelectedActions, i.SelectedActions)
	}
	o := nilIfZero(a)
	if o != nil && d.Enabled == nil && o.Enabled == nil {
		o.Enabled = i.Enabled // required next to any other field
	}
	return o
}

func minimalSelectedActions(defaults, entry, merged, imported *manifest.SelectedActions) *manifest.SelectedActions {
	if imported == nil {
		return nil // allowed_actions is not "selected"
	}
	d, e, m, i := derefSelectedActions(defaults), derefSelectedActions(entry), derefSelectedActions(merged), *imported
	s := manifest.SelectedActions{
		GithubOwnedAllowed: overrideSetting(d.GithubOwnedAllowed, e.GithubOwnedAllowed, m.GithubOwnedAllowed, i.GithubOwnedAllowed),
		VerifiedAllowed:    overrideSetting(d.VerifiedAllowed, e.VerifiedAllowed, m.VerifiedAllowed, i.VerifiedAllowed),
	}
	switch {
	case stringSliceEqual(m.PatternsAllowed, i.PatternsAllowed):
		s.PatternsAllowed = e.PatternsAllowed
	case stringSliceEqual(d.PatternsAllowed, i.PatternsAllowed):
	case len(i.PatternsAllowed) == 0:
		s.PatternsAllowed = []string{}
	default:
		s.PatternsAllowed = i.PatternsAllowed
	}
	return nilIfZero(s)
}

func minimalForkPRWorkflows(defaults, entry, merged, imported *manifest.ForkPRWorkflows) *manifest.ForkPRWorkflows {
	if imported == nil {
		return nil
	}
	d, e, m, i := derefForkPRWorkflows(defaults), derefForkPRWorkflows(entry), derefForkPRWorkflows(merged), *imported
	return nilIfZero(manifest.ForkPRWorkflows{
		RunWorkflowsFromForkPullRequests:  overrideSetting(d.RunWorkflowsFromForkPullRequests, e.RunWorkflowsFromForkPullRequests, m.RunWorkflowsFromForkPullRequests, i.RunWorkflowsFromForkPullRequests),
		SendWriteTokensToWorkflows:        overrideSetting(d.SendWriteTokensToWorkflows, e.SendWriteTokensToWorkflows, m.SendWriteTokensToWorkflows, i.SendWriteTokensToWorkflows),
		SendSecretsAndVariables:           overrideSetting(d.SendSecretsAndVariables, e.SendSecretsAndVariables, m.SendSecretsAndVariables, i.SendSecretsAndVariables),
		RequireApprovalForForkPRWorkflows: overrideSetting(d.RequireApprovalForForkPRWorkflows, e.RequireApprovalForForkPRWorkflows, m.RequireApprovalForForkPRWorkflows, i.RequireApprovalForForkPRWorkflows),
	})
}

// minimalPages returns the Pages fields of the entry. A site GitHub does not
// have cannot be written over the defaults' (an entry cannot drop it):
// missingDefaultsWarnings says so, and the entry is left as it is.
func minimalPages(defaults, entry, merged, imported *manifest.Pages) *manifest.Pages {
	if imported == nil {
		if defaults != nil {
			return entry
		}
		return nil
	}
	if merged == nil {
		return imported
	}
	d, e, m, i := cloneOrZero(defaults), cloneOrZero(entry), *merged, *imported
	p := manifest.Pages{
		BuildType: overrideSetting(d.BuildType, e.BuildType, m.BuildType, i.BuildType),
		// "" removes a domain GitHub does not have.
		CNAME:         overrideSetting(d.CNAME, e.CNAME, m.CNAME, orEmpty(i.CNAME)),
		HTTPSEnforced: overrideSetting(d.HTTPSEnforced, e.HTTPSEnforced, m.HTTPSEnforced, i.HTTPSEnforced),
	}
	switch source := pagesSourceString(i.Source); {
	case pagesSourceString(m.Source) == source:
		p.Source = e.Source
	case pagesSourceString(d.Source) != source:
		p.Source = i.Source
	}
	return nilIfZero(p)
}

// minimalBranchProtection returns the rules of the entry: one the defaults
// lack is written whole, one they have only with the fields that differ.
func minimalBranchProtection(defaults, entry, imported []manifest.BranchProtection) []manifest.BranchProtection {
	find := func(rules []manifest.BranchProtection, pattern string) *manifest.BranchProtection {
		if i := slices.IndexFunc(rules, func(bp manifest.BranchProtection) bool { return bp.Pattern == pattern }); i >= 0 {
			return &rules[i]
		}
		return nil
	}
	var result []manifest.BranchProtection
	for _, i := range imported {
		def, own := find(defaults, i.Pattern), find(entry, i.Pattern)
		if def == nil {
			result = append(result, i)
			continue
		}
		d, e, m := *def, manifest.BranchProtection{Pattern: i.Pattern}, *def
		if own != nil {
			e, m = *own, manifest.MergeBranchProtection(d, *own)
		}
		if !i.RequiresPullRequest() && d.RequiredReviews == nil {
			// GitHub does not require pull requests, so import has no value
			// for these. Where only they make the defaults require one, false
			// takes that back. The defaults' required_reviews cannot be taken
			// back (missingDefaultsWarnings says so).
			i.DismissStaleReviews = falseIfOn(d.DismissStaleReviews)
			i.RequireCodeOwnerReviews = falseIfOn(d.RequireCodeOwnerReviews)
		}
		o := manifest.BranchProtection{
			Pattern: i.Pattern,
			// 0 is a value of its own: it requires pull requests.
			RequiredReviews:         overrideValue(d.RequiredReviews, e.RequiredReviews, m.RequiredReviews, i.RequiredReviews),
			DismissStaleReviews:     overrideSetting(d.DismissStaleReviews, e.DismissStaleReviews, m.DismissStaleReviews, i.DismissStaleReviews),
			RequireCodeOwnerReviews: overrideSetting(d.RequireCodeOwnerReviews, e.RequireCodeOwnerReviews, m.RequireCodeOwnerReviews, i.RequireCodeOwnerReviews),
			EnforceAdmins:           overrideSetting(d.EnforceAdmins, e.EnforceAdmins, m.EnforceAdmins, i.EnforceAdmins),
			RestrictPushes:          overrideSetting(d.RestrictPushes, e.RestrictPushes, m.RestrictPushes, i.RestrictPushes),
			AllowForcePushes:        overrideSetting(d.AllowForcePushes, e.AllowForcePushes, m.AllowForcePushes, i.AllowForcePushes),
			AllowDeletions:          overrideSetting(d.AllowDeletions, e.AllowDeletions, m.AllowDeletions, i.AllowDeletions),
		}
		switch {
		case statusChecksLeft(m.RequireStatusChecks, i.RequireStatusChecks),
			i.RequireStatusChecks == nil && d.RequireStatusChecks != nil: // cannot be dropped, as missingDefaultsWarnings says
			o.RequireStatusChecks = e.RequireStatusChecks
		case !statusChecksEqual(d.RequireStatusChecks, i.RequireStatusChecks):
			o.RequireStatusChecks = i.RequireStatusChecks
		}
		if !reflect.DeepEqual(o, manifest.BranchProtection{Pattern: i.Pattern}) || own != nil && reflect.DeepEqual(o, *own) {
			result = append(result, o)
		}
	}
	return result
}

// statusChecksEqual compares the contexts as a set.
func statusChecksEqual(a, b *manifest.StatusChecks) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Strict == b.Strict && stringSliceEqual(a.Contexts, b.Contexts)
}

// statusChecksLeft reports whether plan leaves GitHub's status checks as they
// are: contexts left out are not compared.
func statusChecksLeft(m, github *manifest.StatusChecks) bool {
	if m != nil && github != nil && m.Contexts == nil {
		return m.Strict == github.Strict
	}
	return statusChecksEqual(m, github)
}

// leavesOptedOut is leaves for an entry that drops the defaults' rulesets with
// []. PlanLeaves takes bypass actors that could not be read as they are in the
// manifest, but this entry has none: the defaults' would be new to it.
func leavesOptedOut(leaves func(manifest.RepositorySpec) bool, unread map[string]error) func(manifest.RepositorySpec) bool {
	return func(spec manifest.RepositorySpec) bool {
		for key := range unread {
			name, ok := rulesetBypassActors(key)
			if ok && slices.ContainsFunc(spec.Rulesets, func(r manifest.Ruleset) bool { return r.Name == name && r.HasBypassActors() }) {
				return false
			}
		}
		return leaves(spec)
	}
}

// planLeaves returns DiffInput.PlanLeaves for a repository.
func planLeaves(ctx context.Context, current *repository.CurrentState, resolver *manifest.Resolver) func(manifest.RepositorySpec) bool {
	return func(spec manifest.RepositorySpec) bool {
		spec.Rulesets = slices.Clone(spec.Rulesets)
		for i, r := range spec.Rulesets {
			if c := current.Rulesets[r.Name]; c != nil && c.BypassActorsUnread {
				spec.Rulesets[i].BypassActors, spec.Rulesets[i].BypassActorsSet = nil, false
			}
		}
		repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: current.Owner, Name: current.Name}, Spec: spec}
		return len(repository.Diff(ctx, repo, current, repository.DiffOptions{Resolver: resolver.For(current.Owner)})) == 0
	}
}
