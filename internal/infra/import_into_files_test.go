package infra

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
)

// filesRunner is importRunner with the files GitHub has, by "owner/repo/path".
type filesRunner struct {
	importRunner
	files map[string]string
}

func (r *filesRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	repo, path, ok := strings.Cut(args[1], "/contents/")
	if args[0] != "api" || !ok {
		return r.importRunner.Run(ctx, args...)
	}
	if strings.Contains(path, "<%") {
		return nil, fmt.Errorf("invalid URL escape in %s", path) // as gh answers
	}
	content, ok := r.files[strings.TrimPrefix(repo, "repos/")+"/"+path]
	if !ok {
		return nil, gh.ErrNotFound
	}
	return fmt.Appendf(nil, `{"content":%q,"encoding":"base64"}`, base64.StdEncoding.EncodeToString([]byte(content))), nil
}

func (r *filesRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r *filesRunner) RunOnce(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func fileSetOf(repos, files string) string {
	return "apiVersion: gh-infra/v1\nkind: FileSet\nmetadata: {owner: o}\nspec:\n  repositories: [" + repos + "]\n  files:\n" + files
}

func writeTree(t *testing.T, tree map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range tree {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		tree[strings.TrimPrefix(path, dir+"/")] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// importAll runs import --into for repo as --auto-approve does.
func importAll(t *testing.T, runner gh.Runner, repo, dir string) (*ImportDiff, string) {
	t.Helper()
	var d *ImportDiff
	out, _ := captureOutput(t, func() {
		var err error
		if d, err = ImportInto(context.Background(), runner, []string{repo}, dir); err != nil {
			t.Error(err)
		}
	})
	if d == nil {
		t.Fatal("no result")
	}
	d.ApplySelections(d.DiffEntries())
	if _, err := d.Write(); err != nil {
		t.Fatalf("write: %v", err)
	}
	return d, out
}

// After o/a was imported, plan has nothing to do for it nor for any other
// repository, and a second import finds nothing.
func TestImportInto_FilesThenPlanHasNoChanges(t *testing.T) {
	const f = "    - path: f.txt\n      source: ./f.txt\n"
	for name, tt := range map[string]struct {
		tree   map[string]string
		github map[string]string
	}{
		"a source two repositories receive": {
			map[string]string{"m.yaml": fileSetOf("a, b", f), "f.txt": "one\ntwo\n"},
			map[string]string{"o/a/f.txt": "one\nTWO\n", "o/b/f.txt": "one\ntwo\n"},
		},
		"inline content two repositories receive": {
			map[string]string{"m.yaml": fileSetOf("a, b", "    - path: f.txt\n      content: |\n        one\n        two\n")},
			map[string]string{"o/a/f.txt": "one\nTWO\n", "o/b/f.txt": "one\ntwo\n"},
		},
		"patches two repositories receive": {
			map[string]string{"m.yaml": fileSetOf("a, b", f+"      patches:\n        - |\n          --- a\n          +++ b\n          @@ -1,2 +1,2 @@\n           one\n          -two\n          +2\n"), "f.txt": "one\ntwo\n"},
			map[string]string{"o/a/f.txt": "one\nTWO\n", "o/b/f.txt": "one\n2\n"},
		},
		"a template as rendered": {
			map[string]string{"m.yaml": fileSetOf("a, b", f), "f.txt": "# a notes\n- <% .Repo.Name %>\n"},
			map[string]string{"o/a/f.txt": "# a notes\n- a\n", "o/b/f.txt": "# a notes\n- b\n"},
		},
		"a template two FileSets share": {
			map[string]string{"1.yaml": fileSetOf("a", f), "2.yaml": fileSetOf("b", f), "f.txt": "module x/<% .Repo.FullName %>\n\ngo 1.24\n"},
			map[string]string{"o/a/f.txt": "module x/o/a\n\ngo 1.25\n", "o/b/f.txt": "module x/o/b\n\ngo 1.24\n"},
		},
		"a patch at the end of a document": {
			map[string]string{"m.yaml": fileSetOf("a", f) + "---\n" + fileSetOf("b", f), "f.txt": "one\ntwo\nthree\n"},
			map[string]string{"o/a/f.txt": "one\nTWO\nthree\n", "o/b/f.txt": "one\ntwo\nthree\n"},
		},
		"a templated path": {
			map[string]string{"m.yaml": fileSetOf("a", "    - path: \"<% .Repo.Name %>.yml\"\n      source: ./f.txt\n    - path: g.txt\n      content: g\n"), "f.txt": "one\n"},
			map[string]string{"o/a/a.yml": "ONE\n", "o/a/g.txt": "G\n"},
		},
		"a templated path two repositories receive": {
			map[string]string{"m.yaml": fileSetOf("a, b", "    - path: \"<% .Repo.Name %>.yml\"\n      source: ./f.txt\n"), "f.txt": "one\n"},
			map[string]string{"o/a/a.yml": "ONE\n", "o/b/b.yml": "one\n"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeTree(t, tt.tree)
			runner := &filesRunner{files: tt.github}
			importAll(t, runner, "o/a", dir)
			written := readTree(t, dir)

			captureOutput(t, func() {
				res, err := Plan(context.Background(), PlanOptions{Paths: []string{dir}, DryRun: true, Runner: runner})
				if err != nil {
					t.Errorf("plan after the import: %v", err)
					return
				}
				if len(res.FailedTargets) > 0 {
					t.Errorf("plan left out %v", res.FailedTargets)
				}
				for _, c := range res.FileChanges {
					if c.Type != fileset.ChangeNoOp {
						t.Errorf("plan after the import: %s %s of %s\n%s", c.Type, c.Path, c.Target, c.Desired)
					}
				}
			})
			if d, out := importAll(t, runner, "o/a", dir); d.HasChanges() || d.HasWarnings() || len(d.FailedTargets) > 0 {
				t.Errorf("a second import finds:\n%s", out)
			}
			if after := readTree(t, dir); !maps.Equal(after, written) {
				t.Errorf("a second import wrote %q, was %q", after, written)
			}
		})
	}
}

// A file whose change cannot reach this repository alone is left as it is by
// default, and the plan says so.
func TestImportInto_SkippedFilesAreExplained(t *testing.T) {
	for name, tt := range map[string]struct {
		tree   map[string]string
		github string
		file   string
		want   string
	}{
		"a directory two repositories receive": {
			map[string]string{"m.yaml": fileSetOf("a, b", "    - path: d\n      source: ./d/\n"), "d/f": "one\n"},
			"ONE\n", "d/f", "skip: shared source of a directory (Tab to change)",
		},
		"a template that cannot be written back": {
			map[string]string{"m.yaml": fileSetOf("a", "    - path: f\n      source: ./f\n"), "f": "<% if true %>x<% end %>\n"},
			"y\n", "f", "skip: cannot safely write back to template (Tab to change)",
		},
		"an inline template that cannot be written back": {
			map[string]string{"m.yaml": fileSetOf("a", "    - path: f\n      content: <% if true %>x<% end %>\n")},
			"y\n", "f", "skip: cannot safely write back to template",
		},
		"a path that plan refuses once rendered": {
			map[string]string{"m.yaml": fileSetOf("a", "    - path: \"<% .Vars.dir %>/f\"\n      vars: {dir: ..}\n      source: ./f\n"), "f": "x\n"},
			"y\n", "../f", `skip: path "../f" must not have a ".." component`,
		},
		"template syntax on GitHub": {
			map[string]string{"m.yaml": fileSetOf("a", "    - path: f\n      source: ./f\n"), "f": "x\n"},
			"x\n<%= erb %>\n", "f", "skip: the content on GitHub has <% in it, which would be read as a template (Tab to change)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeTree(t, tt.tree)
			d, out := importAll(t, &filesRunner{files: map[string]string{"o/a/" + tt.file: tt.github}}, "o/a", dir)
			if !strings.Contains(out, tt.want) {
				t.Errorf("output lacks %q:\n%s", tt.want, out)
			}
			if !d.HasWarnings() && len(d.DiffEntries()) != 0 {
				t.Errorf("%d entries still selected", len(d.DiffEntries()))
			}
			if after := readTree(t, dir); !maps.Equal(after, tt.tree) {
				t.Errorf("wrote %q", after)
			}
		})
	}
}

// Choices in the viewer that undo each other are refused, with nothing
// written, and only write warns that others share the content.
func TestImportInto_SharedContentInTheViewer(t *testing.T) {
	tree := map[string]string{"m.yaml": fileSetOf("a, b", "    - path: f\n      source: ./f\n"), "f": "one\n"}
	dir := writeTree(t, tree)
	runner := &filesRunner{files: map[string]string{"o/a/f": "A\n", "o/b/f": "B\n"}}
	var d *ImportDiff
	captureOutput(t, func() {
		var err error
		if d, err = ImportInto(context.Background(), runner, nil, dir); err != nil {
			t.Error(err)
		}
	})
	entries := d.DiffEntries()
	if len(entries) != 2 {
		t.Fatalf("%d entries, want 2", len(entries))
	}
	const warning = "shared content: write changes 2 files"
	if e := entries[0]; e.Action != "patch" || strings.Contains(e.Current+e.PatchCurrent, warning) || !strings.Contains(e.WriteCurrent, warning) {
		t.Errorf("entry = %+v", e)
	}
	for _, second := range []string{"write", "patch"} {
		entries[0].Action, entries[1].Action = "write", second
		d.ApplySelections(entries)
		if _, err := d.Write(); err == nil || !strings.Contains(err.Error(), "share their content") {
			t.Errorf("write and %s: err = %v", second, err)
		}
		if after := readTree(t, dir); !maps.Equal(after, tree) {
			t.Fatalf("write and %s: wrote %q", second, after)
		}
	}
}

// The same content for two repositories is one change of the shared source.
func TestImportInto_WritesASharedSourceOnce(t *testing.T) {
	dir := writeTree(t, map[string]string{"m.yaml": fileSetOf("a, b", "    - path: f\n      source: ./f\n"), "f": "one\n"})
	runner := &filesRunner{files: map[string]string{"o/a/f": "ONE\n", "o/b/f": "ONE\n"}}
	captureOutput(t, func() {
		d, err := ImportInto(context.Background(), runner, nil, dir)
		if err != nil {
			t.Error(err)
			return
		}
		entries := d.DiffEntries()
		for i := range entries {
			entries[i].Action = "write"
		}
		d.ApplySelections(entries)
		res, err := d.Write()
		if err != nil {
			t.Error(err)
			return
		}
		if want := "Import complete! Updated 1 source file."; len(entries) != 2 || res.Summary() != want {
			t.Errorf("%d entries, summary %q, want 2 and %q", len(entries), res.Summary(), want)
		}
	})
	if got := readTree(t, dir)["f"]; got != "ONE\n" {
		t.Errorf("f = %q", got)
	}
}
