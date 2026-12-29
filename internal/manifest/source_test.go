package manifest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
)

func TestParseGitHubSource(t *testing.T) {
	tests := []struct {
		name      string
		source    string
		wantOwner string
		wantRepo  string
		wantPath  string
		wantRef   string
		wantErr   bool
	}{
		{
			name:      "full path with ref",
			source:    "github://octocat/hello-world/src/main.go@v1.0",
			wantOwner: "octocat",
			wantRepo:  "hello-world",
			wantPath:  "src/main.go",
			wantRef:   "v1.0",
		},
		{
			name:      "full path without ref",
			source:    "github://octocat/hello-world/src/main.go",
			wantOwner: "octocat",
			wantRepo:  "hello-world",
			wantPath:  "src/main.go",
			wantRef:   "",
		},
		{
			name:      "repo only no path",
			source:    "github://octocat/hello-world",
			wantOwner: "octocat",
			wantRepo:  "hello-world",
			wantPath:  "",
			wantRef:   "",
		},
		{
			name:      "repo with ref no path",
			source:    "github://octocat/hello-world@main",
			wantOwner: "octocat",
			wantRepo:  "hello-world",
			wantPath:  "",
			wantRef:   "main",
		},
		{
			name:      "nested path with ref",
			source:    "github://org/repo/deep/nested/path/file.txt@feature-branch",
			wantOwner: "org",
			wantRepo:  "repo",
			wantPath:  "deep/nested/path/file.txt",
			wantRef:   "feature-branch",
		},
		{
			name:    "invalid source missing repo",
			source:  "github://octocat",
			wantErr: true,
		},
		{
			name:    "invalid source empty",
			source:  "github://",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			owner, repo, path, ref, err := parseGitHubSource(tt.source)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if owner != tt.wantOwner {
				t.Errorf("owner: got %q, want %q", owner, tt.wantOwner)
			}
			if repo != tt.wantRepo {
				t.Errorf("repo: got %q, want %q", repo, tt.wantRepo)
			}
			if path != tt.wantPath {
				t.Errorf("path: got %q, want %q", path, tt.wantPath)
			}
			if ref != tt.wantRef {
				t.Errorf("ref: got %q, want %q", ref, tt.wantRef)
			}
		})
	}
}

func TestResolveGitHub_NilRunGH(t *testing.T) {
	r := &SourceResolver{RunGH: nil}
	_, err := r.resolveGitHub(context.Background(), "github://owner/repo/file.txt", "dest.txt")
	if err == nil {
		t.Fatal("expected error when RunGH is nil")
	}
}

func TestResolveGitHub_SingleFile(t *testing.T) {
	content := "file content"
	encoded := base64.StdEncoding.EncodeToString([]byte(content))
	fileResp, _ := json.Marshal(struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}{
		Content:  encoded,
		Encoding: "base64",
	})

	r := &SourceResolver{
		RunGH: func(_ context.Context, args ...string) ([]byte, error) {
			return fileResp, nil
		},
	}

	entries, err := r.resolveGitHub(context.Background(), "github://owner/repo/path/file.go", "dest/file.go")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	if entries[0].Content != content {
		t.Errorf("content: got %q, want %q", entries[0].Content, content)
	}
}

func TestResolveGitHub_WithRef(t *testing.T) {
	var calledEndpoint string
	r := &SourceResolver{
		RunGH: func(_ context.Context, args ...string) ([]byte, error) {
			calledEndpoint = args[1]
			resp, _ := json.Marshal(struct {
				Content  string `json:"content"`
				Encoding string `json:"encoding"`
			}{
				Content:  base64.StdEncoding.EncodeToString([]byte("content")),
				Encoding: "base64",
			})
			return resp, nil
		},
	}

	_, err := r.resolveGitHub(context.Background(), "github://owner/repo/file.go@v2.0", "dest.go")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calledEndpoint != "repos/owner/repo/contents/file.go?ref=v2.0" {
		t.Errorf("endpoint: got %q, want %q", calledEndpoint, "repos/owner/repo/contents/file.go?ref=v2.0")
	}
}

