package repository

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/babarot/gh-infra/internal/manifest"
)

// DiffOptions controls diff behavior.
type DiffOptions struct {
	ForceSecrets bool               // Always re-set existing secrets
	Resolver     *manifest.Resolver // Name resolver for rulesets (optional; nil = skip resolution)
}

// diffContext carries common fields shared across all changes within a diff function.
type diffContext struct {
	resource string
	name     string
}

// appendChanged appends an update Change if desired differs from current,
// setting Resource and Name from the diffContext.
func appendChanged[T comparable](dc diffContext, changes *[]Change, field string, desired *T, current T) {
	if desired != nil && *desired != current {
		*changes = append(*changes, Change{
			Type:     ChangeUpdate,
			Resource: dc.resource,
			Name:     dc.name,
			Field:    field,
			OldValue: current,
			NewValue: *desired,
		})
	}
}

// appendChildChanged appends an update Change for child fields (no Resource/Name).
func appendChildChanged[T comparable](changes *[]Change, field string, desired *T, current T) {
	if desired != nil && *desired != current {
		*changes = append(*changes, Change{
			Type:     ChangeUpdate,
			Field:    field,
			OldValue: current,
			NewValue: *desired,
		})
	}
}

// appendIfSet appends a ChangeCreate child if val is non-nil.
func appendIfSet[T any](children *[]Change, field string, val *T) {
	if val != nil {
		*children = append(*children, Change{
			Type: ChangeCreate, Field: field, NewValue: *val,
		})
	}
}

type deleteField[T any] struct {
	Field string
	Value func(T) (any, bool)
}

func deleteChildrenFromFields[T any](v T, fields []deleteField[T]) []Change {
	children := make([]Change, 0, len(fields))
	for _, field := range fields {
		value, ok := field.Value(v)
		if !ok {
			continue
		}
		children = append(children, Change{
			Type:     ChangeDelete,
			Field:    field.Field,
			OldValue: value,
		})
	}
	return children
}

// group collects child changes and wraps them in a parent Change if non-empty.
func (dc diffContext) group(field string, childFn func(cc *[]Change)) []Change {
	var children []Change
	childFn(&children)
	if len(children) == 0 {
		return nil
	}
	return []Change{{
		Type:     ChangeUpdate,
		Resource: dc.resource,
		Name:     dc.name,
		Field:    field,
		Details:  children,
		Children: children,
	}}
}

// ValidateDependencies verifies cross-field dependencies between the desired
// manifest and the current GitHub state that cannot be checked by the offline
// validate step (which has no access to remote state).
//
// The "effective" state of a field is `desired` when the manifest sets it and
// `current` otherwise (omission means "leave as-is"). A dependency is violated
// when the effective state of a dependent field is incompatible.
//
// A repository that does not exist yet is checked too: what GitHub would refuse
// after creating it is found here. For its current state a check takes what
// GitHub gives a new repository. Where that is not known, it takes what fails,
// so the manifest has to say it, or leaves it to a note of the plan
// (CreateNotes: whether secret scanning is offered) or to a later plan (the
// branch of a Pages site).
//
// Currently checks:
//   - actions.fork_pr_approval is unsupported for private repositories.
//   - actions.fork_pr_workflows is unsupported for public repositories.
//   - security.automated_security_fixes requires security.vulnerability_alerts
//     to be effectively true. Required by the GitHub API.
//   - merge_strategy must leave at least one merge method on.
//   - merge_strategy squash/merge commit title+message must be a valid pairing
//     per the GitHub API.
//   - security.secret_scanning_push_protection requires
//     security.secret_scanning to be effectively true, and disabling secret
//     scanning disables push protection: GitHub does not reject either, it
//     does not save the first and makes the second change too.
//   - security.secret_scanning and security.secret_scanning_push_protection
//     cannot be enabled where GitHub does not offer them.
//   - the rules and conditions of a ruleset must fit its target.
func ValidateDependencies(desired *manifest.Repository, current *CurrentState) error {
	if desired.Spec.Actions != nil && desired.Spec.Actions.ForkPRApproval != nil && effectiveVisibility(desired, current) == manifest.VisibilityPrivate {
		return fmt.Errorf("actions.fork_pr_approval is not supported for private repositories (remove actions.fork_pr_approval or make the repository public/internal)")
	}

	if desired.Spec.Actions != nil && desired.Spec.Actions.ForkPRWorkflows != nil && effectiveVisibility(desired, current) == manifest.VisibilityPublic {
		return fmt.Errorf("actions.fork_pr_workflows is not supported for public repositories (remove actions.fork_pr_workflows, use actions.fork_pr_approval, or make the repository private or internal)")
	}

	if err := validateForkPRWorkflowsDependencies(desired, current); err != nil {
		return err
	}

	if err := validateEnvironmentDependencies(desired, current); err != nil {
		return err
	}
	if err := validatePagesDependencies(desired, current); err != nil {
		return err
	}
	if err := validateSecretScanningOffered(desired, current); err != nil {
		return err
	}
	if err := validatePushProtection(desired, current); err != nil {
		return err
	}
	if err := validateCodeScanningDefaultSetup(desired, current); err != nil {
		return err
	}
	if err := validateAutolinkOverlaps(desired, current); err != nil {
		return err
	}
	if err := validateRulesetTargets(desired, current); err != nil {
		return err
	}

	// How a new repository starts is not known: an owner can have the alerts
	// turned on for it. So it counts as off, as in currentSecretScanning, and
	// the manifest has to enable them.
	s := desired.Spec.Security
	if s != nil && s.AutomatedSecurityFixes != nil && *s.AutomatedSecurityFixes {
		effectiveAlerts := current.Security.VulnerabilityAlerts
		if s.VulnerabilityAlerts != nil {
			effectiveAlerts = *s.VulnerabilityAlerts
		}
		if !effectiveAlerts {
			return fmt.Errorf("security.automated_security_fixes: true requires security.vulnerability_alerts to be enabled (current state is disabled and the manifest does not enable it)")
		}
	}

	if err := validateMergeMethods(desired, current); err != nil {
		return err
	}
	return validateMergeCommitPairs(desired, current)
}

// validateSecretScanningOffered fails when the manifest enables secret
// scanning or its push protection on an existing repository where GitHub
// does not offer them (see fetchSecretScanning), or may not once a
// visibility change makes it not public: that depends on GitHub Secret
// Protection, which plan cannot see, so the visibility change goes first.
func validateSecretScanningOffered(desired *manifest.Repository, current *CurrentState) error {
	s := desired.Spec.Security
	if s == nil || current.IsNew {
		return nil
	}
	name, to := desired.Metadata.FullName(), effectiveVisibility(desired, current)
	if madeNotPublic(desired, current) && (derefBool(s.SecretScanning) || derefBool(s.SecretScanningPushProtection)) {
		return fmt.Errorf("security: whether GitHub offers secret scanning on %s once it is %s is not known (leave security.secret_scanning and security.secret_scanning_push_protection out for the visibility change, then set them again)", name, to)
	}
	var field string
	switch {
	case derefBool(s.SecretScanning) && current.Security.SecretScanning == nil:
		field = "secret_scanning"
	case derefBool(s.SecretScanningPushProtection) && current.Security.SecretScanningPushProtection == nil:
		field = "secret_scanning_push_protection"
	default:
		return nil
	}
	if to == manifest.VisibilityPublic {
		return fmt.Errorf("security.%s: GitHub does not offer it on %s while it is %s (apply the visibility change first, then set security.%s)", field, name, current.Visibility, field)
	}
	return fmt.Errorf("security.%s: GitHub does not offer it on %s (a private repository needs GitHub Secret Protection, on GitHub Team or GitHub Enterprise Cloud)", field, name)
}

// madeNotPublic reports whether the plan makes a public repository private
// or internal.
func madeNotPublic(desired *manifest.Repository, current *CurrentState) bool {
	return current.Visibility == manifest.VisibilityPublic && effectiveVisibility(desired, current) != manifest.VisibilityPublic
}

// currentSecretScanning returns whether secret scanning and its push
// protection are on before apply. How a new repository starts is not known:
// GitHub creates a public one of a user with both on, and an organization's
// security configuration may set them either way. So it counts as the state
// that fails the check: scanning off and push protection on, and the
// manifest sets both.
func currentSecretScanning(current *CurrentState) (scanning, pushProtection bool) {
	if current.IsNew {
		return false, true
	}
	return derefBool(current.Security.SecretScanning), derefBool(current.Security.SecretScanningPushProtection)
}

// validatePushProtection fails when the manifest leaves push protection
// effectively enabled without secret scanning (see ValidateDependencies).
func validatePushProtection(desired *manifest.Repository, current *CurrentState) error {
	s := desired.Spec.Security
	if s == nil {
		return nil
	}
	scanning, pushProtection := currentSecretScanning(current)
	if s.SecretScanning != nil {
		scanning = *s.SecretScanning
	}
	if s.SecretScanningPushProtection != nil {
		pushProtection = *s.SecretScanningPushProtection
	}
	switch {
	case !pushProtection || scanning:
		return nil
	case s.SecretScanningPushProtection != nil:
		return fmt.Errorf("security.secret_scanning_push_protection: true requires security.secret_scanning to be enabled (current state is disabled and the manifest does not enable it)")
	case s.SecretScanning != nil:
		return fmt.Errorf("security.secret_scanning: false also disables secret_scanning_push_protection on GitHub (set security.secret_scanning_push_protection: false as well)")
	}
	return nil
}

