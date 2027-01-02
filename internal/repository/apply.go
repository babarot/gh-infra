package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/logger"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/parallel"
)

// Apply executes all changes in the plan result.
// Changes are grouped by repo and applied in parallel across repos.
// Within a single repo, changes are applied sequentially to maintain ordering,
// and the ones after a failed change are not tried: the plan's order says that
// they may count on it (ADR-023). Their results are ErrNotApplied. Every change
// has a result, also when ctx is canceled: ErrInterrupted for those not tried.
func (p *Processor) Apply(ctx context.Context, changes []Change, repos []*manifest.Repository, reporter ProgressReporter) []ApplyResult {
	if reporter == nil {
		reporter = noopProgressReporter{}
	}
	repoMap := make(map[string]*manifest.Repository)
	for _, r := range repos {
		repoMap[r.Metadata.FullName()] = r
	}

	groups := groupByName(changes)
	if len(groups) == 0 {
		return nil
	}

	// Apply repo groups in parallel
	allResults := parallel.Map(ctx, groups, parallel.DefaultConcurrency, func(ctx context.Context, _ int, g changeGroup) []ApplyResult {
		fields := make([]string, 0, len(g.changes))
		for _, c := range g.changes {
			fields = append(fields, c.Field)
		}
		reporter.Start(g.name, fields)

		start := time.Now()
		var results []ApplyResult
		interrupted := 0
		// created: this run created the repository, so what follows the
		// create runs against the repository GitHub just made.
		var created bool
		// held is why the changes after a failed one are not applied.
		var held error
		heldCount := 0
		for _, c := range g.changes {
			if ctx.Err() != nil {
				results = append(results, ApplyResult{Change: c, Err: ErrInterrupted})
				reporter.Step(g.name, StepNotApplied)
				interrupted++
				continue
			}
			if held != nil {
				results = append(results, ApplyResult{Change: c, Err: held})
				reporter.Step(g.name, StepNotApplied)
				heldCount++
				continue
			}
			if IsDefaultLabelsDeletion(c) {
				reporter.UpdateStatus(g.name, "waiting for GitHub's default labels...")
			} else {
				reporter.UpdateStatus(g.name, "applying "+applyStatusTarget(c)+"...")
			}
			cctx, cp := ctx, p
			if created {
				cctx, cp = withNewRepository(ctx), p.forNewRepository()
			}
			cp, writes := cp.watchingWrites()
			result := cp.applyChange(cctx, c, repoMap[c.Name])
			if ctx.Err() != nil && gh.Interrupted(result.Err) {
				result = interruptedResult(result, writes.Wrote())
			}
			results = append(results, result)
			switch {
			case result.NotApplied():
				reporter.Step(g.name, StepNotApplied)
				interrupted++
			case result.Err != nil:
				reporter.Step(g.name, StepFailed)
				held = notAppliedAfter(result)
			default:
				reporter.Step(g.name, StepApplied)
			}
			if isRepositoryCreate(c) {
				created = true
			}
		}
		elapsed := time.Since(start)

		var errs []error
		for _, r := range results {
			if r.Err != nil && !r.NotApplied() {
				errs = append(errs, r.Err)
			}
		}
		if heldCount > 0 {
			errs = append(errs, CountNotApplied(heldCount, "change", held))
		}
		if interrupted > 0 {
			errs = append(errs, CountNotApplied(interrupted, "change", ErrInterrupted))
		}

		if err := errors.Join(errs...); err != nil {
			reporter.Error(g.name, elapsed, err)
		} else {
			reporter.Done(g.name, elapsed, len(results))
		}
		return results
	})
	// The repositories an interrupt came before.
	for i, g := range groups {
		if allResults[i] != nil {
			continue
		}
		for _, c := range g.changes {
			allResults[i] = append(allResults[i], ApplyResult{Change: c, Err: ErrInterrupted})
			reporter.Step(g.name, StepNotApplied)
		}
		reporter.Error(g.name, 0, CountNotApplied(len(g.changes), "change", ErrInterrupted))
	}
	reporter.Wait()

	// Flatten in order
	var results []ApplyResult
	for _, r := range allResults {
		results = append(results, r...)
	}
	return results
}

// watchingWrites returns p with a runner that notes whether a write may have
// reached GitHub.
func (p *Processor) watchingWrites() (*Processor, *gh.WriteWatch) {
	w := gh.WatchWrites(p.runner, gh.IsWrite)
	q := *p
	q.runner = w
	return &q, w
}

// interruptedResult is the result of a change that an interrupt ended while
// it was applied: not applied when nothing was sent, otherwise unknown. A
// change can take several commands, so a part of it may have been made.
func interruptedResult(r ApplyResult, wrote bool) ApplyResult {
	if !wrote {
		return ApplyResult{Change: r.Change, Err: ErrInterrupted}
	}
	var deletions []LabelDeletion
	for _, d := range r.LabelDeletions {
		if gh.Interrupted(d.Err) {
			if _, ran := errors.AsType[*gh.ExitError](d.Err); !ran {
				continue // not tried
			}
			d.Err = errInterruptedWrite
		}
		deletions = append(deletions, d)
	}
	return ApplyResult{Change: r.Change, Err: errInterruptedWrite, LabelDeletions: deletions}
}

func applyStatusTarget(c Change) string {
	if resource, key, ok := splitApplyResource(c.Resource); ok {
		switch resource {
		case manifest.ResourceRuleset:
			return fmt.Sprintf("ruleset %q", key)
		case manifest.ResourceBranchProtection:
			return fmt.Sprintf("branch protection %q", key)
		case manifest.ResourceEnvironment:
			return fmt.Sprintf("environment %q", key)
		case manifest.ResourceActionsPolicy:
			return fmt.Sprintf("actions policy %q", key)
		}
	}
	switch c.Resource {
	case manifest.ResourceLabel:
		return fmt.Sprintf("label %q", c.Field)
	case manifest.ResourceMilestone:
		return fmt.Sprintf("milestone %q", c.Field)
	case manifest.ResourceAutolink:
		return fmt.Sprintf("autolink %q", c.Field)
	case manifest.ResourceSecret:
		return fmt.Sprintf("secret %q", c.Field)
	case manifest.ResourceVariable:
		return fmt.Sprintf("variable %q", c.Field)
	case manifest.ResourceRuleset:
		return fmt.Sprintf("ruleset %q", c.Field)
	case manifest.ResourceBranchProtection:
		return fmt.Sprintf("branch protection %q", c.Field)
	case manifest.ResourceActions:
		return "actions settings"
	case manifest.ResourcePages:
		return "pages"
	case manifest.ResourceRepository:
		if c.Field == "" {
			return "repository settings"
		}
		return "repository " + c.Field
	default:
		if c.Field == "" {
			return strings.ToLower(c.Resource)
		}
		return c.Field
	}
}

func splitApplyResource(resource string) (name, key string, ok bool) {
	prefix, rest, found := strings.Cut(resource, "[")
	if !found || !strings.HasSuffix(rest, "]") {
		return "", "", false
	}
	key = strings.TrimSuffix(rest, "]")
	if prefix == "" || key == "" {
		return "", "", false
	}
	return prefix, key, true
}

type ApplyResult struct {
	Change Change
	Err    error
	// LabelDeletions are the labels the deletion of GitHub's default labels
	// deleted or failed to delete (IsDefaultLabelsDeletion), in order.
	LabelDeletions []LabelDeletion
}

// NotApplied reports whether the change was not applied because an earlier
// change to the repository failed, or the run was interrupted.
func (r ApplyResult) NotApplied() bool { return errors.Is(r.Err, ErrNotApplied) }

