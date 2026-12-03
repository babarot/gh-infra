package fileset

import (
	"errors"
	"fmt"
	"strings"

	"github.com/babarot/gh-infra/internal/manifest"
)

// writtenState is what a change leaves a file as once applied: removed, or
// with content and, when set, a mode.
type writtenState struct {
	removed bool
	content string
	mode    string
}

// stateAfter returns what c leaves its file as, and false for a change that
// writes nothing: a create_only file that already exists.
func stateAfter(c Change) (writtenState, bool) {
	switch {
	case c.Type == ChangeDelete:
		return writtenState{removed: true}, true
	case c.createOnly && c.Type == ChangeNoOp:
		return writtenState{}, false
	}
	// plan compares content without trailing newlines, and so does this.
	return writtenState{content: strings.TrimRight(c.Desired, "\n"), mode: c.Mode}, true
}

// ConflictError returns an error naming each file that two FileSets leave
// different in one repository: different content, one removing what the
// other writes, or a different executable. Applied in manifest order, the
// later FileSet overwrites the earlier, so the next plan shows the earlier
// one's change again and the file never settles. The same content written
// twice is left alone. Targets must already be spelled one way per
// repository (see infra). describe names a FileSet.
func ConflictError(changes []Change, describe func(*manifest.FileSet) string) error {
	type key struct{ target, path string }
	type claim struct {
		fileSet *manifest.FileSet
		state   writtenState
	}
	first := make(map[key]claim)
	reported := make(map[key]bool)
	var errs []error
	for _, c := range changes {
		state, ok := stateAfter(c)
		if !ok {
			continue
		}
		k := key{c.Target, c.Path}
		prev, seen := first[k]
		if !seen {
			first[k] = claim{c.FileSet, state}
			continue
		}
		if prev.fileSet == c.FileSet || reported[k] {
			continue
		}
		if err := conflict(prev.state, state, describe(prev.fileSet), describe(c.FileSet), c.Path, c.Target); err != nil {
			errs = append(errs, err)
			reported[k] = true
		}
	}
	return errors.Join(errs...)
}

// conflict describes how a and b, written by FileSets named first and
// second, disagree on path in repo, or returns nil when they agree.
func conflict(a, b writtenState, first, second, path, repo string) error {
	const hint = "give the repository its own content with overrides in one FileSet, or remove the file from the other"
	switch {
	case a.removed && b.removed:
		return nil
	case a.removed || b.removed:
		deleter, writer := first, second
		if b.removed {
			deleter, writer = second, first
		}
		return fmt.Errorf("FileSet %s deletes %s in %s, which FileSet %s writes; %s", deleter, path, repo, writer, hint)
	case a.content != b.content:
		return fmt.Errorf("FileSets %s and %s write different content to %s in %s; %s", first, second, path, repo, hint)
	case a.mode != "" && b.mode != "" && a.mode != b.mode:
		return fmt.Errorf("FileSets %s and %s set a different executable on %s in %s; %s", first, second, path, repo, hint)
	}
	return nil
}
