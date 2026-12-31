package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/babarot/gh-infra/internal/logger"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/parallel"
)

// PlanOptions configures the plan phase for repositories.
type PlanOptions struct {
	FilterRepo   string
	ForceSecrets bool
}

type repoResult struct {
	index    int
	repo     *manifest.Repository
	changes  []Change
	deferred []string // notes on what waits for a commit
	err      error
	fatal    bool
}

// FilterRepos returns the repositories that filterRepo (owner/name) selects,
// or all of them when it is empty.
func FilterRepos(repos []*manifest.Repository, filterRepo string) []*manifest.Repository {
	if filterRepo == "" {
		return repos
	}
	var out []*manifest.Repository
	for _, repo := range repos {
		if !manifest.SameRepo(repo.Metadata.FullName(), filterRepo) {
			logger.Debug("skip repo (filter)", "repo", repo.Metadata.FullName())
			continue
		}
		out = append(out, repo)
	}
	return out
}

// PlanTargetRepoNames returns the list of repo full names that would be fetched (after filtering).
func PlanTargetRepoNames(repos []*manifest.Repository, filterRepo string) []string {
	var names []string
	for _, repo := range FilterRepos(repos, filterRepo) {
		names = append(names, repo.Metadata.FullName())
	}
	return names
}

// Plan fetches current state for all repositories, computes diffs, and returns changes.
func (p *Processor) Plan(ctx context.Context, repos []*manifest.Repository, opts PlanOptions, tracker RefreshTracker) ([]Change, []*manifest.Repository, error) {
	if tracker == nil {
		tracker = noopRefreshTracker{}
	}
	targets := FilterRepos(repos, opts.FilterRepo)

	logger.Info("fetching", "repos", len(targets), "parallel", parallel.DefaultConcurrency)

	if len(targets) == 0 {
		return nil, nil, nil
	}

	results := parallel.Map(ctx, targets, parallel.DefaultConcurrency, func(ctx context.Context, idx int, r *manifest.Repository) repoResult {
		// Names in the manifest belong to this repository's organization.
		diffOpts := DiffOptions{ForceSecrets: opts.ForceSecrets, Resolver: p.resolver.For(r.Metadata.Owner)}
		logger.Debug("fetch start", "repo", r.Metadata.FullName())
		fullName := r.Metadata.FullName()
		onStatus := func(status string) {
			tracker.UpdateStatus(fullName, status)
		}
		current, err := p.FetchRepository(ctx, r.Metadata.Owner, r.Metadata.Name, r, onStatus)
		if err != nil {
			logger.Error("fetch failed", "repo", fullName, "err", err)
			tracker.Error(fullName, err)
			return repoResult{index: idx, repo: r, err: err}
		}
		tracker.Checkpoint(fullName, "repository")

		// Cross-field dependencies that need current state to evaluate.
		if err := ValidateDependencies(r, current); err != nil {
			logger.Error("dependency validation failed", "repo", fullName, "err", err)
			tracker.Error(fullName, err)
			return repoResult{index: idx, repo: r, err: err, fatal: true}
		}

		// A name in a ruleset that GitHub does not have is a mistake in the
		// manifest; one that cannot be looked up only leaves the repository out.
		if err := checkRulesetNames(ctx, r, diffOpts.Resolver); err != nil {
			logger.Error("ruleset check failed", "repo", fullName, "err", err)
			tracker.Error(fullName, err)
			return repoResult{index: idx, repo: r, err: err, fatal: errors.Is(err, manifest.ErrNameNotFound)}
		}

		changes := Diff(ctx, r, current, diffOpts)
		// What GitHub would reject or drop in the environment changes.
		if err := p.checkEnvironments(ctx, r, current, changes, diffOpts.Resolver); err != nil {
			logger.Error("environment check failed", "repo", fullName, "err", err)
			tracker.Error(fullName, err)
			return repoResult{index: idx, repo: r, err: err, fatal: true}
		}
		// A name in an Actions policy that GitHub cannot resolve.
		if err := p.checkActionsPolicies(ctx, r, diffOpts.Resolver); err != nil {
			logger.Error("actions policy check failed", "repo", fullName, "err", err)
			tracker.Error(fullName, err)
			return repoResult{index: idx, repo: r, err: err, fatal: true}
		}
		if err := p.checkPagesPlan(ctx, r, current, changes); err != nil {
			logger.Error("pages check failed", "repo", fullName, "err", err)
			tracker.Error(fullName, err)
			return repoResult{index: idx, repo: r, err: err, fatal: true}
		}
		// GitHub does not report CodeQL default setup on an archived
		// repository: report the repository instead of planning it.
		if err := archivedCodeScanningError(r, current); err != nil {
			logger.Error("code scanning default setup of an archived repository", "repo", fullName, "err", err)
			tracker.Error(fullName, err)
			return repoResult{index: idx, repo: r, err: err}
		}
		// gh-infra does not change an archived repository except to unarchive
		// it: report the repository instead of planning changes to it.
		if err := archivedChangesError(current, changes); err != nil {
			logger.Error("changes to an archived repository", "repo", fullName, "err", err)
			tracker.Error(fullName, err)
			return repoResult{index: idx, repo: r, err: err}
		}
		// A policy set to require a lockfile in the UI cannot be updated.
		if err := lockedActionsPolicyError(current, changes); err != nil {
			logger.Error("update of a policy with the lockfile rule", "repo", fullName, "err", err)
			tracker.Error(fullName, err)
			return repoResult{index: idx, repo: r, err: err}
		}
		if hasLabelDeleteChanges(changes) {
			tracker.UpdateStatus(fullName, "checking label usage...")
			p.enrichLabelDeleteInfo(ctx, changes)
		}
		logger.Debug("diff done", "repo", fullName, "changes", len(changes))
		tracker.Done(fullName, SummarizePlan(changes))
		return repoResult{index: idx, repo: r, changes: changes, deferred: waitingForCommitsNotes(r, current)}
	})

	// If canceled, return immediately without printing errors.
	if ctx.Err() != nil {
		return nil, nil, nil
	}

	var allChanges []Change
	var targetRepos []*manifest.Repository
	var skipped int
	var firstFatal error
	p.deferred = make(map[string][]string)
	for _, res := range results {
		if res.err != nil {
			// Fetch/validate errors are already surfaced via the tracker
			// (live inline on the spinner, then collected for post-spinner
			// reporting in RefreshTracker.PrintErrors).
			if res.fatal && firstFatal == nil {
				firstFatal = fmt.Errorf("%s: %w", res.repo.Metadata.FullName(), res.err)
			}
			skipped++
			continue
		}
		allChanges = append(allChanges, res.changes...)
		targetRepos = append(targetRepos, res.repo)
		if len(res.deferred) > 0 {
			p.deferred[strings.ToLower(res.repo.Metadata.FullName())] = res.deferred
		}
	}
	if firstFatal != nil {
		return nil, nil, firstFatal
	}

	logger.Info("plan complete", "total_changes", len(allChanges), "skipped", skipped)
	return allChanges, targetRepos, nil
}

