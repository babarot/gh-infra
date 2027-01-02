package importer

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// contentsRunner answers the contents API from "owner/repo/path" → content.
type contentsRunner map[string]string

func (r contentsRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	repo, path, ok := strings.Cut(strings.TrimPrefix(args[1], "repos/"), "/contents/")
	if !ok || strings.Contains(path, "<%") {
		return nil, fmt.Errorf("unexpected command: %v", args)
	}
	content, ok := r[repo+"/"+path]
	if !ok {
		return nil, gh.ErrNotFound
	}
	return fmt.Appendf(nil, `{"content":%q,"encoding":"base64"}`, base64.StdEncoding.EncodeToString([]byte(content))), nil
}

func (r contentsRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r contentsRunner) RunOnce(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func parseDir(t *testing.T, dir string) *manifest.ParseResult {
	t.Helper()
	parsed, err := manifest.ParseAll(dir, manifest.ParseOptions{Resolver: manifest.NewSourceResolver(nil)})
	if err != nil {
		t.Fatalf("the manifests cannot be read: %v", err)
	}
	return parsed
}

// delivered returns what plan compares with GitHub: the content of every
// file of every repository, by "owner/repo/path".
func delivered(t *testing.T, parsed *manifest.ParseResult) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, doc := range parsed.FileDocs {
		for _, repo := range doc.Resource.Spec.Repositories {
			files, err := doc.Resource.FilesFor(repo)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				fullName := doc.Resource.RepoFullName(repo.Name)
				f, err := fileset.RenderFile(f, fullName)
				if err != nil {
					t.Fatalf("plan fails: %v", err)
				}
				out[fullName+"/"+f.Path] = strings.TrimRight(f.Content, "\n")
			}
		}
	}
	return out
}

// importFiles imports the files of repo from github into the manifests of
// dir. choose picks a mode other than the default; nil keeps the defaults.
func importFiles(t *testing.T, dir, repo string, github contentsRunner, choose func(Change) WriteMode) []Change {
	t.Helper()
	parsed := parseDir(t, dir)
	shares, err := countShares(parsed.FileDocs)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := DiffFiles(context.Background(), github, parsed.FileDocs, DiffFilesOptions{FilterRepo: repo, Shares: shares})
	if err != nil {
		t.Fatal(err)
	}
	manifests := map[string][]byte{}
	for _, doc := range parsed.FileDocs {
		if manifests[doc.SourcePath], err = os.ReadFile(doc.SourcePath); err != nil {
			t.Fatal(err)
		}
	}
	dropUnwritableModes(changes, manifests)
	shown := slices.Clone(changes)
	for i := range changes {
		mode := changes[i].EffectiveWriteMode()
		if changes[i].DefaultSkipReason != "" {
			mode = WriteSkip
		}
		if choose != nil {
			mode = choose(changes[i])
		}
		if changes[i].Type == fileset.ChangeUpdate {
			changes[i].UpdateTypeForMode(mode)
		}
	}
	if _, err := Write(&Result{FileChanges: changes, ManifestEdits: map[string][]byte{}}); err != nil {
		t.Fatal(err)
	}
	return shown
}

