package manifest

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Validate checks that the Repository has valid field values.
func (r *Repository) Validate() error {
	// Recursive tag-based validation for metadata, spec, nested structs,
	// and slice-level checks (unique, etc.)
	if err := ValidateStruct("", r); err != nil {
		return err
	}
	name := r.Metadata.Name
	if err := validateSpecValues(name+": spec", &r.Spec); err != nil {
		return err
	}
	if r.Reconcile != nil {
		if r.Reconcile.Labels != nil {
			if r.Spec.LabelSync != nil {
				return fmt.Errorf("%s: cannot specify both reconcile.labels and spec.label_sync (use reconcile.labels)", name)
			}
		}
	}
	if err := checkVariableValues(name+": spec", &r.Spec); err != nil {
		return err
	}
	if err := checkEnvironmentReviewers(name, r.Spec.Environments); err != nil {
		return err
	}
	// Actions: cross-field checks
	if a := r.Spec.Actions; a != nil {
		if a.ForkPRApproval != nil && r.Spec.Visibility != nil && *r.Spec.Visibility == VisibilityPrivate {
			return fmt.Errorf("%s: actions.fork_pr_approval is not supported for private repositories (remove actions.fork_pr_approval or set visibility to public/internal)", name)
		}
		if a.ForkPRWorkflows != nil && r.Spec.Visibility != nil && *r.Spec.Visibility == VisibilityPublic {
			return fmt.Errorf("%s: actions.fork_pr_workflows is not supported for public repositories (remove actions.fork_pr_workflows, use actions.fork_pr_approval, or set visibility to private/internal)", name)
		}
		// GitHub saves the other three as false while the first is false.
		if f := a.ForkPRWorkflows; f != nil && f.RunWorkflowsFromForkPullRequests != nil && !*f.RunWorkflowsFromForkPullRequests &&
			((f.SendWriteTokensToWorkflows != nil && *f.SendWriteTokensToWorkflows) ||
				(f.SendSecretsAndVariables != nil && *f.SendSecretsAndVariables) ||
				(f.RequireApprovalForForkPRWorkflows != nil && *f.RequireApprovalForForkPRWorkflows)) {
			return fmt.Errorf("%s: actions.fork_pr_workflows: send_write_tokens_to_workflows, send_secrets_and_variables and require_approval_for_fork_pr_workflows cannot be true while run_workflows_from_fork_pull_requests is false (GitHub saves them as false)", name)
		}
		// GitHub API requires "enabled" in every PUT to /actions/permissions.
		// To avoid silently changing the enabled state, require it whenever
		// any other actions field is specified.
		if a.Enabled == nil {
			hasOtherField := a.AllowedActions != nil || a.SHAPinningRequired != nil || a.WorkflowPermissions != nil ||
				a.CanApprovePullRequests != nil || a.SelectedActions != nil || a.ForkPRApproval != nil || a.ForkPRWorkflows != nil
			if hasOtherField {
				return fmt.Errorf("%s: actions.enabled is required when other actions fields are specified (add \"enabled: true\" or \"enabled: false\")", name)
			}
		}
		if a.SelectedActions != nil {
			if a.AllowedActions == nil || *a.AllowedActions != "selected" {
				return fmt.Errorf("%s: actions.selected_actions can only be used when allowed_actions is \"selected\" (add \"allowed_actions: selected\")", name)
			}
		}
	}
	// Security: repository push protection requires secret scanning.
	if s := r.Spec.Security; s != nil && s.SecretScanningPushProtection != nil && *s.SecretScanningPushProtection &&
		s.SecretScanning != nil && !*s.SecretScanning {
		return fmt.Errorf("%s: security.secret_scanning_push_protection requires security.secret_scanning to be enabled", name)
	}
	// CodeQL default setup runs on GitHub Actions.
	if s, a := r.Spec.Security, r.Spec.Actions; s != nil && s.CodeScanningDefaultSetup != nil && *s.CodeScanningDefaultSetup &&
		a != nil && a.Enabled != nil && !*a.Enabled {
		return fmt.Errorf("%s: security.code_scanning_default_setup requires actions.enabled to be true", name)
	}
	// GitHub requires one merge method to stay on. A method the manifest
	// leaves out keeps its current value, which plan checks.
	if ms := r.Spec.MergeStrategy; ms != nil && isFalse(ms.AllowMergeCommit) && isFalse(ms.AllowSquashMerge) && isFalse(ms.AllowRebaseMerge) {
		return fmt.Errorf("%s: %w", name, ErrNoMergeMethod)
	}
	if err := validatePages(name, r.Spec.Pages); err != nil {
		return err
	}
	return nil
}

