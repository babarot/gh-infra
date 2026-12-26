package fileset

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/parallel"
)

// Processor handles FileSet plan and apply operations.
type Processor struct {
	runner gh.Runner
	writer ProgressWriter
}

func NewProcessor(runner gh.Runner, writer ProgressWriter) *Processor {
	if writer == nil {
		writer = noopProgressWriter{}
	}
	return &Processor{runner: runner, writer: writer}
}

// planUnit represents one (fileSet, repository) pair to process.
type planUnit struct {
	fileSet     *manifest.FileSet
	fileSetName string
	target      manifest.FileSetRepository
	files       []manifest.FileEntry
	owner       string
	via         string
}

// fullName returns the full "owner/repo" name for this unit's target.
func (u planUnit) fullName() string {
	return u.owner + "/" + u.target.Name
}

// PlanTargetRepoNames returns the list of repo full names for all FileSet targets.
// If filterRepo is non-empty, only targets matching that repo are included.
func PlanTargetRepoNames(fileSets []*manifest.FileSet, filterRepo string) []string {
	var names []string
	for _, fs := range fileSets {
		for _, target := range fs.Spec.Repositories {
			fullName := fs.Metadata.Owner + "/" + target.Name
			if filterRepo != "" && !manifest.SameRepo(fullName, filterRepo) {
				continue
			}
			names = append(names, fullName)
		}
	}
	return names
}