// Several files of several repositories, imported at once into documents
// where a patch may end up last, are written together.
func TestImportFiles_SeveralAtOnce(t *testing.T) {
	const last = "---\n" + fileSetHead + "  repositories: [z]\n  files:\n    - path: z\n      content: z\n"
	repos := map[string]string{
		"names":     "  repositories:\n    - a\n    - b\n",
		"flow":      "  repositories: [a, b]\n",
		"mappings":  "  repositories:\n    - name: a\n    - name: b\n",
		"overrides": "  repositories:\n    - a\n    - name: b\n      overrides:\n        - path: h\n          content: mine\n",
	}
	files := map[string]string{
		"inline":       "  files:\n    - path: h\n      content: H\n    - path: f\n      content: |\n        one\n        two\n    - path: g\n      content: |\n        uno\n        dos\n",
		"source":       "  files:\n    - path: h\n      content: H\n    - path: f\n      source: ./f\n    - path: g\n      source: ./f\n",
		"blank at end": "  files:\n    - path: h\n      content: H\n    - path: f\n      content: |\n        one\n\n        x\n    - path: g\n      content: |\n        one\n        two\n\n        x\n",
	}
	for repoName, r := range repos {
		for fileName, f := range files {
			for _, doc := range []string{r + f, f + r, r + f + last, f + r + last} {
				for _, target := range []string{"", "o/b"} {
					t.Run(repoName+"/"+fileName+"/"+target, func(t *testing.T) {
						t.Parallel()
						dir := t.TempDir()
						if err := os.WriteFile(filepath.Join(dir, "f"), []byte("one\ntwo\n"), 0o644); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(dir, "m.yaml"), []byte(fileSetHead+doc), 0o644); err != nil {
							t.Fatal(err)
						}
						want := delivered(t, parseDir(t, dir))
						github := contentsRunner(maps.Clone(want))
						for file, c := range github {
							if strings.HasSuffix(file, "/z") {
								continue
							}
							github[file] = strings.NewReplacer("one", "ONE "+file, "uno", "UNO "+file, "H", "H "+file, "mine", "MINE "+file+"\nmore").Replace(c) + "\n"
							if target == "" || strings.HasPrefix(file, target) {
								want[file] = strings.TrimSuffix(github[file], "\n")
							}
						}
						importFiles(t, dir, target, github, nil)
						if got := delivered(t, parseDir(t, dir)); !maps.Equal(got, want) {
							t.Errorf("got %q\nwant %q", got, want)
						}
						for _, c := range importFiles(t, dir, target, github, nil) {
							if c.Type != fileset.ChangeNoOp {
								t.Errorf("a second import still writes %s of %s", c.Path, c.Target)
							}
						}
					})
				}
			}
		}
	}
}

const fileSetHead = "apiVersion: gh-infra/v1\nkind: FileSet\nmetadata: {owner: o}\nspec:\n"

