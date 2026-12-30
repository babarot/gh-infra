package manifest

// These report which settings a repository spec manages, so plan fetches
// only those from GitHub (and needs only their permissions). They match what
// the repository diff and dependency checks read: a setting a spec does not
// manage is never compared.

// ManagesBranchProtection reports whether branch protection is managed.
func (s RepositorySpec) ManagesBranchProtection() bool {
	return s.BranchProtectionSet || len(s.BranchProtection) > 0
}

// ManagesRulesets reports whether rulesets are managed.
func (s RepositorySpec) ManagesRulesets() bool {
	return s.RulesetsSet || len(s.Rulesets) > 0
}

// ManagesSecrets reports whether any secret is declared. `secrets: []` only
// opts out of the defaults' secrets and needs no fetch.
func (s RepositorySpec) ManagesSecrets() bool { return len(s.Secrets) > 0 }

// ManagesVariables reports whether any variable is declared.
func (s RepositorySpec) ManagesVariables() bool { return len(s.Variables) > 0 }

// ManagesEnvironments reports whether any environment is declared.
// `environments: []` only opts out of the defaults' environments: gh-infra
// never deletes an environment.
func (s RepositorySpec) ManagesEnvironments() bool { return len(s.Environments) > 0 }

// ManagesLabels reports whether labels are managed.
func (s RepositorySpec) ManagesLabels() bool {
	return s.LabelsSet || len(s.Labels) > 0 || s.LabelSync != nil
}

// ManagesAutolinks reports whether autolinks are managed.
func (s RepositorySpec) ManagesAutolinks() bool {
	return s.AutolinksSet || len(s.Autolinks) > 0
}

// ManagesMilestones reports whether any milestone is declared.
func (s RepositorySpec) ManagesMilestones() bool { return len(s.Milestones) > 0 }

// ManagesActions reports whether Actions settings are managed.
func (s RepositorySpec) ManagesActions() bool { return s.Actions != nil }

// ManagesActionsPolicies reports whether Actions policies are managed.
func (s RepositorySpec) ManagesActionsPolicies() bool {
	return s.ActionsPoliciesSet || len(s.ActionsPolicies) > 0
}

// ManagesMergeSettings reports whether any merge setting gh repo view does
// not return is managed: auto-merge, branch update suggestions, and the merge
// and squash commit title and message. They are read with a request of their
// own (GraphQL: GitHub's REST API returns them only to a token that can push).
func (s RepositorySpec) ManagesMergeSettings() bool {
	m := s.MergeStrategy
	return m != nil && (m.AllowAutoMerge != nil || m.AllowUpdateBranch != nil ||
		m.MergeCommitTitle != nil || m.MergeCommitMessage != nil ||
		m.SquashMergeCommitTitle != nil || m.SquashMergeCommitMessage != nil)
}

// ManagesPullRequestSettings reports whether the pull request feature or its
// creation policy is managed, both read from GET /repos/{owner}/{repo}.
func (s RepositorySpec) ManagesPullRequestSettings() bool {
	return s.Features != nil && s.Features.PullRequests != nil
}

// ManagesReleaseImmutability reports whether release immutability is managed.
func (s RepositorySpec) ManagesReleaseImmutability() bool { return s.ReleaseImmutability != nil }

// ManagesVulnerabilityAlerts reports whether the current vulnerability alerts
// setting is needed: when it is managed, and when automated security fixes
// are, since enabling those requires alerts to be enabled.
func (s RepositorySpec) ManagesVulnerabilityAlerts() bool {
	return s.Security != nil && (s.Security.VulnerabilityAlerts != nil || s.Security.AutomatedSecurityFixes != nil)
}

// ManagesAutomatedSecurityFixes reports whether automated security fixes are managed.
func (s RepositorySpec) ManagesAutomatedSecurityFixes() bool {
	return s.Security != nil && s.Security.AutomatedSecurityFixes != nil
}

// ManagesPrivateVulnerabilityReporting reports whether private vulnerability
// reporting is managed.
func (s RepositorySpec) ManagesPrivateVulnerabilityReporting() bool {
	return s.Security != nil && s.Security.PrivateVulnerabilityReporting != nil
}

// ManagesSecretScanning reports whether secret scanning is managed.
func (s RepositorySpec) ManagesSecretScanning() bool {
	return s.Security != nil && s.Security.SecretScanning != nil
}

// ManagesSecretScanningPushProtection reports whether secret scanning push
// protection is managed.
func (s RepositorySpec) ManagesSecretScanningPushProtection() bool {
	return s.Security != nil && s.Security.SecretScanningPushProtection != nil
}

// ManagesCodeScanningDefaultSetup reports whether CodeQL default setup is
// managed.
func (s RepositorySpec) ManagesCodeScanningDefaultSetup() bool {
	return s.Security != nil && s.Security.CodeScanningDefaultSetup != nil
}

// ManagesPages reports whether the GitHub Pages site is managed.
func (s RepositorySpec) ManagesPages() bool { return s.Pages != nil }
