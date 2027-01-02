package importer

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/yamledit"
)

// yamledit has its own copy of how the manifest parser splits a file into
// documents. They agree on which document has a number, and on the value that
// ends one: adding a key after it is refused only if it changes.
func TestDocuments_ParserAndEditorAgree(t *testing.T) {
	descriptions := []string{"|\n    a\n    b\n", "|-\n    a\n", "|+\n    a\n\n", ">\n    a\n    b\n", ">+\n    a\n\n", "|\n    a\n\n", "a\n"}
	for _, start := range []string{"", "---\n", "\n\n", "# c\n---\n"} {
		for _, separator := range []string{"---\n", "--- # c\n", "...\n---\n", "---\n\n---\n", "---\n# c\n---\n"} {
			for _, description := range descriptions {
				t.Run(fmt.Sprintf("%q/%q/%q", start, separator, description), func(t *testing.T) {
					var data strings.Builder
					data.WriteString(start)
					for i := range 3 {
						if i > 0 {
							data.WriteString(separator)
						}
						fmt.Fprintf(&data, "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {name: r%d, owner: o}\nspec:\n  description: %s", i, description)
					}
					path := filepath.Join(t.TempDir(), "m.yaml")
					read := func(data string) []*manifest.RepositoryDocument {
						t.Helper()
						if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
							t.Fatal(err)
						}
						parsed, err := manifest.ParseAll(path)
						if err != nil {
							t.Fatal(err)
						}
						if len(parsed.RepositoryDocs) != 3 {
							t.Fatalf("%d repositories, want 3:\n%s", len(parsed.RepositoryDocs), data)
						}
						return parsed.RepositoryDocs
					}
					before := read(data.String())
					for i, doc := range before {
						out, err := yamledit.Merge([]byte(data.String()), doc.DocIndex, "$.spec", map[string]any{"homepage": "https://example.com"})
						if err != nil {
							t.Fatalf("edit of r%d: %v", i, err)
						}
						for j, after := range read(string(out)) {
							spec := after.Resource.Spec
							if edited := spec.Homepage != nil; edited != (i == j) {
								t.Errorf("editing r%d: r%d edited = %v", i, j, edited)
							}
							if got, want := *spec.Description, *before[j].Resource.Spec.Description; got != want {
								t.Errorf("editing r%d: description of r%d = %q, want %q", i, j, got, want)
							}
						}
					}
				})
			}
		}
	}
}

// One import writes an override after a patch that ends a document, whether
// or not it writes that patch too.
func TestImportFiles_AfterAPatchThatEndsADocument(t *testing.T) {
	const doc = fileSetHead + `  files:
    - path: f
      source: ./src
    - path: g
      source: ./src
  repositories:
    - s
    - name: r
      overrides:
        - path: f
          patches:
            - |
              --- a/f
              +++ b/f
              @@ -1 +1 @@
              -P0
              +P1
---
` + fileSetHead + "  repositories: [z]\n  files:\n    - path: z\n      content: z\n"
	for name, changed := range map[string][]string{"another file": {"o/r/g"}, "both files": {"o/r/f", "o/r/g"}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for file, content := range map[string]string{"src": "P0\none\ntwo\nthree\n", "m.yaml": doc} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want := delivered(t, parseDir(t, dir))
			for _, file := range changed {
				want[file] = strings.Replace(want[file], "two", "TWO", 1)
			}
			github := contentsRunner(maps.Clone(want))

			for _, c := range importFiles(t, dir, "o/r", github, nil) {
				if c.Reason != "" || c.DefaultSkipReason != "" {
					t.Errorf("%s is not written: %s%s", c.Path, c.Reason, c.DefaultSkipReason)
				}
			}
			if got := delivered(t, parseDir(t, dir)); !maps.Equal(got, want) {
				t.Errorf("got %q\nwant %q", got, want)
			}
			for _, c := range importFiles(t, dir, "o/r", github, nil) {
				if c.Type != fileset.ChangeNoOp {
					t.Errorf("a second import still writes %s", c.Path)
				}
			}
		})
	}
}