// Importing one repository leaves what every other repository gets as it
// was, and what it gets itself equal to GitHub, unless the change is skipped
// with a reason. A second import then finds nothing to write.
func TestImportFiles_ChangesOnlyTheImportedRepository(t *testing.T) {
	const patch = "      patches:\n        - |\n          --- a/f\n          +++ b/f\n          @@ -1 +1 @@\n          -P0\n          +P1\n"
	layouts := map[string]string{ // %s: the content (inline or source) of the entry
		"one repository":                "  repositories: [r]\n  files:\n    - path: f\n%s",
		"two repositories":              "  repositories:\n    - r # comment\n    - s\n  files:\n    - path: f\n%s",
		"two repositories, flow":        "  repositories: [s, r]\n  files:\n    - path: f\n%s",
		"two repositories, names":       "  repositories:\n    - name: r\n    - {name: s}\n  files:\n    - path: f\n%s",
		"two repositories, patches":     "  repositories: [r, s]\n  files:\n    - path: f\n%s" + patch,
		"one repository, patches":       "  repositories: [r]\n  files:\n    - path: f\n%s" + patch,
		"templated path":                "  repositories: [r, s]\n  files:\n    - path: \"<%% .Repo.Name %%>/f\"\n%s",
		"override of vars":              "  repositories:\n    - name: r\n      overrides:\n        - path: f\n          vars: {v: r}\n    - s\n  files:\n    - path: f\n%s",
		"override of another file":      "  repositories:\n    - name: r\n      overrides:\n        - path: g\n          content: mine\n    - s\n  files:\n    - path: g\n      content: G\n    - path: f\n%s",
		"override with patches":         "  repositories:\n    - name: r\n      overrides:\n        - path: f\n    " + strings.ReplaceAll(patch, "\n      ", "\n          ") + "    - s\n  files:\n    - path: f\n%s",
		"override that empties":         "  repositories:\n    - name: r\n      overrides:\n        - path: f\n          content: \"\"\n    - s\n  files:\n    - path: f\n%s",
		"override without patches":      "  repositories:\n    - name: r\n      overrides:\n        - path: f\n%[2]s          patches: []\n    - s\n  files:\n    - path: f\n      content: P0\n" + patch,
		"override in another FileSet":   "  repositories: [r]\n  files:\n    - path: f\n%[1]s---\n" + fileSetHead + "  repositories:\n    - name: s\n      overrides:\n        - path: h\n%[2]s  files:\n    - path: h\n      content: H\n",
		"the same entry in another one": "  repositories: [r]\n  files:\n    - path: f\n%[1]s---\n" + fileSetHead + "  repositories: [s]\n  files:\n    - path: f\n%[1]s",
	}
	contents := map[string]string{
		"plain":                      "P0\none\ntwo\nthree\n",
		"no final line break":        "P0\none\ntwo\nthree",
		"template":                   "P0\n# r notes\n- <% .Repo.Name %>\none\ngo <% .Repo.FullName %> x\ntwo\nthree\n",
		"template that has the name": "P0\n- r\n- <% .Repo.Name %>\none\ntwo\nthree\n",
		"control flow":               "P0\n<% if eq .Repo.Name \"r\" %>one<% end %>\ntwo\nthree\n",
	}
	edits := map[string]func(string) string{
		"unchanged":            func(s string) string { return s },
		"line changed":         func(s string) string { return strings.Replace(s, "two", "TWO", 1) },
		"line added":           func(s string) string { return strings.Replace(s, "one\n", "one\n- r\n", 1) },
		"first line changed":   func(s string) string { return "first\n" + s[strings.Index(s, "\n")+1:] },
		"notes changed":        func(s string) string { return strings.Replace(s, "# r notes\n- r", "# r NOTES\n* r", 1) },
		"placeholder removed":  func(s string) string { return strings.Replace(s, "- r\n", "", 1) },
		"template syntax":      func(s string) string { return s + "<%= erb %>\n" },
		"everything rewritten": func(string) string { return "new\n" },
		"empty":                func(string) string { return "" },
	}
	modes := map[string]func(Change) WriteMode{"default": nil, "write": func(c Change) WriteMode {
		for _, m := range c.AvailableModes {
			if m != WritePatch {
				return m
			}
		}
		return WriteSkip
	}}

	for layoutName, layout := range layouts {
		for contentName, content := range contents {
			for _, inline := range []bool{false, true} {
				for editName, edit := range edits {
					for modeName, choose := range modes {
						name := fmt.Sprintf("%s/%s/inline=%v/%s/%s", layoutName, contentName, inline, editName, modeName)
						t.Run(name, func(t *testing.T) {
							t.Parallel()
							dir := t.TempDir()
							entry := "      source: ./src\n"
							if inline {
								entry = "      content: |\n        " + strings.ReplaceAll(strings.TrimSuffix(content, "\n"), "\n", "\n        ") + "\n"
							} else if err := os.WriteFile(filepath.Join(dir, "src"), []byte(content), 0o644); err != nil {
								t.Fatal(err)
							}
							args := []any{entry}
							if strings.Contains(layout, "%[2]s") {
								args = append(args, strings.ReplaceAll(entry, "      ", "          "))
							}
							if err := os.WriteFile(filepath.Join(dir, "m.yaml"), fmt.Appendf(nil, fileSetHead+layout, args...), 0o644); err != nil {
								t.Fatal(err)
							}
							before := delivered(t, parseDir(t, dir))
							github := contentsRunner(maps.Clone(before))
							for file, c := range github {
								if strings.HasPrefix(file, "o/r/") && !strings.HasSuffix(file, "/g") {
									github[file] = edit(c)
								}
							}

							first := importFiles(t, dir, "o/r", github, choose)
							after := delivered(t, parseDir(t, dir))
							for file, was := range before {
								if !strings.HasPrefix(file, "o/r/") && choose == nil && after[file] != was {
									t.Errorf("%s changed to %q, was %q", file, after[file], was)
								}
							}
							for _, c := range first {
								file := c.Target + "/" + c.Path
								want := strings.TrimRight(github[file], "\n")
								if after[file] == want {
									continue
								}
								skipped := c.Reason != "" || c.DefaultSkipReason != "" || choose != nil && choose(c) == WriteSkip
								if !skipped || after[file] != before[file] {
									t.Errorf("%s = %q, want %q (%+v)", file, after[file], want, c)
								}
							}
							for i, c := range importFiles(t, dir, "o/r", github, choose) {
								if f := first[i]; c.Type == fileset.ChangeUpdate && f.DefaultSkipReason == "" && f.SupportsMode(c.EffectiveWriteMode()) && (choose == nil || choose(f) != WriteSkip) {
									t.Errorf("a second import still writes %s: %+v", c.Path, c)
								}
							}
						})
					}
				}
			}
		}
	}
}