func (p *Processor) applyChange(ctx context.Context, c Change, repo *manifest.Repository) ApplyResult {
	// Merge strategy children are batched into a single PATCH to avoid
	// ordering issues (e.g. squash_merge_commit_title requires allow_squash_merge).
	if len(c.Children) > 0 && c.Field == "merge_strategy" {
		return p.applyMergeStrategyBatch(ctx, c)
	}

	// Generic: Children are concrete apply units. Details are display-only plan
	// information and must not be interpreted as API work.
	if len(c.Children) > 0 && c.Type != ChangeDelete {
		for _, child := range c.Children {
			child.Resource = c.Resource
			child.Name = c.Name
			if result := p.applyChange(ctx, child, repo); result.Err != nil {
				return ApplyResult{Change: c, Err: result.Err}
			}
		}
		return ApplyResult{Change: c}
	}

	var err error

	switch {
	case IsDefaultLabelsDeletion(c):
		return p.deleteDefaultLabels(ctx, c, repo)
	case isRepositoryCreate(c):
		err = p.createRepo(ctx, repo)
	case c.Resource == manifest.ResourceRepository:
		err = p.applyRepoSetting(ctx, c, repo)
	case strings.HasPrefix(c.Resource, manifest.ResourceBranchProtection):
		err = p.applyBranchProtection(ctx, c, repo)
	case strings.HasPrefix(c.Resource, manifest.ResourceRuleset):
		err = p.applyRuleset(ctx, c, repo)
	case strings.HasPrefix(c.Resource, manifest.ResourceEnvironment+"["):
		err = p.applyEnvironment(ctx, c, repo)
	case strings.HasPrefix(c.Resource, manifest.ResourceActionsPolicy+"["):
		err = p.applyActionsPolicy(ctx, c, repo)
	case c.Resource == manifest.ResourceSecret:
		err = p.applySecret(ctx, c, repo)
	case c.Resource == manifest.ResourceVariable:
		err = p.applyVariable(ctx, c, repo)
	case c.Resource == manifest.ResourceLabel:
		err = p.applyLabel(ctx, c, repo)
	case c.Resource == manifest.ResourceMilestone:
		err = p.applyMilestone(ctx, c, repo)
	case c.Resource == manifest.ResourceAutolink:
		err = p.applyAutolink(ctx, c, repo)
	case c.Resource == manifest.ResourceActions:
		err = p.applyActions(ctx, c, repo)
	case c.Resource == manifest.ResourcePages:
		err = p.applyPages(ctx, c, repo)
	default:
		err = fmt.Errorf("unknown resource type: %s", c.Resource)
	}

	return ApplyResult{Change: c, Err: err}
}

// errRepoNotCreated marks a failure of gh repo create itself, one with an
// unknown outcome included, as opposed to
// a setting applied after it.
var errRepoNotCreated = errors.New("repository not created")

// ErrNotApplied is matched by the error of a change that was not tried
// because an earlier change to its repository failed, or the run was
// interrupted.
var ErrNotApplied = errors.New("not applied")

// notAppliedError is ErrNotApplied with the reason. It does not wrap the
// earlier failure: an unknown outcome of that one is not one of this change.
type notAppliedError struct{ reason string }

// ErrInterrupted is the ErrNotApplied of a change that was not applied
// because the run was interrupted.
var ErrInterrupted error = notAppliedError{"interrupted"}

// errInterruptedWrite is the error of a change that was being applied when the
// run was interrupted.
var errInterruptedWrite error = &gh.OutcomeUnknownError{
	Err:    errors.New("interrupted"),
	Advice: "GitHub may have made this change, or a part of it; run plan to check",
}

func (e notAppliedError) Error() string        { return ErrNotApplied.Error() + ": " + e.reason }
func (e notAppliedError) Is(target error) bool { return target == ErrNotApplied }

// NotApplied is the error of a change not tried because what, an earlier
// change, ended with err.
func NotApplied(what string, err error) error {
	if errors.Is(err, gh.ErrOutcomeUnknown) {
		return notAppliedError{"it is not known whether " + what + " was applied"}
	}
	return notAppliedError{what + " failed"}
}

// CountNotApplied is err for n changes at once, as in "2 changes not
// applied: ...". noun is the singular.
func CountNotApplied(n int, noun string, err error) error {
	if n != 1 {
		noun += "s"
	}
	return fmt.Errorf("%d %s %w", n, noun, err)
}

// notAppliedAfter is the error of the changes after the failed change r.
func notAppliedAfter(r ApplyResult) error {
	switch {
	case errors.Is(r.Err, errRepoNotCreated):
		if errors.Is(r.Err, gh.ErrOutcomeUnknown) {
			return notAppliedError{"it is not known whether the repository was created"}
		}
		return notAppliedError{"the repository was not created"}
	case isRepositoryCreate(r.Change):
		return NotApplied("a setting of the new repository", r.Err)
	case IsDefaultLabelsDeletion(r.Change):
		return NotApplied("the deletion of GitHub's default labels", r.Err)
	}
	return NotApplied(applyStatusTarget(r.Change), r.Err)
}

// HeldRepos returns, by lowercase name, the repositories results have a
// failed change for, each with the error of what is not applied to it then.
func HeldRepos(results []ApplyResult) map[string]error {
	held := make(map[string]error)
	for _, r := range results {
		name := strings.ToLower(r.Change.Name)
		if r.Err != nil && !r.NotApplied() && held[name] == nil {
			held[name] = notAppliedAfter(r)
		}
	}
	return held
}

// notCreatedError is err marked with errRepoNotCreated.
type notCreatedError struct{ err error }

func (e notCreatedError) Error() string   { return e.err.Error() }
func (e notCreatedError) Unwrap() []error { return []error{e.err, errRepoNotCreated} }

func isRepositoryCreate(c Change) bool {
	return c.Resource == manifest.ResourceRepository && c.Type == ChangeCreate && c.Field == "repository"
}

// newRepositoryKey marks a context for changes to a repository this run has
// just created.
type newRepositoryKey struct{}

func withNewRepository(ctx context.Context) context.Context {
	return context.WithValue(ctx, newRepositoryKey{}, true)
}

func isNewRepository(ctx context.Context) bool {
	v, _ := ctx.Value(newRepositoryKey{}).(bool)
	return v
}

func (p *Processor) createRepo(ctx context.Context, repo *manifest.Repository) error {
	owner := repo.Metadata.Owner
	name := repo.Metadata.Name
	fullName := owner + "/" + name

	args := []string{"repo", "create", fullName}

	// Visibility
	visibility := "private" // default
	if repo.Spec.Visibility != nil {
		visibility = *repo.Spec.Visibility
	}
	args = append(args, "--"+visibility)

	// Description
	if repo.Spec.Description != nil {
		args = append(args, "--description", *repo.Spec.Description)
	}

	// Disable features that are false
	if f := repo.Spec.Features; f != nil {
		if f.Wiki != nil && !*f.Wiki {
			args = append(args, "--disable-wiki")
		}
		if f.Issues != nil && !*f.Issues {
			args = append(args, "--disable-issues")
		}
	}

	_, err := p.runner.RunOnce(ctx, nil, args...)
	if err != nil {
		return notCreatedError{wrapError(err, fullName, "create")}
	}

	// GitHub may answer the first writes to the repository it has just
	// made with 404: forNewRepository retries them.
	return p.forNewRepository().applyAllSettings(ctx, repo)
}