// validateCodeScanningDefaultSetup fails when the manifest sets CodeQL
// default setup where GitHub would refuse it or plan cannot know it (see
// fetchCodeScanningDefaultSetup):
//
//   - Enabling it needs GitHub Actions enabled: the manifest's actions.enabled,
//     else the current state. A new repository has Actions enabled.
//   - GitHub does not report it on an archived repository, so the next plan
//     could not see it enabled: the plan that archives the repository cannot
//     enable it or keep it enabled. A repository that is archived already is
//     left to archivedCodeScanningError, which reports only that repository.
//   - Where GitHub does not offer code scanning, it refuses even a disable,
//     and does not show the setting. Making the repository public brings
//     back the setting it had, so the visibility change goes first, whatever
//     the manifest sets. Making a public repository private or internal may
//     take code scanning away, depending on GitHub Code Security, which plan
//     cannot see.
func validateCodeScanningDefaultSetup(desired *manifest.Repository, current *CurrentState) error {
	s := desired.Spec.Security
	if s == nil || s.CodeScanningDefaultSetup == nil || current.Archived {
		return nil
	}
	setup := *s.CodeScanningDefaultSetup
	actions := current.IsNew || !current.Security.ActionsDisabled
	if a := desired.Spec.Actions; a != nil && a.Enabled != nil {
		actions = *a.Enabled
	}
	name, to := desired.Metadata.FullName(), effectiveVisibility(desired, current)
	switch {
	case setup && !actions:
		return fmt.Errorf("security.code_scanning_default_setup: true requires GitHub Actions to be enabled (current state is disabled and the manifest does not enable it)")
	case setup && derefBool(desired.Spec.Archived):
		return fmt.Errorf("security.code_scanning_default_setup: GitHub does not report default setup on an archived repository, so the plan that archives %s cannot enable it (set security.code_scanning_default_setup to false, or leave it out)", name)
	case current.IsNew:
		return nil
	}
	offered := current.Security.CodeScanningDefaultSetup != nil
	switch {
	case setup && madeNotPublic(desired, current):
		return fmt.Errorf("security: whether GitHub offers code scanning on %s once it is %s is not known (leave security.code_scanning_default_setup out for the visibility change, then set it again)", name, to)
	case !offered && to == manifest.VisibilityPublic:
		return fmt.Errorf("security.code_scanning_default_setup: GitHub does not offer code scanning on %s while it is %s (apply the visibility change first, then set security.code_scanning_default_setup)", name, current.Visibility)
	case !offered && setup:
		return fmt.Errorf("security.code_scanning_default_setup: GitHub does not offer code scanning on %s (GitHub Code Security has to be enabled on the repository, which is not public; gh-infra does not enable it)", name)
	}
	return nil
}

// archivedCodeScanningError returns an error when the manifest sets CodeQL
// default setup on a repository that is archived, where GitHub does not
// report it (it keeps the setting, and reports it again once the repository
// is unarchived): true, which plan cannot show as applied, and either value
// while the plan unarchives the repository, as what GitHub has is known only
// after that. false on a repository that stays archived plans nothing. The
// repository is archived already, so this reports it and leaves it out, as
// archivedChangesError does, instead of failing the run.
func archivedCodeScanningError(desired *manifest.Repository, current *CurrentState) error {
	s := desired.Spec.Security
	if !current.Archived || s == nil || s.CodeScanningDefaultSetup == nil || current.Security.CodeScanningDefaultSetup != nil {
		return nil
	}
	if desired.Spec.Archived != nil && !*desired.Spec.Archived {
		return fmt.Errorf("security.code_scanning_default_setup: GitHub does not report default setup while the repository is archived, so it cannot be planned with the unarchive (leave security.code_scanning_default_setup out until archived: false is applied, then set it)")
	}
	if *s.CodeScanningDefaultSetup {
		return fmt.Errorf("security.code_scanning_default_setup: GitHub does not report default setup while the repository is archived (unarchive the repository first, then set it; or set it to false, or leave it out)")
	}
	return nil
}

// enablesActionsWithCodeScanningUnknown reports whether the plan enables
// GitHub Actions while it is disabled, which hides whether CodeQL default
// setup is configured (see fetchCodeScanningDefaultSetup).
func enablesActionsWithCodeScanningUnknown(desired *manifest.Repository, current *CurrentState) bool {
	a := desired.Spec.Actions
	return !current.IsNew && current.Security.ActionsDisabled && a != nil && derefBool(a.Enabled)
}

// disablesCodeScanningBeforeActions reports whether the plan disables CodeQL
// default setup while it enables Actions, which hides the setting: GitHub
// saves a disable while Actions is disabled, so it goes before Actions.
func disablesCodeScanningBeforeActions(desired *manifest.Repository, current *CurrentState) bool {
	s := desired.Spec.Security
	return s != nil && s.CodeScanningDefaultSetup != nil && !*s.CodeScanningDefaultSetup && enablesActionsWithCodeScanningUnknown(desired, current)
}

// validateForkPRWorkflowsDependencies checks that fork_pr_workflows does not
// set a field GitHub would save as false: while run_workflows_from_fork_pull_requests
// is false (the manifest's value, else the current one) it saves the other
// three as false, so the plan would show the change again after every apply.
// Nothing is known of the current value for a repository that is not private
// or internal yet, or does not exist: the manifest has to enable it then.
func validateForkPRWorkflowsDependencies(desired *manifest.Repository, current *CurrentState) error {
	if desired.Spec.Actions == nil || desired.Spec.Actions.ForkPRWorkflows == nil {
		return nil
	}
	f := desired.Spec.Actions.ForkPRWorkflows
	run := false
	unknown := current.IsNew || current.Actions.ForkPRWorkflows == nil
	switch {
	case f.RunWorkflowsFromForkPullRequests != nil:
		run = *f.RunWorkflowsFromForkPullRequests
	case unknown:
		// Nothing is known of what GitHub will have (a new repository, or
		// one that is public now), so a field set to true needs the manifest
		// to enable run_workflows_from_fork_pull_requests: apply would
		// find it disabled and send nothing.
	default:
		run = current.Actions.ForkPRWorkflows.RunWorkflowsFromForkPullRequests
	}
	if run {
		return nil
	}
	if f.RunWorkflowsFromForkPullRequests != nil {
		// Turning it off turns the others off with it. A field the manifest
		// leaves out is not to change, so it has to be off already: say so
		// rather than turn it off unasked, which no later plan would show
		// when run is turned on again.
		cur := current.Actions.ForkPRWorkflows
		for _, o := range []struct {
			field string
			v     *bool
			have  func(CurrentForkPRWorkflows) bool
		}{
			{"send_write_tokens_to_workflows", f.SendWriteTokensToWorkflows, func(c CurrentForkPRWorkflows) bool { return c.SendWriteTokensToWorkflows }},
			{"send_secrets_and_variables", f.SendSecretsAndVariables, func(c CurrentForkPRWorkflows) bool { return c.SendSecretsAndVariables }},
			{"require_approval_for_fork_pr_workflows", f.RequireApprovalForForkPRWorkflows, func(c CurrentForkPRWorkflows) bool { return c.RequireApprovalForForkPRWorkflows }},
		} {
			if o.v != nil {
				continue
			}
			if unknown {
				return fmt.Errorf("actions.fork_pr_workflows.run_workflows_from_fork_pull_requests: false also turns %s off on GitHub, which is not known for %s yet (set actions.fork_pr_workflows.%s: false as well)", o.field, desired.Metadata.Name, o.field)
			}
			if o.have(*cur) {
				return fmt.Errorf("actions.fork_pr_workflows.run_workflows_from_fork_pull_requests: false also turns %s off on GitHub, where it is on (set actions.fork_pr_workflows.%s: false as well)", o.field, o.field)
			}
		}
	}
	for field, v := range map[string]*bool{
		"send_write_tokens_to_workflows":         f.SendWriteTokensToWorkflows,
		"send_secrets_and_variables":             f.SendSecretsAndVariables,
		"require_approval_for_fork_pr_workflows": f.RequireApprovalForForkPRWorkflows,
	} {
		if v == nil || !*v {
			continue
		}
		if unknown && f.RunWorkflowsFromForkPullRequests == nil {
			return fmt.Errorf("actions.fork_pr_workflows.%s: true requires actions.fork_pr_workflows.run_workflows_from_fork_pull_requests: true in the manifest (GitHub has no fork PR workflow settings for %s yet, and saves %s as false while it is disabled)", field, desired.Metadata.Name, field)
		}
		return fmt.Errorf("actions.fork_pr_workflows.%s: true requires actions.fork_pr_workflows.run_workflows_from_fork_pull_requests to be enabled (it is disabled, and GitHub saves %s as false while it is)", field, field)
	}
	return nil
}

// validSquashCombinations lists all GitHub-accepted (title, message) pairs for
// squash merges.
var validSquashCombinations = map[[2]string]bool{
	{"PR_TITLE", "PR_BODY"}:                   true,
	{"PR_TITLE", "BLANK"}:                     true,
	{"PR_TITLE", "COMMIT_MESSAGES"}:           true,
	{"COMMIT_OR_PR_TITLE", "COMMIT_MESSAGES"}: true,
}

