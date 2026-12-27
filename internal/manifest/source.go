package manifest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const githubScheme = "github://"

// SourceResolver resolves file sources (local files, directories, GitHub URLs).
type SourceResolver struct {
	// RunGH executes a gh CLI command and returns stdout.
	// Set by the caller to avoid importing the gh package.
	RunGH func(ctx context.Context, args ...string) ([]byte, error)

	skipRemote bool // leave github:// sources unresolved (ParseOptions.SkipRemoteSources)
}

// NewSourceResolver creates a SourceResolver that delegates gh CLI calls to the given function.
func NewSourceResolver(runGH func(ctx context.Context, args ...string) ([]byte, error)) *SourceResolver {
	return &SourceResolver{RunGH: runGH}
}

// ResolveFiles expands source references in FileSet entries.
func (r *SourceResolver) ResolveFiles(ctx context.Context, files []FileEntry, yamlDir string) ([]FileEntry, error) {
	var resolved []FileEntry
	for _, entry := range files {
		// Resolve patch file paths to their contents before propagating
		patches, err := resolvePatches(entry.Patches, yamlDir)
		if err != nil {
			return nil, fmt.Errorf("resolve patches for %s: %w", entry.Path, err)
		}
		if entry.Source == "" {
			entry.Patches = patches
			resolved = append(resolved, entry)
			continue
		}

		if strings.HasPrefix(entry.Source, githubScheme) {
			if r.skipRemote {
				resolved = append(resolved, entry)
				continue
			}
			entries, err := r.resolveGitHub(ctx, entry.Source, entry.Path)
			if err != nil {
				return nil, fmt.Errorf("resolve %s: %w", entry.Source, err)
			}
			if len(entries) == 0 {
				return nil, fmt.Errorf("%s: source %s has no files", entry.Path, entry.Source)
			}
			// Preserve metadata from the original entry
			isDir := len(entries) > 1 || strings.HasSuffix(entry.Source, "/")
			if isDir && entry.MovedFrom != "" {
				return nil, fmt.Errorf("%s: moved_from applies to a single file, not a directory source", entry.Path)
			}
			for i := range entries {
				entries[i].Vars = entry.Vars
				entries[i].Patches = patches
				entries[i].Reconcile = entry.Reconcile
				entries[i].MovedFrom = entry.MovedFrom
				entries[i].Executable = entry.Executable
				entries[i].Description = entry.Description
				entries[i].Source = entry.Source
				entries[i].Origin = entry.Origin
				if isDir {
					entries[i].DirScope = entry.Path
					entries[i].Origin.Dir = true
				}
			}
			resolved = append(resolved, entries...)
		} else {
			entries, err := resolveLocal(entry.Source, entry.Path, yamlDir)
			if err != nil {
				return nil, fmt.Errorf("resolve %s: %w", entry.Source, err)
			}
			if len(entries) == 0 {
				return nil, fmt.Errorf("%s: source %s has no files", entry.Path, entry.Source)
			}
			// Preserve metadata from the original entry
			isDir := len(entries) > 1 || strings.HasSuffix(entry.Source, "/")
			if isDir && entry.MovedFrom != "" {
				return nil, fmt.Errorf("%s: moved_from applies to a single file, not a directory source", entry.Path)
			}
			for i := range entries {
				entries[i].Vars = entry.Vars
				entries[i].Patches = patches
				entries[i].Reconcile = entry.Reconcile
				entries[i].MovedFrom = entry.MovedFrom
				entries[i].Executable = entry.Executable
				entries[i].Description = entry.Description
				entries[i].Source = entry.Source
				entries[i].Origin = entry.Origin
				if isDir {
					entries[i].DirScope = entry.Path
					entries[i].Origin.Dir = true
				}
			}
			resolved = append(resolved, entries...)
		}
	}
	// Check for duplicate paths after source expansion
	if err := checkDuplicatePaths(resolved); err != nil {
		return nil, err
	}
	return resolved, nil
}

// checkDuplicatePaths returns an error if any file path appears more than once.
// This catches overlapping source directories (e.g. ".github" and ".github/workflows/").
func checkDuplicatePaths(files []FileEntry) error {
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		if seen[f.Path] {
			return fmt.Errorf("duplicate file path %q (check for overlapping source directories)", f.Path)
		}
		seen[f.Path] = true
	}
	return nil
}

// resolveLocal handles local file and directory sources.
func resolveLocal(source, destPath, yamlDir string) ([]FileEntry, error) {
	srcPath := source
	if !filepath.IsAbs(srcPath) {
		srcPath = filepath.Join(yamlDir, srcPath)
	}
	info, err := os.Stat(srcPath)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return expandDir(srcPath, destPath)
	}
	content, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, err
	}
	return []FileEntry{{Path: destPath, Content: string(content), OriginalSource: srcPath}}, nil
}

