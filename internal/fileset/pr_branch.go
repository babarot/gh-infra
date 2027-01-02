package fileset

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// prBranch is the branch a pull request is opened from.
type prBranch struct {
	name string
	// named is set for a branch that spec.branch names. It can be a branch
	// somebody works on, so it is reset only as long as it is at head, where
	// plan found nothing to lose (see checkPRBranch); head is empty when
	// there was no such branch.
	named bool
	head  string
}

// namesPRBranch reports whether branch, a FileSet's spec.branch, is a name
// of its own rather than the one gh-infra makes.
func namesPRBranch(branch, fileSetID string) bool {
	return branch != "" && branch != manifest.DefaultPRBranch(fileSetID)
}

// prBranchPlan is what plan found about the branch that spec.branch names.
type prBranchPlan struct {
	head string // the commit it is at, "" when there is no such branch
	note string // what the plan says about resetting it, "" for gh-infra's own
}

// checkPRBranch returns an error when the pull requests of fs cannot be opened
// from its branch without a change the plan does not show: the default branch
// would get the commit itself, and an existing branch is reset to the default
// one, which discards its commits. files are the paths the FileSet plans in
// repo, and dirs the directories it owns whole.
func (p *Processor) checkPRBranch(ctx context.Context, repo, defaultBranch string, fs *manifest.FileSet, files, dirs map[string]bool) (prBranchPlan, error) {
	branch := fs.PRBranch()
	if err := checkNotDefaultBranch(branch, defaultBranch); err != nil {
		return prBranchPlan{}, err
	}
	if !namesPRBranch(fs.Spec.Branch, fs.Identity()) {
		return prBranchPlan{}, nil
	}
	head, err := p.getRefSHA(ctx, repo, branch)
	if errors.Is(err, gh.ErrNotFound) {
		return prBranchPlan{}, nil
	}
	if err != nil {
		return prBranchPlan{}, fmt.Errorf("read branch %s: %w", branch, err)
	}
	work, others, err := p.branchWork(ctx, repo, defaultBranch, head, files, dirs)
	if err != nil {
		return prBranchPlan{}, fmt.Errorf("compare branch %s with %s: %w", branch, defaultBranch, err)
	}
	if work && others == "" {
		return prBranchPlan{head: head}, nil
	}
	if work {
		merged, err := p.isMergedHead(ctx, repo, defaultBranch, branch, head)
		if err != nil {
			return prBranchPlan{}, fmt.Errorf("look for a merged pull request from branch %s: %w", branch, err)
		}
		if !merged {
			return prBranchPlan{}, fmt.Errorf("spec.branch %q is an existing branch that %s; apply would reset it to %s and lose that; "+
				"set another spec.branch, or delete the branch if nothing in it is needed",
				branch, others, defaultBranch)
		}
	}
	// Nothing is lost, but it can be a branch somebody uses, such as one that
	// follows the default branch for deployments.
	return prBranchPlan{head: head, note: fmt.Sprintf("resets the existing branch %s, whose commits are all merged into %s", branch, defaultBranch)}, nil
}

func checkNotDefaultBranch(branch, defaultBranch string) error {
	if branch != defaultBranch {
		return nil
	}
	return fmt.Errorf("spec.branch %q is the default branch, which apply would commit to without a pull request; "+
		"set another spec.branch to open one, or via: push to commit to the default branch", branch)
}

// branchWork reports whether the branch at head has commits that the default
// branch does not, and what in them is not the work of gh-infra, "" when all
// can be. gh-infra leaves one commit on top of the default branch, which
// changes files of the FileSet; merges of the default branch ("Update branch"
// on a pull request) can follow it.
func (p *Processor) branchWork(ctx context.Context, repo, defaultBranch, head string, files, dirs map[string]bool) (work bool, others string, err error) {
	out, err := p.runner.Run(ctx, "api", fmt.Sprintf("repos/%s/compare/%s...%s", repo, gh.EscapePath(defaultBranch), head),
		"--jq", "{ahead_by, commits: [.commits[] | {parents: [.parents[].sha]}], files: [.files[] | {filename, previous_filename}]}")
	if errors.Is(err, gh.ErrNotFound) {
		// The answer for branches without a common ancestor, since head exists.
		return true, "shares no history with " + defaultBranch, nil
	}
	if err != nil {
		return false, "", err
	}
	var diff struct {
		AheadBy int `json:"ahead_by"`
		Commits []struct {
			Parents []string `json:"parents"`
		} `json:"commits"`
		Files []struct {
			Filename string `json:"filename"`
			Previous string `json:"previous_filename"`
		} `json:"files"`
	}
	if err := json.Unmarshal(out, &diff); err != nil {
		return false, "", err
	}
	if diff.AheadBy == 0 {
		return false, "", nil
	}
	// GitHub lists 250 commits at most; the others count as somebody's.
	commits := diff.AheadBy - len(diff.Commits)
	for _, c := range diff.Commits {
		if len(c.Parents) < 2 {
			commits++
		}
	}
	if commits > 1 {
		return true, fmt.Sprintf("has %d commits that are not in %s", commits, defaultBranch), nil
	}
	for _, f := range diff.Files {
		for _, path := range []string{f.Filename, f.Previous} {
			if path != "" && !files[path] && !inDirs(path, dirs) {
				return true, fmt.Sprintf("changes %s, which this FileSet does not manage", path), nil
			}
		}
	}
	return true, "", nil
}

func inDirs(path string, dirs map[string]bool) bool {
	for dir := range dirs {
		if strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/") {
			return true
		}
	}
	return false
}

// isMergedHead reports whether a pull request from branch into the default
// branch was merged at the commit head. A squash or a rebase leaves commits on
// the branch that the default branch does not have.
func (p *Processor) isMergedHead(ctx context.Context, repo, defaultBranch, branch, head string) (bool, error) {
	prs, err := p.pullRequests(ctx, repo, defaultBranch, branch, "merged")
	return slices.ContainsFunc(prs, func(pr pullRequest) bool { return pr.Head == head }), err
}

type pullRequest struct {
	URL  string `json:"url"`
	Head string `json:"headRefOid"`
	Fork bool   `json:"isCrossRepository"`
}

// pullRequests returns the pull requests in state from the branch head of repo
// into base. gh pr view would read a branch named 123 as the number of a pull
// request, and gh pr list also lists those from a branch of that name in a
// fork, which are left out.
func (p *Processor) pullRequests(ctx context.Context, repo, base, head, state string) ([]pullRequest, error) {
	out, err := p.runner.Run(ctx, "pr", "list",
		"--repo", repo,
		"--base", base,
		"--head", head,
		"--state", state,
		"--json", "url,headRefOid,isCrossRepository",
	)
	if err != nil {
		return nil, err
	}
	var prs []pullRequest
	if err := json.Unmarshal(out, &prs); err != nil {
		return nil, fmt.Errorf("parse pull requests: %w", err)
	}
	return slices.DeleteFunc(prs, func(pr pullRequest) bool { return pr.Fork }), nil
}
