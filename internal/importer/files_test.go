package importer

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// notFoundRunner answers every command as if the file did not exist.
type notFoundRunner struct{}

func (notFoundRunner) Run(context.Context, ...string) ([]byte, error) { return nil, gh.ErrNotFound }
func (notFoundRunner) RunWithStdin(context.Context, []byte, ...string) ([]byte, error) {
	return nil, gh.ErrNotFound
}

func (r notFoundRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.RunWithStdin(ctx, body, args...)
}

// helper to call planImportEntry with default repo values for tests that don't need them.
// A nil runner finds no file on GitHub.
func callPlan(t *testing.T, ctx context.Context, runner gh.Runner, fullName string, file manifest.FileEntry, doc *manifest.FileDocument, repoCount int) Change {
	t.Helper()
	return callPlanWith(t, ctx, runner, fullName, file, importEntryContext{Doc: doc, Repo: manifest.FileSetRepository{Name: "repo"}, RepoCount: repoCount})
}

// callPlanShared is like callPlan but marks the source as shared.
func callPlanShared(t *testing.T, ctx context.Context, runner gh.Runner, fullName string, file manifest.FileEntry, doc *manifest.FileDocument, repoCount int) Change {
	t.Helper()
	return callPlanWith(t, ctx, runner, fullName, file, importEntryContext{Doc: doc, Repo: manifest.FileSetRepository{Name: "repo"}, RepoCount: repoCount, Shares: 2})
}

func callPlanWith(t *testing.T, ctx context.Context, runner gh.Runner, fullName string, file manifest.FileEntry, meta importEntryContext) Change {
	t.Helper()
	if runner == nil {
		runner = notFoundRunner{}
	}
	change, err := planImportEntry(ctx, runner, fullName, file, meta)
	if err != nil {
		t.Fatalf("planImportEntry: %v", err)
	}
	return change
}

func TestPlanImportEntry_ExclusiveSourceUsesWriteSource(t *testing.T) {
	// A source used by only one entry should use WriteSource (direct update).
	file := manifest.FileEntry{
		Path:           ".github/workflows/ci.yaml",
		Content:        "old content",
		OriginalSource: "/tmp/local/ci.yaml",
	}
	doc := &manifest.FileDocument{
		Resource:   &manifest.FileSet{},
		SourcePath: "/tmp/manifest.yaml",
		DocIndex:   0,
	}

	change := callPlan(t, context.TODO(), nil, "org/repo", file, doc, 1)

	if change.WriteMode != WriteSource {
		t.Errorf("WriteMode = %q, want %q", change.WriteMode, WriteSource)
	}
}

func TestPlanImportEntry_WriteInline(t *testing.T) {
	file := manifest.FileEntry{
		Path:    ".github/dependabot.yaml",
		Content: "inline content",
		// No OriginalSource → inline
		Origin: manifest.FileOrigin{Index: 3}, // set by parse
	}
	doc := &manifest.FileDocument{
		Resource: &manifest.FileSet{
			Spec: manifest.FileSetSpec{
				Files: []manifest.FileEntry{
					{Path: "other.yaml"},
					{Path: "another.yaml"},
					{Path: "third.yaml"},
					{Path: ".github/dependabot.yaml"},
				},
			},
		},
		SourcePath: "/tmp/manifest.yaml",
		DocIndex:   2,
	}

	change := callPlan(t, context.TODO(), nil, "org/repo", file, doc, 1)

	if change.WriteMode != WriteInline {
		t.Errorf("WriteMode = %q, want %q", change.WriteMode, WriteInline)
	}
	if change.ManifestPath != "/tmp/manifest.yaml" {
		t.Errorf("ManifestPath = %q, want %q", change.ManifestPath, "/tmp/manifest.yaml")
	}
	if change.DocIndex != 2 {
		t.Errorf("DocIndex = %d, want 2", change.DocIndex)
	}
	if change.YAMLPath != "$.spec.files[3].content" {
		t.Errorf("YAMLPath = %q, want %q", change.YAMLPath, "$.spec.files[3].content")
	}
}