// Plan computes changes for all FileSets concurrently.
// If filterRepo is non-empty, only targets matching that repo are processed.
func (p *Processor) Plan(ctx context.Context, fileSets []*manifest.FileSet, filterRepo string, tracker RefreshTracker) ([]Change, error) {
	if tracker == nil {
		tracker = noopRefreshTracker{}
	}
	// Build work units (order-preserving index).
	var units []planUnit
	for _, fs := range fileSets {
		for _, target := range fs.Spec.Repositories {
			fullName := fs.Metadata.Owner + "/" + target.Name
			if filterRepo != "" && !manifest.SameRepo(fullName, filterRepo) {
				continue
			}
			files, err := fs.FilesFor(target)
			if err != nil {
				return nil, err
			}
			units = append(units, planUnit{
				fileSet:     fs,
				fileSetName: fs.Identity(),
				target:      target,
				files:       files,
				owner:       fs.Metadata.Owner,
				via:         fs.Spec.Via,
			})
		}
	}

	archived := newArchivedLookup(p)

	// Process each unit concurrently; collect results in order.
	type unitResult struct {
		changes []Change
		err     error
	}
	results := parallel.Map(ctx, units, 0, func(ctx context.Context, i int, u planUnit) unitResult {
		fullName := u.fullName()
		updateStatus := func(s string) {
			tracker.UpdateStatus(fullName, s)
		}
		// Checked first against every file of the FileSet, so a template
		// error is reported even if the files cannot be fetched, and again
		// below against the files the commit would change.
		if err := CheckMessages(u.fileSet, u.target, nil); err != nil {
			tracker.Error(fullName, err)
			return unitResult{err: err}
		}
		// The manifest entry of each file: a directory source's files share
		// the directory's entry, at the position of its first file.
		type entryInfo struct {
			index       int
			description string
		}
		dirEntries := make(map[string]entryInfo)
		for i, file := range u.files {
			if _, ok := dirEntries[file.DirScope]; file.DirScope != "" && !ok {
				dirEntries[file.DirScope] = entryInfo{i, file.Description}
			}
		}
		var out, moves []Change
		var modes *modeLookup // fetched on first use by a file with `executable` set
		for i, file := range u.files {
			updateStatus("fetching file " + file.Path + "...")
			file, err := renderFile(file, fullName)
			if err != nil {
				tracker.Error(fullName, err)
				return unitResult{err: err}
			}
			// create_only: create if missing, skip entirely if exists
			plan := p.planFile
			if file.Reconcile == manifest.ReconcileCreateOnly {
				plan = p.planCreateOnly
			}
			change, err := plan(ctx, u.fileSetName, fullName, file)
			if err == nil && change.Mode != "" {
				if modes == nil {
					modes, err = p.newModeLookup(ctx, fullName)
				}
				if err == nil {
					err = resolveMode(ctx, modes, &change)
				}
			}
			if err != nil {
				// The file's current state is unknown, so skip this repo
				// rather than plan a create over a file that may exist.
				tracker.Error(fullName, err)
				return unitResult{}
			}
			change.Entry, change.EntryIndex, change.Description = file.Path, i, file.Description
			if e, ok := dirEntries[file.DirScope]; ok {
				change.Entry, change.EntryIndex = file.DirScope, e.index
			}
			out = append(out, change)
			if file.MovedFrom != "" {
				moves = append(moves, movedAway(change, file.MovedFrom))
			}
		}
		if err := checkMoves(out, moves); err != nil {
			tracker.Error(fullName, err)
			return unitResult{err: err}
		}
		for _, m := range moves {
			updateStatus("fetching file " + m.Path + "...")
			old, err := p.fetchCurrentFile(ctx, fullName, m.Path)
			if err != nil {
				// Writing the new path alone could leave both files.
				tracker.Error(fullName, err)
				return unitResult{}
			}
			if old.Exists {
				m.Type, m.Current, m.SHA = ChangeDelete, old.Content, old.SHA
			}
			out = append(out, m)
		}
		// Authoritative mode: detect orphaned files in target repo
		allPlannedPaths := make(map[string]bool)
		for _, change := range out {
			allPlannedPaths[change.Path] = true
		}
		authoritativeDirs := make(map[string]bool)
		for _, file := range u.files {
			if file.Reconcile == manifest.ReconcileAuthoritative && file.DirScope != "" {
				authoritativeDirs[file.DirScope] = true
			}
		}
		for dirScope := range authoritativeDirs {
			updateStatus("scanning " + dirScope + "...")
			repoFiles, err := p.fetchDirectoryContents(ctx, fullName, dirScope)
			if errors.Is(err, gh.ErrNotFound) {
				// Directory doesn't exist in repo yet — nothing to delete
				continue
			}
			if err != nil {
				tracker.Error(fullName, fmt.Errorf("list %s: %w", dirScope, err))
				return unitResult{}
			}
			for _, repoFile := range repoFiles {
				if !allPlannedPaths[repoFile] {
					e := dirEntries[dirScope]
					out = append(out, Change{
						Type:        ChangeDelete,
						Target:      fullName,
						Path:        repoFile,
						FileSetID:   u.fileSetName,
						Entry:       dirScope,
						EntryIndex:  e.index,
						Description: e.description,
					})
				}
			}
		}

		// Tag all changes with their FileSet (for apply) and commit strategy (for display)
		for i := range out {
			out[i].FileSet = u.fileSet
			out[i].Via = u.via
		}
		if HasChanges(out) {
			if err := CheckMessages(u.fileSet, u.target, out); err != nil {
				tracker.Error(fullName, err)
				return unitResult{err: err}
			}
		}
		if HasChanges(out) {
			updateStatus("checking whether the repository is archived...")
			isArchived, err := archived.get(ctx, fullName)
			if err != nil {
				tracker.Error(fullName, err)
				return unitResult{}
			}
			for i := range out {
				out[i].Archived = isArchived
			}
		}
		if u.via == manifest.ViaPullRequest && HasChanges(out) {
			empty, err := p.hasNoCommits(ctx, fullName, modes)
			if err != nil {
				tracker.Error(fullName, err)
				return unitResult{}
			}
			if empty {
				PushToEmpty(out, fullName)
			}
		}

		tracker.Done(fullName, SummarizePlan(out))
		return unitResult{changes: out}
	})

	// If canceled, return immediately without surfacing errors.
	if ctx.Err() != nil {
		return nil, nil
	}

	// Flatten in original order; return first error.
	var changes []Change
	for _, r := range results {
		if r.err != nil {
			return nil, r.err
		}
		changes = append(changes, r.changes...)
	}
	return changes, nil
}