// parseGitHubSource parses "github://owner/repo/path@ref" into components.
func parseGitHubSource(source string) (owner, repo, path, ref string, err error) {
	s := strings.TrimPrefix(source, githubScheme)

	// Split off @ref if present
	ref = "" // default branch
	if idx := strings.LastIndex(s, "@"); idx != -1 {
		ref = s[idx+1:]
		s = s[:idx]
	}

	parts := strings.SplitN(s, "/", 3)
	if len(parts) < 2 {
		return "", "", "", "", fmt.Errorf("invalid github source %q (expected github://owner/repo/path)", source)
	}
	owner = parts[0]
	repo = parts[1]
	if len(parts) == 3 {
		path = parts[2]
	}
	return owner, repo, path, ref, nil
}

// resolveGitHub fetches file(s) from a GitHub repository via Contents API.
func (r *SourceResolver) resolveGitHub(ctx context.Context, source, destPath string) ([]FileEntry, error) {
	if r.RunGH == nil {
		return nil, fmt.Errorf("GitHub source %q requires gh CLI", source)
	}

	owner, repo, path, ref, err := parseGitHubSource(source)
	if err != nil {
		return nil, err
	}

	isDir := strings.HasSuffix(path, "/")
	path = strings.TrimSuffix(path, "/")

	endpoint := fmt.Sprintf("repos/%s/%s/contents/%s", owner, repo, path)
	if ref != "" {
		endpoint += "?ref=" + ref
	}

	out, err := r.RunGH(ctx, "api", endpoint)
	if err != nil {
		return nil, fmt.Errorf("fetch %s/%s/%s: %w", owner, repo, path, err)
	}

	if isDir {
		return r.resolveGitHubDir(ctx, out, owner, repo, path, ref, destPath)
	}
	return r.resolveGitHubFile(out, destPath)
}

// resolveGitHubFile parses a single file response from Contents API.
func (r *SourceResolver) resolveGitHubFile(data []byte, destPath string) ([]FileEntry, error) {
	var file struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("parse file response: %w", err)
	}
	content := file.Content
	if file.Encoding == "base64" {
		decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(content, "\n", ""))
		if err != nil {
			return nil, fmt.Errorf("decode base64: %w", err)
		}
		content = string(decoded)
	}
	return []FileEntry{{Path: destPath, Content: content}}, nil
}

// resolveGitHubDir lists a directory and fetches each file.
func (r *SourceResolver) resolveGitHubDir(ctx context.Context, data []byte, owner, repo, dirPath, ref, destPrefix string) ([]FileEntry, error) {
	var items []struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Type string `json:"type"` // "file" or "dir"
	}
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("parse directory response: %w", err)
	}

	var entries []FileEntry
	for _, item := range items {
		rel, _ := filepath.Rel(dirPath, item.Path)
		destPath := filepath.ToSlash(filepath.Join(destPrefix, rel))

		if item.Type == "dir" {
			// Recurse into subdirectory
			subSource := fmt.Sprintf("%s%s/%s/%s/", githubScheme, owner, repo, item.Path)
			if ref != "" {
				subSource = fmt.Sprintf("%s%s/%s/%s/@%s", githubScheme, owner, repo, item.Path, ref)
			}
			subEntries, err := r.resolveGitHub(ctx, subSource, destPath)
			if err != nil {
				return nil, err
			}
			entries = append(entries, subEntries...)
		} else {
			// Fetch file content
			endpoint := fmt.Sprintf("repos/%s/%s/contents/%s", owner, repo, item.Path)
			if ref != "" {
				endpoint += "?ref=" + ref
			}
			out, err := r.RunGH(ctx, "api", endpoint)
			if err != nil {
				return nil, fmt.Errorf("fetch %s: %w", item.Path, err)
			}
			fileEntries, err := r.resolveGitHubFile(out, destPath)
			if err != nil {
				return nil, err
			}
			entries = append(entries, fileEntries...)
		}
	}
	return entries, nil
}

// resolvePatches resolves patch entries: file paths are read from disk,
// inline strings (containing newlines) are kept as-is.
func resolvePatches(patches []string, yamlDir string) ([]string, error) {
	if len(patches) == 0 {
		return patches, nil // [] in an override drops the patches of the entry
	}
	resolved := make([]string, 0, len(patches))
	for i, p := range patches {
		if strings.ContainsRune(p, '\n') {
			// Inline patch content
			resolved = append(resolved, p)
			continue
		}
		// File path — resolve relative to YAML directory
		patchPath := p
		if !filepath.IsAbs(patchPath) {
			patchPath = filepath.Join(yamlDir, patchPath)
		}
		content, err := os.ReadFile(patchPath)
		if err != nil {
			return nil, fmt.Errorf("patches[%d]: %w", i, err)
		}
		resolved = append(resolved, string(content))
	}
	return resolved, nil
}
