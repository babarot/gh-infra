package fileset

import (
	"errors"
	"fmt"
	"strings"

	"github.com/babarot/gh-infra/internal/manifest"
)

// claim is what one FileSet asks of a file: that it is removed, or that it
// has content and, when set, a mode.
type claim struct {
	fileSet *manifest.FileSet
	removed bool
	moved   bool // removed by moved_from, not reconcile: authoritative
	content string
	mode    string
}

// claimOf returns what c asks of its file. A create_only file asks for its
// content whether or not it exists: when another FileSet writes other
// content, which one is left depends on the order they are applied in, and
// the create_only content does not last. It asks for no mode, since it
// sets one only when it creates the file.
func claimOf(c Change) claim {
	switch {
	case c.movedAway:
		return claim{fileSet: c.FileSet, removed: true, moved: true}
	case c.Type == ChangeDelete:
		return claim{fileSet: c.FileSet, removed: true}
	case c.createOnly:
		return claim{fileSet: c.FileSet, content: trimContent(c.createOnlyContent)}
	}
	return claim{fileSet: c.FileSet, content: trimContent(c.Desired), mode: c.Mode}
}

// trimContent drops trailing newlines, which plan does not compare.
func trimContent(s string) string { return strings.TrimRight(s, "\n") }

// Conflicts returns, by target repository, an error naming each file that
// two FileSets leave different there: different content, a different
// executable, or one FileSet deleting, under reconcile: authoritative, a
// file that another writes. Applied in manifest order, the later FileSet
// overwrites the earlier, so the next plan shows the earlier one's change
// again and the file never settles. The same content written twice is left
// alone. Targets must already be spelled one way per repository (see
// infra). describe names a FileSet.
func Conflicts(changes []Change, describe func(*manifest.FileSet) string) map[string]error {
	type key struct{ target, path string }
	claims := make(map[key][]claim)
	var order []key
	for _, c := range changes {
		k := key{c.Target, c.Path}
		if _, ok := claims[k]; !ok {
			order = append(order, k)
		}
		claims[k] = append(claims[k], claimOf(c))
	}

	errs := make(map[string][]error)
	reported := make(map[key]bool)
	for _, k := range order {
		if err := conflictAmong(claims[k], describe, k.path); err != nil {
			errs[k.target] = append(errs[k.target], err)
			reported[k] = true
		}
	}

	// A FileSet deletes every file in its authoritative directories that
	// it does not write, including one that another FileSet writes but
	// that does not exist yet, which the changes above do not show.
	for _, scope := range authoritativeScopes(changes) {
		for _, k := range order {
			if k.target != scope.target || reported[k] || !strings.HasPrefix(k.path, scope.dir+"/") {
				continue
			}
			var writer *manifest.FileSet
			owned := false
			for _, c := range claims[k] {
				switch {
				case c.fileSet == scope.fileSet:
					owned = true
				case !c.removed && writer == nil:
					writer = c.fileSet
				}
			}
			if !owned && writer != nil {
				errs[k.target] = append(errs[k.target], deleteConflict(describe(scope.fileSet), describe(writer), k.path))
				reported[k] = true
			}
		}
	}
	if len(errs) == 0 {
		return nil
	}
	out := make(map[string]error, len(errs))
	for target, es := range errs {
		out[target] = errors.Join(es...)
	}
	return out
}

// conflictAmong returns how the first two of claims, from different
// FileSets, disagree on path, or nil when they all agree.
func conflictAmong(claims []claim, describe func(*manifest.FileSet) string, path string) error {
	for i, a := range claims {
		for _, b := range claims[i+1:] {
			if a.fileSet == b.fileSet {
				continue
			}
			if err := conflict(a, b, describe, path); err != nil {
				return err
			}
		}
	}
	return nil
}

const conflictHint = "give the repository its own content with overrides in one FileSet, or remove the file from the other"

