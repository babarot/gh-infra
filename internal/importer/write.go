package importer

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"

	yaml "github.com/babarot/go-yaml/v2"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/yamledit"
)

type editKind string

const (
	editSet        editKind = "set"
	editSetLiteral editKind = "set_literal"
	editMerge      editKind = "merge"
	editDelete     editKind = "delete"
)

type editOp struct {
	kind     editKind
	docIndex int
	path     string
	value    any
}

// WriteResult is what Write wrote: manifest files (including inline content
// and patches written into them) and local source files.
type WriteResult struct {
	Manifests   int
	Sources     int
	FileChanges int // file changes written (source, inline or patch)
}

// Wrote reports whether anything was written.
func (w WriteResult) Wrote() bool { return w.Manifests+w.Sources > 0 }

// Write writes the planned changes to disk.
// It applies manifest edits (repo spec patches) and file changes. Every edit
// is made before the first file is written, so an edit that fails leaves the
// files as they were.
func Write(plan *Result) (WriteResult, error) {
	sources := map[string]string{}
	var written WriteResult
	if err := checkSharedWrites(plan.FileChanges); err != nil {
		return WriteResult{}, err
	}

	// Overrides are added first: content written before them could end the
	// document, where it reads without its last line break (see patchText)
	// until something is added after it.
	changes := slices.Clone(plan.FileChanges)
	slices.SortStableFunc(changes, func(a, b Change) int {
		return cmp.Compare(addsOverride(b), addsOverride(a))
	})
	for _, c := range changes {
		mode := c.EffectiveWriteMode()
		if err := c.ValidateWriteMode(); err != nil {
			return WriteResult{}, err
		}
		if c.Type != fileset.ChangeUpdate || mode == WriteSkip {
			continue
		}
		written.FileChanges++
		if mode == WriteSource {
			sources[c.LocalTarget] = c.contentToWrite()
			if c.StalePatches == "" {
				continue
			}
		}

		// The manifest may already be patched by repo edits.
		data, ok := plan.ManifestEdits[c.ManifestPath]
		if !ok {
			var err error
			data, err = os.ReadFile(c.ManifestPath)
			if err != nil {
				return WriteResult{}, fmt.Errorf("read manifest for %s edit %s: %w", mode, c.ManifestPath, err)
			}
		}
		updated, err := editManifest(data, c, mode)
		if err != nil {
			return WriteResult{}, fmt.Errorf("%s edit of %s in %s: %w", mode, c.Path, c.ManifestPath, err)
		}
		plan.ManifestEdits[c.ManifestPath] = updated
	}

	for path, data := range plan.ManifestEdits {
		if err := os.WriteFile(path, data, 0644); err != nil {
			return WriteResult{}, fmt.Errorf("write manifest %s: %w", path, err)
		}
		written.Manifests++
	}
	written.Sources = len(sources)
	for path, content := range sources {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			return WriteResult{}, fmt.Errorf("write source %s: %w", path, err)
		}
	}
	return written, nil
}

func addsOverride(c Change) int {
	if c.EffectiveWriteMode() == WritePatch && c.PatchOverride != nil {
		return 1
	}
	return 0
}

// checkSharedWrites refuses choices that undo each other: writing content
// that another change writes otherwise, or that another change patches as it
// was before. The defaults never do this, since shared content is patched.
func checkSharedWrites(changes []Change) error {
	writes := map[string]Change{}
	for _, patches := range []bool{false, true} {
		for _, c := range changes {
			mode := c.EffectiveWriteMode()
			if c.Type != fileset.ChangeUpdate || mode == WriteSkip || c.ContentID == "" || patches != (mode == WritePatch) {
				continue
			}
			first, ok := writes[c.ContentID]
			switch {
			case !ok && !patches:
				writes[c.ContentID] = c
			case ok && (patches || first.contentToWrite() != c.contentToWrite()):
				return fmt.Errorf("%s of %s and %s of %s share their content, and write for %s changes it for both: choose write for one of them and skip for the other, then import again", first.Path, first.Target, c.Path, c.Target, first.Target)
			}
		}
	}
	return nil
}

// editManifest returns the manifest data with c written into it: its content
// (WriteInline) or its patches (WritePatch). Writing the content, there or
// to a source (WriteSource), removes the patches it already has applied.
func editManifest(data []byte, c Change, mode WriteMode) ([]byte, error) {
	if mode == WritePatch {
		if c.PatchEntry == nil {
			return nil, fmt.Errorf("WritePatch for %s but PatchEntry is nil", c.Path)
		}
		return applyPatchChange(data, c)
	}
	var ops []editOp
	if mode == WriteInline {
		ops = append(ops, editOp{
			kind:     editSetLiteral,
			docIndex: c.DocIndex,
			path:     c.YAMLPath,
			value:    c.contentToWrite(),
		})
	}
	if c.StalePatches != "" {
		ops = append(ops, editOp{kind: editDelete, docIndex: c.DocIndex, path: c.StalePatches})
	}
	return applyEditOps(data, ops)
}

// dropUnwritableModes takes away the write modes whose edit of the manifest
// cannot be made, so that the plan says it before anything is confirmed.
// A change that loses its suggested mode is skipped unless the user picks
// another one.
func dropUnwritableModes(changes []Change, manifests map[string][]byte) {
	for i := range changes {
		c := &changes[i]
		if c.Type != fileset.ChangeUpdate {
			continue
		}
		reasons := map[WriteMode]string{}
		for _, mode := range c.AvailableModes {
			if mode == WriteSource && c.StalePatches == "" {
				continue
			}
			if _, err := editManifest(manifests[c.ManifestPath], *c, mode); err != nil {
				reasons[mode] = unwritableReason(mode, err)
			}
		}
		dropModes(c, reasons)
	}
}