// validMergeCombinations lists all GitHub-accepted (title, message) pairs for
// regular merge commits.
var validMergeCombinations = map[[2]string]bool{
	{"PR_TITLE", "PR_BODY"}:       true,
	{"PR_TITLE", "BLANK"}:         true,
	{"MERGE_MESSAGE", "PR_TITLE"}: true,
}

// newRepositoryMergeStrategy is the merge methods, titles and messages GitHub
// gives a new repository (seen 2026-12).
var newRepositoryMergeStrategy = CurrentMergeStrategy{
	AllowMergeCommit: true, AllowSquashMerge: true, AllowRebaseMerge: true,
	MergeCommitTitle: "MERGE_MESSAGE", MergeCommitMessage: "PR_TITLE",
	SquashMergeCommitTitle: "COMMIT_OR_PR_TITLE", SquashMergeCommitMessage: "COMMIT_MESSAGES",
}

// currentMergeStrategy returns the merge settings before apply.
func currentMergeStrategy(current *CurrentState) CurrentMergeStrategy {
	if current.IsNew {
		return newRepositoryMergeStrategy
	}
	return current.MergeStrategy
}

// validateMergeMethods fails when the plan turns off every merge method that
// is on: GitHub requires one (no_merge_method). When none is on already, the
// plan turns nothing off, and there is nothing for GitHub to refuse.
func validateMergeMethods(desired *manifest.Repository, current *CurrentState) error {
	ms := desired.Spec.MergeStrategy
	if ms == nil {
		return nil
	}
	cur := currentMergeStrategy(current)
	wasOn := false
	var keptOff []string // off on GitHub and left out of the manifest
	for _, m := range []struct {
		field   string
		desired *bool
		current bool
	}{
		{"allow_merge_commit", ms.AllowMergeCommit, cur.AllowMergeCommit},
		{"allow_squash_merge", ms.AllowSquashMerge, cur.AllowSquashMerge},
		{"allow_rebase_merge", ms.AllowRebaseMerge, cur.AllowRebaseMerge},
	} {
		if effectiveBool(m.desired, m.current) {
			return nil
		}
		wasOn = wasOn || m.current
		if m.desired == nil {
			keptOff = append(keptOff, m.field)
		}
	}
	switch {
	case !wasOn:
		return nil
	case len(keptOff) > 0:
		return fmt.Errorf("%w; not set in the manifest and false on GitHub: %s", manifest.ErrNoMergeMethod, strings.Join(keptOff, ", "))
	}
	return manifest.ErrNoMergeMethod
}

// effectiveBool returns the value a setting has after apply: the manifest's,
// or the current one when the manifest leaves it out.
func effectiveBool(desired *bool, current bool) bool {
	if desired != nil {
		return *desired
	}
	return current
}

// validateMergeCommitPairs checks that the effective squash/merge commit
// title+message combinations are valid per the GitHub API. When a merge type
// is effectively disabled, GitHub rejects any change to its title/message
// (no_merge_strategy / no_squash_merge_strategy), so only unchanged values are
// allowed; the combination itself is not checked since nothing is sent.
func validateMergeCommitPairs(desired *manifest.Repository, current *CurrentState) error {
	ms := desired.Spec.MergeStrategy
	if ms == nil {
		return nil
	}
	cur := currentMergeStrategy(current)

	type pair struct {
		scope          string
		allowField     string
		allowEnabled   bool
		validCombos    map[[2]string]bool
		desiredTitle   *string
		desiredMessage *string
		currentTitle   string
		currentMessage string
	}
	pairs := []pair{
		{
			scope:          "merge_strategy.squash_merge_commit",
			allowField:     "allow_squash_merge",
			allowEnabled:   effectiveBool(ms.AllowSquashMerge, cur.AllowSquashMerge),
			validCombos:    validSquashCombinations,
			desiredTitle:   ms.SquashMergeCommitTitle,
			desiredMessage: ms.SquashMergeCommitMessage,
			currentTitle:   cur.SquashMergeCommitTitle,
			currentMessage: cur.SquashMergeCommitMessage,
		},
		{
			scope:          "merge_strategy.merge_commit",
			allowField:     "allow_merge_commit",
			allowEnabled:   effectiveBool(ms.AllowMergeCommit, cur.AllowMergeCommit),
			validCombos:    validMergeCombinations,
			desiredTitle:   ms.MergeCommitTitle,
			desiredMessage: ms.MergeCommitMessage,
			currentTitle:   cur.MergeCommitTitle,
			currentMessage: cur.MergeCommitMessage,
		},
	}

	for _, p := range pairs {
		// Neither field set — nothing to validate.
		if p.desiredTitle == nil && p.desiredMessage == nil {
			continue
		}
		if !p.allowEnabled {
			// An unknown current value (403/404 fallback) is left to GitHub.
			changed := func(desired *string, current string) bool {
				return desired != nil && current != "" && *desired != current
			}
			if changed(p.desiredTitle, p.currentTitle) || changed(p.desiredMessage, p.currentMessage) {
				return fmt.Errorf("%s_title/message cannot be changed while merge_strategy.%s is false",
					p.scope, p.allowField)
			}
			continue
		}
		effectiveTitle := p.currentTitle
		if p.desiredTitle != nil {
			effectiveTitle = *p.desiredTitle
		}
		effectiveMessage := p.currentMessage
		if p.desiredMessage != nil {
			effectiveMessage = *p.desiredMessage
		}
		// The current value is unknown when the merge settings could not be
		// read (import leaves them unread). Leave the pair to GitHub rather
		// than reporting a combination with an empty half.
		if effectiveTitle == "" || effectiveMessage == "" {
			continue
		}
		key := [2]string{effectiveTitle, effectiveMessage}
		if !p.validCombos[key] {
			return fmt.Errorf("%s: invalid combination title=%q message=%q",
				p.scope, effectiveTitle, effectiveMessage)
		}
	}
	return nil
}

func effectiveVisibility(desired *manifest.Repository, current *CurrentState) string {
	if desired.Spec.Visibility != nil {
		return *desired.Spec.Visibility
	}
	if current.IsNew {
		return manifest.VisibilityPrivate
	}
	return current.Visibility
}

// Diff compares desired state with current state and returns changes.
// If the repository does not exist (current.IsNew), a single ChangeCreate is returned.
func Diff(ctx context.Context, desired *manifest.Repository, current *CurrentState, opts ...DiffOptions) []Change {
	var opt DiffOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	name := desired.Metadata.FullName()

	if current.IsNew {
		return diffNew(ctx, desired, current, opt)
	}

	// An archived repository is read-only: unarchive before anything else,
	// and archive after everything else (apply also archives after the
	// FileSets of the same run).
	var archived []Change
	appendChanged(diffContext{resource: manifest.ResourceRepository, name: name}, &archived, "archived", desired.Spec.Archived, current.Archived)
	unarchive := len(archived) > 0 && IsUnarchive(archived[0])

	var changes []Change
	if unarchive {
		changes = append(changes, archived...)
	}
	// A repository made not public may lose secret scanning, and GitHub
	// refuses a change of it, even a disable, where it does not offer it:
	// security goes before the visibility change then. A disable of CodeQL
	// default setup goes before Actions is enabled, as it is saved only
	// while GitHub hides the setting.
	security := diffSecurity(name, desired, current)
	securityFirst := madeNotPublic(desired, current) || disablesCodeScanningBeforeActions(desired, current)
	if securityFirst {
		changes = append(changes, security...)
	}
	changes = append(changes, diffRepoSettings(name, desired, current)...)
	changes = append(changes, diffFeatures(name, desired, current)...)
	changes = append(changes, diffMergeStrategy(name, desired, current)...)
	if !waitsForCommits(desired, current) {
		changes = append(changes, diffBranchProtection(name, desired, current)...)
	}
	changes = append(changes, diffRulesets(ctx, name, desired, current, opt.Resolver)...)
	changes = append(changes, diffSecrets(name, desired, current, opt.ForceSecrets)...)
	changes = append(changes, diffVariables(name, desired, current)...)
	changes = append(changes, diffEnvironments(name, desired, current, opt.ForceSecrets)...)
	// After the environments: enabling a workflow site lets GitHub create
	// its github-pages environment, which a declared one then is already.
	if !waitsForCommits(desired, current) || current.Pages.Enabled {
		changes = append(changes, diffPages(name, desired, current)...)
	}
	changes = append(changes, diffLabels(name, desired, current, manifest.LabelsReconcileMode(desired.Reconcile, desired.Spec.LabelSync))...)
	changes = append(changes, diffAutolinks(name, desired, current)...)
	changes = append(changes, diffMilestones(name, desired, current)...)
	changes = append(changes, diffActions(name, desired, current)...)
	changes = append(changes, diffActionsPolicies(ctx, name, desired, current, opt.Resolver)...)
	if !securityFirst {
		changes = append(changes, security...)
	}
	if !unarchive {
		changes = append(changes, archived...)
	}

	return changes
}

