package fileset

import "github.com/babarot/gh-infra/internal/manifest"

// State represents the current state of a file in a repository.
type State struct {
	Path    string
	Content string
	SHA     string // needed for updates via Contents API
	Exists  bool
}

// Change represents a planned change for a file.
type Change struct {
	// FileSet is the FileSet that planned this change. Apply matches changes
	// on it rather than FileSetID, which distinct FileSets can share.
	FileSet *manifest.FileSet
	// FileSetID is the FileSet's Identity(): it names the FileSet in plan
	// output and JSON and derives the default PR branch. It is not unique
	// across FileSets.
	FileSetID   string
	Target      string // owner/repo
	Path        string
	Type        ChangeType
	Current     string // current content (if exists)
	Desired     string // desired content
	SHA         string // current SHA (for updates)
	Mode        string // desired file mode from `executable`; empty leaves the mode as is
	CurrentMode string // file mode on GitHub; set only when Mode is set and the file exists
	Via         string // "push" or "pull_request"; push for a pull_request FileSet when NoCommits
	// NoCommits is set when the target repository has no commits, so a
	// pull_request FileSet is pushed to it (see PushToEmpty).
	NoCommits bool
	// PRBranchNote says that apply resets an existing branch that may not be
	// gh-infra's own (see checkPRBranch); empty for most changes.
	PRBranchNote string
	// Archived is set when the target repository is archived, which only
	// a repository plan that unarchives it lets through (ArchivedErrors).
	Archived bool
	// Entry is the path of the manifest file entry that planned this
	// change: the directory for a file from a directory source, otherwise
	// Path. EntryIndex orders entries as the manifest lists them, and
	// Description is the entry's description, not yet rendered. They make
	// .Files in commit and pull request messages.
	Entry       string
	EntryIndex  int
	Description string

	// createOnly is set for a file with reconcile: create_only, which
	// writes nothing to a file that exists, and createOnlyContent is the
	// content it creates a missing file with.
	createOnly        bool
	createOnlyContent string
	// movedAway is set for the old path of a file with moved_from: a
	// delete when it exists, a no-op when it does not. Either way the
	// FileSet asks for the path to be absent (see Conflicts).
	movedAway bool
	// prBranchHead is the commit that the branch spec.branch names was at
	// when plan found that it can be reset, "" when there was no such branch
	// (see checkPRBranch).
	prBranchHead string
	// From is the old path of a ChangeMove.
	From string
}

// NoCommitsNote explains why a pull_request FileSet is pushed to a repository.
const NoCommitsNote = "pushed to the default branch: the repository has no commits to open a pull request from"

// PushToEmpty plans the changes of pull_request FileSets for target as a
// push. A repository with no commits has no branch to open a pull request
// from, so apply pushes the files to it, and the plan has to say so.
func PushToEmpty(changes []Change, target string) {
	for i := range changes {
		c := &changes[i]
		if c.Target == target && c.Via == manifest.ViaPullRequest {
			c.Via = manifest.ViaPush
			c.NoCommits = true
		}
	}
}

// Git file modes that a FileSet can set.
const (
	ModeFile       = "100644"
	ModeExecutable = "100755"
)

// ModeChanged reports whether applying the change alters the file mode.
// createCommitOnBranch creates files as 100644 and keeps the mode of existing
// files, so only a change away from that needs the Git Data API.
func (c Change) ModeChanged() bool {
	if c.Mode == "" || c.Type == ChangeDelete || c.Type == ChangeNoOp {
		return false
	}
	current := c.CurrentMode
	if current == "" {
		current = ModeFile
	}
	return c.Mode != current
}

type ChangeType string

const (
	ChangeCreate ChangeType = "create"
	ChangeUpdate ChangeType = "update"
	ChangeDelete ChangeType = "delete"
	ChangeNoOp   ChangeType = "noop"
	// ChangeMove is a moved_from delete and the create of its new path,
	// shown as one change (see ForDisplay). Plan and apply never hold it.
	ChangeMove ChangeType = "move"
)