func TestPlanImportEntry_SkipGitHubSource(t *testing.T) {
	file := manifest.FileEntry{
		Path:   ".github/workflows/ci.yaml",
		Source: "github://other-org/templates/ci.yaml",
	}
	doc := &manifest.FileDocument{
		Resource:   &manifest.FileSet{},
		SourcePath: "/tmp/manifest.yaml",
	}

	change := callPlan(t, context.TODO(), nil, "org/repo", file, doc, 1)

	if change.WriteMode != WriteSkip {
		t.Errorf("WriteMode = %q, want %q", change.WriteMode, WriteSkip)
	}
	if change.Reason == "" {
		t.Error("Reason should be set for skipped entries")
	}
}

func TestPlanImportEntry_UnsupportedTemplateSyntaxSkips(t *testing.T) {
	file := manifest.FileEntry{
		Path:    "README.md",
		Content: "<% if .Repo.Name %>enabled<% end %>\n",
		Vars:    map[string]string{"repo_name": "test"},
	}
	doc := &manifest.FileDocument{
		Resource:   &manifest.FileSet{},
		SourcePath: "/tmp/manifest.yaml",
	}

	runner := &gh.MockRunner{Strict: true, Responses: map[string][]byte{
		"api repos/org/repo/contents/README.md": []byte(`{"type":"file","encoding":"base64","content":"ZGlzYWJsZWQK"}`),
	}}
	change := callPlan(t, context.TODO(), runner, "org/repo", file, doc, 1)

	if change.WriteMode != WriteSkip || !change.Unwritable {
		t.Errorf("WriteMode = %q, Unwritable = %v, want %q and true", change.WriteMode, change.Unwritable, WriteSkip)
	}
	if change.Reason != "cannot safely write back to template" {
		t.Errorf("Reason = %q, want 'cannot safely write back to template'", change.Reason)
	}
}

func TestPlanImportEntry_PatchesUsesWritePatch(t *testing.T) {
	// Files with patches should use WritePatch mode, not WriteSkip.
	file := manifest.FileEntry{
		Path:           "config.yaml",
		Content:        "base content\n",
		Patches:        []string{"--- a/config.yaml\n+++ b/config.yaml\n@@ -1 +1 @@\n-base content\n+patched content\n"},
		OriginalSource: "/tmp/template/config.yaml",
	}
	doc := &manifest.FileDocument{
		Resource: &manifest.FileSet{
			Spec: manifest.FileSetSpec{
				Files: []manifest.FileEntry{{Path: "config.yaml"}},
			},
		},
		SourcePath: "/tmp/manifest.yaml",
	}

	// nil runner → fetch will fail → NoOp, but WriteMode should be WritePatch
	change := callPlan(t, context.TODO(), nil, "org/repo", file, doc, 1)

	if change.WriteMode != WritePatch {
		t.Errorf("WriteMode = %q, want %q", change.WriteMode, WritePatch)
	}
}

func TestPlanImportEntry_CreateOnly_NotSkipped(t *testing.T) {
	file := manifest.FileEntry{
		Path:           "CODEOWNERS",
		Content:        "* @team",
		Reconcile:      manifest.ReconcileCreateOnly,
		OriginalSource: "/tmp/CODEOWNERS",
	}
	doc := &manifest.FileDocument{
		Resource:   &manifest.FileSet{},
		SourcePath: "/tmp/manifest.yaml",
	}

	// Non-shared source + create_only → WriteSource (direct update).
	change := callPlan(t, context.TODO(), nil, "org/repo", file, doc, 1)

	if change.WriteMode == WriteSkip {
		t.Errorf("WriteMode should not be WriteSkip for create_only, got %q", change.WriteMode)
	}
	if change.WriteMode != WriteSource {
		t.Errorf("WriteMode = %q, want %q", change.WriteMode, WriteSource)
	}
}

func TestPlanImportEntry_SharedSourceUsesWritePatch(t *testing.T) {
	file := manifest.FileEntry{
		Path:           ".github/workflows/ci.yaml",
		Content:        "content",
		OriginalSource: "/tmp/shared/ci.yaml",
	}
	doc := &manifest.FileDocument{
		Resource: &manifest.FileSet{
			Spec: manifest.FileSetSpec{
				Files: []manifest.FileEntry{{Path: ".github/workflows/ci.yaml"}},
			},
		},
		SourcePath: "/tmp/manifest.yaml",
	}

	// shared=true → should use WritePatch instead of WriteSource
	change := callPlanShared(t, context.TODO(), nil, "org/repo", file, doc, 1)

	if change.WriteMode != WritePatch {
		t.Errorf("WriteMode = %q, want %q", change.WriteMode, WritePatch)
	}
}