func TestResolveGitHub_APIError(t *testing.T) {
	r := &SourceResolver{
		RunGH: func(_ context.Context, args ...string) ([]byte, error) {
			return nil, fmt.Errorf("API error: not found")
		},
	}

	_, err := r.resolveGitHub(context.Background(), "github://owner/repo/missing.go", "dest.go")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestResolveGitHubDir(t *testing.T) {
	fileContent := "package main"
	encodedContent := base64.StdEncoding.EncodeToString([]byte(fileContent))

	dirResp, _ := json.Marshal([]struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Type string `json:"type"`
	}{
		{Name: "main.go", Path: "src/main.go", Type: "file"},
		{Name: "util.go", Path: "src/util.go", Type: "file"},
	})

	fileResp, _ := json.Marshal(struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}{
		Content:  encodedContent,
		Encoding: "base64",
	})

	r := &SourceResolver{
		RunGH: func(_ context.Context, args ...string) ([]byte, error) {
			return fileResp, nil
		},
	}

	entries, err := r.resolveGitHubDir(context.Background(), dirResp, "owner", "repo", "src", "", "dest")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	if entries[0].Path != "dest/main.go" {
		t.Errorf("entry[0] path: got %q, want %q", entries[0].Path, "dest/main.go")
	}
	if entries[1].Path != "dest/util.go" {
		t.Errorf("entry[1] path: got %q, want %q", entries[1].Path, "dest/util.go")
	}
	if entries[0].Content != fileContent {
		t.Errorf("entry[0] content: got %q, want %q", entries[0].Content, fileContent)
	}
}

func TestResolveGitHubDir_InvalidJSON(t *testing.T) {
	r := &SourceResolver{}
	_, err := r.resolveGitHubDir(context.Background(), []byte("not json"), "o", "r", "p", "", "d")
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestResolveLocal_File(t *testing.T) {
	dir := t.TempDir()
	content := "local file content\n"
	if err := os.WriteFile(filepath.Join(dir, "src.txt"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	entries, err := resolveLocal("src.txt", "dest.txt", dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	if entries[0].Path != "dest.txt" {
		t.Errorf("path: got %q, want %q", entries[0].Path, "dest.txt")
	}
	if entries[0].Content != content {
		t.Errorf("content: got %q, want %q", entries[0].Content, content)
	}
}

func TestResolveLocal_AbsolutePath(t *testing.T) {
	dir := t.TempDir()
	absPath := filepath.Join(dir, "abs.txt")
	content := "absolute content"
	if err := os.WriteFile(absPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	entries, err := resolveLocal(absPath, "dest.txt", "/some/other/dir")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if entries[0].Content != content {
		t.Errorf("content: got %q, want %q", entries[0].Content, content)
	}
}

func TestResolveLocal_Directory(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "subdir")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "a.txt"), []byte("aaa"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "b.txt"), []byte("bbb"), 0644); err != nil {
		t.Fatal(err)
	}

	entries, err := resolveLocal("subdir", "dest", dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(entries) < 2 {
		t.Fatalf("expected at least 2 entries, got %d", len(entries))
	}
}

func TestResolveLocal_NotFound(t *testing.T) {
	_, err := resolveLocal("nonexistent.txt", "dest.txt", t.TempDir())
	if err == nil {
		t.Fatal("expected error for nonexistent file")
	}
}

func TestResolveFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "local.txt"), []byte("local"), 0644); err != nil {
		t.Fatal(err)
	}

	r := &SourceResolver{}

	t.Run("entry with content is passed through", func(t *testing.T) {
		files := []FileEntry{
			{Path: "dest.txt", Content: "inline content"},
		}
		result, err := r.ResolveFiles(context.Background(), files, dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(result) != 1 {
			t.Fatalf("expected 1 entry, got %d", len(result))
		}
		if result[0].Content != "inline content" {
			t.Errorf("content: got %q, want %q", result[0].Content, "inline content")
		}
	})

	t.Run("entry without source is passed through", func(t *testing.T) {
		files := []FileEntry{
			{Path: "dest.txt"},
		}
		result, err := r.ResolveFiles(context.Background(), files, dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(result) != 1 {
			t.Fatalf("expected 1 entry, got %d", len(result))
		}
	})

	t.Run("local source is resolved", func(t *testing.T) {
		files := []FileEntry{
			{Path: "dest.txt", Source: "local.txt"},
		}
		result, err := r.ResolveFiles(context.Background(), files, dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(result) != 1 {
			t.Fatalf("expected 1 entry, got %d", len(result))
		}
		if result[0].Content != "local" {
			t.Errorf("content: got %q, want %q", result[0].Content, "local")
		}
	})

	t.Run("github source without RunGH fails", func(t *testing.T) {
		files := []FileEntry{
			{Path: "dest.txt", Source: "github://owner/repo/file.txt"},
		}
		_, err := r.ResolveFiles(context.Background(), files, dir)
		if err == nil {
			t.Fatal("expected error for github source without RunGH")
		}
	})

	t.Run("local source not found fails", func(t *testing.T) {
		files := []FileEntry{
			{Path: "dest.txt", Source: "missing.txt"},
		}
		_, err := r.ResolveFiles(context.Background(), files, dir)
		if err == nil {
			t.Fatal("expected error for missing source")
		}
	})
}

func TestResolveFiles_DirScope_LocalDirectory(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "configs")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "a.yml"), []byte("aaa"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "b.yml"), []byte("bbb"), 0644); err != nil {
		t.Fatal(err)
	}

	r := &SourceResolver{}

	files := []FileEntry{
		{
			Path:        ".github/workflows",
			Source:      "configs",
			Reconcile:   ReconcileAuthoritative,
			Description: "Workflows",
		},
	}
	result, err := r.ResolveFiles(context.Background(), files, dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result) < 2 {
		t.Fatalf("expected at least 2 entries, got %d", len(result))
	}

	// All expanded entries should have DirScope set to the destination path
	for i, entry := range result {
		if entry.DirScope != ".github/workflows" {
			t.Errorf("result[%d].DirScope = %q, want %q", i, entry.DirScope, ".github/workflows")
		}
		if entry.Reconcile != ReconcileAuthoritative {
			t.Errorf("result[%d].Reconcile = %q, want %q", i, entry.Reconcile, ReconcileAuthoritative)
		}
		if entry.Description != "Workflows" {
			t.Errorf("result[%d].Description = %q, want %q", i, entry.Description, "Workflows")
		}
	}
}

