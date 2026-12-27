package importer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// DiffFilesOptions configures file-level import diffing.
type DiffFilesOptions struct {
	FilterRepo string
	Shares     map[string]int // how many files of repositories have each content (countShares)
	OnStatus   func(string)
}

// DiffFiles computes file-level import changes for all matched FileSets.
// It fetches current content from GitHub and compares against local content.
// A file missing on GitHub has no change; any other failure to fetch a file
// is returned, since the file's content on GitHub is unknown.
func DiffFiles(ctx context.Context, runner gh.Runner, fileSets []*manifest.FileDocument, opts DiffFilesOptions) ([]Change, error) {
	var changes []Change

	for _, doc := range fileSets {
		fs := doc.Resource
		for repoIdx, repo := range fs.Spec.Repositories {
			fullName := fs.Metadata.Owner + "/" + repo.Name
			if opts.FilterRepo != "" && fullName != opts.FilterRepo {
				continue
			}

			files, err := fs.FilesFor(repo)
			if err != nil {
				return nil, err
			}

			for _, file := range files {
				if opts.OnStatus != nil {
					opts.OnStatus("fetching file " + file.Path + "...")
				}
				meta := importEntryContext{
					Doc:       doc,
					RepoIndex: repoIdx,
					Repo:      repo,
					RepoCount: len(fs.Spec.Repositories),
				}
				meta.Shares = opts.Shares[contentID(doc, repoIdx, file)]
				change, err := planImportEntry(ctx, runner, fullName, file, meta)
				if err != nil {
					return nil, err
				}
				changes = append(changes, change)
			}
		}
	}

	return changes, nil
}

// countShares counts how many files of repositories have each content, by
// contentID. An entry of a FileSet counts once for every repository that
// receives it, so writing content counted more than once changes files other
// than the imported one.
func countShares(fileSets []*manifest.FileDocument) (map[string]int, error) {
	counts := make(map[string]int)
	for _, doc := range fileSets {
		for i, repo := range doc.Resource.Spec.Repositories {
			files, err := doc.Resource.FilesFor(repo)
			if err != nil {
				return nil, err
			}
			for _, file := range files {
				if id := contentID(doc, i, file); id != "" {
					counts[id]++
				}
			}
		}
	}
	return counts, nil
}

// contentID identifies the place the content of file is written in: a local
// file, or the content of an entry of the manifest. It is empty for a remote
// source.
func contentID(doc *manifest.FileDocument, repoIndex int, file manifest.FileEntry) string {
	if isRemote(file) {
		return ""
	}
	if file.OriginalSource != "" {
		if abs, err := filepath.Abs(file.OriginalSource); err == nil {
			return abs
		}
		return file.OriginalSource
	}
	return fmt.Sprintf("%s#%d%s", doc.SourcePath, doc.DocIndex, contentYAMLPath(doc, repoIndex, file))
}

// contentYAMLPath returns the YAML path of the inline content of file. An
// override without content of its own has that of the entry it overrides.
func contentYAMLPath(doc *manifest.FileDocument, repoIndex int, file manifest.FileEntry) string {
	entry := entryYAMLPath(file, repoIndex)
	if file.Origin.Override {
		for _, o := range doc.Resource.Spec.Repositories[repoIndex].Overrides {
			if o.Origin.Index != file.Origin.Index || o.Content != "" {
				continue
			}
			for _, f := range doc.Resource.Spec.Files {
				if f.Path == file.Path {
					entry = entryYAMLPath(f, repoIndex)
				}
			}
		}
	}
	return entry + ".content"
}

func isRemote(file manifest.FileEntry) bool {
	return strings.HasPrefix(file.Source, "github://")
}

type importEntryContext struct {
	Doc       *manifest.FileDocument
	RepoIndex int
	Repo      manifest.FileSetRepository
	RepoCount int
	Shares    int // how many files of repositories have the same content
}

