package manifest

import (
	"context"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const fixPatch = "--- a/f\n+++ b/f\n@@ -1 +1 @@\n-foo\n+bar\n"

// parseManifest parses doc next to a few local files. A github:// source is
// an empty file, or a directory without files when it ends in none/.
func parseManifest(t *testing.T, doc string) (*FileSet, error) {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"m.yaml": doc, "foo.txt": "foo\n", "empty.txt": "", "fix.patch": fixPatch,
		"dir/a": "a", "empty/": "",
	})
	resolver := NewSourceResolver(func(_ context.Context, args ...string) ([]byte, error) {
		if strings.HasSuffix(args[1], "/none") {
			return []byte("[]"), nil
		}
		return fmt.Appendf(nil, `{"content":%q,"encoding":"base64"}`, base64.StdEncoding.EncodeToString(nil)), nil
	})
	parsed, err := ParseAll(filepath.Join(dir, "m.yaml"), ParseOptions{Resolver: resolver})
	if err != nil {
		if !strings.Contains(err.Error(), filepath.Join(dir, "m.yaml")) {
			t.Errorf("the error does not name the manifest: %v", err)
		}
		return nil, err
	}
	return parsed.FileSets[0], nil
}

func fileEntriesDoc(overrides, files string) string {
	if overrides != "" {
		overrides = "\n      overrides:\n" + overrides
	}
	return "kind: FileSet\nmetadata: {owner: o, name: shared}\nspec:\n  repositories:\n    - name: r" + overrides + "\n  files:\n" + files
}

// An entry of files has to say what the file is: a forgotten source: line
// would otherwise empty the file. content: "" says an empty file.
func TestParse_FilesNeedContentOrSource(t *testing.T) {
	const required = `content or source is required; for an empty file, write content: ""`
	for name, tt := range map[string]struct{ entry, want string }{
		"path alone":             {"", required},
		"content without value":  {"      content:\n", required},
		"content: ~":             {"      content: ~\n", required},
		"empty source":           {"      source: \"\"\n", required},
		"other fields":           {"      executable: true\n      reconcile: create_only\n", required},
		"both, content empty":    {"      content: \"\"\n      source: foo.txt\n", "cannot have both content and source"},
		"both":                   {"      content: x\n      source: foo.txt\n", "cannot have both content and source"},
		"empty content":          {"      content: \"\"\n", ""},
		"empty block":            {"      content: |\n      executable: false\n", ""},
		"tagged":                 {"      content: !!str\n", ""},
		"unquoted number":        {"      content: 1\n", ""},
		"empty file":             {"      source: empty.txt\n", ""},
		"empty file on GitHub":   {"      source: github://o/src/empty.txt\n", ""},
		"source, content null":   {"      content:\n      source: foo.txt\n", ""},
		"directory without file": {"      source: ./empty/\n", "f: source ./empty/ has no files"},
		"the same on GitHub":     {"      source: github://o/src/none/\n", "f: source github://o/src/none/ has no files"},
	} {
		t.Run(name, func(t *testing.T) {
			entry := "    - path: ok\n      content: x\n    - path: f\n" + tt.entry
			for kind, doc := range map[string]string{
				"FileSet": fileEntriesDoc("", entry),
				"File":    "kind: File\nmetadata: {owner: o, name: shared}\nspec:\n  files:\n" + entry,
			} {
				_, err := parseManifest(t, doc)
				if tt.want == "" {
					if err != nil {
						t.Errorf("%s: %v", kind, err)
					}
					continue
				}
				want := []string{kind + ` "o/shared": `, tt.want}
				if !strings.Contains(tt.want, "has no files") {
					want = append(want, "spec.files[1] (f): ")
				}
				for _, w := range want {
					if err == nil || !strings.Contains(err.Error(), w) {
						t.Errorf("%s: err = %v, want %q", kind, err, w)
					}
				}
			}
		})
	}
}

func TestParse_ContentThroughAnchors(t *testing.T) {
	fs, err := parseManifest(t, "kind: FileSet\nmetadata: {owner: o}\nspec:\n  commit_message: &empty \"\"\n  repositories:\n"+
		"    - name: r\n      overrides:\n        - &entry\n          path: a\n          content: \"\"\n"+
		"        - path: b\n          content: *empty\n"+
		"        - path: c\n          <<: &fields {content: \"\"}\n"+
		"    - name: s\n      overrides:\n        - *entry\n"+
		"  files:\n    - {path: a, content: A}\n    - {path: b, content: B}\n    - {path: c, content: C}\n")
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{{"", "", ""}, {"", "B", "C"}} {
		for j, f := range filesFor(t, fs, fs.Spec.Repositories[i]) {
			if f.Content != want[j] {
				t.Errorf("%s of %s = %q, want %q", f.Path, fs.Spec.Repositories[i].Name, f.Content, want[j])
			}
		}
	}
}