func TestResolveFiles_ExecutablePropagated(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pre-commit"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	executable := true
	files := []FileEntry{
		{Path: ".hooks/pre-commit", Source: "pre-commit", Executable: &executable},
	}

	result, err := (&SourceResolver{}).ResolveFiles(context.Background(), files, dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 1 || result[0].Executable == nil || !*result[0].Executable {
		t.Errorf("executable must survive source resolution, got %+v", result)
	}
}

func TestResolvePatches(t *testing.T) {
	dir := t.TempDir()

	// Create a patch file with tab characters (the real-world case)
	patchContent := "--- a/.tagpr\n+++ b/.tagpr\n@@ -1,3 +1,3 @@\n [tagpr]\n-\tvPrefix = true\n+\tvPrefix = false\n \tchangelog = true\n"
	if err := os.WriteFile(filepath.Join(dir, "my.patch"), []byte(patchContent), 0644); err != nil {
		t.Fatal(err)
	}

	t.Run("file path is resolved", func(t *testing.T) {
		patches, err := resolvePatches([]string{"my.patch"}, dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(patches) != 1 {
			t.Fatalf("expected 1 patch, got %d", len(patches))
		}
		if patches[0] != patchContent {
			t.Errorf("patch content mismatch:\ngot:  %q\nwant: %q", patches[0], patchContent)
		}
	})

	t.Run("inline content is kept as-is", func(t *testing.T) {
		inline := "--- a/f\n+++ b/f\n@@ -1 +1 @@\n-old\n+new\n"
		patches, err := resolvePatches([]string{inline}, dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if patches[0] != inline {
			t.Errorf("inline patch should be kept as-is")
		}
	})

	t.Run("mixed file and inline", func(t *testing.T) {
		inline := "--- a/f\n+++ b/f\n@@ -1 +1 @@\n-a\n+b\n"
		patches, err := resolvePatches([]string{"my.patch", inline}, dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(patches) != 2 {
			t.Fatalf("expected 2 patches, got %d", len(patches))
		}
		if patches[0] != patchContent {
			t.Errorf("first patch should be file content")
		}
		if patches[1] != inline {
			t.Errorf("second patch should be inline content")
		}
	})

	t.Run("missing file returns error", func(t *testing.T) {
		_, err := resolvePatches([]string{"nonexistent.patch"}, dir)
		if err == nil {
			t.Fatal("expected error for missing patch file")
		}
	})

	t.Run("nil patches returns nil", func(t *testing.T) {
		patches, err := resolvePatches(nil, dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if patches != nil {
			t.Errorf("expected nil, got %v", patches)
		}
	})
}

func TestResolveFiles_PatchesPropagated(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "src.txt"), []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}
	patchContent := "--- a/f\n+++ b/f\n@@ -1 +1 @@\n-old\n+new\n"
	if err := os.WriteFile(filepath.Join(dir, "fix.patch"), []byte(patchContent), 0644); err != nil {
		t.Fatal(err)
	}

	r := &SourceResolver{}
	files := []FileEntry{
		{
			Path:    "dest.txt",
			Source:  "src.txt",
			Patches: []string{"fix.patch"},
		},
	}
	result, err := r.ResolveFiles(context.Background(), files, dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(result))
	}
	if len(result[0].Patches) != 1 {
		t.Fatalf("expected 1 patch, got %d", len(result[0].Patches))
	}
	// Patch file path should be resolved to its content
	if result[0].Patches[0] != patchContent {
		t.Errorf("patch should be resolved to file content:\ngot:  %q\nwant: %q", result[0].Patches[0], patchContent)
	}
}

func TestParseFileSet_OverrideSourceResolved(t *testing.T) {
	t.Run("source resolved to content", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "default.yml"), []byte("default-content\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "override.yml"), []byte("override-content\n"), 0644); err != nil {
			t.Fatal(err)
		}

		yamlContent := `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: testowner
spec:
  repositories:
    - name: repo-a
      overrides:
        - path: .github/workflows/ci.yml
          source: override.yml
  files:
    - path: .github/workflows/ci.yml
      source: default.yml
  via: push
  commit_message: "test"
`
		if err := os.WriteFile(filepath.Join(dir, "fileset.yaml"), []byte(yamlContent), 0644); err != nil {
			t.Fatal(err)
		}

		fs, _, _, err := parseFileSet(context.Background(), []byte(yamlContent), filepath.Join(dir, "fileset.yaml"), &SourceResolver{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if fs.Spec.Files[0].Content != "default-content\n" {
			t.Errorf("default content: got %q, want %q", fs.Spec.Files[0].Content, "default-content\n")
		}
		if fs.Spec.Repositories[0].Overrides[0].Content != "override-content\n" {
			t.Errorf("override content: got %q, want %q", fs.Spec.Repositories[0].Overrides[0].Content, "override-content\n")
		}
	})

	t.Run("missing override source returns error", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "default.yml"), []byte("default-content\n"), 0644); err != nil {
			t.Fatal(err)
		}

		yamlContent := `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: testowner
spec:
  repositories:
    - name: repo-a
      overrides:
        - path: .github/workflows/ci.yml
          source: missing.yml
  files:
    - path: .github/workflows/ci.yml
      source: default.yml
  via: push
  commit_message: "test"
`
		if err := os.WriteFile(filepath.Join(dir, "fileset.yaml"), []byte(yamlContent), 0644); err != nil {
			t.Fatal(err)
		}

		_, _, _, err := parseFileSet(context.Background(), []byte(yamlContent), filepath.Join(dir, "fileset.yaml"), &SourceResolver{})
		if err == nil {
			t.Fatal("expected error for missing override source")
		}
		if !strings.Contains(err.Error(), "resolve overrides") {
			t.Errorf("error should contain %q, got: %v", "resolve overrides", err)
		}
	})
}