func TestPlanImportEntry_NoDiff(t *testing.T) {
	// A file that does not exist on GitHub has nothing to import.
	file := manifest.FileEntry{
		Path:           "test.txt",
		Content:        "local content",
		OriginalSource: "/tmp/test.txt",
	}
	doc := &manifest.FileDocument{
		Resource:   &manifest.FileSet{},
		SourcePath: "/tmp/manifest.yaml",
	}

	// nil runner → not found → NoOp
	change := callPlan(t, context.TODO(), nil, "org/repo", file, doc, 1)

	if change.Type != fileset.ChangeNoOp {
		t.Errorf("Type = %q, want %q", change.Type, fileset.ChangeNoOp)
	}
}

func TestDiffFiles_ReportsPerFileStatus(t *testing.T) {
	doc := &manifest.FileDocument{
		Resource: &manifest.FileSet{
			Metadata: manifest.FileSetMetadata{Owner: "org"},
			Spec: manifest.FileSetSpec{
				Repositories: []manifest.FileSetRepository{{Name: "repo"}},
				Files: []manifest.FileEntry{
					{Path: "a.txt", Content: "a"},
					{Path: "b.txt", Content: "b"},
				},
			},
		},
	}

	var statuses []string
	_, err := DiffFiles(context.TODO(), notFoundRunner{}, []*manifest.FileDocument{doc}, DiffFilesOptions{
		FilterRepo: "org/repo",
		Shares:     map[string]int{},
		OnStatus: func(status string) {
			statuses = append(statuses, status)
		},
	})
	if err != nil {
		t.Fatalf("DiffFiles error: %v", err)
	}
	if len(statuses) != 2 {
		t.Fatalf("expected 2 statuses, got %d: %v", len(statuses), statuses)
	}
	if statuses[0] != "fetching file a.txt..." {
		t.Fatalf("first status = %q, want %q", statuses[0], "fetching file a.txt...")
	}
	if statuses[1] != "fetching file b.txt..." {
		t.Fatalf("second status = %q, want %q", statuses[1], "fetching file b.txt...")
	}
	if strings.Contains(strings.Join(statuses, "\n"), "comparing files") {
		t.Fatalf("unexpected coarse status in statuses: %v", statuses)
	}
}

func TestPlanImportEntry_TemplateSyntaxImportsLiteralDiff(t *testing.T) {
	file := manifest.FileEntry{
		Path:           "go.mod",
		Content:        "module github.com/<% .Repo.FullName %>\n\ngo 1.26.0\n",
		OriginalSource: "/tmp/templates/go.mod",
	}
	doc := &manifest.FileDocument{
		Resource: &manifest.FileSet{
			Spec: manifest.FileSetSpec{
				Files: []manifest.FileEntry{{Path: "go.mod"}},
			},
		},
		SourcePath: "/tmp/manifest.yaml",
	}
	runner := &gh.MockRunner{
		Strict: true,
		Responses: map[string][]byte{
			"api repos/org/repo/contents/go.mod": []byte(`{"content":"` + base64.StdEncoding.EncodeToString([]byte("module github.com/org/repo\n\ngo 1.27.0\n\nrequire example.com/foo v1.2.3\n")) + `","encoding":"base64"}`),
		},
	}

	change := callPlan(t, context.TODO(), runner, "org/repo", file, doc, 1)

	if change.WriteMode != WriteSource {
		t.Fatalf("WriteMode = %q, want %q", change.WriteMode, WriteSource)
	}
	if change.Type != fileset.ChangeUpdate {
		t.Fatalf("Type = %q, want %q", change.Type, fileset.ChangeUpdate)
	}
	want := "module github.com/<% .Repo.FullName %>\n\ngo 1.27.0\n\nrequire example.com/foo v1.2.3\n"
	if change.WriteDesired != want {
		t.Fatalf("WriteDesired = %q, want %q", change.WriteDesired, want)
	}
	if change.Reason != "" {
		t.Fatalf("Reason = %q, want empty", change.Reason)
	}
}

