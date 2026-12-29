package infra

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file that cannot be written into its manifest is in the plan, also when
// it is the only change, and is not taken for "no changes".
func TestImportInto_UnwritableFileIsShown(t *testing.T) {
	const repo = "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {owner: o, name: b}\nspec:\n  description: local\n"
	const set = "apiVersion: gh-infra/v1\nkind: FileSet\nmetadata: {owner: o}\nspec:\n  repositories: [a]\n  files:\n    - path: f.txt\n"
	for name, tt := range map[string]struct{ src, reason string }{
		"content read through an alias":    {repo + "---\n" + set + "      content: &c local\n  commit_message: *c\n", "spec.files[0].content is also read through an alias (*c)"},
		"the same after an empty document": {repo + "---\n---\n" + set + "      content: &c local\n  commit_message: *c\n", "spec.files[0].content is also read through an alias (*c)"},
	} {
		t.Run(name, func(t *testing.T) { checkUnwritableFile(t, tt.src, tt.reason) })
	}
}

// Content is written into the FileSet of the imported repository, also when
// empty documents are before it: the manifest parser does not count them.
func TestImportInto_WritesAfterAnEmptyDocument(t *testing.T) {
	const set = "apiVersion: gh-infra/v1\nkind: FileSet\nmetadata: {owner: o}\nspec:\n  repositories: [%s]\n  files:\n    - path: f.txt\n      content: local\n"
	a, b := fmt.Sprintf(set, "a"), fmt.Sprintf(set, "b")
	const other = "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {owner: o, name: c}\nspec:\n  description: local\n---\n---\n"
	written := func(set string) string {
		return strings.Replace(set, "content: local\n", "content: |\n        remote\n", 1)
	}
	for target, want := range map[string]string{
		"o/a": other + written(a) + "---\n" + b,
		"o/b": other + a + "---\n" + written(b),
	} {
		t.Run(target, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "m.yaml")
			if err := os.WriteFile(path, []byte(other+a+"---\n"+b), 0o644); err != nil {
				t.Fatal(err)
			}
			captureOutput(t, func() {
				d, err := ImportInto(context.Background(), &importRunner{}, []string{target}, path)
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := d.Write(); err != nil {
					t.Error(err)
				}
			})
			if data, _ := os.ReadFile(path); string(data) != want {
				t.Errorf("got\n%s\nwant\n%s", data, want)
			}
		})
	}
}

func checkUnwritableFile(t *testing.T, src, reason string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	var d *ImportDiff
	out, _ := captureOutput(t, func() {
		var err error
		if d, err = ImportInto(context.Background(), &importRunner{}, []string{"o/a"}, path); err != nil {
			t.Error(err)
		}
	})
	if d == nil {
		t.Fatal("no result")
	}
	if d.HasChanges() || !d.HasWarnings() || len(d.DiffEntries()) != 0 {
		t.Errorf("HasChanges = %v, HasWarnings = %v, entries = %d", d.HasChanges(), d.HasWarnings(), len(d.DiffEntries()))
	}
	for _, want := range []string{"cannot be fully imported", "skip: the content could not be written to the manifest: " + reason} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if data, _ := os.ReadFile(path); string(data) != src {
		t.Errorf("the manifest changed:\n%s", data)
	}
}