// dropModes takes away the write modes that reasons has. A change that loses
// its suggested mode is skipped unless the user picks another one.
func dropModes(c *Change, reasons map[WriteMode]string) {
	var left []WriteMode
	for _, mode := range c.AvailableModes {
		if _, dropped := reasons[mode]; !dropped {
			left = append(left, mode)
		}
	}
	reason, dropped := reasons[c.SuggestedWriteMode]
	if !dropped {
		c.AvailableModes = left
		return
	}
	if len(left) > 0 {
		setWriteMetadata(c, left[0], left...)
		c.UpdateTypeForMode(left[0])
		c.DefaultSkipReason = reason
		if c.Type == fileset.ChangeUpdate {
			return
		}
	}
	setWriteMetadata(c, WriteSkip)
	c.Type = fileset.ChangeNoOp
	c.Reason = reason
	c.Unwritable = true
}

func unwritableReason(mode WriteMode, err error) string {
	what := "the content"
	if mode == WritePatch {
		what = "the patch"
	}
	return what + " could not be written to the manifest: " + editReason(err)
}

func applyPatchChange(data []byte, c Change) ([]byte, error) {
	if c.PatchOverride != nil {
		return addPatchOverride(data, c)
	}
	ops, err := patchEditOps(data, c)
	if err != nil {
		return nil, err
	}
	return applyEditOps(data, ops)
}

// patchText returns patch as it is written into the manifest data. The
// manifest parser reads a block scalar that ends a document without its last
// line break when another document follows. In a file of several documents the
// patch is written without it, which means the same (fileset.ApplyPatches),
// so that it reads the same when something is added after it.
func patchText(data []byte, patch string) string {
	if bytes.Contains(data, []byte("\n---")) {
		return strings.TrimSuffix(patch, "\n")
	}
	return patch
}

// addPatchOverride adds an override with the patch to the repository, which
// spec.repositories may list by its name alone.
func addPatchOverride(data []byte, c Change) ([]byte, error) {
	repoPath, o := c.PatchYAMLPath, c.PatchOverride
	overridesPath := repoPath + ".overrides"
	index := 0
	for {
		exists, err := yamledit.Exists(data, c.DocIndex, fmt.Sprintf("%s[%d]", overridesPath, index))
		if err != nil {
			return nil, err
		}
		if !exists {
			break
		}
		index++
	}
	if index == 0 && o.HasOverrides {
		return nil, &yamledit.EditError{Path: repoPath, DocIndex: c.DocIndex,
			Reason: strings.TrimPrefix(overridesPath, "$.") + " is not a plain list"}
	}
	override := yaml.MapSlice{{Key: "path", Value: o.Path}, {Key: "patches", Value: []string{""}}} // written below
	named, err := yamledit.Exists(data, c.DocIndex, repoPath+".name")
	if err != nil {
		return nil, err
	}
	switch {
	case index > 0:
		data, err = yamledit.Append(data, c.DocIndex, overridesPath, override)
	case named:
		data, err = yamledit.Merge(data, c.DocIndex, repoPath, yaml.MapSlice{{Key: "overrides", Value: []any{override}}})
	default:
		data, err = yamledit.Set(data, c.DocIndex, repoPath, yaml.MapSlice{{Key: "name", Value: o.Repo}, {Key: "overrides", Value: []any{override}}})
	}
	if err != nil {
		return nil, err
	}
	return yamledit.SetLiteral(data, c.DocIndex, fmt.Sprintf("%s[%d].patches[0]", overridesPath, index), patchText(data, c.PatchContent))
}

func patchEditOps(data []byte, c Change) ([]editOp, error) {
	basePath := c.PatchYAMLPath
	if basePath == "" {
		basePath = c.YAMLPath
	}
	patchesPath := basePath + ".patches"

	if c.PatchContent == "" {
		return []editOp{{
			kind:     editDelete,
			docIndex: c.DocIndex,
			path:     patchesPath,
		}}, nil
	}

	exists, err := yamledit.Exists(data, c.DocIndex, patchesPath)
	if err != nil {
		return nil, err
	}

	var ops []editOp
	if exists {
		ops = append(ops, editOp{
			kind:     editSet,
			docIndex: c.DocIndex,
			path:     patchesPath,
			value:    []string{""}, // written below
		})
	} else {
		ops = append(ops, editOp{
			kind:     editMerge,
			docIndex: c.DocIndex,
			path:     basePath,
			value: map[string]any{
				"patches": []string{""}, // written below
			},
		})
	}

	patchContentPath := patchesPath + "[0]"
	ops = append(ops, editOp{
		kind:     editSetLiteral,
		docIndex: c.DocIndex,
		path:     patchContentPath,
		value:    patchText(data, c.PatchContent),
	})
	return ops, nil
}

func applyEditOps(data []byte, ops []editOp) ([]byte, error) {
	var err error
	updated := data
	for _, op := range ops {
		switch op.kind {
		case editSet:
			updated, err = yamledit.Set(updated, op.docIndex, op.path, op.value)
		case editSetLiteral:
			content, ok := op.value.(string)
			if !ok {
				return nil, fmt.Errorf("edit %s at %s requires string value", op.kind, op.path)
			}
			updated, err = yamledit.SetLiteral(updated, op.docIndex, op.path, content)
		case editMerge:
			updated, err = yamledit.Merge(updated, op.docIndex, op.path, op.value)
		case editDelete:
			updated, err = yamledit.Delete(updated, op.docIndex, op.path)
		default:
			return nil, fmt.Errorf("unknown edit op kind %q", op.kind)
		}
		if err != nil {
			return nil, err
		}
	}
	return updated, nil
}
