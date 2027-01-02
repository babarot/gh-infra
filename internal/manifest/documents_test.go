package manifest

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/babarot/go-yaml/v2"
)

const fileSetContent = "apiVersion: gh-infra/v1\nkind: FileSet\nmetadata: {owner: o}\nspec:\n  repositories: [r]\n  files:\n    - path: f\n      content: "

// A document is read the same whether or not another one follows it.
func TestSplitDocuments_KeepsValues(t *testing.T) {
	values := map[string]string{
		"|": "|\n        a\n", "|-": "|-\n        a\n", "|+": "|+\n        a\n",
		"| and a blank line": "|\n        a\n\n", "|+ and a blank line": "|+\n        a\n\n",
		"| and a comment": "|\n        a\n# c\n",
		">":               ">\n        a\n        b\n", ">-": ">-\n        a\n        b\n", ">+": ">+\n        a\n\n",
		"plain": "a\n", "quoted": "\"a\\n\"\n",
	}
	separators := []string{"---\n", "--- \n", "--- # c\n", "...\n---\n", "---\n\n---\n"}
	for name, value := range values {
		for _, separator := range separators {
			for _, lineBreak := range []string{"\n", "\r\n"} {
				t.Run(fmt.Sprintf("%s/%q/%q", name, separator, lineBreak), func(t *testing.T) {
					data := strings.ReplaceAll(fileSetContent+value+separator+fileSetContent+value, "\n", lineBreak)

					var want []string // the file read as a whole
					dec := yaml.NewDecoder(strings.NewReader(data))
					for {
						var fs FileSet
						err := dec.Decode(&fs)
						if errors.Is(err, io.EOF) {
							break
						}
						if err != nil {
							t.Fatal(err)
						}
						if len(fs.Spec.Files) > 0 {
							want = append(want, fs.Spec.Files[0].Content)
						}
					}
					if len(want) != 2 {
						t.Fatalf("the YAML library reads %q, want two documents", want)
					}

					parsed, err := ParseAll(writeManifest(t, data), fileOpts())
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for _, fs := range parsed.FileSets {
						got = append(got, fs.Spec.Files[0].Content)
					}
					if fmt.Sprintf("%q", got) != fmt.Sprintf("%q", want) {
						t.Errorf("content = %q, want %q", got, want)
					}
				})
			}
		}
	}
}

// What YAML does not see as a separator is still one: a document that could be
// read with it stays readable.
func TestSplitDocuments_SeparatorWithoutSpace(t *testing.T) {
	repo := "kind: Repository\napiVersion: gh-infra/v1\nmetadata: {name: %s, owner: o}\n"
	parsed, err := ParseAll(writeManifest(t, fmt.Sprintf(repo+"---"+repo, "a", "b")), fileOpts())
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Repositories) != 2 {
		t.Errorf("%d repositories, want 2", len(parsed.Repositories))
	}
}

// Errors give the position in the file, whichever document they are in.
func TestParseAll_ErrorPositions(t *testing.T) {
	good := "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {name: a, owner: o}\nspec:\n  description: x\n"
	bad := "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {name: b, owner: o}\nspec:\n  BAD: x\n"
	for name, data := range map[string]string{
		"first document":                  bad,
		"first, after a separator":        "---\n" + bad,
		"second":                          good + "---\n" + bad,
		"second, CRLF":                    strings.ReplaceAll(good+"---\n"+bad, "\n", "\r\n"),
		"second, comment on the line":     good + "--- # c\n" + bad,
		"third":                           good + "---\n" + strings.Replace(good, "name: a", "name: c", 1) + "---\n" + bad,
		"after an empty document":         good + "---\n\n---\n" + bad,
		"on the line of the separator":    good + "--- {kind: Repository, BAD: 1}\n",
		"value of the wrong type":         good + "---\n" + strings.Replace(bad, "BAD: x", "visibility: [BAD]", 1),
		"syntax":                          good + "---\n" + strings.Replace(bad, "BAD: x", "BAD: x: y", 1),
		"kind":                            good + "---\nkind: [BAD]\n",
		"second, separator with no space": good + "---kind: Repository\nspec:\n  BAD: x\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseAll(writeManifest(t, data), fileOpts())
			var yamlErr yaml.Error
			if !errors.As(err, &yamlErr) {
				t.Fatalf("err = %v, want one with a position", err)
			}
			line := yamlErr.GetToken().Position.Line
			lines := strings.Split(data, "\n")
			if line > len(lines) || !strings.Contains(lines[line-1], "BAD") {
				t.Errorf("error at line %d of\n%s\n%v", line, data, err)
			}
			if name == "on the line of the separator" {
				if col := yamlErr.GetToken().Position.Column; !strings.HasPrefix(lines[line-1][col-1:], "BAD") {
					t.Errorf("column = %d of %q", col, lines[line-1])
				}
			}
		})
	}
}