func (p *Processor) applyAllSettings(ctx context.Context, repo *manifest.Repository) error {
	owner := repo.Metadata.Owner
	name := repo.Metadata.Name
	fullName := owner + "/" + name

	// Batch features, merge strategy, and homepage into a single PATCH.
	// This avoids ordering issues (e.g. squash_merge_commit_title requires
	// allow_squash_merge) and reduces API calls.
	if err := p.applyRepoPatch(ctx, fullName, repo); err != nil {
		return err
	}

	// Topics
	if len(repo.Spec.Topics) > 0 {
		if err := p.replaceTopics(ctx, fullName, repo.Spec.Topics); err != nil {
			return err
		}
	}

	// Release immutability
	if repo.Spec.ReleaseImmutability != nil {
		if err := p.applyReleaseImmutability(ctx, owner, name, *repo.Spec.ReleaseImmutability); err != nil {
			return err
		}
	}

	// Security (Advanced Security)
	if s := repo.Spec.Security; s != nil {
		if s.VulnerabilityAlerts != nil {
			if err := p.applyVulnerabilityAlerts(ctx, owner, name, *s.VulnerabilityAlerts); err != nil {
				return err
			}
		}
		if s.AutomatedSecurityFixes != nil {
			if err := p.applyAutomatedSecurityFixes(ctx, owner, name, *s.AutomatedSecurityFixes); err != nil {
				return err
			}
		}
		if s.PrivateVulnerabilityReporting != nil {
			if err := p.applyPrivateVulnerabilityReporting(ctx, owner, name, *s.PrivateVulnerabilityReporting); err != nil {
				return err
			}
		}
	}

	// Actions (permissions, workflow defaults, selected actions, fork PR)
	if a := repo.Spec.Actions; a != nil && a.Enabled != nil {
		visibility := repo.Spec.Visibility
		if visibility == nil {
			visibility = manifest.Ptr(manifest.VisibilityPrivate)
		}
		if err := p.applyActionsPermissions(ctx, owner, name, a); err != nil {
			return err
		}
		if err := p.applyActionsWorkflow(ctx, owner, name, a); err != nil {
			return err
		}
		if a.SelectedActions != nil {
			if err := p.applyActionsSelectedActions(ctx, owner, name, a); err != nil {
				return err
			}
		}
		if a.ForkPRApproval != nil {
			if err := p.applyActionsForkPR(ctx, owner, name, a, visibility); err != nil {
				return err
			}
		}
		if a.ForkPRWorkflows != nil {
			if err := p.applyActionsForkPRWorkflows(ctx, owner, name, a, visibility); err != nil {
				return err
			}
		}
	}

	// Secret scanning last: GitHub may not offer it on a repository that is
	// not public (see CreateNotes). A new public repository has both on, so
	// what the manifest sets is sent; one that is not public is taken to
	// have both off, so only what it enables is sent, as GitHub refuses
	// even a disable where it does not offer them. Push protection requires
	// secret scanning: scanning is enabled first, and disabled last.
	if s := repo.Spec.Security; s != nil {
		public := effectiveVisibility(repo, &CurrentState{IsNew: true}) == manifest.VisibilityPublic
		settings := []struct {
			field string
			value *bool
		}{{"secret_scanning", s.SecretScanning}, {"secret_scanning_push_protection", s.SecretScanningPushProtection}}
		if !derefBool(s.SecretScanning) {
			slices.Reverse(settings)
		}
		for _, st := range settings {
			if st.value == nil || !*st.value && !public {
				continue
			}
			if err := p.applySecretScanning(ctx, owner, name, st.field, *st.value); err != nil {
				return err
			}
		}
		// After Actions, which it needs, and for the same reason as secret
		// scanning: a new repository has default setup off, so on one that
		// is not public only an enable is sent, as GitHub refuses even a
		// disable where it does not offer code scanning.
		if v := s.CodeScanningDefaultSetup; v != nil && (*v || public) {
			if err := p.applyCodeScanningDefaultSetup(ctx, owner, name, *v); err != nil {
				return err
			}
		}
	}

	return nil
}

