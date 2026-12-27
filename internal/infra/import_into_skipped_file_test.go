package infra

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// A template that cannot be rendered is in the plan with the reason, also
// when it is the only file, and is not taken for "no changes".
func TestImportInto_UnrenderableTemplateIsShown(t *testing.T) {
	dir := writeTree(t, map[string]string{"fs.yaml": fileSetOf("a", "    - path: f.txt\n      content: \"<% .Nope.X %>\"\n")})
	var d *ImportDiff
	out, _ := captureOutput(t, func() {
		var err error
		if d, err = ImportInto(context.Background(), &importRunner{}, []string{"o/a"}, filepath.Join(dir, "fs.yaml")); err != nil {
			t.Error(err)
		}
	})
	if d == nil || d.HasChanges() || !d.HasWarnings() {
		t.Fatalf("diff = %+v, want no changes and a warning", d)
	}
	if !strings.Contains(out, "skip: cannot render the template") {
		t.Errorf("the reason is not shown:\n%s", out)
	}
}
