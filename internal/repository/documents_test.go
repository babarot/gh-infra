package repository

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

// A variable whose value ends a document that another one follows is set with
// its last line break, and is then up to date.
func TestApplyProperties_ValueEndsADocument(t *testing.T) {
	const doc = "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {name: r, owner: o}\nspec:\n  variables:\n    - name: V\n      value: "
	for value, want := range map[string]string{
		"|\n        a\n":            "a\n",
		"|-\n        a\n":           "a",
		"|+\n        a\n\n":         "a\n\n",
		">\n        a\n        b\n": "a b\n",
	} {
		t.Run(value, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "m.yaml")
			if err := os.WriteFile(path, []byte(doc+value+"---\nkind: Other\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			repos, err := manifest.ParsePath(path)
			if err != nil || len(repos) != 1 {
				t.Fatalf("err = %v, %d repositories", err, len(repos))
			}
			after := checkApplyProperties(t, propState(), repos[0], false)
			if got := after.Variables["V"]; got != want {
				t.Errorf("V = %q, want %q", got, want)
			}
		})
	}
}