// applyRepoPatch batches features, merge strategy, and homepage into a single
// repos PATCH call. Used during repo creation to avoid ordering issues and
// reduce API calls. The answer is compared with what was sent, as
// applyMergeStrategyBatch does, since GitHub answers 200 to some settings it
// does not save.
func (p *Processor) applyRepoPatch(ctx context.Context, fullName string, repo *manifest.Repository) error {
	payload := map[string]any{}

	// Features
	if f := repo.Spec.Features; f != nil {
		if f.Projects != nil {
			payload["has_projects"] = *f.Projects
		}
		if f.Discussions != nil {
			payload["has_discussions"] = *f.Discussions
		}
		if f.PullRequests != nil {
			if f.PullRequests.Enabled != nil {
				payload["has_pull_requests"] = *f.PullRequests.Enabled
			}
			if f.PullRequests.Creation != nil {
				payload["pull_request_creation_policy"] = *f.PullRequests.Creation
			}
		}
	}

	// Merge strategy
	if ms := repo.Spec.MergeStrategy; ms != nil {
		if ms.AllowMergeCommit != nil {
			payload["allow_merge_commit"] = *ms.AllowMergeCommit
		}
		if ms.AllowSquashMerge != nil {
			payload["allow_squash_merge"] = *ms.AllowSquashMerge
		}
		if ms.AllowRebaseMerge != nil {
			payload["allow_rebase_merge"] = *ms.AllowRebaseMerge
		}
		if ms.AllowAutoMerge != nil {
			payload["allow_auto_merge"] = *ms.AllowAutoMerge
		}
		if ms.AllowUpdateBranch != nil {
			payload["allow_update_branch"] = *ms.AllowUpdateBranch
		}
		if ms.AutoDeleteHeadBranches != nil {
			payload["delete_branch_on_merge"] = *ms.AutoDeleteHeadBranches
		}
		if ms.SquashMergeCommitTitle != nil {
			payload["squash_merge_commit_title"] = *ms.SquashMergeCommitTitle
		}
		if ms.SquashMergeCommitMessage != nil {
			payload["squash_merge_commit_message"] = *ms.SquashMergeCommitMessage
		}
		if ms.MergeCommitTitle != nil {
			payload["merge_commit_title"] = *ms.MergeCommitTitle
		}
		if ms.MergeCommitMessage != nil {
			payload["merge_commit_message"] = *ms.MergeCommitMessage
		}
	}

	// Homepage
	if repo.Spec.Homepage != nil {
		payload["homepage"] = *repo.Spec.Homepage
	}

	if len(payload) == 0 {
		return nil
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	out, err := p.runner.RunWithStdin(ctx, body,
		"api", fmt.Sprintf("repos/%s", fullName),
		"--method", "PATCH",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	if err != nil {
		return wrapError(err, fullName, "settings")
	}
	return verifyPatchResponse(fullName, "settings", payload, out)
}

// applyMergeStrategyBatch sends the changed merge strategy fields in a single
// repos PATCH call. Every update of merge_strategy goes through it, whether
// one field changes or several.
//
// GitHub requires squash_merge_commit_title and squash_merge_commit_message to
// be sent together, and merge_commit_title and merge_commit_message to be sent
// together. If only one half of a coupled pair appears in the diff, the
// current value of the companion is read from GitHub so both are always
// present; when it cannot be read, the change fails and nothing is sent
// (fillMergeCommitCompanions).
func (p *Processor) applyMergeStrategyBatch(ctx context.Context, c Change) ApplyResult {
	fullName := c.Name
	payload := map[string]any{}
	for _, child := range c.Children {
		payload[canonicalAPIField(child.Field)] = child.NewValue
	}

	if err := p.fillMergeCommitCompanions(ctx, fullName, payload); err != nil {
		return ApplyResult{Change: c, Err: wrapError(err, fullName, "merge_strategy")}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return ApplyResult{Change: c, Err: err}
	}
	out, err := p.runner.RunWithStdin(ctx, body,
		"api", fmt.Sprintf("repos/%s", fullName),
		"--method", "PATCH",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	if err != nil {
		return ApplyResult{Change: c, Err: wrapError(err, fullName, "merge_strategy")}
	}

	// GitHub silently ignores some settings (e.g. allow_auto_merge on private
	// repos without branch protection), returning 200 without updating the
	// stored value. The PATCH response contains the updated repository, so
	// compare it against what we sent.
	return ApplyResult{Change: c, Err: verifyPatchResponse(fullName, "merge_strategy", payload, out)}
}

// mergeCommitPairs lists the coupled title/message fields that GitHub
// rejects when only one half is sent in a repos PATCH.
var mergeCommitPairs = [][2]string{
	{"squash_merge_commit_title", "squash_merge_commit_message"},
	{"merge_commit_title", "merge_commit_message"},
}

// fillMergeCommitCompanions adds the current value of the missing half of each
// coupled pair to payload. The merge settings are fetched at most once per
// call, and only when a pair is incomplete, through GraphQL: the REST API
// answers null to a token that cannot push (mergeSettingsQuery). Settings
// that cannot be read fail the change rather than send a guessed value.
func (p *Processor) fillMergeCommitCompanions(ctx context.Context, fullName string, payload map[string]any) error {
	var missing []string
	for _, pair := range mergeCommitPairs {
		_, hasTitle := payload[pair[0]]
		_, hasMessage := payload[pair[1]]
		switch {
		case hasTitle && !hasMessage:
			missing = append(missing, pair[1])
		case hasMessage && !hasTitle:
			missing = append(missing, pair[0])
		}
	}
	if len(missing) == 0 {
		return nil
	}

	owner, name, ok := strings.Cut(fullName, "/")
	if !ok {
		return fmt.Errorf("invalid repository name %q", fullName)
	}
	current, err := p.fetchMergeSettings(ctx, owner, name)
	if err != nil {
		return err
	}
	companions := map[string]string{
		"squash_merge_commit_title":   current.SquashMergeCommitTitle,
		"squash_merge_commit_message": current.SquashMergeCommitMessage,
		"merge_commit_title":          current.MergeCommitTitle,
		"merge_commit_message":        current.MergeCommitMessage,
	}
	for _, field := range missing {
		payload[field] = companions[field]
	}
	return nil
}

func (p *Processor) applyRepoSetting(ctx context.Context, c Change, repo *manifest.Repository) error {
	owner := repo.Metadata.Owner
	name := repo.Metadata.Name
	fullName := owner + "/" + name

	switch c.Field {
	case "description":
		_, err := p.runner.Run(ctx, "repo", "edit", fullName, "--description", fmt.Sprintf("%v", c.NewValue))
		return wrapError(err, fullName, c.Field)

	case "homepage":
		_, err := p.runner.Run(ctx, "repo", "edit", fullName, "--homepage", fmt.Sprintf("%v", c.NewValue))
		return wrapError(err, fullName, c.Field)

	case "visibility":
		_, err := p.runner.RunOnce(ctx, nil, "repo", "edit", fullName, "--visibility", fmt.Sprintf("%v", c.NewValue), "--accept-visibility-change-consequences")
		return wrapError(err, fullName, c.Field)

	case "archived":
		archived, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for archived: %T", c.NewValue)
		}
		if archived {
			return wrapError(p.archiveRepository(ctx, fullName), fullName, c.Field)
		}
		_, err := p.runner.Run(ctx, "repo", "unarchive", fullName, "--yes")
		return wrapError(err, fullName, c.Field)

	case "topics":
		topics, ok := c.NewValue.([]string)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.replaceTopics(ctx, fullName, topics)

	case "release_immutability":
		enabled, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.applyReleaseImmutability(ctx, owner, name, enabled)

	case "vulnerability_alerts":
		enabled, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.applyVulnerabilityAlerts(ctx, owner, name, enabled)

	case "automated_security_fixes":
		enabled, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.applyAutomatedSecurityFixes(ctx, owner, name, enabled)

	case "private_vulnerability_reporting":
		enabled, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.applyPrivateVulnerabilityReporting(ctx, owner, name, enabled)

	case "secret_scanning", "secret_scanning_push_protection":
		enabled, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.applySecretScanning(ctx, owner, name, c.Field, enabled)

	case "code_scanning_default_setup":
		enabled, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.applyCodeScanningDefaultSetup(ctx, owner, name, enabled)

	case "issues":
		v, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.toggleFeature(ctx, fullName, "enable-issues", v)
	case "projects":
		v, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.toggleFeature(ctx, fullName, "enable-projects", v)
	case "wiki":
		v, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.toggleFeature(ctx, fullName, "enable-wiki", v)
	case "discussions":
		v, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.toggleFeature(ctx, fullName, "enable-discussions", v)
	case "pull_requests":
		v, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.updateRepoField(ctx, owner+"/"+name, "has_pull_requests", v)
	case "pull_requests.creation":
		v, ok := c.NewValue.(string)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.updateRepoField(ctx, owner+"/"+name, "pull_request_creation_policy", v)
	case "allow_merge_commit":
		v, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.toggleFeature(ctx, fullName, "enable-merge-commit", v)
	case "allow_squash_merge":
		v, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.toggleFeature(ctx, fullName, "enable-squash-merge", v)
	case "allow_rebase_merge":
		v, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.toggleFeature(ctx, fullName, "enable-rebase-merge", v)
	case "auto_delete_head_branches":
		v, ok := c.NewValue.(bool)
		if !ok {
			return fmt.Errorf("unexpected type for %s: %T", c.Field, c.NewValue)
		}
		return p.toggleFeature(ctx, fullName, "delete-branch-on-merge", v)

	case "merge_commit_title", "merge_commit_message", "squash_merge_commit_title", "squash_merge_commit_message":
		return p.updateRepoField(ctx, owner+"/"+name, c.Field, fmt.Sprintf("%v", c.NewValue))

	default:
		return fmt.Errorf("unknown field: %s", c.Field)
	}
}

// updateRepoField sends value as JSON, which keeps its type: gh api -f would
// send a boolean as a string, which GitHub answers with 200 and does not take
// as meant (verifyPatchResponse).
func (p *Processor) updateRepoField(ctx context.Context, fullName, field string, value any) error {
	payload := map[string]any{field: value}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	out, err := p.runner.RunWithStdin(ctx, body,
		"api", fmt.Sprintf("repos/%s", fullName),
		"--method", "PATCH",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	if err != nil {
		return wrapError(err, fullName, field)
	}
	return verifyPatchResponse(fullName, field, payload, out)
}

func (p *Processor) toggleFeature(ctx context.Context, repo, flag string, enable bool) error {
	arg := fmt.Sprintf("--%s=%t", flag, enable)
	_, err := p.runner.Run(ctx, "repo", "edit", repo, arg)
	return wrapError(err, repo, flag)
}

// replaceTopics makes topics the whole list of the repository's topics, as the
// plan shows it. An empty list removes them all.
func (p *Processor) replaceTopics(ctx context.Context, fullName string, topics []string) error {
	if topics == nil {
		topics = []string{} // null is not an empty list
	}
	body, err := json.Marshal(map[string][]string{"names": topics})
	if err != nil {
		return err
	}
	_, err = p.runner.RunWithStdin(ctx, body,
		"api", fmt.Sprintf("repos/%s/topics", fullName),
		"--method", "PUT",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	return wrapError(err, fullName, "topics")
}

func (p *Processor) applyReleaseImmutability(ctx context.Context, owner, name string, enable bool) error {
	endpoint := fmt.Sprintf("repos/%s/%s/immutable-releases", owner, name)
	fullName := owner + "/" + name
	if enable {
		_, err := p.runner.Run(ctx, "api", endpoint, "--method", "PUT")
		return wrapError(err, fullName, "release_immutability")
	}
	_, err := p.runner.RunOnce(ctx, nil, "api", endpoint, "--method", "DELETE")
	return wrapError(err, fullName, "release_immutability")
}

func (p *Processor) applyVulnerabilityAlerts(ctx context.Context, owner, name string, enable bool) error {
	endpoint := fmt.Sprintf("repos/%s/%s/vulnerability-alerts", owner, name)
	fullName := owner + "/" + name
	if enable {
		_, err := p.runner.Run(ctx, "api", endpoint, "--method", "PUT")
		return wrapError(err, fullName, "vulnerability_alerts")
	}
	_, err := p.runner.RunOnce(ctx, nil, "api", endpoint, "--method", "DELETE")
	return wrapError(err, fullName, "vulnerability_alerts")
}

func (p *Processor) applyAutomatedSecurityFixes(ctx context.Context, owner, name string, enable bool) error {
	endpoint := fmt.Sprintf("repos/%s/%s/automated-security-fixes", owner, name)
	fullName := owner + "/" + name
	if enable {
		_, err := p.runner.Run(ctx, "api", endpoint, "--method", "PUT")
		return wrapError(err, fullName, "automated_security_fixes")
	}
	_, err := p.runner.RunOnce(ctx, nil, "api", endpoint, "--method", "DELETE")
	return wrapError(err, fullName, "automated_security_fixes")
}

func (p *Processor) applyPrivateVulnerabilityReporting(ctx context.Context, owner, name string, enable bool) error {
	endpoint := fmt.Sprintf("repos/%s/%s/private-vulnerability-reporting", owner, name)
	fullName := owner + "/" + name
	if enable {
		_, err := p.runner.Run(ctx, "api", endpoint, "--method", "PUT")
		return wrapError(err, fullName, "private_vulnerability_reporting")
	}
	_, err := p.runner.RunOnce(ctx, nil, "api", endpoint, "--method", "DELETE")
	return wrapError(err, fullName, "private_vulnerability_reporting")
}

// applySecretScanning enables or disables field of the repository's
// security_and_analysis (secret_scanning, secret_scanning_push_protection).
func (p *Processor) applySecretScanning(ctx context.Context, owner, name, field string, enabled bool) error {
	fullName := owner + "/" + name
	status := "disabled"
	if enabled {
		status = "enabled"
	}
	body, err := json.Marshal(map[string]any{
		"security_and_analysis": map[string]any{field: map[string]string{"status": status}},
	})
	if err != nil {
		return err
	}
	out, err := p.runner.RunWithStdin(ctx, body,
		"api", fmt.Sprintf("repos/%s", fullName),
		"--method", "PATCH",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	if err != nil {
		return wrapError(err, fullName, field)
	}
	// As verifyPatchResponse does for the other settings of the PATCH:
	// GitHub may return 200 without saving the setting.
	var resp struct {
		SecurityAndAnalysis map[string]struct {
			Status string `json:"status"`
		} `json:"security_and_analysis"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		logger.Debug("cannot parse PATCH response, skipping verification", "repo", fullName, "err", err)
		return nil
	}
	// GitHub leaves out what it does not offer on the repository, which is
	// off.
	got, ok := resp.SecurityAndAnalysis[field]
	switch {
	case !ok && enabled:
		return wrapError(fmt.Errorf("applied %s=%s but GitHub does not report %s (setting may not be supported for this repository configuration)", field, status, field), fullName, field)
	case ok && got.Status != status:
		return wrapError(fmt.Errorf("applied %s=%s but GitHub reports %s=%s (setting may not be supported for this repository configuration)", field, status, field, got.Status), fullName, field)
	}
	return nil
}

// applyCodeScanningDefaultSetup configures or unconfigures CodeQL default
// setup with GitHub's default query suite and the languages it detects.
// GitHub answers an enable with 202 and starts a CodeQL Setup workflow run,
// and reports the new state at once, on a repository without commits too;
// either answer is the same when sent again (seen 2026-12, a public
// repository of a user).
func (p *Processor) applyCodeScanningDefaultSetup(ctx context.Context, owner, name string, enabled bool) error {
	fullName := owner + "/" + name
	state := "not-configured"
	if enabled {
		state = "configured"
	}
	body, err := json.Marshal(map[string]string{"state": state})
	if err != nil {
		return err
	}
	_, err = p.runner.RunWithStdin(ctx, body,
		"api", fmt.Sprintf("repos/%s/code-scanning/default-setup", fullName),
		"--method", "PATCH",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	return wrapError(err, fullName, "code_scanning_default_setup")
}

func (p *Processor) applyBranchProtection(ctx context.Context, c Change, repo *manifest.Repository) error {
	owner := repo.Metadata.Owner
	name := repo.Metadata.Name

	// Find the matching branch protection rule from desired state
	var pattern string
	// Extract pattern from resource name like "BranchProtection[main]"
	if after, ok := strings.CutPrefix(c.Resource, manifest.ResourceBranchProtection+"["); ok {
		pattern = strings.TrimSuffix(after, "]")
	}

	if c.Type == ChangeDelete {
		endpoint := fmt.Sprintf("repos/%s/%s/branches/%s/protection", owner, name, gh.EscapePath(pattern))
		_, err := p.runner.RunOnce(ctx, nil, "api", endpoint, "--method", "DELETE")
		return wrapError(err, owner+"/"+name, "branch_protection:"+pattern)
	}

	var bp *manifest.BranchProtection
	for i := range repo.Spec.BranchProtection {
		if repo.Spec.BranchProtection[i].Pattern == pattern {
			bp = &repo.Spec.BranchProtection[i]
			break
		}
	}
	if bp == nil {
		return fmt.Errorf("branch protection rule %q not found in desired state", pattern)
	}

	// Use the field-based API approach (Runner doesn't pipe stdin).
	return p.applyBranchProtectionViaAPI(ctx, owner, name, bp)
}

func (p *Processor) applyBranchProtectionViaAPI(ctx context.Context, owner, name string, bp *manifest.BranchProtection) error {
	endpoint := fmt.Sprintf("repos/%s/%s/branches/%s/protection", owner, name, gh.EscapePath(bp.Pattern))

	// The PUT replaces the whole protection, so an update is built from the
	// current one. Read it here instead of trusting the planned change type:
	// a protected branch that plan missed must not be overwritten from the
	// manifest alone. 404 means the branch is not protected yet.
	var payload map[string]any
	current, err := p.runner.Run(ctx, "api", endpoint)
	switch {
	case errors.Is(err, gh.ErrNotFound):
		payload = buildBranchProtectionPayload(bp)
	case err != nil:
		return wrapError(err, owner+"/"+name, "branch_protection:"+bp.Pattern)
	default:
		payload, err = buildBranchProtectionUpdatePayload(bp, current)
		if err != nil {
			return err
		}
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal branch protection: %w", err)
	}

	_, err = p.runner.RunWithStdin(ctx, payloadJSON,
		"api", endpoint,
		"--method", "PUT",
		"--header", "Accept: application/vnd.github+json",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	return wrapError(err, owner+"/"+name, "branch_protection:"+bp.Pattern)
}

func (p *Processor) applyRuleset(ctx context.Context, c Change, repo *manifest.Repository) error {
	owner := repo.Metadata.Owner
	name := repo.Metadata.Name

	// Extract ruleset name from resource like "Ruleset[protect-main]"
	rulesetName := strings.TrimSuffix(strings.TrimPrefix(c.Resource, manifest.ResourceRuleset+"["), "]")

	if c.Type == ChangeDelete {
		rulesetID, ok := c.OldValue.(int)
		if !ok || rulesetID == 0 {
			return fmt.Errorf("ruleset %q delete change is missing ruleset ID", rulesetName)
		}
		_, err := p.runner.RunOnce(ctx, nil, "api", fmt.Sprintf("repos/%s/%s/rulesets/%d", owner, name, rulesetID), "--method", "DELETE")
		return wrapError(err, owner+"/"+name, "ruleset:"+rulesetName)
	}

	var rs *manifest.Ruleset
	for i := range repo.Spec.Rulesets {
		if repo.Spec.Rulesets[i].Name == rulesetName {
			rs = &repo.Spec.Rulesets[i]
			break
		}
	}
	if rs == nil {
		return fmt.Errorf("ruleset %q not found in desired state", rulesetName)
	}

	switch c.Type {
	case ChangeCreate:
		payload, err := buildRulesetPayload(ctx, rs, p.resolver.For(owner))
		if err != nil {
			return err
		}
		payloadJSON, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("marshal ruleset payload: %w", err)
		}
		_, err = p.runner.RunOnce(ctx, payloadJSON,
			"api",
			fmt.Sprintf("repos/%s/%s/rulesets", owner, name),
			"--method", "POST",
			"--header", "Accept: application/vnd.github+json",
			"--header", "Content-Type: application/json",
			"--input", "-",
		)
		return wrapError(err, owner+"/"+name, "ruleset:"+rulesetName)

	case ChangeUpdate:
		if c.ObjectID == 0 {
			return fmt.Errorf("ruleset %q update change is missing ruleset ID", rulesetName)
		}
		// The PUT replaces the whole ruleset, so build it from the current
		// one. Never fall back to the manifest alone: that would reset or
		// drop everything the manifest leaves out.
		current, err := p.currentRuleset(ctx, owner, name, rulesetName, c.ObjectID)
		if err != nil {
			return err
		}
		payload, err := buildRulesetUpdatePayload(ctx, rs, current, p.resolver.For(owner))
		if err != nil {
			return err
		}
		payloadJSON, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("marshal ruleset payload: %w", err)
		}
		resp, err := p.runner.RunWithStdin(ctx, payloadJSON,
			"api",
			fmt.Sprintf("repos/%s/%s/rulesets/%d", owner, name, c.ObjectID),
			"--method", "PUT",
			"--header", "Accept: application/vnd.github+json",
			"--header", "Content-Type: application/json",
			"--input", "-",
		)
		if err == nil {
			err = verifyRulesetTarget(payload["target"], resp)
		}
		return wrapError(err, owner+"/"+name, "ruleset:"+rulesetName)
	}

	return nil
}

// currentRuleset reads the ruleset an update is about to replace. The one the
// plan read can be gone or renamed since; the update then fails instead of
// changing another ruleset or taking the rename back, which the plan does not
// show.
func (p *Processor) currentRuleset(ctx context.Context, owner, repo, name string, id int) ([]byte, error) {
	current, err := p.runner.Run(ctx, "api", fmt.Sprintf("repos/%s/%s/rulesets/%d", owner, repo, id))
	if errors.Is(err, gh.ErrNotFound) {
		return nil, fmt.Errorf("ruleset %q (ID %d) not found: it was deleted or created again after the plan read it; run plan again: %w", name, id, err)
	}
	if err != nil {
		return nil, wrapError(err, owner+"/"+repo, "ruleset:"+name)
	}
	var got struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(current, &got); err != nil {
		return nil, fmt.Errorf("parse current ruleset %q: %w", name, err)
	}
	if got.Name != name {
		return nil, fmt.Errorf("ruleset %q (ID %d) was renamed to %q after the plan read it; run plan again", name, id, got.Name)
	}
	return current, nil
}

// verifyRulesetTarget reports a target that GitHub answered with success but
// did not save. As in verifyPatchResponse, an answer without it is not checked.
func verifyRulesetTarget(sent any, resp []byte) error {
	var got struct {
		Target string `json:"target"`
	}
	if err := json.Unmarshal(resp, &got); err != nil || got.Target == "" || got.Target == sent {
		return nil
	}
	return fmt.Errorf("applied target=%v but GitHub reports target=%s", sent, got.Target)
}

func (p *Processor) applySecret(ctx context.Context, c Change, repo *manifest.Repository) error {
	owner := repo.Metadata.Owner
	name := repo.Metadata.Name
	fullName := owner + "/" + name

	// Find secret value from desired state
	var value string
	for _, s := range repo.Spec.Secrets {
		if s.Name == c.Field {
			value = s.Value
			break
		}
	}

	err := p.setSecret(ctx, fullName, "", c.Field, value)
	return wrapError(err, fullName, "secret:"+c.Field)
}

func (p *Processor) applyVariable(ctx context.Context, c Change, repo *manifest.Repository) error {
	owner := repo.Metadata.Owner
	name := repo.Metadata.Name
	fullName := owner + "/" + name

	// Find variable value from desired state
	var value string
	for _, v := range repo.Spec.Variables {
		if v.Name == c.Field {
			value = v.Value
			break
		}
	}

	// Not on stdin, as a secret is: gh drops a newline at the end there, and
	// plan would show the difference on every run.
	_, err := p.runner.Run(ctx, "variable", "set", c.Field,
		"--repo", fullName,
		"--body", value,
	)
	return wrapError(err, fullName, "variable:"+c.Field)
}

func (p *Processor) applyLabel(ctx context.Context, c Change, repo *manifest.Repository) error {
	owner := repo.Metadata.Owner
	name := repo.Metadata.Name
	fullName := owner + "/" + name

	if c.Type == ChangeDelete {
		return wrapError(p.deleteLabel(ctx, fullName, c.Field), fullName, "label:"+c.Field)
	}

	// Find label from desired state (required for create/update)
	var label *manifest.Label
	for i := range repo.Spec.Labels {
		if repo.Spec.Labels[i].Name == c.Field {
			label = &repo.Spec.Labels[i]
			break
		}
	}
	if label == nil {
		return fmt.Errorf("label %q not found in desired state", c.Field)
	}

	switch c.Type {
	case ChangeCreate:
		args := []string{"label", "create", "--repo", fullName, "--color", label.Color}
		if d := derefStr(label.Description); d != "" {
			args = append(args, "--description", d)
		}
		// After "--", as in deleteLabel: gh would read a label named "-c" as
		// --color with the value "--repo", and create a label named after
		// the repository in the repository of the current directory.
		_, err := p.runner.RunOnce(ctx, nil, append(args, "--", c.Field)...)
		// GitHub creates default labels in a new repository, and their
		// contents are not known at plan time: one with this name is
		// updated instead, as an existing label would be.
		if err != nil && isNewRepository(ctx) && strings.Contains(err.Error(), "already exists") {
			return p.updateLabel(ctx, fullName, label, c.Field, label.Name)
		}
		return wrapError(err, fullName, "label:"+c.Field)
	case ChangeUpdate:
		// GitHub finds the label by its current name; a case-only rename
		// is planned as a "name" child holding that name.
		currentName := c.Field
		newName := ""
		for _, d := range c.Details {
			if d.Field == "name" {
				if old, ok := d.OldValue.(string); ok {
					currentName = old
					newName = label.Name
				}
			}
		}
		return p.updateLabel(ctx, fullName, label, currentName, newName)
	}

	return nil
}

// deleteLabel deletes the label name. The name comes after "--": before it, gh
// reads a name that starts with a hyphen as a flag, and for one named "--help"
// it prints its help and exits with 0, with nothing deleted.
func (p *Processor) deleteLabel(ctx context.Context, fullName, name string) error {
	_, err := p.runner.RunOnce(ctx, nil, "label", "delete", "--repo", fullName, "--yes", "--", name)
	return err
}

// updateLabel sets label's color, and its description when the manifest sets
// one, on the label GitHub knows as currentName; a non-empty newName renames
// it. It uses the REST API: gh label edit never sends an empty description,
// so it cannot clear one, and an omitted description is left as it is.
func (p *Processor) updateLabel(ctx context.Context, fullName string, label *manifest.Label, currentName, newName string) error {
	payload := map[string]any{"color": label.Color}
	if label.Description != nil {
		payload["description"] = *label.Description
	}
	if newName != "" {
		payload["new_name"] = newName
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	send := p.runner.RunWithStdin
	if newName != "" {
		// Sent again, it might not find the label by its old name.
		send = p.runner.RunOnce
	}
	_, err = send(ctx, body,
		"api",
		fmt.Sprintf("repos/%s/labels/%s", fullName, gh.EscapeSegment(currentName)),
		"--method", "PATCH",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	return wrapError(err, fullName, "label:"+label.Name)
}

func (p *Processor) applyMilestone(ctx context.Context, c Change, repo *manifest.Repository) error {
	owner := repo.Metadata.Owner
	name := repo.Metadata.Name
	fullName := owner + "/" + name

	// Find milestone from desired state
	var ms *manifest.Milestone
	for i := range repo.Spec.Milestones {
		if repo.Spec.Milestones[i].Title == c.Field {
			ms = &repo.Spec.Milestones[i]
			break
		}
	}
	if ms == nil {
		return fmt.Errorf("milestone %q not found in desired state", c.Field)
	}

	// Send only what the manifest sets: the update is a PATCH, so what is
	// left out keeps its value.
	payload := map[string]any{"title": ms.Title}
	if ms.Description != nil {
		payload["description"] = *ms.Description
	}
	if ms.State != nil {
		payload["state"] = *ms.State
	}
	if ms.DueOn != nil {
		switch {
		case *ms.DueOn != "":
			payload["due_on"] = *ms.DueOn + "T00:00:00Z"
		case c.Type == ChangeUpdate:
			payload["due_on"] = nil // clear
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	switch c.Type {
	case ChangeCreate:
		_, err = p.runner.RunOnce(ctx, body,
			"api",
			fmt.Sprintf("repos/%s/%s/milestones", owner, name),
			"--method", "POST",
			"--header", "Content-Type: application/json",
			"--input", "-",
		)
	case ChangeUpdate:
		if c.ObjectID == 0 {
			return fmt.Errorf("milestone %q update change is missing the milestone number", c.Field)
		}
		if err := p.checkMilestone(ctx, owner, name, c.Field, c.ObjectID); err != nil {
			return err
		}
		_, err = p.runner.RunWithStdin(ctx, body,
			"api",
			fmt.Sprintf("repos/%s/%s/milestones/%d", owner, name, c.ObjectID),
			"--method", "PATCH",
			"--header", "Content-Type: application/json",
			"--input", "-",
		)
	}

	return wrapError(err, fullName, "milestone:"+c.Field)
}

// checkMilestone checks that the milestone the plan read, by its number, still
// has its title. As in currentRuleset, an update fails otherwise: a milestone
// created again with the title is not the one the plan shows, and the PATCH,
// which sends the title, would take a rename back.
func (p *Processor) checkMilestone(ctx context.Context, owner, name, title string, number int) error {
	out, err := p.runner.Run(ctx,
		"api",
		fmt.Sprintf("repos/%s/%s/milestones?state=all&per_page=100", owner, name),
		"--paginate",
	)
	if err != nil {
		return wrapError(fmt.Errorf("read the milestones: %w", err), owner+"/"+name, "milestone:"+title)
	}

	var milestones []struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal(out, &milestones); err != nil {
		return fmt.Errorf("parse the milestones of %s/%s: %w", owner, name, err)
	}

	for _, m := range milestones {
		if m.Number != number {
			continue
		}
		if m.Title != title {
			return fmt.Errorf("milestone %q (number %d) was renamed to %q after the plan read it; run plan again", title, number, m.Title)
		}
		return nil
	}
	return fmt.Errorf("milestone %q (number %d) no longer exists on %s/%s: it was deleted or created again after the plan read it; run plan again", title, number, owner, name)
}

func (p *Processor) applyActions(ctx context.Context, c Change, repo *manifest.Repository) error {
	a := repo.Spec.Actions
	if a == nil {
		return nil
	}
	owner := repo.Metadata.Owner
	name := repo.Metadata.Name

	switch {
	case c.Field == "enabled" || c.Field == "allowed_actions" || c.Field == "sha_pinning_required":
		return p.applyActionsPermissions(ctx, owner, name, a)
	case c.Field == "workflow_permissions" || c.Field == "can_approve_pull_requests":
		return p.applyActionsWorkflow(ctx, owner, name, a)
	case c.Field == "fork_pr_approval":
		return p.applyActionsForkPR(ctx, owner, name, a, repo.Spec.Visibility)
	case strings.HasPrefix(c.Field, "fork_pr_workflows."):
		return p.applyActionsForkPRWorkflows(ctx, owner, name, a, repo.Spec.Visibility)
	case strings.HasPrefix(c.Field, "selected_actions."):
		return p.applyActionsSelectedActions(ctx, owner, name, a)
	}
	return nil
}

func (p *Processor) applyActionsPermissions(ctx context.Context, owner, name string, a *manifest.Actions) error {
	if a.Enabled == nil {
		return nil // nothing to apply (empty actions block)
	}
	// GitHub API requires "enabled" in every PUT to this endpoint.
	// Validation ensures enabled is always set when other actions fields are present.
	// While Actions is disabled GitHub rejects allowed_actions with 409 (observed;
	// not in the API docs) and sha_pinning_required has no effect, so only
	// enabled is sent.
	payload := map[string]any{
		"enabled": *a.Enabled,
	}
	if !a.Disabled() {
		if a.AllowedActions != nil {
			payload["allowed_actions"] = *a.AllowedActions
		}
		if a.SHAPinningRequired != nil {
			payload["sha_pinning_required"] = *a.SHAPinningRequired
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = p.runner.RunWithStdin(ctx, body,
		"api",
		fmt.Sprintf("repos/%s/%s/actions/permissions", owner, name),
		"--method", "PUT",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	return wrapError(err, owner+"/"+name, "actions.permissions")
}

func (p *Processor) applyActionsWorkflow(ctx context.Context, owner, name string, a *manifest.Actions) error {
	payload := map[string]any{}
	if a.WorkflowPermissions != nil {
		payload["default_workflow_permissions"] = *a.WorkflowPermissions
	}
	if a.CanApprovePullRequests != nil {
		payload["can_approve_pull_request_reviews"] = *a.CanApprovePullRequests
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = p.runner.RunWithStdin(ctx, body,
		"api",
		fmt.Sprintf("repos/%s/%s/actions/permissions/workflow", owner, name),
		"--method", "PUT",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	return wrapError(err, owner+"/"+name, "actions.workflow")
}

func (p *Processor) applyActionsSelectedActions(ctx context.Context, owner, name string, a *manifest.Actions) error {
	// The selected-actions endpoints only work while allowed_actions is
	// "selected", which a repo with Actions disabled neither reports nor accepts.
	if a.SelectedActions == nil || a.Disabled() {
		return nil
	}
	sa := a.SelectedActions
	endpoint := fmt.Sprintf("repos/%s/%s/actions/permissions/selected-actions", owner, name)

	// Start from the current settings so that what the manifest leaves out
	// keeps its value. 409 means allowed_actions is not "selected" yet, so
	// there is nothing to keep.
	payload := map[string]any{}
	current, err := p.runner.Run(ctx, "api", endpoint)
	switch {
	case errors.Is(err, gh.ErrConflict):
	case err != nil:
		return wrapError(err, owner+"/"+name, "actions.selected_actions")
	default:
		if err := json.Unmarshal(current, &payload); err != nil {
			return fmt.Errorf("parse current selected actions for %s/%s: %w", owner, name, err)
		}
	}
	if sa.GithubOwnedAllowed != nil {
		payload["github_owned_allowed"] = *sa.GithubOwnedAllowed
	}
	if sa.VerifiedAllowed != nil {
		payload["verified_allowed"] = *sa.VerifiedAllowed
	}
	if sa.PatternsAllowed != nil {
		payload["patterns_allowed"] = sa.PatternsAllowed
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = p.runner.RunWithStdin(ctx, body,
		"api",
		endpoint,
		"--method", "PUT",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	return wrapError(err, owner+"/"+name, "actions.selected_actions")
}

func (p *Processor) applyActionsForkPR(ctx context.Context, owner, name string, a *manifest.Actions, visibility *string) error {
	if a.ForkPRApproval == nil {
		return nil
	}
	if visibility != nil && *visibility == manifest.VisibilityPrivate {
		return fmt.Errorf("actions.fork_pr_approval is not supported for private repositories")
	}
	payload := map[string]any{
		"approval_policy": *a.ForkPRApproval,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = p.runner.RunWithStdin(ctx, body,
		"api",
		fmt.Sprintf("repos/%s/%s/actions/permissions/fork-pr-contributor-approval", owner, name),
		"--method", "PUT",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	return wrapError(err, owner+"/"+name, "actions.fork_pr_approval")
}

// applyActionsForkPRWorkflows sets the fork PR workflow settings of a private
// or internal repository. The PUT replaces all four, so the current ones are
// read and sent back with only what the manifest sets changed. GitHub answers
// 200 and keeps a value it does not accept (for example one that depends on
// run_workflows_from_fork_pull_requests), so they are read again and
// compared with what the manifest sets.
func (p *Processor) applyActionsForkPRWorkflows(ctx context.Context, owner, name string, a *manifest.Actions, visibility *string) error {
	f := a.ForkPRWorkflows
	if f == nil {
		return nil
	}
	if visibility != nil && *visibility == manifest.VisibilityPublic {
		return fmt.Errorf("actions.fork_pr_workflows is not supported for public repositories")
	}
	fullName := owner + "/" + name
	endpoint := forkPRWorkflowsEndpoint("repos/" + fullName)
	cur, err := p.fetchForkPRWorkflows(ctx, "repos/"+fullName)
	if err != nil {
		return wrapError(err, fullName, "actions.fork_pr_workflows")
	}
	want := *cur
	set := func(dst *bool, v *bool) {
		if v != nil {
			*dst = *v
		}
	}
	set(&want.RunWorkflowsFromForkPullRequests, f.RunWorkflowsFromForkPullRequests)
	set(&want.SendWriteTokensToWorkflows, f.SendWriteTokensToWorkflows)
	set(&want.SendSecretsAndVariables, f.SendSecretsAndVariables)
	set(&want.RequireApprovalForForkPRWorkflows, f.RequireApprovalForForkPRWorkflows)
	if !want.RunWorkflowsFromForkPullRequests {
		// GitHub saves the others as false while it is false: a field the
		// manifest sets to true would be dropped without a word (plan checks
		// this where it can).
		for field, v := range map[string]*bool{
			"send_write_tokens_to_workflows":         f.SendWriteTokensToWorkflows,
			"send_secrets_and_variables":             f.SendSecretsAndVariables,
			"require_approval_for_fork_pr_workflows": f.RequireApprovalForForkPRWorkflows,
		} {
			if v != nil && *v {
				return wrapError(fmt.Errorf("%s: true cannot be applied while run_workflows_from_fork_pull_requests is false (GitHub saves it as false)", field), fullName, "actions.fork_pr_workflows")
			}
		}
		want = CurrentForkPRWorkflows{}
	}
	if want == *cur {
		return nil
	}
	body, err := json.Marshal(map[string]bool{
		"run_workflows_from_fork_pull_requests":  want.RunWorkflowsFromForkPullRequests,
		"send_write_tokens_to_workflows":         want.SendWriteTokensToWorkflows,
		"send_secrets_and_variables":             want.SendSecretsAndVariables,
		"require_approval_for_fork_pr_workflows": want.RequireApprovalForForkPRWorkflows,
	})
	if err != nil {
		return err
	}
	if _, err := p.runner.RunWithStdin(ctx, body,
		"api", endpoint,
		"--method", "PUT",
		"--header", "Content-Type: application/json",
		"--input", "-",
	); err != nil {
		return wrapError(err, fullName, "actions.fork_pr_workflows")
	}
	got, err := p.fetchForkPRWorkflows(ctx, "repos/"+fullName)
	if err != nil {
		return wrapError(err, fullName, "actions.fork_pr_workflows")
	}
	if *got != want {
		return wrapError(fmt.Errorf("applied %+v but GitHub reports %+v (a setting may depend on another, or not be supported for this repository configuration)", want, *got), fullName, "actions.fork_pr_workflows")
	}
	return nil
}

func wrapError(err error, repo, field string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gh.ErrForbidden) {
		return fmt.Errorf("no permission to edit %s %s: check token scopes: %w", repo, field, err)
	}
	if errors.Is(err, gh.ErrValidation) {
		return fmt.Errorf("validation failed for %s %s: %w", repo, field, err)
	}
	// A 404 falls here too: the repository may exist while a setting of it
	// does not, or GitHub does not know it yet, so say which setting and
	// keep GitHub's answer rather than "<repo> not found".
	return fmt.Errorf("update %s %s: %w", repo, field, err)
}

func canonicalAPIField(field string) string {
	if field == "auto_delete_head_branches" {
		return "delete_branch_on_merge"
	}
	return field
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func derefBool(b *bool) bool {
	if b == nil {
		return false
	}
	return *b
}

// verifyPatchResponse compares the fields sent in a repos PATCH against the
// repository returned in the response, and reports every field whose stored
// value differs from what was sent. Verification is best-effort: if the
// response cannot be parsed, or a field is absent from it, it is skipped and
// the next plan will surface any real drift. target names what was changed in
// the error.
func verifyPatchResponse(fullName, target string, sent map[string]any, resp []byte) error {
	var got map[string]any
	if err := json.Unmarshal(resp, &got); err != nil {
		logger.Debug("cannot parse PATCH response, skipping verification", "repo", fullName, "err", err)
		return nil
	}
	fields := make([]string, 0, len(sent))
	for field := range sent {
		fields = append(fields, field)
	}
	slices.Sort(fields)

	var errs []error
	for _, field := range fields {
		actual, ok := got[field]
		if !ok || actual == nil {
			continue
		}
		want := fmt.Sprint(sent[field])
		if have := fmt.Sprint(actual); have != want {
			errs = append(errs, fmt.Errorf(
				"applied %s=%s but GitHub reports %s=%s (setting may not be supported for this repository configuration)",
				field, want, field, have,
			))
		}
	}
	return wrapError(errors.Join(errs...), fullName, target)
}

// archiveRepository retries only GitHub's transient archive mutation failure,
// which can occur while a just-created repository is still being initialized.
func (p *Processor) archiveRepository(ctx context.Context, fullName string) error {
	const attempts = 3
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := p.runner.Run(ctx, "repo", "archive", fullName, "--yes")
		if err == nil {
			return nil
		}
		var exitErr *gh.ExitError
		if attempt >= attempts || !errors.As(err, &exitErr) ||
			!strings.HasPrefix(strings.TrimSpace(exitErr.Stderr), "GraphQL: An error occurred when trying to archive repository ") ||
			!strings.HasSuffix(strings.TrimSpace(exitErr.Stderr), "(archiveRepository)") {
			return err
		}
		if err := p.sleep(ctx, archiveRetryDelay); err != nil {
			return err
		}
	}
}

// archiveRetryDelay is the wait between archive attempts.
const archiveRetryDelay = time.Second

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
