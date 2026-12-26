package infra

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
)

// targetsRepo reports whether a Repository or a FileSet of parsed is for
// repo.
func targetsRepo(parsed *manifest.ParseResult, repo string) bool {
	return len(repository.PlanTargetRepoNames(parsed.Repositories, repo)) > 0 ||
		len(fileset.PlanTargetRepoNames(parsed.FileSets, repo)) > 0
}

// checkRepoFilter returns an error when --repo selects nothing in parsed, the
// manifests at paths: a repository spelled wrong would otherwise look up to
// date. The error names the repositories called the same under another owner.
func checkRepoFilter(repo string, parsed *manifest.ParseResult, paths []string) error {
	if repo == "" || targetsRepo(parsed, repo) {
		return nil
	}
	names, _ := rowNames(slices.Concat(
		repository.PlanTargetRepoNames(parsed.Repositories, ""),
		fileset.PlanTargetRepoNames(parsed.FileSets, "")))
	name := repo[strings.LastIndex(repo, "/")+1:]
	var similar []string
	for _, n := range uniqueStrings(names) {
		if _, base, _ := strings.Cut(n, "/"); strings.EqualFold(base, name) {
			similar = append(similar, n)
		}
	}
	displayPaths := make([]string, len(paths))
	for i, p := range paths {
		displayPaths[i] = tildePath(p)
	}
	msg := fmt.Sprintf("--repo %s matches no repository in the manifests in %s", repo, strings.Join(displayPaths, ", "))
	switch {
	case len(similar) > 0:
		msg += "; did you mean " + strings.Join(similar, " or ") + "?"
	case !strings.Contains(repo, "/"):
		msg += "; give it as owner/name"
	}
	return errors.New(msg)
}

// countResources returns the number of resources in parsed: each
// RepositorySet entry counts once.
func countResources(parsed *manifest.ParseResult) int {
	return len(parsed.RepositoryDocs) + len(parsed.FileDocs)
}