// The content of an override that empties a file is the override's own:
// writing it, even when the user picks that, leaves the entry of files and
// the repositories that receive it as they are.
func TestImportFiles_IntoAnEmptyOverride(t *testing.T) {
	inline := func(c Change) WriteMode {
		if !c.SupportsMode(WriteInline) {
			t.Errorf("%s cannot be written: %s", c.Path, c.Reason)
		}
		return WriteInline
	}
	for name, base := range map[string]string{
		"inline": "      content: |\n        base\n",
		"source": "      source: ./src\n",
	} {
		for modeName, choose := range map[string]func(Change) WriteMode{"default": nil, "write": inline} {
			t.Run(name+"/"+modeName, func(t *testing.T) {
				dir := t.TempDir()
				doc := fileSetHead + "  repositories:\n    - name: r\n      overrides:\n        - path: f\n          content: \"\"\n    - s\n  files:\n    - path: f\n" + base
				for file, content := range map[string]string{"m.yaml": doc, "src": "base\n"} {
					if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}

				importFiles(t, dir, "o/r", contentsRunner{"o/r/f": "new\n"}, choose)

				want := map[string]string{"o/r/f": "new", "o/s/f": "base"}
				if got := delivered(t, parseDir(t, dir)); !maps.Equal(got, want) {
					t.Errorf("delivered = %q, want %q", got, want)
				}
			})
		}
	}
}

// A file emptied on GitHub is written as an empty file, not as a file whose
// content is left out.
func TestImportFiles_EmptiedOnGitHub(t *testing.T) {
	for name, doc := range map[string]string{
		"entry":    "  repositories: [r]\n  files:\n    - path: f\n      content: |\n        x\n",
		"override": "  repositories:\n    - name: r\n      overrides:\n        - path: f\n          content: |\n            x\n  files:\n    - path: f\n      content: base\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "m.yaml"), []byte(fileSetHead+doc), 0o644); err != nil {
				t.Fatal(err)
			}
			importFiles(t, dir, "o/r", contentsRunner{"o/r/f": ""}, nil)
			if got := delivered(t, parseDir(t, dir))["o/r/f"]; got != "" {
				t.Errorf("delivered = %q, want an empty file", got)
			}
		})
	}
}

// A repository selected in another case than the FileSet spells it is
// compared as plan renders it, with the FileSet's spelling.
func TestImportFiles_NameInAnotherCase(t *testing.T) {
	dir := t.TempDir()
	doc := fileSetHead + "  repositories: [a]\n  files:\n    - path: f\n      content: |\n        name <% .Repo.FullName %>\n        one\n"
	if err := os.WriteFile(filepath.Join(dir, "fs.yaml"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	var key, content string
	for k, v := range delivered(t, parseDir(t, dir)) {
		key, content = k, v
	}
	name := strings.TrimSuffix(key, "/f")
	changes := importFiles(t, dir, strings.ToUpper(name), contentsRunner{key: content + "\ntwo\n"}, nil)
	if len(changes) != 1 || changes[0].Type != fileset.ChangeUpdate || strings.TrimRight(changes[0].Current, "\n") != content {
		t.Fatalf("changes = %+v, want the line added on GitHub, compared with %q", changes, content)
	}
	if got := delivered(t, parseDir(t, dir))[key]; got != content+"\ntwo" {
		t.Errorf("after the import plan has %q, want what GitHub has", got)
	}
}