// Validate checks the defaults of a RepositorySet on their own, with the
// checks that do not depend on the merge into an entry, so that a value no
// entry uses (every entry overrides it, or there are no entries) is checked
// too. Messages name the field as defaults.spec....
//
// Checks between fields are left to Repository.Validate on each merged
// entry, since an entry may supply what the defaults lack: actions.enabled
// for the other actions fields, allowed_actions for selected_actions,
// visibility for fork_pr_approval and fork_pr_workflows, the fork_pr_workflows
// fields among themselves, the merge methods among themselves (one has to
// stay on), secret_scanning for push protection,
// pages.build_type for pages.source, reviewers of an environment for
// prevent_self_review. So are empty values of variables, which an entry may
// fill in. reconcile.labels with label_sync is left there too.
func (d *RepositorySetDefaults) Validate() error {
	if err := validateStructRecursive("", "defaults", d); err != nil {
		return err
	}
	return validateSpecValues("defaults.spec", &d.Spec)
}

// Validate checks an entry of a RepositorySet before it is merged with the
// defaults, with the same checks as the defaults get: the merge keys each
// collection, so it would fold two items of the entry with the same key into
// one (or combine them, for collections merged by field), and the merged
// repository would show no duplicate. Checks between fields wait for the
// merge, as for the defaults.
func (e *RepositorySetEntry) Validate() error {
	if err := validateStructRecursive(e.Name, "spec", &e.Spec); err != nil {
		return err
	}
	return validateSpecValues(e.Name+": spec", &e.Spec)
}

// validateSpecValues checks the values of a spec that do not depend on other
// fields of it: the elements of each collection (which a set's merge passes
// on or replaces whole, except branch protection and environments, merged by
// field but with no check between their fields here) and single values.
// spec is how messages name the spec: "<name>: spec" or "defaults.spec".
// The spec's own tags are checked by the caller.
func validateSpecValues(spec string, s *RepositorySpec) error {
	if err := checkTopics(spec+".topics", s.Topics); err != nil {
		return err
	}
	if err := checkLabelNames(spec+".labels", s.Labels); err != nil {
		return err
	}
	if err := checkAutolinks(spec+".autolinks", s.Autolinks); err != nil {
		return err
	}
	for i, l := range s.Labels {
		if err := ValidateStruct(fmt.Sprintf("%s.labels[%d]", spec, i), &l); err != nil {
			return err
		}
		if !labelColor.MatchString(l.Color) {
			return fmt.Errorf("%s.labels[%d].color %q must be 6 hexadecimal digits (e.g. d73a4a)", spec, i, l.Color)
		}
	}
	for i, bp := range s.BranchProtection {
		if err := ValidateStruct(fmt.Sprintf("%s.branch_protection[%d]", spec, i), &bp); err != nil {
			return err
		}
		if n := bp.RequiredReviews; n != nil && (*n < 0 || *n > requiredReviewsMax) {
			return fmt.Errorf("%s.branch_protection[%d].required_reviews must be between 0 and %d", spec, i, requiredReviewsMax)
		}
	}
	for i, rs := range s.Rulesets {
		if err := validateRuleset(fmt.Sprintf("%s.rulesets[%d]", spec, i), fmt.Sprintf("%s.rulesets[%s]", spec, rs.Name), rs); err != nil {
			return err
		}
	}
	for i, p := range s.ActionsPolicies {
		if err := validateActionsPolicy(fmt.Sprintf("%s.actions_policies[%d]", spec, i), p); err != nil {
			return err
		}
	}
	if err := checkSecretsAndVariables(spec, s.Secrets, s.Variables); err != nil {
		return err
	}
	if err := validateEnvironments(spec, s.Environments); err != nil {
		return err
	}
	for i, ms := range s.Milestones {
		if err := ValidateStruct(fmt.Sprintf("%s.milestones[%d]", spec, i), &ms); err != nil {
			return err
		}
		if err := checkDueOn(fmt.Sprintf("%s.milestones[%d].due_on", spec, i), ms.DueOn); err != nil {
			return err
		}
	}
	// GitHub may store a domain in another form than it was sent in; accept
	// only the form it reports, so a plan after apply shows no change.
	if p := s.Pages; p != nil && p.CNAME != nil && *p.CNAME != "" && !validPagesDomain(*p.CNAME) {
		return fmt.Errorf("%s.pages.cname %q must be a lowercase domain name without a scheme, path or trailing dot (e.g. docs.example.com)", spec, *p.CNAME)
	}
	return nil
}