// A YAML file that is no manifest is skipped, whatever its root is.
func TestParseAll_OtherYAML(t *testing.T) {
	const repo = "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {name: a, owner: o}\n"
	strict := fileOpts()
	strict.FailOnUnknown = true
	for name, tt := range map[string]struct {
		data string
		skip bool
	}{
		"list":                    {"- a\n- b\n", true},
		"list of mappings":        {"- name: a\n  apiVersion: v1\n", true},
		"text":                    {"just text\n", true},
		"null":                    {"~\n", true},
		"list with an anchor":     {"&x\n- a\n", true},
		"list with a manifest":    {"- apiVersion: gh-infra/v1\n  kind: Repository\n", false},
		"manifest later in it":    {"- a\n- apiVersion: gh-infra/v1\n", false},
		"not YAML":                {"- a\nb: [\n", false},
		"kind of the wrong type":  {"kind: [a]\n", false},
		"list with unclosed item": {"- [a\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for file, data := range map[string]string{"a.yaml": tt.data, "b.yaml": repo, "c.yaml": strings.Replace(repo, "name: a", "name: c", 1) + "---\n" + tt.data} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			parsed, err := ParseAll(dir, fileOpts())
			if tt.skip && (err != nil || len(parsed.Repositories) != 2 || len(parsed.Warnings) != 0) {
				t.Errorf("err = %v, want the file skipped without a warning", err)
			}
			if !tt.skip && err == nil {
				t.Error("no error")
			}
			if _, err := ParseAll(filepath.Join(dir, "a.yaml"), strict); err == nil {
				t.Error("no error with FailOnUnknown")
			}
		})
	}
}

// Messages show the path of a manifest from the home directory on.
func TestParseAll_DisplayedPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	sep := string(filepath.Separator)
	repo := "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {name: a, owner: o}\nspec:\n"
	set := "apiVersion: gh-infra/v1\nkind: RepositorySet\nmetadata: {owner: o}\n"
	file := "apiVersion: gh-infra/v1\nkind: File\nmetadata: {name: a, owner: o}\n"
	fileSet := "apiVersion: gh-infra/v1\nkind: FileSet\nmetadata: {owner: o}\n"
	for name, data := range map[string]string{
		"syntax":               "a: [\n",
		"Repository field":     repo + "  bogus: x\n",
		"Repository value":     repo + "  visibility: bogus\n",
		"RepositorySet field":  set + "bogus: x\n",
		"RepositorySet value":  set + "repositories:\n  - name: a\n    spec: {visibility: bogus}\n",
		"RepositorySet base":   set + "defaults:\n  spec: {visibility: bogus}\nrepositories: []\n",
		"File field":           file + "bogus: x\n",
		"File value":           file + "spec:\n  files:\n    - {path: /f, content: x}\n",
		"File source":          file + "spec:\n  files:\n    - {path: f, source: ./none}\n",
		"File patch":           file + "spec:\n  files:\n    - {path: f, content: x, patches: [./none]}\n",
		"FileSet field":        fileSet + "bogus: x\n",
		"FileSet source":       fileSet + "spec:\n  repositories: [a]\n  files:\n    - {path: f, source: ./none}\n",
		"FileSet override":     fileSet + "spec:\n  repositories:\n    - name: a\n      overrides:\n        - {path: f, source: ./none}\n  files:\n    - {path: f, content: x}\n",
		"FileSet no such file": fileSet + "spec:\n  repositories:\n    - name: a\n      overrides:\n        - {path: g, content: x}\n  files:\n    - {path: f, content: x}\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(home, "m.yaml")
			if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := ParseAll(path, fileOpts())
			if err == nil {
				t.Fatal("no error")
			}
			if strings.Contains(err.Error(), home) || !strings.Contains(err.Error(), "~"+sep+"m.yaml") {
				t.Errorf("err = %v, want the path as ~%sm.yaml", err, sep)
			}
		})
	}

	_, err := ParseAll(filepath.Join(home, "none"), fileOpts())
	if !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), home) {
		t.Errorf("no such path: err = %v", err)
	}
	if _, err = ResolvePaths([]string{home, filepath.Join(home, "a")}); err == nil || strings.Contains(err.Error(), home) {
		t.Errorf("overlapping paths: err = %v", err)
	}

	path := filepath.Join(home, "m.yaml")
	if err := os.WriteFile(path, []byte(repo+"  variables:\n    - {name: A, value: 1.10}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseAll(path, fileOpts())
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Warnings) != 1 || strings.Contains(parsed.Warnings[0], home) {
		t.Errorf("warnings = %q", parsed.Warnings)
	}
	if got := parsed.RepositoryDocs[0].SourcePath; got != path {
		t.Errorf("SourcePath = %q, which is read again, want %q", got, path)
	}
}

func writeManifest(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}