func TestPlanImportEntry_ChangedVarsPlaceholderSkipsByDefault(t *testing.T) {
	file := manifest.FileEntry{
		Path:           "Makefile",
		Content:        "GO_VERSION=<% .Vars.go_version %>\nTOOL=old\n",
		Vars:           map[string]string{"go_version": "1.26.1"},
		OriginalSource: "/tmp/templates/Makefile",
	}
	doc := &manifest.FileDocument{
		Resource: &manifest.FileSet{
			Spec: manifest.FileSetSpec{
				Files: []manifest.FileEntry{{Path: "Makefile"}},
			},
		},
		SourcePath: "/tmp/manifest.yaml",
	}
	runner := &gh.MockRunner{
		Strict: true,
		Responses: map[string][]byte{
			"api repos/org/repo/contents/Makefile": []byte(`{"content":"` + base64.StdEncoding.EncodeToString([]byte("GO_VERSION=1.27.3\nTOOL=new\n")) + `","encoding":"base64"}`),
		},
	}

	change := callPlan(t, context.TODO(), runner, "org/repo", file, doc, 1)

	// The template is left alone; a patch is still possible, if chosen.
	if change.SupportsMode(WriteSource) || !change.SupportsMode(WritePatch) {
		t.Fatalf("AvailableModes = %v, want patch only", change.AvailableModes)
	}
	if change.DefaultSkipReason != "cannot safely write back to template" {
		t.Fatalf("DefaultSkipReason = %q, want %q", change.DefaultSkipReason, "cannot safely write back to template")
	}
}

func TestPlanImportEntry_TemplateLineLiteralChangeAroundPlaceholder(t *testing.T) {
	file := manifest.FileEntry{
		Path:           ".gitignore",
		Content:        "/<% .Repo.Name %>\ncoverage.out\n",
		OriginalSource: "/tmp/templates/.gitignore",
	}
	doc := &manifest.FileDocument{
		Resource: &manifest.FileSet{
			Spec: manifest.FileSetSpec{
				Files: []manifest.FileEntry{{Path: ".gitignore"}},
			},
		},
		SourcePath: "/tmp/manifest.yaml",
	}
	runner := &gh.MockRunner{
		Strict: true,
		Responses: map[string][]byte{
			"api repos/org/repo/contents/.gitignore": []byte(`{"content":"` + base64.StdEncoding.EncodeToString([]byte("repo*\ndist\ncoverage.out\n")) + `","encoding":"base64"}`),
		},
	}

	change := callPlan(t, context.TODO(), runner, "org/repo", file, doc, 1)

	if change.WriteMode != WriteSource {
		t.Fatalf("WriteMode = %q, want %q", change.WriteMode, WriteSource)
	}
	if change.Type != fileset.ChangeUpdate {
		t.Fatalf("Type = %q, want %q", change.Type, fileset.ChangeUpdate)
	}
	want := "<% .Repo.Name %>*\ndist\ncoverage.out\n"
	if change.WriteDesired != want {
		t.Fatalf("WriteDesired = %q, want %q", change.WriteDesired, want)
	}
	if change.Reason != "" {
		t.Fatalf("Reason = %q, want empty", change.Reason)
	}
}

// Removing the patches of an entry changes every repository that inherits
// them, also one with content of its own, so write says so.
func TestDiffFiles_WriteWarnsOfSharedPatches(t *testing.T) {
	path := tempManifest(t, fileSetHead+"  repositories:\n    - r\n    - name: s\n      overrides:\n        - path: f\n          content: |\n            one\n            zwei\n"+
		"  files:\n    - path: f\n      content: |\n        one\n        two\n      patches:\n        - |\n          --- a\n          +++ b\n          @@ -1 +1 @@\n          -one\n          +ONE\n")
	changes := importFiles(t, path, "o/r", contentsRunner{"o/r/f": "1\ntwo\n"}, func(Change) WriteMode { return WriteSkip })
	const want = "shared patches: write removes them for 2 repositories"
	if len(changes) != 1 || len(changes[0].Warnings) != 1 || changes[0].Warnings[0] != want {
		t.Errorf("changes = %+v, want the warning %q", changes, want)
	}
}
