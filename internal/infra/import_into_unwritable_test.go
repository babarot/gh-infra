package infra

import (
	"context"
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
		// The YAML library does not reach the documents after two separators
		// in a row; once it does, this case is written.
		"library: after an empty document": {repo + "---\n---\n" + set + "      content: local\n", "document 2 of the file cannot be found"},
		"content read through an alias":    {repo + "---\n" + set + "      content: &c local\n  commit_message: *c\n", "spec.files[0].content is also read through an alias (*c)"},
	} {
		t.Run(name, func(t *testing.T) { checkUnwritableFile(t, tt.src, tt.reason) })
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