func TestResolveFiles_DuplicatePathError(t *testing.T) {
	dir := t.TempDir()

	r := &SourceResolver{}

	t.Run("inline duplicate paths", func(t *testing.T) {
		files := []FileEntry{
			{Path: "README.md", Content: "hello"},
			{Path: "README.md", Content: "world"},
		}
		_, err := r.ResolveFiles(context.Background(), files, dir)
		if err == nil {
			t.Fatal("expected error for duplicate paths")
		}
		if !strings.Contains(err.Error(), "duplicate file path") {
			t.Errorf("unexpected error message: %v", err)
		}
	})

	t.Run("overlapping source directories", func(t *testing.T) {
		// Create directory structure: configs/sub/a.txt
		sub := filepath.Join(dir, "configs", "sub")
		if err := os.MkdirAll(sub, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, "a.txt"), []byte("aaa"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "configs", "b.txt"), []byte("bbb"), 0644); err != nil {
			t.Fatal(err)
		}

		files := []FileEntry{
			{Path: ".github", Source: "configs"},         // expands to .github/b.txt, .github/sub/a.txt
			{Path: ".github/sub", Source: "configs/sub"}, // expands to .github/sub/a.txt (duplicate!)
		}
		_, err := r.ResolveFiles(context.Background(), files, dir)
		if err == nil {
			t.Fatal("expected error for overlapping source directories")
		}
		if !strings.Contains(err.Error(), "duplicate file path") {
			t.Errorf("unexpected error message: %v", err)
		}
	})
}