// conflict describes how a and b disagree on path, or returns nil when they
// agree.
func conflict(a, b claim, describe func(*manifest.FileSet) string, path string) error {
	switch {
	case a.removed && b.removed:
		return nil
	case a.removed:
		return removeConflict(a, describe(a.fileSet), describe(b.fileSet), path)
	case b.removed:
		return removeConflict(b, describe(b.fileSet), describe(a.fileSet), path)
	case a.content != b.content:
		return fmt.Errorf("two FileSets write different content to %s: %s and %s; %s", path, describe(a.fileSet), describe(b.fileSet), conflictHint)
	case a.mode != "" && b.mode != "" && a.mode != b.mode:
		return fmt.Errorf("two FileSets set a different executable on %s: %s and %s; %s", path, describe(a.fileSet), describe(b.fileSet), conflictHint)
	}
	return nil
}

// removeConflict says that path, which writer writes, is removed by the
// claim r of remover.
func removeConflict(r claim, remover, writer, path string) error {
	if r.moved {
		return fmt.Errorf("a FileSet moves %s away with moved_from that another writes: moved by %s, written by %s; %s", path, remover, writer, conflictHint)
	}
	return deleteConflict(remover, writer, path)
}

// deleteConflict says that path, which writer writes, is deleted by deleter
// under reconcile: authoritative. The path and what is wrong come first, so
// that they are kept where the message is cut (a spinner row, a markdown
// comment).
func deleteConflict(deleter, writer, path string) error {
	return fmt.Errorf("a FileSet with reconcile: authoritative deletes %s that another writes: deleted by %s, written by %s; %s", path, deleter, writer, conflictHint)
}

// scope is a directory that a FileSet holds with reconcile: authoritative
// in one repository.
type scope struct {
	fileSet *manifest.FileSet
	target  string
	dir     string
}

// authoritativeScopes returns the authoritative directories of each FileSet
// in each repository it has changes for. A repository whose plan failed has
// no changes and is left out.
func authoritativeScopes(changes []Change) []scope {
	type unit struct {
		fileSet *manifest.FileSet
		target  string
	}
	seen := make(map[unit]bool)
	var out []scope
	for _, c := range changes {
		u := unit{c.FileSet, c.Target}
		if c.FileSet == nil || seen[u] {
			continue
		}
		seen[u] = true
		for _, repo := range c.FileSet.Spec.Repositories {
			if !strings.EqualFold(c.FileSet.RepoFullName(repo.Name), c.Target) {
				continue
			}
			files, err := c.FileSet.FilesFor(repo)
			if err != nil {
				continue // planning the FileSet has failed on it already
			}
			dirs := make(map[string]bool)
			for _, f := range files {
				if f.Reconcile == manifest.ReconcileAuthoritative && f.DirScope != "" && !dirs[f.DirScope] {
					dirs[f.DirScope] = true
					out = append(out, scope{c.FileSet, c.Target, f.DirScope})
				}
			}
		}
	}
	return out
}

// DesiredChanges returns, for each repository of fs that targets selects,
// a no-op change per file with the content fs writes, rendered without
// reading GitHub. It lets Conflicts compare FileSets that are not
// planned (with --changed-since, those whose manifests did not change) with
// those that are; the changes are for that comparison only.
func DesiredChanges(fs *manifest.FileSet, selects func(target string) bool) ([]Change, error) {
	var out []Change
	for _, repo := range fs.Spec.Repositories {
		target := fs.RepoFullName(repo.Name)
		if !selects(target) {
			continue
		}
		files, err := fs.FilesFor(repo)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			f, err := renderFile(f, target)
			if err != nil {
				return nil, err
			}
			c := Change{FileSet: fs, FileSetID: fs.Identity(), Target: target, Path: f.Path, Type: ChangeNoOp, Desired: f.Content, Mode: fileMode(f.Executable)}
			if f.Reconcile == manifest.ReconcileCreateOnly {
				c.createOnly, c.createOnlyContent = true, f.Content
			}
			out = append(out, c)
			if f.MovedFrom != "" {
				out = append(out, Change{FileSet: fs, FileSetID: fs.Identity(), Target: target, Path: f.MovedFrom, Type: ChangeNoOp, movedAway: true})
			}
		}
	}
	return out, nil
}