// diffNew plans a repository that does not exist yet: the create, which
// also applies the settings, features, merge strategy, topics, security and
// Actions, and then what can be planned exactly against the empty repository
// GitHub makes, applied in the same run. What cannot is listed by
// CreateNotes.
func diffNew(ctx context.Context, desired *manifest.Repository, empty *CurrentState, opt DiffOptions) []Change {
	name := desired.Metadata.FullName()
	changes := []Change{{
		Type:     ChangeCreate,
		Resource: manifest.ResourceRepository,
		Name:     name,
		Field:    "repository",
		NewValue: name,
	}}
	changes = append(changes, diffRulesets(ctx, name, desired, empty, opt.Resolver)...)
	changes = append(changes, diffSecrets(name, desired, empty, opt.ForceSecrets)...)
	changes = append(changes, diffVariables(name, desired, empty)...)
	changes = append(changes, diffEnvironments(name, desired, empty, opt.ForceSecrets)...)
	// GitHub's default labels are not known here: a label with the name of
	// one of them is updated by apply instead of created (see CreateNotes),
	// and under authoritative reconcile the ones not declared are deleted by
	// one change, whose labels apply reads once GitHub has made them.
	labelsMode := manifest.LabelsReconcileMode(desired.Reconcile, desired.Spec.LabelSync)
	changes = append(changes, diffLabels(name, desired, empty, labelsMode)...)
	if desired.Spec.ManagesLabels() && labelsMode == manifest.CollectionReconcileAuthoritative {
		changes = append(changes, DefaultLabelsDeletion(name))
	}
	changes = append(changes, diffAutolinks(name, desired, empty)...)
	changes = append(changes, diffMilestones(name, desired, empty)...)
	changes = append(changes, diffActionsPolicies(ctx, name, desired, empty, opt.Resolver)...)
	// An archived repository is read-only, so the archive goes last.
	appendChanged(diffContext{resource: manifest.ResourceRepository, name: name}, &changes, "archived", desired.Spec.Archived, false)
	return changes
}

// waitsForCommits reports whether what needs a branch is left to a later
// plan: the repository has no commits, as one GitHub has just made. GitHub
// refuses to protect a branch that does not exist, and a refused change keeps
// the FileSets that would make the branch from being applied (ADR-023). An
// archived repository gets no change at all (archivedChangesError).
func waitsForCommits(desired *manifest.Repository, current *CurrentState) bool {
	readOnly := current.Archived && (desired.Spec.Archived == nil || *desired.Spec.Archived)
	return current.NoCommits && !readOnly
}

// waitingForCommitsNotes says what waitsForCommits leaves out, as CreateNotes
// says it for a repository that does not exist yet.
func waitingForCommitsNotes(desired *manifest.Repository, current *CurrentState) []string {
	if !waitsForCommits(desired, current) {
		return nil
	}
	notes := branchProtectionCreateNotes(desired)
	if !current.Pages.Enabled {
		notes = append(notes, pagesCreateNotes(desired)...)
	}
	return notes
}

// branchProtectionCreateNotes says that a repository without a branch gets
// its branch protection from a later plan.
func branchProtectionCreateNotes(desired *manifest.Repository) []string {
	var notes []string
	for _, bp := range desired.Spec.BranchProtection {
		notes = append(notes, fmt.Sprintf("branch protection for %s is applied by a later plan, once the branch exists", bp.Pattern))
	}
	return notes
}

// CreateNotes explains how creating a repository that does not exist yet
// differs from what its plan shows: GitHub creates default labels, so one
// with the name of a declared label is updated instead of created; and what
// the creating run cannot apply, so a later plan does: branch protection,
// since a new repository has no branch; and what the run may fail to apply:
// secret scanning and code scanning on a repository that is not public.
func CreateNotes(desired *manifest.Repository) []string {
	var notes []string
	if len(desired.Spec.Labels) > 0 {
		notes = append(notes, "a label named like one of GitHub's default labels is updated instead of created")
	}
	notes = append(notes, branchProtectionCreateNotes(desired)...)
	notes = append(notes, environmentCreateNotes(desired)...)
	notes = append(notes, pagesCreateNotes(desired)...)
	// Whether GitHub offers secret scanning and code scanning on a
	// repository that is not public, and whether the owner's security
	// configuration turns them on, is not known before it exists.
	if s := desired.Spec.Security; s != nil && effectiveVisibility(desired, &CurrentState{IsNew: true}) != manifest.VisibilityPublic {
		if derefBool(s.SecretScanning) {
			notes = append(notes, "secret scanning is enabled only if GitHub offers it on the repository, which is not public (it needs GitHub Secret Protection); otherwise apply fails")
		}
		if (s.SecretScanning != nil && !*s.SecretScanning) || (s.SecretScanningPushProtection != nil && !*s.SecretScanningPushProtection) {
			notes = append(notes, "secret scanning is taken to start off on a repository that is not public, so disabling it is not sent; if the owner's security configuration turns it on, the next plan shows it")
		}
		if derefBool(s.CodeScanningDefaultSetup) {
			notes = append(notes, "code scanning default setup is enabled only if GitHub Code Security is enabled on the repository, which is not public (gh-infra does not enable it); otherwise apply fails")
		}
		if s.CodeScanningDefaultSetup != nil && !*s.CodeScanningDefaultSetup {
			notes = append(notes, "code scanning default setup is taken to start off on a repository that is not public, so disabling it is not sent; if the owner's security configuration turns it on, the next plan shows it")
		}
	}
	return notes
}

// DefaultLabelsField is the field of the change that deletes the labels
// GitHub creates in a new repository and the manifest does not declare.
const DefaultLabelsField = "GitHub's default labels not declared here"

// defaultLabelsMarker is the NewValue of that change, so that a label with
// the same name as DefaultLabelsField is not taken for it.
type defaultLabelsMarker struct{}

// DefaultLabelsDeletion is the change, planned under the create of a
// repository with authoritative label reconcile, that deletes GitHub's
// default labels the manifest does not declare. Which labels GitHub creates
// is not known before the repository exists, so apply reads them then
// (deleteDefaultLabels); the plan shows the deletion as this one change.
func DefaultLabelsDeletion(name string) Change {
	return Change{
		Type:     ChangeDelete,
		Resource: manifest.ResourceLabel,
		Name:     name,
		Field:    DefaultLabelsField,
		NewValue: defaultLabelsMarker{},
	}
}

// IsDefaultLabelsDeletion reports whether c is the change that deletes
// GitHub's default labels in a new repository.
func IsDefaultLabelsDeletion(c Change) bool {
	_, ok := c.NewValue.(defaultLabelsMarker)
	return ok && c.Resource == manifest.ResourceLabel && c.Type == ChangeDelete
}

// IsArchive reports whether c archives a repository.
func IsArchive(c Change) bool {
	archived, _ := c.NewValue.(bool)
	return c.Resource == manifest.ResourceRepository && c.Field == "archived" && archived
}

// IsUnarchive reports whether c unarchives a repository. Diff puts it first
// among the changes to the repository, so the others apply after it.
func IsUnarchive(c Change) bool {
	return c.Resource == manifest.ResourceRepository && c.Field == "archived" && !IsArchive(c)
}

func diffSecurity(name string, desired *manifest.Repository, current *CurrentState) []Change {
	if desired.Spec.Security == nil {
		return nil
	}
	dc := diffContext{resource: manifest.ResourceRepository, name: name}
	s := desired.Spec.Security
	return dc.group("security", func(cc *[]Change) {
		appendChildChanged(cc, "vulnerability_alerts", s.VulnerabilityAlerts, current.Security.VulnerabilityAlerts)
		appendChildChanged(cc, "automated_security_fixes", s.AutomatedSecurityFixes, current.Security.AutomatedSecurityFixes)
		appendChildChanged(cc, "private_vulnerability_reporting", s.PrivateVulnerabilityReporting, current.Security.PrivateVulnerabilityReporting)
		// Push protection requires secret scanning (see
		// ValidateDependencies): scanning is enabled before push protection,
		// and push protection disabled before scanning, which would disable
		// it too. What GitHub does not offer on the repository is off.
		scanning := derefBool(current.Security.SecretScanning)
		pushProtection := derefBool(current.Security.SecretScanningPushProtection)
		if derefBool(s.SecretScanning) {
			appendChildChanged(cc, "secret_scanning", s.SecretScanning, scanning)
			appendChildChanged(cc, "secret_scanning_push_protection", s.SecretScanningPushProtection, pushProtection)
		} else {
			appendChildChanged(cc, "secret_scanning_push_protection", s.SecretScanningPushProtection, pushProtection)
			appendChildChanged(cc, "secret_scanning", s.SecretScanning, scanning)
		}
		// Last. Enabling it needs Actions, which Diff changes before
		// security unless the plan makes the repository not public, where
		// ValidateDependencies refuses an enable, or disables it. Where
		// GitHub does not offer code scanning, it is off. While Actions is
		// disabled, what GitHub has is unknown: when the plan disables it and
		// enables Actions, plan the disable. On an archived repository it is
		// unknown too: false plans nothing, and archivedCodeScanningError
		// leaves out the rest.
		if disablesCodeScanningBeforeActions(desired, current) {
			appendIfSet(cc, "code_scanning_default_setup", s.CodeScanningDefaultSetup)
		} else {
			appendChildChanged(cc, "code_scanning_default_setup", s.CodeScanningDefaultSetup, derefBool(current.Security.CodeScanningDefaultSetup))
		}
	})
}