func TestParseAll_LocalDeps(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("t/ci.yml", "ci")
	write("t/hooks/pre", "pre")
	for _, name := range []string{"fix", "inline", "override"} {
		write("p/"+name+".patch", "--- a/ci.yml\n+++ b/ci.yml\n")
	}
	write("fs.yaml", `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - name: a
      overrides:
        - path: .hooks
          source: t/hooks/
        - path: ci.yml
          patches:
            - p/override.patch
  files:
    - path: ci.yml
      source: t/ci.yml
      patches:
        - p/fix.patch
    - path: remote.txt
      source: github://org/src/remote.txt
    - path: inline.txt
      content: x
      patches:
        - p/inline.patch
    - path: .hooks
      source: t/hooks/
---
apiVersion: gh-infra/v1
kind: File
metadata:
  owner: org
  name: b
spec:
  files:
    - path: ci.yml
      source: t/ci.yml
`)

	calls := 0
	resolver := NewSourceResolver(func(ctx context.Context, args ...string) ([]byte, error) {
		calls++
		return nil, errors.New("no API in this test")
	})
	parsed, err := ParseAll(filepath.Join(dir, "fs.yaml"), ParseOptions{Resolver: resolver, SkipRemoteSources: true})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Errorf("SkipRemoteSources made %d gh calls", calls)
	}
	if len(parsed.FileDocs) != 2 {
		t.Fatalf("expected 2 file documents, got %d", len(parsed.FileDocs))
	}
	want := [][]string{
		{filepath.Join(dir, "t/ci.yml"), filepath.Join(dir, "p/fix.patch"), filepath.Join(dir, "p/inline.patch"), filepath.Join(dir, "t/hooks"),
			filepath.Join(dir, "t/hooks"), filepath.Join(dir, "p/override.patch")},
		{filepath.Join(dir, "t/ci.yml")},
	}
	for i, d := range parsed.FileDocs {
		if !reflect.DeepEqual(d.LocalDeps, want[i]) {
			t.Errorf("doc %d LocalDeps = %v, want %v", i, d.LocalDeps, want[i])
		}
	}

	// Without SkipRemoteSources the github:// source is fetched.
	if _, err := ParseAll(filepath.Join(dir, "fs.yaml"), ParseOptions{Resolver: resolver}); err == nil || calls == 0 {
		t.Errorf("expected the github:// source to be fetched, err=%v calls=%d", err, calls)
	}
}