// An override is checked as an entry of files is, except that it may leave
// out content and source.
func TestParse_OverridesAreValidated(t *testing.T) {
	const dir = "    - path: f\n      source: ./dir/\n"
	const file = "    - path: f\n      source: foo.txt\n"
	for name, tt := range map[string]struct{ override, files, want string }{
		"reconcile":              {"          reconcile: create-only\n", file, `spec.repositories[0].overrides[0] (f): invalid reconcile "create-only" (must be one of: `},
		"both":                   {"          content: x\n          source: foo.txt\n", file, "spec.repositories[0].overrides[0] (f): cannot have both content and source"},
		"both, content empty":    {"          content: \"\"\n          source: foo.txt\n", file, "spec.repositories[0].overrides[0] (f): cannot have both content and source"},
		"empty content, a dir":   {"          content: \"\"\n", dir, "gives a directory entry a single file"},
		"missing patch file":     {"          patches: [none.patch]\n", file, "resolve patches for f: patches[0]"},
		"no content":             {"          patches: [fix.patch]\n", file, ""},
		"fields of a dir":        {"          description: x\n", dir, ""},
		"deprecated reconcile":   {"          reconcile: patch\n", file, ""},
		"path alone":             {"", file, ""},
		"directory without file": {"          source: ./empty/\n", dir, "f: source ./empty/ has no files"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseManifest(t, fileEntriesDoc("        - path: f\n"+tt.override, tt.files))
			if tt.want == "" {
				if err != nil {
					t.Error(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

// What an override leaves out is inherited, and what it empties is empty.
func TestParse_EmptyOverrides(t *testing.T) {
	for name, tt := range map[string]struct {
		override, content string
		patches           []string
		sourced           bool // still backed by foo.txt
	}{
		"fields only":            {"          description: x\n", "foo\n", []string{fixPatch}, true},
		"patches":                {"          patches: [fix.patch, fix.patch]\n", "foo\n", []string{fixPatch, fixPatch}, true},
		"no patches":             {"          patches: []\n", "foo\n", []string{}, true},
		"content null":           {"          content:\n", "foo\n", []string{fixPatch}, true},
		"empty content":          {"          content: \"\"\n          patches: []\n", "", []string{}, false},
		"empty content, patches": {"          content: \"\"\n", "", []string{fixPatch}, false},
		"empty file":             {"          source: empty.txt\n          patches: []\n", "", []string{}, false},
		"empty file on GitHub":   {"          source: github://o/src/e\n          patches: []\n", "", []string{}, false},
		"source, no patches":     {"          source: foo.txt\n          patches: []\n", "foo\n", []string{}, true},
		"source":                 {"          source: foo.txt\n", "foo\n", []string{fixPatch}, true},
	} {
		t.Run(name, func(t *testing.T) {
			fs, err := parseManifest(t, fileEntriesDoc("        - path: f\n"+tt.override,
				"    - path: f\n      source: foo.txt\n      patches: [fix.patch]\n"))
			if err != nil {
				t.Fatal(err)
			}
			f := filesFor(t, fs, fs.Spec.Repositories[0])[0]
			if f.Content != tt.content {
				t.Errorf("content = %q, want %q", f.Content, tt.content)
			}
			if len(f.Patches) != len(tt.patches) || len(f.Patches) > 0 && !reflect.DeepEqual(f.Patches, tt.patches) {
				t.Errorf("patches = %q, want %q", f.Patches, tt.patches)
			}
			if sourced := filepath.Base(f.OriginalSource) == "foo.txt"; sourced != tt.sourced {
				t.Errorf("OriginalSource = %q", f.OriginalSource)
			}
		})
	}
}

func TestParse_PatchFilesOfInlineContent(t *testing.T) {
	const entry = "    - path: f\n      content: |\n        foo\n      patches: [fix.patch]\n"
	for _, doc := range []string{fileEntriesDoc("", entry), "kind: File\nmetadata: {owner: o, name: r}\nspec:\n  files:\n" + entry} {
		fs, err := parseManifest(t, doc)
		if err != nil {
			t.Fatal(err)
		}
		if got := fs.Spec.Files[0].Patches; !reflect.DeepEqual(got, []string{fixPatch}) {
			t.Errorf("patches = %q, want the content of the file", got)
		}
	}
}