// planImportEntry determines the suggested write mode, supported write modes, and
// diff contents for a single file entry. It returns an error only when the
// file could not be fetched for a reason other than not existing.
//
// Everything is compared as plan does, after templates and patches: Current
// is what gh-infra would deliver, and Desired is what GitHub has.
func planImportEntry(ctx context.Context, runner gh.Runner, fullName string, file manifest.FileEntry, meta importEntryContext) (Change, error) {
	change := Change{
		Target:             fullName,
		Path:               file.Path,
		Type:               fileset.ChangeNoOp,
		CreateOnly:         file.Reconcile == manifest.ReconcileCreateOnly,
		HasExistingPatches: len(file.Patches) > 0,
	}
	shared := meta.Shares > 1
	sourceBacked := file.OriginalSource != "" && !isRemote(file)

	// Populate write target info upfront so it's available even for skipped entries.
	if !isRemote(file) {
		change.ContentID = contentID(meta.Doc, meta.RepoIndex, file)
		if sourceBacked {
			change.LocalTarget = file.OriginalSource
		} else {
			change.ManifestPath = meta.Doc.SourcePath
			change.DocIndex = meta.Doc.DocIndex
			change.YAMLPath = contentYAMLPath(meta.Doc, meta.RepoIndex, file)
		}
		if shared {
			change.Warnings = append(change.Warnings, fmt.Sprintf("shared content: write changes %d files", meta.Shares))
		}
	}

	unpatched := file
	unpatched.Patches = nil
	rendered, err := fileset.RenderFile(unpatched, fullName)
	if err != nil {
		setWriteMetadata(&change, WriteSkip)
		change.Reason = "cannot render the template"
		return change, nil
	}
	change.Path = rendered.Path
	if err := manifest.CheckFilePath(rendered.Path); err != nil {
		setWriteMetadata(&change, WriteSkip)
		change.Reason = "path " + err.Error()
		change.Unwritable = true
		return change, nil
	}

	if isRemote(file) {
		setWriteMetadata(&change, WriteSkip)
		change.Reason = "remote source (github://)"
		return change, nil
	}

	patchSupported := false
	if len(file.Patches) > 0 || sourceBacked || shared {
		patchSupported = configurePatchTarget(&change, file, meta)
	}
	if len(file.Patches) > 0 && !patchSupported {
		setWriteMetadata(&change, WriteSkip)
		change.Reason = "expanded from directory source"
		return change, nil
	}
	write := WriteInline
	if sourceBacked {
		write = WriteSource
	}
	modes := []WriteMode{write}
	suggested := write
	if patchSupported {
		modes = append(modes, WritePatch)
		if len(file.Patches) > 0 || shared {
			suggested = WritePatch
		}
	}
	setWriteMetadata(&change, suggested, modes...)
	if shared && !patchSupported {
		// Without a patch, writing would change the files of others, so
		// it is left to the user to choose.
		change.DefaultSkipReason = "shared source of a directory"
	}

	// Fetch current content from GitHub
	remote, err := fetchFileContent(ctx, runner, fullName, rendered.Path)
	if errors.Is(err, gh.ErrNotFound) {
		// File doesn't exist on GitHub — nothing to import
		return change, nil
	}
	if err != nil {
		return change, fmt.Errorf("fetch %s from %s: %w", rendered.Path, fullName, err)
	}

	skip := func(reason string) (Change, error) {
		setWriteMetadata(&change, WriteSkip)
		change.Type = fileset.ChangeNoOp
		change.Reason = reason
		change.Unwritable = true
		return change, nil
	}

	current := rendered.Content
	if len(file.Patches) > 0 {
		current, err = fileset.ApplyPatches(fileset.EnsureTrailingNewline(current), file.Patches)
		if err != nil {
			line, _, _ := strings.Cut(err.Error(), "\n")
			return skip("cannot apply existing patches: " + line)
		}
	}
	change.Current, change.WriteCurrent, change.PatchCurrent = current, current, current
	change.Desired = remote
	change.UpdateTypeForMode(suggested)
	if change.Type == fileset.ChangeNoOp {
		return change, nil
	}

	// What each mode writes, and why a mode is not possible.
	reasons := map[WriteMode]string{}
	if source, reason := writableSource(file, fullName, remote); reason == "" {
		change.WriteDesired = source
	} else {
		reasons[write] = reason
	}
	// An override cannot remove patches of the entry it overrides, which
	// apply again when its own are gone.
	basePatches := file.BaseHasPatches
	if len(file.Patches) > 0 {
		if file.Origin.Override && basePatches {
			reasons[write] = "the patches of files cannot be removed by an override"
		} else {
			change.StalePatches = entryYAMLPath(file, meta.RepoIndex) + ".patches"
			// The other repositories may have content of their own and
			// still get the patches of the entry.
			if !shared && !file.Origin.Override && meta.RepoCount > 1 {
				change.Warnings = append(change.Warnings, fmt.Sprintf("shared patches: write removes them for %d repositories", meta.RepoCount))
			}
		}
	}
	if patchSupported {
		patch, err := fileset.GeneratePatch(rendered.Content, remote, rendered.Path)
		switch {
		case err != nil:
			line, _, _ := strings.Cut(err.Error(), "\n")
			reasons[WritePatch] = "patch generation failed: " + line
		case patch == "" && (change.PatchOverride != nil || file.Origin.Override && basePatches):
			return skip("the patches of files cannot be removed by an override")
		}
		change.PatchContent = patch
	}
	dropModes(&change, reasons)
	return change, nil
}