func diffRepoSettings(name string, desired *manifest.Repository, current *CurrentState) []Change {
	dc := diffContext{resource: manifest.ResourceRepository, name: name}
	var changes []Change

	appendChanged(dc, &changes, "description", desired.Spec.Description, current.Description)
	appendChanged(dc, &changes, "homepage", desired.Spec.Homepage, current.Homepage)
	appendChanged(dc, &changes, "visibility", desired.Spec.Visibility, current.Visibility)
	appendChanged(dc, &changes, "release_immutability", desired.Spec.ReleaseImmutability, current.ReleaseImmutability)

	// An omitted topics leaves the current topics alone; topics: [] removes them.
	topicsSet := desired.Spec.TopicsSet || len(desired.Spec.Topics) > 0
	if topicsSet && (len(desired.Spec.Topics) > 0 || len(current.Topics) > 0) {
		if !stringSliceEqual(desired.Spec.Topics, current.Topics) {
			changes = append(changes, Change{
				Type:     ChangeUpdate,
				Resource: dc.resource,
				Name:     dc.name,
				Field:    "topics",
				OldValue: current.Topics,
				NewValue: desired.Spec.Topics,
			})
		}
	}

	return changes
}

func diffFeatures(name string, desired *manifest.Repository, current *CurrentState) []Change {
	if desired.Spec.Features == nil {
		return nil
	}
	dc := diffContext{resource: manifest.ResourceRepository, name: name}
	f := desired.Spec.Features
	return dc.group("features", func(cc *[]Change) {
		appendChildChanged(cc, "issues", f.Issues, current.Features.Issues)
		appendChildChanged(cc, "projects", f.Projects, current.Features.Projects)
		appendChildChanged(cc, "wiki", f.Wiki, current.Features.Wiki)
		appendChildChanged(cc, "discussions", f.Discussions, current.Features.Discussions)
		appendChildChanged(cc, "pull_requests", f.PullRequests.IsEnabled(), current.Features.PullRequests)
		if f.PullRequests != nil && f.PullRequests.Creation != nil {
			appendChildChanged(cc, "pull_requests.creation", f.PullRequests.Creation, current.Features.PullRequestCreation)
		}
	})
}

func diffMergeStrategy(name string, desired *manifest.Repository, current *CurrentState) []Change {
	if desired.Spec.MergeStrategy == nil {
		return nil
	}
	dc := diffContext{resource: manifest.ResourceRepository, name: name}
	ms := desired.Spec.MergeStrategy
	return dc.group("merge_strategy", func(cc *[]Change) {
		appendChildChanged(cc, "allow_merge_commit", ms.AllowMergeCommit, current.MergeStrategy.AllowMergeCommit)
		appendChildChanged(cc, "allow_squash_merge", ms.AllowSquashMerge, current.MergeStrategy.AllowSquashMerge)
		appendChildChanged(cc, "allow_rebase_merge", ms.AllowRebaseMerge, current.MergeStrategy.AllowRebaseMerge)
		appendChildChanged(cc, "allow_auto_merge", ms.AllowAutoMerge, current.MergeStrategy.AllowAutoMerge)
		appendChildChanged(cc, "allow_update_branch", ms.AllowUpdateBranch, current.MergeStrategy.AllowUpdateBranch)
		appendChildChanged(cc, "auto_delete_head_branches", ms.AutoDeleteHeadBranches, current.MergeStrategy.AutoDeleteHeadBranches)
		appendChildChanged(cc, "merge_commit_title", ms.MergeCommitTitle, current.MergeStrategy.MergeCommitTitle)
		appendChildChanged(cc, "merge_commit_message", ms.MergeCommitMessage, current.MergeStrategy.MergeCommitMessage)
		appendChildChanged(cc, "squash_merge_commit_title", ms.SquashMergeCommitTitle, current.MergeStrategy.SquashMergeCommitTitle)
		appendChildChanged(cc, "squash_merge_commit_message", ms.SquashMergeCommitMessage, current.MergeStrategy.SquashMergeCommitMessage)
	})
}

func diffBranchProtection(name string, desired *manifest.Repository, current *CurrentState) []Change {
	if !desired.Spec.ManagesBranchProtection() {
		return nil
	}

	var changes []Change
	desiredPatterns := make(map[string]struct{}, len(desired.Spec.BranchProtection))

	for _, dbp := range desired.Spec.BranchProtection {
		desiredPatterns[dbp.Pattern] = struct{}{}
		cbp, exists := current.BranchProtection[dbp.Pattern]
		resource := fmt.Sprintf("%s[%s]", manifest.ResourceBranchProtection, dbp.Pattern)

		if !exists {
			children := []Change{
				{Type: ChangeCreate, Field: "pattern", NewValue: dbp.Pattern},
			}
			appendPullRequestRule(&children, dbp)
			appendIfSet(&children, "enforce_admins", dbp.EnforceAdmins)
			appendIfSet(&children, "restrict_pushes", dbp.RestrictPushes)
			appendIfSet(&children, "allow_force_pushes", dbp.AllowForcePushes)
			appendIfSet(&children, "allow_deletions", dbp.AllowDeletions)
			if dbp.RequireStatusChecks != nil {
				children = append(children, Change{
					Type: ChangeCreate, Field: "require_status_checks.strict", NewValue: dbp.RequireStatusChecks.Strict,
				})
				if len(dbp.RequireStatusChecks.Contexts) > 0 {
					children = append(children, Change{
						Type: ChangeCreate, Field: "require_status_checks.contexts", NewValue: dbp.RequireStatusChecks.Contexts,
					})
				}
			}
			changes = append(changes, Change{
				Type:     ChangeCreate,
				Resource: resource,
				Name:     name,
				Field:    "branch_protection",
				NewValue: dbp.Pattern,
				Details:  children,
			})
			continue
		}

		var fieldChanges []Change
		if pr := cbp.PullRequest; pr != nil {
			appendChildChanged(&fieldChanges, "required_reviews", dbp.RequiredReviews, pr.RequiredReviews)
			appendChildChanged(&fieldChanges, "dismiss_stale_reviews", dbp.DismissStaleReviews, pr.DismissStaleReviews)
			appendChildChanged(&fieldChanges, "require_code_owner_reviews", dbp.RequireCodeOwnerReviews, pr.RequireCodeOwnerReviews)
		} else if dbp.RequiresPullRequest() {
			appendPullRequestRule(&fieldChanges, dbp)
		}
		// On a protected branch, what the manifest leaves out keeps its
		// current value (apply builds the update from the current
		// protection), so only what it sets is compared.
		appendChildChanged(&fieldChanges, "enforce_admins", dbp.EnforceAdmins, cbp.EnforceAdmins)
		appendChildChanged(&fieldChanges, "restrict_pushes", dbp.RestrictPushes, cbp.RestrictPushes)
		appendChildChanged(&fieldChanges, "allow_force_pushes", dbp.AllowForcePushes, cbp.AllowForcePushes)
		appendChildChanged(&fieldChanges, "allow_deletions", dbp.AllowDeletions, cbp.AllowDeletions)

		if dbp.RequireStatusChecks != nil {
			if cbp.RequireStatusChecks == nil {
				fieldChanges = append(fieldChanges, Change{
					Type: ChangeCreate, Field: "require_status_checks.strict",
					NewValue: dbp.RequireStatusChecks.Strict,
				})
				if len(dbp.RequireStatusChecks.Contexts) > 0 {
					fieldChanges = append(fieldChanges, Change{
						Type: ChangeCreate, Field: "require_status_checks.contexts",
						NewValue: dbp.RequireStatusChecks.Contexts,
					})
				}
			} else {
				if dbp.RequireStatusChecks.Strict != cbp.RequireStatusChecks.Strict {
					fieldChanges = append(fieldChanges, Change{
						Type: ChangeUpdate, Field: "require_status_checks.strict",
						OldValue: cbp.RequireStatusChecks.Strict, NewValue: dbp.RequireStatusChecks.Strict,
					})
				}
				if dbp.RequireStatusChecks.Contexts != nil && !stringSliceEqual(dbp.RequireStatusChecks.Contexts, cbp.RequireStatusChecks.Contexts) {
					fieldChanges = append(fieldChanges, Change{
						Type: ChangeUpdate, Field: "require_status_checks.contexts",
						OldValue: cbp.RequireStatusChecks.Contexts, NewValue: dbp.RequireStatusChecks.Contexts,
					})
				}
			}
		}

		if len(fieldChanges) > 0 {
			changes = append(changes, Change{
				Type:     ChangeUpdate,
				Resource: resource,
				Name:     name,
				Field:    "branch_protection",
				NewValue: dbp.Pattern,
				Details:  fieldChanges,
			})
		}
	}

	if manifest.BranchProtectionReconcileMode(desired.Reconcile) == manifest.CollectionReconcileAuthoritative {
		for pattern, cbp := range current.BranchProtection {
			if _, ok := desiredPatterns[pattern]; ok {
				continue
			}
			changes = append(changes, Change{
				Type:     ChangeDelete,
				Resource: fmt.Sprintf("%s[%s]", manifest.ResourceBranchProtection, pattern),
				Name:     name,
				Field:    "branch_protection",
				OldValue: pattern,
				NewValue: "not declared; reconcile.branch_protection=authoritative",
				Details:  bpDeleteChildren(cbp),
			})
		}
	}

	return changes
}

// appendPullRequestRule appends the changes of a branch that does not require
// pull requests yet: that it will, when bp asks for it, since the branch then
// refuses direct pushes, which required_reviews: 0 alone would not say; then
// the fields bp sets.
func appendPullRequestRule(children *[]Change, bp manifest.BranchProtection) {
	if bp.RequiresPullRequest() {
		*children = append(*children, Change{Type: ChangeCreate, Field: "pull_request", NewValue: "enabled"})
	}
	appendIfSet(children, "required_reviews", bp.RequiredReviews)
	appendIfSet(children, "dismiss_stale_reviews", bp.DismissStaleReviews)
	appendIfSet(children, "require_code_owner_reviews", bp.RequireCodeOwnerReviews)
}