func TestParseAll_RemoteSourceUsesContext(t *testing.T) {
	for kind, manifest := range map[string]string{
		"File": `apiVersion: gh-infra/v1
kind: File
metadata:
  owner: org
  name: a
spec:
  files:
    - path: remote.txt
      source: github://org/src/remote.txt
`,
		"FileSet": `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories: [a]
  files:
    - path: remote.txt
      source: github://org/src/remote.txt
`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "fs.yaml"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var got context.Context
		resolver := NewSourceResolver(func(ctx context.Context, args ...string) ([]byte, error) {
			got = ctx
			return nil, ctx.Err()
		})
		_, err := ParseAll(filepath.Join(dir, "fs.yaml"), ParseOptions{Resolver: resolver, Context: ctx})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: err = %v, want context.Canceled", kind, err)
		}
		if got == nil || got.Err() == nil {
			t.Errorf("%s: the github:// fetch did not get the parse context", kind)
		}
	}
}

// Every file of a directory source carries the entry's description, from a
// GitHub source as from a local one.
func TestResolveFiles_GitHubDirectoryKeepsDescription(t *testing.T) {
	dirResp, _ := json.Marshal([]struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Type string `json:"type"`
	}{
		{Name: "a.rego", Path: "policy/a.rego", Type: "file"},
		{Name: "b.rego", Path: "policy/b.rego", Type: "file"},
	})
	fileResp, _ := json.Marshal(struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}{Content: base64.StdEncoding.EncodeToString([]byte("package x")), Encoding: "base64"})
	r := &SourceResolver{RunGH: func(_ context.Context, args ...string) ([]byte, error) {
		if args[len(args)-1] == "repos/owner/repo/contents/policy" {
			return dirResp, nil
		}
		return fileResp, nil
	}}

	result, err := r.ResolveFiles(context.Background(), []FileEntry{
		{Path: ".regomark/policy", Source: "github://owner/repo/policy/", Description: "Policies", Origin: FileOrigin{Index: 2}},
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(result) != 2 {
		t.Fatalf("expected 2 entries, got %+v", result)
	}
	for i, e := range result {
		if e.Description != "Policies" || e.DirScope != ".regomark/policy" || e.Source != "github://owner/repo/policy/" || e.Origin != (FileOrigin{Index: 2, Dir: true}) {
			t.Errorf("result[%d] = %+v, want the entry's description and DirScope", i, e)
		}
	}
}

func TestParseFileSet_MovedFrom(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ci.yml"), []byte("ci\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "wf"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "wf", "a.yml"), []byte("a\n"), 0644); err != nil {
		t.Fatal(err)
	}
	parse := func(file string) (*FileSet, error) {
		doc := `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: o
spec:
  repositories:
    - r
  files:
` + file
		fs, _, _, err := parseFileSet(context.Background(), []byte(doc), filepath.Join(dir, "fileset.yaml"), &SourceResolver{})
		return fs, err
	}

	fs, err := parse("    - path: .github/workflows/shared-ci.yml\n      source: ci.yml\n      moved_from: .github/workflows/ci.yml\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := fs.Spec.Files[0].MovedFrom; got != ".github/workflows/ci.yml" {
		t.Errorf("MovedFrom after source resolution = %q", got)
	}

	_, err = parse("    - path: .github/workflows/\n      source: wf/\n      moved_from: old/\n")
	if err == nil || !strings.Contains(err.Error(), "moved_from applies to a single file, not a directory source") {
		t.Errorf("directory source: err = %v", err)
	}
}

// sourceAnswers answers gh api by its endpoint.
func sourceAnswers(answers map[string]string) *SourceResolver {
	return NewSourceResolver(func(_ context.Context, args ...string) ([]byte, error) {
		answer, ok := answers[args[1]]
		if !ok {
			return nil, fmt.Errorf("unexpected endpoint %s", args[1])
		}
		return []byte(answer), nil
	})
}

