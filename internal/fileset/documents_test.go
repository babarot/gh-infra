package fileset

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

// A file whose content ends a document that another one follows is committed
// with its last line break, and is then up to date.
func TestDocuments_PlanApplyPlan(t *testing.T) {
	const doc = "apiVersion: gh-infra/v1\nkind: FileSet\nmetadata: {owner: owner}\nspec:\n  repositories: [repo]\n  files:\n    - path: "
	for name, tt := range map[string]struct{ file, want string }{
		"|":    {"f\n      content: |\n        a\n", "a\n"},
		"|-":   {"f\n      content: |-\n        a\n", "a"},
		"|+":   {"f\n      content: |+\n        a\n\n", "a\n\n"},
		">":    {"f\n      content: >\n        a\n        b\n", "a b\n"},
		"vars": {"f\n      content: |\n        <% .Vars.v %>\n        end\n      vars:\n        v: |\n          a\n", "a\n\nend\n"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "m.yaml")
			if err := os.WriteFile(path, []byte(doc+tt.file+"---\nkind: Other\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			f := &fakeFiles{files: map[string]string{"other": "x"}}
			plan := func() []Change {
				t.Helper()
				parsed, err := manifest.ParseAll(path, manifest.ParseOptions{Resolver: manifest.NewSourceResolver(nil)})
				if err != nil {
					t.Fatal(err)
				}
				tracker := &recordingTracker{}
				changes, err := NewProcessor(f, nil).Plan(context.Background(), parsed.FileSets, "", tracker)
				if err != nil || len(tracker.errors) > 0 {
					t.Fatal(err, tracker.errors)
				}
				return changes
			}
			for _, r := range NewProcessor(f, nil).Apply(context.Background(), plan(), ApplyOptions{Via: manifest.ViaPush}, nil) {
				if r.Err != nil {
					t.Fatal(r.Err)
				}
			}
			if want := map[string]string{"other": "x", "f": tt.want}; !maps.Equal(f.files, want) {
				t.Errorf("GitHub has %q, want %q", f.files, want)
			}
			if HasChanges(plan()) {
				t.Error("the second plan has changes")
			}
		})
	}
}