func diffRulesets(ctx context.Context, name string, desired *manifest.Repository, current *CurrentState, resolver *manifest.Resolver) []Change {
	if !desired.Spec.ManagesRulesets() {
		return nil
	}

	var changes []Change
	desiredNames := make(map[string]struct{}, len(desired.Spec.Rulesets))

	for _, drs := range desired.Spec.Rulesets {
		desiredNames[drs.Name] = struct{}{}
		crs, exists := current.Rulesets[drs.Name]
		resource := fmt.Sprintf("%s[%s]", manifest.ResourceRuleset, drs.Name)

		if !exists {
			children := []Change{
				{Type: ChangeCreate, Field: "name", NewValue: drs.Name},
			}
			appendIfSet(&children, "enforcement", drs.Enforcement)
			appendIfSet(&children, "target", drs.Target)
			appendIfSet(&children, "rules.non_fast_forward", drs.Rules.NonFastForward)
			appendIfSet(&children, "rules.update", drs.Rules.Update.IsEnabled())
			if drs.Rules.Update != nil {
				appendIfSet(&children, "rules.update.allows_fetch_and_merge", drs.Rules.Update.AllowsFetchAndMerge)
			}
			appendIfSet(&children, "rules.deletion", drs.Rules.Deletion)
			appendIfSet(&children, "rules.creation", drs.Rules.Creation)
			appendIfSet(&children, "rules.required_linear_history", drs.Rules.RequiredLinearHistory)
			appendIfSet(&children, "rules.required_signatures", drs.Rules.RequiredSignatures)
			if drs.Rules.PullRequestEnabled() {
				children = append(children, Change{
					Type: ChangeCreate, Field: "rules.pull_request", NewValue: "enabled",
				})
			}
			if drs.Rules.StatusChecksEnabled() {
				children = append(children, Change{
					Type: ChangeCreate, Field: "rules.required_status_checks", NewValue: "enabled",
				})
			}
			if len(drs.BypassActors) > 0 {
				children = append(children, Change{
					Type: ChangeCreate, Field: "bypass_actors", NewValue: fmt.Sprintf("%d actors", len(drs.BypassActors)),
				})
			}
			if drs.Conditions != nil && drs.Conditions.RefName != nil {
				children = append(children, Change{
					Type: ChangeCreate, Field: "conditions", NewValue: formatConditions(drs.Conditions.RefName.Include, drs.Conditions.RefName.Exclude),
				})
			}
			changes = append(changes, Change{
				Type:     ChangeCreate,
				Resource: resource,
				Name:     name,
				Field:    "ruleset",
				NewValue: drs.Name,
				Details:  children,
			})
			continue
		}

		var fieldChanges []Change

		appendChildChanged(&fieldChanges, "enforcement", drs.Enforcement, crs.Enforcement)
		appendChildChanged(&fieldChanges, "target", drs.Target, crs.Target)

		// On an existing ruleset, what the manifest leaves out keeps its
		// current value (apply builds the update from the current ruleset),
		// so only what it sets is compared.

		// bypass_actors
		if drs.HasBypassActors() && !rulesetBypassActorsEqual(ctx, drs.BypassActors, crs.BypassActors, resolver) {
			fieldChanges = append(fieldChanges, Change{
				Type: ChangeUpdate, Field: "bypass_actors",
				OldValue: fmt.Sprintf("%d actors", len(crs.BypassActors)),
				NewValue: fmt.Sprintf("%d actors", len(drs.BypassActors)),
			})
		}

		// conditions
		if drs.Conditions != nil && drs.Conditions.RefName != nil && !rulesetConditionsEqual(drs.Conditions, crs.Conditions) {
			oldCond := "(none)"
			if crs.Conditions != nil && crs.Conditions.RefName != nil {
				oldCond = formatConditions(crs.Conditions.RefName.Include, crs.Conditions.RefName.Exclude)
			}
			fieldChanges = append(fieldChanges, Change{
				Type: ChangeUpdate, Field: "conditions",
				OldValue: oldCond, NewValue: formatConditions(drs.Conditions.RefName.Include, drs.Conditions.RefName.Exclude),
			})
		}

		// toggle rules
		appendChildChanged(&fieldChanges, "rules.non_fast_forward", drs.Rules.NonFastForward, crs.Rules.NonFastForward)
		appendChildChanged(&fieldChanges, "rules.update", drs.Rules.Update.IsEnabled(), crs.Rules.Update != nil)
		// GitHub does not always return update_allows_fetch_and_merge (e.g. for
		// user-owned, non-fork repos it is accepted but omitted from responses).
		// Only compare when the current value is known; otherwise setting it
		// would show a diff on every plan that apply can never resolve.
		if drs.Rules.Update != nil && crs.Rules.Update != nil && crs.Rules.Update.AllowsFetchAndMerge != nil {
			appendChildChanged(
				&fieldChanges,
				"rules.update.allows_fetch_and_merge",
				drs.Rules.Update.AllowsFetchAndMerge,
				*crs.Rules.Update.AllowsFetchAndMerge,
			)
		}
		appendChildChanged(&fieldChanges, "rules.deletion", drs.Rules.Deletion, crs.Rules.Deletion)
		appendChildChanged(&fieldChanges, "rules.creation", drs.Rules.Creation, crs.Rules.Creation)
		appendChildChanged(&fieldChanges, "rules.required_linear_history", drs.Rules.RequiredLinearHistory, crs.Rules.RequiredLinearHistory)
		appendChildChanged(&fieldChanges, "rules.required_signatures", drs.Rules.RequiredSignatures, crs.Rules.RequiredSignatures)

		// pull_request rule
		switch {
		case drs.Rules.PullRequestDisabled():
			if crs.Rules.PullRequest != nil {
				fieldChanges = append(fieldChanges, Change{
					Type: ChangeDelete, Field: "rules.pull_request", OldValue: "enabled",
				})
			}
		case drs.Rules.PullRequestEnabled():
			if crs.Rules.PullRequest == nil {
				fieldChanges = append(fieldChanges, Change{
					Type: ChangeCreate, Field: "rules.pull_request", NewValue: "enabled",
				})
			} else {
				// Unset parameters keep their current values on update.
				pr := drs.Rules.PullRequest
				cpr := crs.Rules.PullRequest
				appendChildChanged(&fieldChanges, "rules.pull_request.required_approving_review_count", pr.RequiredApprovingReviewCount, cpr.RequiredApprovingReviewCount)
				appendChildChanged(&fieldChanges, "rules.pull_request.dismiss_stale_reviews_on_push", pr.DismissStaleReviewsOnPush, cpr.DismissStaleReviewsOnPush)
				appendChildChanged(&fieldChanges, "rules.pull_request.require_code_owner_review", pr.RequireCodeOwnerReview, cpr.RequireCodeOwnerReview)
				appendChildChanged(&fieldChanges, "rules.pull_request.require_last_push_approval", pr.RequireLastPushApproval, cpr.RequireLastPushApproval)
				appendChildChanged(&fieldChanges, "rules.pull_request.required_review_thread_resolution", pr.RequiredReviewThreadResolution, cpr.RequiredReviewThreadResolution)
				// A set of methods: the order does not matter.
				if pr.AllowedMergeMethods != nil && !stringSliceEqual(pr.AllowedMergeMethods, cpr.AllowedMergeMethods) {
					fieldChanges = append(fieldChanges, Change{
						Type:     ChangeUpdate,
						Field:    "rules.pull_request.allowed_merge_methods",
						OldValue: cpr.AllowedMergeMethods,
						NewValue: pr.AllowedMergeMethods,
					})
				}
			}
		}

		// required_status_checks rule
		switch {
		case drs.Rules.StatusChecksDisabled():
			if crs.Rules.RequiredStatusChecks != nil {
				fieldChanges = append(fieldChanges, Change{
					Type: ChangeDelete, Field: "rules.required_status_checks", OldValue: "enabled",
				})
			}
		case drs.Rules.StatusChecksEnabled():
			if crs.Rules.RequiredStatusChecks == nil {
				fieldChanges = append(fieldChanges, Change{
					Type: ChangeCreate, Field: "rules.required_status_checks", NewValue: "enabled",
				})
			} else {
				sc := drs.Rules.RequiredStatusChecks
				csc := crs.Rules.RequiredStatusChecks
				if sc.StrictRequiredStatusChecksPolicy != nil && *sc.StrictRequiredStatusChecksPolicy != csc.StrictRequiredStatusChecksPolicy {
					fieldChanges = append(fieldChanges, Change{
						Type: ChangeUpdate, Field: "rules.required_status_checks.strict",
						OldValue: csc.StrictRequiredStatusChecksPolicy, NewValue: *sc.StrictRequiredStatusChecksPolicy,
					})
				}
				if sc.DoNotEnforceOnCreate != nil && *sc.DoNotEnforceOnCreate != csc.DoNotEnforceOnCreate {
					fieldChanges = append(fieldChanges, Change{
						Type: ChangeUpdate, Field: "rules.required_status_checks.do_not_enforce_on_create",
						OldValue: csc.DoNotEnforceOnCreate, NewValue: *sc.DoNotEnforceOnCreate,
					})
				}
				if sc.Contexts != nil && !rulesetStatusChecksEqual(ctx, sc.Contexts, csc.Contexts, resolver) {
					fieldChanges = append(fieldChanges, Change{
						Type: ChangeUpdate, Field: "rules.required_status_checks.contexts",
						OldValue: currentStatusChecks(ctx, csc.Contexts, sc.Contexts, resolver), NewValue: desiredStatusChecks(sc.Contexts),
					})
				}
			}
		}

		if len(fieldChanges) > 0 {
			changes = append(changes, Change{
				Type:     ChangeUpdate,
				Resource: resource,
				Name:     name,
				Field:    "ruleset",
				NewValue: drs.Name,
				ObjectID: crs.ID,
				Details:  fieldChanges,
			})
		}
	}

	if manifest.RulesetsReconcileMode(desired.Reconcile) == manifest.CollectionReconcileAuthoritative {
		for rulesetName, crs := range current.Rulesets {
			if _, ok := desiredNames[rulesetName]; ok {
				continue
			}
			changes = append(changes, Change{
				Type:     ChangeDelete,
				Resource: fmt.Sprintf("%s[%s]", manifest.ResourceRuleset, rulesetName),
				Name:     name,
				Field:    "ruleset",
				OldValue: crs.ID,
				NewValue: "not declared; reconcile.rulesets=authoritative",
				Details:  rsDeleteChildren(crs),
			})
		}
	}

	return changes
}