// A source over 1 MB is delivered with its content, not as an empty file.
func TestResolveGitHub_LargeFile(t *testing.T) {
	large := strings.Repeat("a line\n", 200_000)
	r := sourceAnswers(map[string]string{
		"repos/o/r/contents/d?ref=v1":     `[{"path":"d/big","type":"file"}]`,
		"repos/o/r/contents/d/big?ref=v1": fmt.Sprintf(`{"type":"file","encoding":"none","content":"","size":%d,"sha":"abc"}`, len(large)),
		"repos/o/r/git/blobs/abc":         fmt.Sprintf(`{"encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte(large))),
	})
	for _, source := range []string{"github://o/r/d/big@v1", "github://o/r/d/@v1"} {
		entries, err := r.resolveGitHub(context.Background(), source, "x")
		if err != nil || len(entries) != 1 || entries[0].Content != large {
			t.Errorf("%s: %d entries, err %v, want the whole file", source, len(entries), err)
		}
	}
}

// A name reaches GitHub as it is written: gh api would replace "{repo}" and
// drop what follows a "#".
func TestResolveGitHub_Names(t *testing.T) {
	files := map[string]string{"{repo}/a:owner.md": "braces", "{repo}/日 #?%20.md": "signs"}
	r := NewSourceResolver(func(_ context.Context, args ...string) ([]byte, error) {
		sent, err := gh.MockAPIPath(args[1])
		if err != nil {
			return nil, err
		}
		u, err := url.Parse(sent)
		if err != nil {
			return nil, err
		}
		if ref := u.Query().Get("ref"); ref != "feat/{branch}#1+2" {
			return nil, fmt.Errorf("ref %q", ref)
		}
		path := strings.TrimPrefix(u.Path, "repos/o/r/contents/")
		if path == "{repo}" {
			return []byte(`[{"path":"{repo}/a:owner.md","type":"file"},{"path":"{repo}/日 #?%20.md","type":"file"}]`), nil
		}
		content, ok := files[path]
		if !ok {
			return nil, fmt.Errorf("%s: %w", path, gh.ErrNotFound)
		}
		return fmt.Appendf(nil, `{"type":"file","encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte(content))), nil
	})
	entries, err := r.resolveGitHub(context.Background(), "github://o/r/{repo}/@feat/{branch}#1+2", "x")
	if err != nil || len(entries) != 2 || entries[0].Content != "braces" || entries[1].Content != "signs" || entries[1].Path != "x/日 #?%20.md" {
		t.Errorf("entries = %+v, err %v", entries, err)
	}
	entry, err := r.resolveGitHub(context.Background(), "github://o/r/{repo}/a:owner.md@feat/{branch}#1+2", "x")
	if err != nil || len(entry) != 1 || entry[0].Content != "braces" {
		t.Errorf("entry = %+v, err %v", entry, err)
	}
}

// A source that is not a file is an error, also inside a directory, where
// the list says "file" for a submodule.
func TestResolveGitHub_NotRegular(t *testing.T) {
	r := sourceAnswers(map[string]string{
		"repos/o/r/contents/d":      `[{"path":"d/ok","type":"file"},{"path":"d/lib","type":"file"}]`,
		"repos/o/r/contents/d/ok":   `{"type":"file","encoding":"base64","content":"eA=="}`,
		"repos/o/r/contents/d/lib":  `{"type":"submodule"}`,
		"repos/o/r/contents/s":      `[{"path":"s/link","type":"symlink"}]`,
		"repos/o/r/contents/s/link": `{"type":"symlink","target":"../d"}`,
	})
	for source, want := range map[string]string{
		"github://o/r/d/lib": "fetch o/r/d/lib: is a submodule on GitHub, not a file",
		"github://o/r/d/":    "fetch o/r/d/lib: is a submodule on GitHub, not a file",
		"github://o/r/s/":    "fetch o/r/s/link: is a symlink on GitHub that does not lead to a file",
		"github://o/r/d":     "fetch o/r/d: is a directory on GitHub, not a file",
	} {
		if _, err := r.resolveGitHub(context.Background(), source, "x"); err == nil || err.Error() != want {
			t.Errorf("%s: err = %v, want %q", source, err, want)
		}
	}
}