// validateRuleset checks one ruleset. at names it by index and by name.
func validateRuleset(at, named string, rs Ruleset) error {
	if rs.Conditions != nil && rs.Conditions.RefName == nil {
		return fmt.Errorf("%s.conditions has no ref_name; list the refs in conditions.ref_name.include, or leave conditions out", named)
	}
	if err := ValidateStruct(at, &rs); err != nil {
		return err
	}
	for j, ba := range rs.BypassActors {
		// Exactly one actor type must be specified
		count := 0
		if ba.Role != "" {
			count++
		}
		if ba.Team != "" {
			count++
		}
		if ba.App != "" {
			count++
		}
		if ba.OrgAdmin != nil {
			count++
		}
		if ba.CustomRole != "" {
			count++
		}
		if count == 0 {
			return fmt.Errorf("%s.bypass_actors[%d] must specify one of: role, team, app, org-admin, or custom-role", named, j)
		}
		if count > 1 {
			return fmt.Errorf("%s.bypass_actors[%d] must specify exactly one of: role, team, app, org-admin, or custom-role", named, j)
		}
		if ba.OrgAdmin != nil && !*ba.OrgAdmin {
			return fmt.Errorf("%s.bypass_actors[%d].org-admin must be true; to not let organization admins bypass, remove the entry", named, j)
		}
		if err := ValidateStruct(fmt.Sprintf("%s.bypass_actors[%d]", at, j), &ba); err != nil {
			return err
		}
	}
	if rs.Conditions != nil && rs.Conditions.RefName != nil {
		if len(rs.Conditions.RefName.Include) == 0 {
			return fmt.Errorf("%s.conditions.ref_name.include must not be empty", named)
		}
	}
	if rs.Rules.PullRequestEnabled() {
		if n := rs.Rules.PullRequest.RequiredApprovingReviewCount; n != nil && (*n < 0 || *n > rulesetReviewsMax) {
			return fmt.Errorf("%s.rules.pull_request.required_approving_review_count must be between 0 and %d", named, rulesetReviewsMax)
		}
		if err := validateAllowedMergeMethods(rs.Rules.PullRequest.AllowedMergeMethods); err != nil {
			return fmt.Errorf("%s.rules.pull_request.allowed_merge_methods %w", named, err)
		}
	}
	if update := rs.Rules.Update; update != nil && update.AllowsFetchAndMerge != nil {
		if update.Enabled != nil && !*update.Enabled {
			return fmt.Errorf("%s.rules.update.allows_fetch_and_merge requires update to be enabled", named)
		}
		if rs.Target != nil && *rs.Target == RulesetTargetTag {
			return fmt.Errorf("%s.rules.update.allows_fetch_and_merge is only supported for branch rulesets", named)
		}
	}
	// Left out, the target is known only to plan (it keeps the current one),
	// which checks the ruleset against it.
	var target string
	if rs.Target != nil {
		target = *rs.Target
	}
	if err := rs.CheckTarget(target); err != nil {
		return fmt.Errorf("%s.%w", named, err)
	}
	return nil
}

// validatePages checks how the Pages site is built, as far as that needs no
// current state. The domain is checked by validateSpecValues.
func validatePages(name string, p *Pages) error {
	if p == nil {
		return nil
	}
	// GitHub ignores the source of a workflow site but keeps reporting the
	// last one, so a source is only meaningful, and required, with legacy.
	if p.Legacy() && p.Source == nil {
		return fmt.Errorf("%s: pages.source is required when pages.build_type is legacy", name)
	}
	if p.Source != nil && !p.Legacy() {
		return fmt.Errorf("%s: pages.source can only be used with \"build_type: legacy\"", name)
	}
	return nil
}