func rulesetBypassActorsEqual(ctx context.Context, desired []manifest.RulesetBypassActor, current []CurrentRulesetBypassActor, resolver *manifest.Resolver) bool {
	if len(desired) != len(current) {
		return false
	}
	dm := make(map[string]bool)
	if resolver != nil {
		resolved, err := resolver.ResolveBypassActors(ctx, desired)
		if err != nil {
			return false
		}
		for _, a := range resolved {
			dm[fmt.Sprintf("%d:%s:%s", a.ActorID, a.ActorType, a.BypassMode)] = true
		}
	}
	for _, a := range current {
		if a.ActorType == "OrganizationAdmin" {
			if !dm[fmt.Sprintf("%d:%s:%s", 1, a.ActorType, a.BypassMode)] {
				found := false
				for k := range dm {
					if strings.Contains(k, ":OrganizationAdmin:"+a.BypassMode) {
						found = true
						break
					}
				}
				if !found {
					return false
				}
			}
		} else if !dm[fmt.Sprintf("%d:%s:%s", a.ActorID, a.ActorType, a.BypassMode)] {
			return false
		}
	}
	return true
}

func rulesetConditionsEqual(desired *manifest.RulesetConditions, current *CurrentRulesetConditions) bool {
	if desired == nil && current == nil {
		return true
	}
	if desired == nil || current == nil {
		return false
	}
	if desired.RefName == nil && current.RefName == nil {
		return true
	}
	if desired.RefName == nil || current.RefName == nil {
		return false
	}
	return stringSliceEqual(desired.RefName.Include, current.RefName.Include) &&
		stringSliceEqual(desired.RefName.Exclude, current.RefName.Exclude)
}

func formatConditions(include, exclude []string) string {
	return fmt.Sprintf("include:%v exclude:%v", include, exclude)
}

func rulesetStatusChecksEqual(ctx context.Context, desired []manifest.RulesetStatusCheck, current []CurrentRulesetStatusCheck, resolver *manifest.Resolver) bool {
	if len(desired) != len(current) {
		return false
	}
	dm := make(map[string]bool)
	if resolver != nil {
		resolved, err := resolver.ResolveStatusChecks(ctx, desired)
		if err != nil {
			return false
		}
		for _, c := range resolved {
			dm[fmt.Sprintf("%s:%d", c.Context, c.IntegrationID)] = true
		}
	}
	for _, c := range current {
		if !dm[fmt.Sprintf("%s:%d", c.Context, c.IntegrationID)] {
			return false
		}
	}
	return true
}

// bpDeleteChildren builds display-only children showing the current values of
// a branch protection rule that is about to be deleted. applyChange must not
// expand these children into separate API calls.
func bpDeleteChildren(cbp *CurrentBranchProtection) []Change {
	return deleteChildrenFromFields(cbp, branchProtectionDeleteFields)
}

// rsDeleteChildren builds display-only children showing the current values of
// a ruleset that is about to be deleted. applyChange must not expand these
// children into separate API calls.
func rsDeleteChildren(rs *CurrentRuleset) []Change {
	return deleteChildrenFromFields(rs, rulesetDeleteFields)
}

// pullRequestDeleteField shows a field of the pull request rule, and nothing
// when the branch does not require pull requests.
func pullRequestDeleteField(field string, value func(*CurrentPullRequestRule) any) deleteField[*CurrentBranchProtection] {
	return deleteField[*CurrentBranchProtection]{Field: field, Value: func(bp *CurrentBranchProtection) (any, bool) {
		if bp.PullRequest == nil {
			return nil, false
		}
		return value(bp.PullRequest), true
	}}
}

var branchProtectionDeleteFields = []deleteField[*CurrentBranchProtection]{
	pullRequestDeleteField("required_reviews", func(pr *CurrentPullRequestRule) any { return pr.RequiredReviews }),
	pullRequestDeleteField("dismiss_stale_reviews", func(pr *CurrentPullRequestRule) any { return pr.DismissStaleReviews }),
	pullRequestDeleteField("require_code_owner_reviews", func(pr *CurrentPullRequestRule) any { return pr.RequireCodeOwnerReviews }),
	{Field: "enforce_admins", Value: func(bp *CurrentBranchProtection) (any, bool) { return bp.EnforceAdmins, true }},
	{Field: "allow_force_pushes", Value: func(bp *CurrentBranchProtection) (any, bool) { return bp.AllowForcePushes, true }},
	{Field: "allow_deletions", Value: func(bp *CurrentBranchProtection) (any, bool) { return bp.AllowDeletions, true }},
	{
		Field: "require_status_checks.strict",
		Value: func(bp *CurrentBranchProtection) (any, bool) {
			if bp.RequireStatusChecks == nil {
				return nil, false
			}
			return bp.RequireStatusChecks.Strict, true
		},
	},
	{
		Field: "require_status_checks.contexts",
		Value: func(bp *CurrentBranchProtection) (any, bool) {
			if bp.RequireStatusChecks == nil || len(bp.RequireStatusChecks.Contexts) == 0 {
				return nil, false
			}
			return bp.RequireStatusChecks.Contexts, true
		},
	},
}

var rulesetDeleteFields = []deleteField[*CurrentRuleset]{
	{Field: "target", Value: func(rs *CurrentRuleset) (any, bool) { return rs.Target, true }},
	{Field: "enforcement", Value: func(rs *CurrentRuleset) (any, bool) { return rs.Enforcement, true }},
	{
		Field: "bypass_actors",
		Value: func(rs *CurrentRuleset) (any, bool) {
			if len(rs.BypassActors) == 0 {
				return nil, false
			}
			return fmt.Sprintf("%d actors", len(rs.BypassActors)), true
		},
	},
	{
		Field: "conditions",
		Value: func(rs *CurrentRuleset) (any, bool) {
			if rs.Conditions == nil || rs.Conditions.RefName == nil {
				return nil, false
			}
			return formatConditions(rs.Conditions.RefName.Include, rs.Conditions.RefName.Exclude), true
		},
	},
	{
		Field: "rules.non_fast_forward",
		Value: func(rs *CurrentRuleset) (any, bool) { return true, rs.Rules.NonFastForward },
	},
	{
		Field: "rules.update",
		Value: func(rs *CurrentRuleset) (any, bool) { return true, rs.Rules.Update != nil },
	},
	{
		Field: "rules.deletion",
		Value: func(rs *CurrentRuleset) (any, bool) { return true, rs.Rules.Deletion },
	},
	{
		Field: "rules.creation",
		Value: func(rs *CurrentRuleset) (any, bool) { return true, rs.Rules.Creation },
	},
	{
		Field: "rules.required_linear_history",
		Value: func(rs *CurrentRuleset) (any, bool) { return true, rs.Rules.RequiredLinearHistory },
	},
	{
		Field: "rules.required_signatures",
		Value: func(rs *CurrentRuleset) (any, bool) { return true, rs.Rules.RequiredSignatures },
	},
	{
		Field: "rules.pull_request",
		Value: func(rs *CurrentRuleset) (any, bool) {
			return "enabled", rs.Rules.PullRequest != nil
		},
	},
	{
		Field: "rules.required_status_checks",
		Value: func(rs *CurrentRuleset) (any, bool) {
			return "enabled", rs.Rules.RequiredStatusChecks != nil
		},
	},
}

func diffSecrets(name string, desired *manifest.Repository, current *CurrentState, forceSecrets bool) []Change {
	var changes []Change

	currentSet := make(map[string]bool)
	for _, s := range current.Secrets {
		currentSet[s] = true
	}

	for _, ds := range desired.Spec.Secrets {
		if !currentSet[ds.Name] {
			changes = append(changes, Change{
				Type:     ChangeCreate,
				Resource: manifest.ResourceSecret,
				Name:     name,
				Field:    ds.Name,
				NewValue: "(new)",
			})
		}
		if forceSecrets {
			changes = append(changes, Change{
				Type:     ChangeUpdate,
				Resource: manifest.ResourceSecret,
				Name:     name,
				Field:    ds.Name,
				OldValue: "(exists)",
				NewValue: "(force update)",
			})
		}
	}

	return changes
}

