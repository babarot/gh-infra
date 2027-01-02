package fileset

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/babarot/gh-infra/internal/gh"
)

// archivedLookup reads once per repository, for one Plan, whether it is
// archived: several FileSets can write to the same repository.
type archivedLookup struct {
	p     *Processor
	mu    sync.Mutex
	repos map[string]*archivedRead
}

type archivedRead struct {
	once     sync.Once
	archived bool
	err      error
}

func newArchivedLookup(p *Processor) *archivedLookup {
	return &archivedLookup{p: p, repos: make(map[string]*archivedRead)}
}

// get reports whether repo is archived. A repository that does not exist
// is not: the plan of the repository that creates it decides, as for
// planDefaultBranch.
func (l *archivedLookup) get(ctx context.Context, repo string) (bool, error) {
	l.mu.Lock()
	r, ok := l.repos[strings.ToLower(repo)]
	if !ok {
		r = &archivedRead{}
		l.repos[strings.ToLower(repo)] = r
	}
	l.mu.Unlock()
	r.once.Do(func() {
		out, err := l.p.runner.Run(ctx, "repo", "view", repo, "--json", "isArchived", "--jq", ".isArchived")
		switch {
		case err != nil && gh.IsRepoNotFound(err):
		case err != nil:
			r.err = fmt.Errorf("read whether the repository is archived: %w", err)
		default:
			r.archived = strings.TrimSpace(string(out)) == "true"
		}
	})
	return r.archived, r.err
}

// ArchivedErrors returns an error for each repository, by lowercase name,
// that changes write to while it is archived, unless unarchived reports that
// the same apply unarchives it first. GitHub makes an archived repository
// read-only, and gh-infra does not change one except to unarchive it.
func ArchivedErrors(changes []Change, unarchived func(target string) bool) map[string]error {
	paths := make(map[string][]string)
	var order []string
	for _, c := range changes {
		if !c.Archived || c.Type == ChangeNoOp || unarchived(c.Target) {
			continue
		}
		key := strings.ToLower(c.Target)
		if _, ok := paths[key]; !ok {
			order = append(order, key)
		}
		paths[key] = append(paths[key], c.Path)
	}
	if len(order) == 0 {
		return nil
	}
	const shown = 3
	errs := make(map[string]error, len(order))
	for _, key := range order {
		names := paths[key]
		list := strings.Join(names[:min(shown, len(names))], ", ")
		if len(names) > shown {
			list += fmt.Sprintf(" and %d more", len(names)-shown)
		}
		errs[key] = fmt.Errorf("repository is archived (read-only): gh-infra does not change an archived repository except to unarchive it, so these FileSet changes are not applied: %s; set archived: false in its Repository manifest to change it, or remove the files from the FileSet", list)
	}
	return errs
}