// DeferredNotes explains what the last Plan left out of the changes to the
// repository name because it has no commits yet, as CreateNotes does for a
// repository that does not exist.
func (p *Processor) DeferredNotes(name string) []string {
	return p.deferred[strings.ToLower(name)]
}

func hasLabelDeleteChanges(changes []Change) bool {
	for _, c := range changes {
		if c.Resource == manifest.ResourceLabel && c.Type == ChangeDelete && !IsDefaultLabelsDeletion(c) {
			return true
		}
	}
	return false
}

// archivedChangesError returns an error when current is archived and changes
// would write to it without unarchiving it first (Diff puts an unarchive
// first). GitHub makes an archived repository read-only; some of its APIs
// still accept writes (secrets, variables, topics, Actions permissions), but
// gh-infra does not rely on that and leaves an archived repository alone.
func archivedChangesError(current *CurrentState, changes []Change) error {
	if !current.Archived || !HasChanges(changes) {
		return nil
	}
	if IsUnarchive(changes[0]) {
		return nil
	}
	const shown = 3
	var names []string
	for _, c := range changes {
		if c.Type == ChangeNoOp {
			continue
		}
		names = append(names, applyStatusTarget(c))
	}
	list := strings.Join(names[:min(shown, len(names))], ", ")
	if len(names) > shown {
		list += fmt.Sprintf(" and %d more", len(names)-shown)
	}
	return fmt.Errorf("repository is archived (read-only): gh-infra does not change an archived repository except to unarchive it, so these changes are not applied: %s; set archived: false to change it, or remove the changes from the manifest", list)
}