// renderFile returns file as it is written to repo: its path and content
// with templates rendered, then its patches applied.
func renderFile(file manifest.FileEntry, repo string) (manifest.FileEntry, error) {
	if HasTemplate(file.Content, file.Vars) || HasTemplate(file.Path, nil) {
		varsCopy := copyVars(file.Vars) // deep copy to avoid data races
		if HasTemplate(file.Path, nil) {
			renderedPath, err := RenderTemplate(file.Path, repo, varsCopy)
			if err != nil {
				return file, fmt.Errorf("template path %s for %s: %w", file.Path, repo, err)
			}
			file.Path = renderedPath
		}
		rendered, err := RenderTemplate(file.Content, repo, varsCopy)
		if err != nil {
			return file, fmt.Errorf("template %s for %s: %w", file.Path, repo, err)
		}
		file.Content = rendered
	}
	if HasTemplate(file.MovedFrom, nil) {
		rendered, err := RenderTemplate(file.MovedFrom, repo, copyVars(file.Vars))
		if err != nil {
			return file, fmt.Errorf("template moved_from %s for %s: %w", file.MovedFrom, repo, err)
		}
		file.MovedFrom = rendered
	}
	if len(file.Patches) > 0 {
		patched, err := ApplyPatches(EnsureTrailingNewline(file.Content), file.Patches)
		if err != nil {
			return file, fmt.Errorf("patch %s for %s: %w", file.Path, repo, err)
		}
		file.Content = patched
	}
	return file, nil
}

// hasNoCommits reports whether repo exists and has no commits, which is how
// apply tells whether it can open a pull request (getHeadSHA). A repository
// that does not exist yet is reported as false: the plan of the repository
// that creates it decides (see infra). modes is reused when it was fetched.
func (p *Processor) hasNoCommits(ctx context.Context, repo string, modes *modeLookup) (bool, error) {
	if modes != nil {
		return modes.empty(), nil
	}
	branch, err := p.defaultBranch(ctx, repo)
	if err != nil {
		if gh.IsRepoNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("read default branch: %w", err)
	}
	return branch == "", nil
}

// fileMode returns the file mode that `executable` asks for, or "" when it is unset.
func fileMode(executable *bool) string {
	switch {
	case executable == nil:
		return ""
	case *executable:
		return ModeExecutable
	default:
		return ModeFile
	}
}

// planCreateOnly handles reconcile: create_only — create if missing, NoOp if exists.
func (p *Processor) planCreateOnly(ctx context.Context, fileSetName, repo string, file manifest.FileEntry) (Change, error) {
	current, err := p.fetchCurrentFile(ctx, repo, file.Path)
	if err != nil {
		return Change{}, err
	}
	if !current.Exists {
		return Change{
			FileSetID:         fileSetName,
			Target:            repo,
			Path:              file.Path,
			Type:              ChangeCreate,
			Desired:           file.Content,
			Mode:              fileMode(file.Executable),
			createOnly:        true,
			createOnlyContent: file.Content,
		}, nil
	}
	return Change{
		FileSetID:         fileSetName,
		Target:            repo,
		Path:              file.Path,
		Type:              ChangeNoOp,
		createOnly:        true,
		createOnlyContent: file.Content,
	}, nil
}

