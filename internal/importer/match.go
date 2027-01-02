package importer

import (
	"strings"

	"github.com/babarot/gh-infra/internal/manifest"
)

// FindMatches searches parsed manifests for resources matching the given full
// name (owner/repo), compared without case as GitHub does.
func FindMatches(parsed *manifest.ParseResult, fullName string) Matches {
	var m Matches
	found := func(name string) {
		if m.IsEmpty() {
			owner, repo, _ := strings.Cut(name, "/")
			m.Target = Target{Owner: owner, Name: repo}
		}
	}

	for _, doc := range parsed.RepositoryDocs {
		name := doc.Resource.Metadata.FullName()
		if !manifest.SameRepo(name, fullName) {
			continue
		}
		found(name)
		if doc.FromSet {
			m.RepositorySets = append(m.RepositorySets, doc)
		} else {
			m.Repositories = append(m.Repositories, doc)
		}
	}

	for _, doc := range parsed.FileDocs {
		for _, repo := range doc.Resource.Spec.Repositories {
			name := doc.Resource.RepoFullName(repo.Name)
			if manifest.SameRepo(name, fullName) {
				found(name)
				m.FileSets = append(m.FileSets, doc)
				break
			}
		}
	}

	return m
}
