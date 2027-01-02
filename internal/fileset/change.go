package fileset

import (
	"slices"
	"strings"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/babarot/gh-infra/internal/manifest"
)

// HasChanges returns true if any file changes are non-noop.
func HasChanges(changes []Change) bool {
	for _, c := range changes {
		if c.Type != ChangeNoOp {
			return true
		}
	}
	return false
}

// CountChanges returns create, update, delete counts.
func CountChanges(changes []Change) (creates, updates, deletes int) {
	for _, c := range changes {
		switch c.Type {
		case ChangeCreate:
			creates++
		case ChangeUpdate:
			updates++
		case ChangeDelete:
			deletes++
		}
	}
	return
}

// DiffStat counts added and removed lines between two strings using a proper
// sequence diff algorithm. This correctly handles line moves (reordering) as
// additions and removals, matching what unified diff displays.
func DiffStat(current, desired string) (added, removed int) {
	diff, _ := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A:       difflib.SplitLines(current),
		B:       difflib.SplitLines(desired),
		Context: 0, // no context lines — only +/- lines
	})
	for line := range strings.SplitSeq(diff, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			added++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			removed++
		}
	}
	return
}

// ForDisplay returns changes as the plan shows them: a moved_from delete and
// the create of its new path become one ChangeMove at the create's place,
// diffing the old content against the new. A delete whose new path already
// exists stays a delete. Apply takes the changes themselves.
func ForDisplay(changes []Change) []Change {
	type key struct {
		fileSet *manifest.FileSet
		target  string
		entry   string
	}
	moved := make(map[key]Change)
	for _, c := range changes {
		if c.movedAway && c.Type == ChangeDelete {
			moved[key{c.FileSet, c.Target, c.Entry}] = c
		}
	}
	if len(moved) == 0 {
		return changes
	}
	out := make([]Change, 0, len(changes))
	folded := make(map[key]bool)
	for _, c := range changes {
		k := key{c.FileSet, c.Target, c.Entry}
		if old, ok := moved[k]; ok && c.Type == ChangeCreate && c.Path == c.Entry {
			c.Type, c.From, c.Current = ChangeMove, old.Path, old.Current
			folded[k] = true
		}
		out = append(out, c)
	}
	return slices.DeleteFunc(out, func(c Change) bool {
		return c.movedAway && c.Type == ChangeDelete && folded[key{c.FileSet, c.Target, c.Entry}]
	})
}

// Skip makes the changes that shown stands for no-ops, so apply leaves them
// out. shown is one of the changes ForDisplay returns for changes: a
// ChangeMove stands for both the create and the delete, which are never
// applied one without the other (ADR-011). Entries are told apart by their
// position, since the templates of two can render to one path.
func Skip(changes []Change, shown Change) {
	for i := range changes {
		c := &changes[i]
		if c.FileSet != shown.FileSet || c.Target != shown.Target || c.EntryIndex != shown.EntryIndex {
			continue
		}
		if c.Path == shown.Path || (shown.Type == ChangeMove && c.movedAway) {
			c.Type = ChangeNoOp
		}
	}
}

// CountMoves returns how many changes ForDisplay shows as a move.
func CountMoves(changes []Change) int {
	n := 0
	for _, c := range ForDisplay(changes) {
		if c.Type == ChangeMove {
			n++
		}
	}
	return n
}