func validPagesDomain(d string) bool {
	if len(d) > 253 || !strings.Contains(d, ".") {
		return false
	}
	for label := range strings.SplitSeq(d, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

// validateEnvironments checks the environments the manifest declares, as far
// as that needs no current state and no other environment fields than the
// one checked: a set merges environments by field. spec is how messages name
// the spec.
func validateEnvironments(spec string, envs []Environment) error {
	seen := make(map[string]string, len(envs))
	for i, env := range envs {
		path := fmt.Sprintf("%s.environments[%d]", spec, i)
		if err := ValidateStruct(path, &env); err != nil {
			return err
		}
		// GitHub matches environment names case-insensitively.
		key := strings.ToLower(env.Name)
		if prev, ok := seen[key]; ok {
			return fmt.Errorf("%s.environments: %q and %q are the same environment on GitHub (environment names are case-insensitive)", spec, prev, env.Name)
		}
		seen[key] = env.Name

		path = fmt.Sprintf("%s.environments[%s]", spec, env.Name)
		if w := env.WaitTimer; w != nil && (*w < 0 || *w > EnvironmentWaitTimerMax) {
			return fmt.Errorf("%s.wait_timer must be between 0 and %d minutes", path, EnvironmentWaitTimerMax)
		}
		if len(env.Reviewers) > EnvironmentReviewersMax {
			return fmt.Errorf("%s.reviewers can list at most %d users or teams", path, EnvironmentReviewersMax)
		}
		reviewers := make(map[EnvironmentReviewer]bool, len(env.Reviewers))
		for j, rv := range env.Reviewers {
			if (rv.User == "") == (rv.Team == "") {
				return fmt.Errorf("%s.reviewers[%d] must specify exactly one of: user or team", path, j)
			}
			k := EnvironmentReviewer{User: strings.ToLower(rv.User), Team: strings.ToLower(rv.Team)}
			if reviewers[k] {
				return fmt.Errorf("%s.reviewers[%d] is listed twice", path, j)
			}
			reviewers[k] = true
		}
		if err := checkSecretsAndVariables(path, env.Secrets, env.Variables); err != nil {
			return err
		}
		if p := env.DeploymentBranchPolicy; p != nil {
			if p.ProtectedBranches != nil && p.HasCustom() {
				return fmt.Errorf("%s.deployment_branch_policy cannot have both protected_branches and custom_branch_policies", path)
			}
			if p.ProtectedBranches != nil && !*p.ProtectedBranches {
				return fmt.Errorf("%s.deployment_branch_policy.protected_branches: false means nothing; use deployment_branch_policy: {} to allow all branches and tags", path)
			}
			rules := make(map[[2]string]bool, len(p.CustomBranchPolicies))
			for j, rule := range p.CustomBranchPolicies {
				if err := ValidateStruct(fmt.Sprintf("%s.deployment_branch_policy.custom_branch_policies[%d]", path, j), &rule); err != nil {
					return err
				}
				k := [2]string{rule.Name, rule.RuleType()}
				if rules[k] {
					return fmt.Errorf("%s.deployment_branch_policy.custom_branch_policies: duplicate %s pattern %q", path, rule.RuleType(), rule.Name)
				}
				rules[k] = true
			}
		}
	}
	return nil
}

// checkEnvironmentReviewers rejects prevent_self_review on an environment
// that lists no reviewers: GitHub keeps it in the reviewers rule, which has
// none to hold it. It looks at two fields, which a set merges separately, so
// it runs on the merged repository only.
func checkEnvironmentReviewers(name string, envs []Environment) error {
	for _, env := range envs {
		if env.ReviewersSet && len(env.Reviewers) == 0 && env.PreventSelfReview != nil {
			return fmt.Errorf("%s: spec.environments[%s].prevent_self_review needs at least one reviewer (remove prevent_self_review or list reviewers)", name, env.Name)
		}
	}
	return nil
}

// checkLabelNames rejects two labels whose names differ only in case:
// GitHub label names are unique case-insensitively, so they are the same
// label there.
func checkLabelNames(path string, labels []Label) error {
	seen := make(map[string]string, len(labels))
	for _, l := range labels {
		key := strings.ToLower(l.Name)
		if prev, ok := seen[key]; ok && prev != l.Name {
			return fmt.Errorf("%s: %q and %q are the same label on GitHub (label names are case-insensitive)", path, prev, l.Name)
		}
		seen[key] = l.Name
	}
	return nil
}

// autolinkPrefix is what GitHub accepts as an autolink prefix.
var autolinkPrefix = regexp.MustCompile(`^[A-Za-z0-9.\-_+=:/#]{1,32}$`)

// checkAutolinks rejects the autolinks GitHub would refuse to create: a
// prefix with other characters or over 32 of them, a URL template that is not
// an absolute URL or has no <num>, and two prefixes that are the same or
// where one starts with the other, compared without case.
func checkAutolinks(path string, autolinks []Autolink) error {
	for i, a := range autolinks {
		p := fmt.Sprintf("%s[%d]", path, i)
		if err := ValidateStruct(p, &a); err != nil {
			return err
		}
		if !autolinkPrefix.MatchString(a.KeyPrefix) {
			return fmt.Errorf("%s: key_prefix %q must be 1 to 32 letters, numbers or .-_+=:/#", p, a.KeyPrefix)
		}
		if !strings.Contains(a.URLTemplate, "<num>") {
			return fmt.Errorf("%s: url_template %q must contain <num>, which stands for the reference", p, a.URLTemplate)
		}
		if u, err := url.Parse(a.URLTemplate); err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("%s: url_template %q must be an absolute URL", p, a.URLTemplate)
		}
		for _, b := range autolinks[:i] {
			if AutolinksOverlap(a.KeyPrefix, b.KeyPrefix) {
				return fmt.Errorf("%s: key_prefix %q overlaps %q: GitHub refuses two prefixes where one starts with the other, ignoring case", path, b.KeyPrefix, a.KeyPrefix)
			}
		}
	}
	return nil
}

// AutolinksOverlap reports whether GitHub refuses autolinks with prefixes a
// and b on the same repository: one starts with the other, ignoring case,
// which includes the same prefix.
func AutolinksOverlap(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// Validate checks that the File has valid field values.
func (f *File) Validate() error {
	// Recursive tag-based validation for metadata and spec
	if err := ValidateStruct("", f); err != nil {
		return err
	}
	return validateFiles(fmt.Sprintf("File %q", f.Metadata.FullName()), f.Spec.Files)
}

// Validate checks that the FileSet has valid field values.
func (fs *FileSet) Validate() error {
	// Recursive tag-based validation for metadata and spec
	// (unique on repositories handled by tags)
	if err := ValidateStruct("", fs); err != nil {
		return err
	}
	name := fmt.Sprintf("FileSet %q", fs.Identity())
	// Default via to push
	if fs.Spec.Via == "" {
		fs.Spec.Via = ViaPush
	}
	if err := validateFiles(name, fs.Spec.Files); err != nil {
		return err
	}
	// Repositories: element tag validation
	for i, r := range fs.Spec.Repositories {
		at := fmt.Sprintf("%s: spec.repositories[%d]", name, i)
		if err := ValidateStruct(at, &r); err != nil {
			return err
		}
		for _, prev := range fs.Spec.Repositories[:i] {
			if SameRepo(fs.RepoFullName(prev.Name), fs.RepoFullName(r.Name)) {
				return fmt.Errorf("%s: spec.repositories: %q and %q are the same repository on GitHub (repository names are case-insensitive)", name, prev.Name, r.Name)
			}
		}
		for j, o := range r.Overrides {
			if err := validateFileEntry(fmt.Sprintf("%s.overrides[%d]", at, j), o); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateFiles checks the entries of spec.files of the manifest name. One
// without content or source is an error rather than an empty file: with a
// source: line forgotten, that would empty the file in every repository.
func validateFiles(name string, files []FileEntry) error {
	for i, f := range files {
		at := fmt.Sprintf("%s: spec.files[%d]", name, i)
		if err := validateFileEntry(at, f); err != nil {
			return err
		}
		if !f.HasContent() {
			return fmt.Errorf("%s (%s): content or source is required; for an empty file, write content: \"\"", at, f.Path)
		}
	}
	return nil
}

// validateFileEntry checks what holds for an entry of spec.files and for an
// override alike.
func validateFileEntry(at string, f FileEntry) error {
	if f.Path != "" {
		at += " (" + f.Path + ")"
	}
	if err := ValidateStruct(at, &f); err != nil {
		return err
	}
	// The tag takes content: "" as left out.
	if f.ContentSet && f.Source != "" {
		return fmt.Errorf("%s: cannot have both content and source", at)
	}
	return nil
}

// Validate checks rules that span documents and files, so callers run it on
// the result merged from every manifest path.
//
// Two via: pull_request FileSets that commit to the same branch of the same
// repository are rejected: apply resets the PR branch to the default branch
// before committing, so the second FileSet would discard the first's commit
// while the first still reported success.
//
// A via: pull_request FileSet whose branch is longer than MaxBranchNameBytes
// is rejected too: GitHub refuses to create such a ref at apply.
//
// A repository declared twice is rejected as well (see checkDeclaredOnce).
func (r *ParseResult) Validate() error {
	if err := r.checkDeclaredOnce(); err != nil {
		return err
	}
	type prTarget struct{ repo, branch string }
	claimedBy := make(map[prTarget]*FileSet)
	for _, fs := range r.FileSets {
		if fs.Spec.Via != ViaPullRequest {
			continue
		}
		branch := fs.PRBranch()
		if len(branch) > MaxBranchNameBytes {
			return fmt.Errorf("the pull request branch of %s is %d bytes, over the %d GitHub accepts (refs are limited to %d bytes with refs/heads/); "+
				"set a shorter spec.branch, or a shorter metadata.name (kind: FileSet only)",
				r.describeFileSet(fs), len(branch), MaxBranchNameBytes, MaxRefBytes)
		}
		for _, repo := range fs.Spec.Repositories {
			fullName := fs.RepoFullName(repo.Name)
			key := prTarget{repo: strings.ToLower(fullName), branch: branch}
			if first, ok := claimedBy[key]; ok {
				return fmt.Errorf("FileSets %s and %s both open a pull request on %s from branch %q; "+
					"applying the second would reset the branch and discard the first's commit. "+
					"Set a distinct spec.branch on one of them, or a distinct metadata.name (kind: FileSet only)",
					r.describeFileSet(first), r.describeFileSet(fs), fullName, branch)
			}
			claimedBy[key] = fs
		}
	}
	return nil
}

// checkDeclaredOnce rejects a repository that two documents, or two entries
// of a RepositorySet, declare. Each would be planned against GitHub on its
// own, and nothing says which one counts where they differ.
func (r *ParseResult) checkDeclaredOnce() error {
	for i, doc := range r.RepositoryDocs {
		for _, first := range r.RepositoryDocs[:i] {
			name := first.Resource.Metadata.FullName()
			if SameRepo(name, doc.Resource.Metadata.FullName()) {
				return fmt.Errorf("repository %s is declared twice: %s and %s; declare each repository in one place (names are case-insensitive)",
					name, first.describe(), doc.describe())
			}
		}
	}
	return nil
}

// describe names the repository and where the manifests declare it.
func (d *RepositoryDocument) describe() string {
	at := fmt.Sprintf("%s, document %d", d.SourcePath, d.DocIndex+1)
	if d.FromSet {
		at += fmt.Sprintf(", repositories[%d]", d.SetEntryIndex)
	}
	return fmt.Sprintf("%s (%s)", d.Resource.Metadata.FullName(), at)
}

// describeFileSet names a FileSet by its Identity and, when known, the
// manifest document it was parsed from.
func (r *ParseResult) describeFileSet(fs *FileSet) string {
	for _, doc := range r.FileDocs {
		if doc.Resource == fs {
			return fmt.Sprintf("%q (%s, document %d)", fs.Identity(), doc.SourcePath, doc.DocIndex+1)
		}
	}
	return fmt.Sprintf("%q", fs.Identity())
}

// validateAllowedMergeMethods checks a ruleset's allowed_merge_methods, which
// GitHub rejects when it is empty or names a method it does not know. nil is
// a list the manifest leaves out.
func validateAllowedMergeMethods(methods []string) error {
	if methods == nil {
		return nil
	}
	if len(methods) == 0 {
		return fmt.Errorf("is empty; list at least one of merge, squash, rebase, or leave it out")
	}
	seen := make(map[string]bool, len(methods))
	for _, m := range methods {
		switch m {
		case "merge", "squash", "rebase":
		default:
			return fmt.Errorf("has unknown method %q; use merge, squash or rebase", m)
		}
		if seen[m] {
			return fmt.Errorf("lists %q twice", m)
		}
		seen[m] = true
	}
	return nil
}