// writableSource returns the source that is delivered to repo as remote, or
// the reason why there is none.
func writableSource(file manifest.FileEntry, repo, remote string) (source, reason string) {
	const notReversible = "cannot safely write back to template"
	source = remote
	if fileset.HasTemplate(file.Content, nil) {
		trace, ok := prepareTemplateReverse(file.Content, repo, file.Vars)
		if !ok {
			return "", notReversible
		}
		if source, ok = reverseRenderedTemplate(trace, remote); !ok {
			return "", notReversible
		}
	}
	if fileset.HasTemplate(source, nil) {
		back, err := fileset.RenderTemplate(source, repo, file.Vars)
		if err != nil || back != remote {
			return "", "the content on GitHub has <% in it, which would be read as a template"
		}
	}
	return source, ""
}

// configurePatchTarget sets where a patch for file is written: the patches
// of the entry it comes from. The patches of an entry of spec.files apply to
// every repository of the FileSet, so when there are others, an override of
// this repository is added instead. A file of a directory has none, since
// the patches of a directory entry apply to each of its files.
func configurePatchTarget(change *Change, file manifest.FileEntry, meta importEntryContext) bool {
	if file.Origin.Dir {
		return false
	}
	change.ManifestPath = meta.Doc.SourcePath
	change.DocIndex = meta.Doc.DocIndex
	change.PatchYAMLPath = entryYAMLPath(file, meta.RepoIndex)
	if !file.Origin.Override && meta.RepoCount > 1 {
		change.PatchYAMLPath = fmt.Sprintf("$.spec.repositories[%d]", meta.RepoIndex)
		change.PatchOverride = &PatchOverride{
			Repo:         meta.Repo.Name,
			Path:         file.Path,
			HasOverrides: len(meta.Repo.Overrides) > 0,
		}
	}

	entryCopy := file
	change.PatchEntry = &entryCopy
	return true
}

func setWriteMetadata(change *Change, suggested WriteMode, available ...WriteMode) {
	change.WriteMode = suggested
	change.SuggestedWriteMode = suggested
	change.AvailableModes = append([]WriteMode(nil), available...)
}

// entryYAMLPath returns the YAML path of the entry file is written in: an
// entry of spec.files, or of the repository's overrides.
func entryYAMLPath(file manifest.FileEntry, repoIndex int) string {
	if file.Origin.Override {
		return fmt.Sprintf("$.spec.repositories[%d].overrides[%d]", repoIndex, file.Origin.Index)
	}
	return fmt.Sprintf("$.spec.files[%d]", file.Origin.Index)
}

// fetchFileContent fetches a file's content from GitHub via the Contents API.
func fetchFileContent(ctx context.Context, runner gh.Runner, repo, path string) (string, error) {
	if runner == nil {
		return "", fmt.Errorf("no runner available")
	}
	out, err := runner.Run(ctx, "api", fmt.Sprintf("repos/%s/contents/%s", repo, path))
	if err != nil {
		return "", err
	}

	var raw struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return "", err
	}

	content := raw.Content
	if raw.Encoding == "base64" {
		decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(content, "\n", ""))
		if err != nil {
			return "", fmt.Errorf("decode base64 for %s: %w", path, err)
		}
		content = string(decoded)
	}

	return content, nil
}