func diffVariables(name string, desired *manifest.Repository, current *CurrentState) []Change {
	var changes []Change

	for _, dv := range desired.Spec.Variables {
		cv, exists := current.Variables[dv.Name]
		if !exists {
			changes = append(changes, Change{
				Type:     ChangeCreate,
				Resource: manifest.ResourceVariable,
				Name:     name,
				Field:    dv.Name,
				NewValue: dv.Value,
			})
		} else if cv != dv.Value {
			changes = append(changes, Change{
				Type:     ChangeUpdate,
				Resource: manifest.ResourceVariable,
				Name:     name,
				Field:    dv.Name,
				OldValue: cv,
				NewValue: dv.Value,
			})
		}
	}

	return changes
}

func diffLabels(name string, desired *manifest.Repository, current *CurrentState, reconcileMode string) []Change {
	if !desired.Spec.ManagesLabels() {
		return nil
	}

	var changes []Change

	// GitHub label names are unique case-insensitively, so match by
	// lowercase name; a difference only in case renames the label.
	currentByKey := make(map[string]*CurrentLabel, len(current.Labels))
	for labelName, cl := range current.Labels {
		currentByKey[strings.ToLower(labelName)] = cl
	}

	desiredSet := make(map[string]bool)
	for _, dl := range desired.Spec.Labels {
		desiredSet[strings.ToLower(dl.Name)] = true
		cl, exists := currentByKey[strings.ToLower(dl.Name)]
		if !exists {
			changes = append(changes, Change{
				Type:     ChangeCreate,
				Resource: manifest.ResourceLabel,
				Name:     name,
				Field:    dl.Name,
				NewValue: labelSummary(dl.Color, derefStr(dl.Description)),
			})
			continue
		}

		var children []Change
		if dl.Name != cl.Name {
			children = append(children, Change{
				Type:     ChangeUpdate,
				Field:    "name",
				OldValue: cl.Name,
				NewValue: dl.Name,
			})
		}
		if dl.Color != cl.Color {
			children = append(children, Change{
				Type:     ChangeUpdate,
				Field:    "color",
				OldValue: cl.Color,
				NewValue: dl.Color,
			})
		}
		// An omitted description is left as it is; "" clears it.
		appendChildChanged(&children, "description", dl.Description, cl.Description)
		if len(children) > 0 {
			changes = append(changes, Change{
				Type:     ChangeUpdate,
				Resource: manifest.ResourceLabel,
				Name:     name,
				Field:    dl.Name,
				Details:  children,
			})
		}
	}

	// Authoritative mode: delete labels not in the manifest
	if reconcileMode == manifest.CollectionReconcileAuthoritative {
		for labelName, cl := range current.Labels {
			if !desiredSet[strings.ToLower(labelName)] {
				changes = append(changes, Change{
					Type:     ChangeDelete,
					Resource: manifest.ResourceLabel,
					Name:     name,
					Field:    labelName,
					OldValue: labelSummary(cl.Color, cl.Description),
				})
			}
		}
	}

	return changes
}

func labelSummary(color, description string) string {
	if description != "" {
		return fmt.Sprintf("#%s %q", color, description)
	}
	return "#" + color
}

func diffMilestones(name string, desired *manifest.Repository, current *CurrentState) []Change {
	var changes []Change

	for _, dm := range desired.Spec.Milestones {
		cm, exists := current.Milestones[dm.Title]
		if !exists {
			changes = append(changes, Change{
				Type:     ChangeCreate,
				Resource: manifest.ResourceMilestone,
				Name:     name,
				Field:    dm.Title,
				NewValue: milestoneSummary(manifest.MilestoneState(dm.State), derefStr(dm.DueOn), derefStr(dm.Description)),
			})
			continue
		}

		// On an existing milestone, what the manifest leaves out keeps its
		// value (apply sends a partial update), so only what it sets is
		// compared. due_on: "" and description: "" clear.
		var children []Change
		appendChildChanged(&children, "state", dm.State, cm.State)
		appendChildChanged(&children, "description", dm.Description, cm.Description)
		appendChildChanged(&children, "due_on", dm.DueOn, cm.DueOn)
		if len(children) > 0 {
			changes = append(changes, Change{
				Type:     ChangeUpdate,
				Resource: manifest.ResourceMilestone,
				Name:     name,
				Field:    dm.Title,
				ObjectID: cm.Number,
				Details:  children,
			})
		}
	}

	return changes
}

func milestoneSummary(state, dueOn, description string) string {
	s := state
	if dueOn != "" {
		s += " due:" + dueOn
	}
	if description != "" {
		s += fmt.Sprintf(" %q", description)
	}
	return s
}

func diffActions(name string, desired *manifest.Repository, current *CurrentState) []Change {
	if !desired.Spec.ManagesActions() {
		return nil
	}
	dc := diffContext{resource: manifest.ResourceActions, name: name}
	a := desired.Spec.Actions
	return dc.group("actions", func(cc *[]Change) {
		appendChildChanged(cc, "enabled", a.Enabled, current.Actions.Enabled)
		// While Actions is disabled GitHub omits allowed_actions and rejects it,
		// and sha_pinning_required has no effect, so comparing them would only
		// report drift apply can't fix.
		if !a.Disabled() {
			appendChildChanged(cc, "allowed_actions", a.AllowedActions, current.Actions.AllowedActions)
			appendChildChanged(cc, "sha_pinning_required", a.SHAPinningRequired, current.Actions.SHAPinningRequired)
		}
		appendChildChanged(cc, "workflow_permissions", a.WorkflowPermissions, current.Actions.WorkflowPermissions)
		appendChildChanged(cc, "can_approve_pull_requests", a.CanApprovePullRequests, current.Actions.CanApprovePullRequests)

		// Skipped while disabled too: the selected-actions endpoints require
		// allowed_actions to be "selected".
		if a.SelectedActions != nil && !a.Disabled() && current.Actions.SelectedActions == nil {
			// GitHub reports the selected actions only while allowed_actions
			// is "selected", so when it is not yet, what GitHub has is
			// unknown: plan everything the manifest sets.
			sa := a.SelectedActions
			appendIfSet(cc, "selected_actions.github_owned_allowed", sa.GithubOwnedAllowed)
			appendIfSet(cc, "selected_actions.verified_allowed", sa.VerifiedAllowed)
			if sa.PatternsAllowed != nil {
				*cc = append(*cc, Change{Type: ChangeCreate, Field: "selected_actions.patterns_allowed", NewValue: sa.PatternsAllowed})
			}
		} else if a.SelectedActions != nil && !a.Disabled() {
			sa := a.SelectedActions
			currentSA := *current.Actions.SelectedActions
			appendChildChanged(cc, "selected_actions.github_owned_allowed", sa.GithubOwnedAllowed, currentSA.GithubOwnedAllowed)
			appendChildChanged(cc, "selected_actions.verified_allowed", sa.VerifiedAllowed, currentSA.VerifiedAllowed)
			// patterns_allowed left out keeps the current patterns; [] clears.
			if sa.PatternsAllowed != nil && !stringSliceEqual(sa.PatternsAllowed, currentSA.PatternsAllowed) {
				*cc = append(*cc, Change{
					Type:     ChangeUpdate,
					Field:    "selected_actions.patterns_allowed",
					OldValue: currentSA.PatternsAllowed,
					NewValue: sa.PatternsAllowed,
				})
			}
		}

		appendChildChanged(cc, "fork_pr_approval", a.ForkPRApproval, current.Actions.ForkPRApproval)

		if f := a.ForkPRWorkflows; f != nil {
			fields := []struct {
				field string
				want  *bool
				have  func(CurrentForkPRWorkflows) bool
			}{
				{"fork_pr_workflows.run_workflows_from_fork_pull_requests", f.RunWorkflowsFromForkPullRequests, func(c CurrentForkPRWorkflows) bool { return c.RunWorkflowsFromForkPullRequests }},
				{"fork_pr_workflows.send_write_tokens_to_workflows", f.SendWriteTokensToWorkflows, func(c CurrentForkPRWorkflows) bool { return c.SendWriteTokensToWorkflows }},
				{"fork_pr_workflows.send_secrets_and_variables", f.SendSecretsAndVariables, func(c CurrentForkPRWorkflows) bool { return c.SendSecretsAndVariables }},
				{"fork_pr_workflows.require_approval_for_fork_pr_workflows", f.RequireApprovalForForkPRWorkflows, func(c CurrentForkPRWorkflows) bool { return c.RequireApprovalForForkPRWorkflows }},
			}
			cur := current.Actions.ForkPRWorkflows
			for _, fl := range fields {
				// GitHub has none while the repository is public, and the
				// plan makes it private or internal: plan what is set.
				if cur == nil {
					appendIfSet(cc, fl.field, fl.want)
					continue
				}
				appendChildChanged(cc, fl.field, fl.want, fl.have(*cur))
			}
		}
	})
}

func stringSliceEqual(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	if len(a) != len(b) {
		return false
	}
	sa := make([]string, len(a))
	sb := make([]string, len(b))
	copy(sa, a)
	copy(sb, b)
	sort.Strings(sa)
	sort.Strings(sb)
	for i := range sa {
		if sa[i] != sb[i] {
			return false
		}
	}
	return true
}