func (p *Processor) planFile(ctx context.Context, fileSetName, repo string, file manifest.FileEntry) (Change, error) {
	current, err := p.fetchCurrentFile(ctx, repo, file.Path)
	if err != nil {
		return Change{}, err
	}
	if !current.Exists {
		return Change{
			FileSetID: fileSetName,
			Target:    repo,
			Path:      file.Path,
			Type:      ChangeCreate,
			Desired:   file.Content,
			Mode:      fileMode(file.Executable),
		}, nil
	}

	// Normalize for comparison (trim trailing newlines)
	currentContent := strings.TrimRight(current.Content, "\n")
	desiredContent := strings.TrimRight(file.Content, "\n")

	if currentContent == desiredContent {
		return Change{
			FileSetID: fileSetName,
			Target:    repo,
			Path:      file.Path,
			Type:      ChangeNoOp,
			Current:   current.Content,
			Desired:   current.Content,
			Mode:      fileMode(file.Executable),
		}, nil
	}

	// Content differs — update
	return Change{
		FileSetID: fileSetName,
		Target:    repo,
		Path:      file.Path,
		Type:      ChangeUpdate,
		Current:   current.Content,
		Desired:   file.Content,
		SHA:       current.SHA,
		Mode:      fileMode(file.Executable),
	}, nil
}

// fetchCurrentFile fetches a file for planning. A 404 means the file does not
// exist yet; any other error is returned, because the file's state is unknown.
func (p *Processor) fetchCurrentFile(ctx context.Context, repo, path string) (*State, error) {
	current, err := p.fetchFileContent(ctx, repo, path)
	if errors.Is(err, gh.ErrNotFound) {
		return &State{Path: path, Exists: false}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", path, err)
	}
	return current, nil
}

func (p *Processor) fetchFileContent(ctx context.Context, repo, path string) (*State, error) {
	out, err := p.runner.Run(ctx, "api", fmt.Sprintf("repos/%s/contents/%s", repo, path))
	if err != nil {
		return &State{Path: path, Exists: false}, err
	}

	var raw struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		SHA      string `json:"sha"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return &State{Path: path, Exists: false}, err
	}

	content := raw.Content
	if raw.Encoding == "base64" {
		decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(content, "\n", ""))
		if err != nil {
			return nil, fmt.Errorf("decode base64 for %s: %w", path, err)
		}
		content = string(decoded)
	}

	return &State{
		Path:    path,
		Content: content,
		SHA:     raw.SHA,
		Exists:  true,
	}, nil
}

// fetchDirectoryContents returns all file paths under a directory in a repo (recursively).
func (p *Processor) fetchDirectoryContents(ctx context.Context, repo, dirPath string) ([]string, error) {
	out, err := p.runner.Run(ctx, "api", fmt.Sprintf("repos/%s/contents/%s", repo, dirPath))
	if err != nil {
		return nil, err
	}

	var items []struct {
		Path string `json:"path"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(out, &items); err != nil {
		return nil, err
	}

	var files []string
	for _, item := range items {
		switch item.Type {
		case "file":
			files = append(files, item.Path)
		case "dir":
			subFiles, err := p.fetchDirectoryContents(ctx, repo, item.Path)
			if err != nil {
				return nil, err
			}
			files = append(files, subFiles...)
		}
	}
	return files, nil
}

// movedAway returns the change for the old path of a file with moved_from,
// planned by the same entry as c: a no-op until the old path is read.
func movedAway(c Change, oldPath string) Change {
	return Change{
		FileSetID:   c.FileSetID,
		Target:      c.Target,
		Path:        oldPath,
		Type:        ChangeNoOp,
		Entry:       c.Entry,
		EntryIndex:  c.EntryIndex,
		Description: c.Description,
		movedAway:   true,
	}
}

// checkMoves returns an error when a FileSet's moved_from, once rendered,
// names a path the same FileSet writes or another of its entries moves
// away: it would delete or keep a file it also declares. Between FileSets
// the same is a conflict (see Conflicts).
func checkMoves(writes, moves []Change) error {
	written := make(map[string]bool, len(writes))
	for _, c := range writes {
		written[c.Path] = true
	}
	moved := make(map[string]bool, len(moves))
	for _, m := range moves {
		switch {
		case written[m.Path]:
			return fmt.Errorf("moved_from %s on %s names a file the same FileSet writes", m.Path, m.Entry)
		case moved[m.Path]:
			return fmt.Errorf("moved_from %s is set on two entries", m.Path)
		}
		moved[m.Path] = true
	}
	return nil
}
