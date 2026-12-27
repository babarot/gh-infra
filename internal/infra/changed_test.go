package infra

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

// gitRepo creates a git repository in a temp dir with files committed, and
// returns its root (symlinks resolved) after changing into it.
func gitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := normalizePath(t.TempDir())
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	git(t, dir, "init", "-q", "-b", "main")
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "init")
	t.Chdir(dir)
	return dir
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func changedList(t *testing.T, c *gitChanges) []string {
	t.Helper()
	var out []string
	for p := range c.paths {
		rel, err := filepath.Rel(c.toplevel, p)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, filepath.ToSlash(rel))
	}
	sort.Strings(out)
	return out
}

func TestChangedSince(t *testing.T) {
	dir := gitRepo(t, map[string]string{
		"a.yaml":           "a",
		"b.yaml":           "b",
		"old.yaml":         "old",
		"templates/ci.yml": "ci",
	})
	git(t, dir, "checkout", "-q", "-b", "feature")
	writeFile(t, filepath.Join(dir, "a.yaml"), "a2") // committed on the branch
	git(t, dir, "mv", "old.yaml", "new.yaml")
	git(t, dir, "commit", "-q", "-am", "change")

	// main moves on after the branch point; merge-base semantics ignore it.
	git(t, dir, "checkout", "-q", "main")
	writeFile(t, filepath.Join(dir, "b.yaml"), "b2")
	git(t, dir, "commit", "-q", "-am", "main moves")
	git(t, dir, "checkout", "-q", "feature")

	writeFile(t, filepath.Join(dir, "templates/ci.yml"), "ci2")  // uncommitted
	writeFile(t, filepath.Join(dir, "other/untracked.txt"), "x") // untracked, outside the cwd below

	// Run from a subdirectory: untracked files elsewhere must still count.
	t.Chdir(filepath.Join(dir, "templates"))
	changes, err := changedSince(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if changes.toplevel != dir {
		t.Errorf("toplevel = %s, want %s", changes.toplevel, dir)
	}
	got := strings.Join(changedList(t, changes), " ")
	want := "a.yaml new.yaml old.yaml other/untracked.txt templates/ci.yml"
	if got != want {
		t.Errorf("changed = %s, want %s", got, want)
	}

	if _, err := changedSince(context.Background(), "no-such-ref"); err == nil || !strings.Contains(err.Error(), "bad revision") {
		t.Errorf("expected a bad revision error, got %v", err)
	}
}

func TestParseChanged_Selects(t *testing.T) {
	const fileSet = `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - %s
  files:
    - path: %s
      source: %s
`
	repo := func(name string) string {
		return "apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: org\n  name: " + name + "\nspec:\n  description: x\n"
	}
	dir := gitRepo(t, map[string]string{
		"repos/a.yaml":             repo("a"),
		"repos/b.yaml":             repo("b"),
		"repos/ci.yaml":            sprintf(fileSet, "a", ".github/ci.yml", "../templates/ci.yml"),
		"repos/hooks.yaml":         sprintf(fileSet, "b", ".hooks", "../templates/hooks/"),
		"repos/remote.yaml":        sprintf(fileSet, "name: c\n      overrides:\n        - path: x.txt\n          source: github://org/src/empty\n          patches: []", "x.txt", "github://org/src/x.txt") + "      patches:\n        - ../patches/x.patch\n",
		"repos/inline.yaml":        strings.Replace(sprintf(fileSet, "d", "i.txt", "x"), "source: x", "content: |\n        a\n      patches:\n        - ../patches/inline.patch", 1),
		"repos/override.yaml":      sprintf(fileSet, "name: e\n      overrides:\n        - path: o.txt\n          patches: [../patches/override.patch]", "o.txt", "../templates/o.txt"),
		"templates/o.txt":          "o",
		"patches/inline.patch":     "--- a/i.txt\n+++ b/i.txt\n@@ -1 +1 @@\n-a\n+b\n",
		"patches/override.patch":   "--- a/o.txt\n+++ b/o.txt\n",
		"templates/ci.yml":         "ci",
		"templates/hooks/pre":      "pre",
		"patches/x.patch":          "--- a/x.txt\n+++ b/x.txt\n",
		"templates/unused/file.md": "u",
	})
	paths := []string{filepath.Join(dir, "repos")}
	noRemote := manifest.ParseOptions{Resolver: manifest.NewSourceResolver(func(ctx context.Context, args ...string) ([]byte, error) {
		t.Fatalf("unexpected gh call: %v", args)
		return nil, nil
	})}

	selected := func(t *testing.T) []string {
		t.Helper()
		parsed, _, err := parseChanged(context.Background(), paths, "HEAD", "", noRemote)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, r := range parsed.Repositories {
			names = append(names, "repo:"+r.Metadata.Name)
		}
		for _, fs := range parsed.FileSets {
			names = append(names, "fileset:"+fs.Spec.Repositories[0].Name)
		}
		sort.Strings(names)
		return names
	}
	reset := func() { git(t, dir, "checkout", "-q", "."); git(t, dir, "clean", "-qfd") }

	for _, tt := range []struct {
		name   string
		change func()
		want   string
	}{
		{"nothing", func() {}, ""},
		{"manifest", func() { writeFile(t, filepath.Join(dir, "repos/a.yaml"), repo("a")+"  homepage: y\n") }, "repo:a"},
		{"template file", func() { writeFile(t, filepath.Join(dir, "templates/ci.yml"), "ci2") }, "fileset:a"},
		{"file added to source dir", func() { writeFile(t, filepath.Join(dir, "templates/hooks/post"), "post") }, "fileset:b"},
		{"patch file", func() { writeFile(t, filepath.Join(dir, "patches/x.patch"), "--- a/x.txt\n+++ b/x.txt\n\n") }, ""},
		{"patch file of inline content", func() { writeFile(t, filepath.Join(dir, "patches/inline.patch"), "--- a/i.txt\n") }, "fileset:d"},
		{"patch file of an override", func() { writeFile(t, filepath.Join(dir, "patches/override.patch"), "--- a/o.txt\n") }, "fileset:e"},
		{"unrelated file", func() { writeFile(t, filepath.Join(dir, "templates/unused/file.md"), "u2") }, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer reset()
			tt.change()
			if tt.name == "patch file" {
				// The remote FileSet is selected; parsing it again fetches its
				// github:// source, which noRemote rejects.
				if _, _, err := parseChanged(context.Background(), paths, "HEAD", "", manifest.ParseOptions{
					Resolver: manifest.NewSourceResolver(func(ctx context.Context, args ...string) ([]byte, error) {
						return nil, errFetched
					}),
				}); err == nil || !strings.Contains(err.Error(), errFetched.Error()) {
					t.Errorf("expected the remote FileSet to be selected and fetched, got %v", err)
				}
				return
			}
			if got := strings.Join(selected(t), " "); got != tt.want {
				t.Errorf("selected = %q, want %q", got, tt.want)
			}
		})
	}

	t.Run("path outside the repository", func(t *testing.T) {
		_, _, err := parseChanged(context.Background(), []string{t.TempDir()}, "HEAD", "", noRemote)
		if err == nil || !strings.Contains(err.Error(), "is not in the git repository") {
			t.Errorf("expected an outside-repository error, got %v", err)
		}
	})

	t.Run("validation still covers unchanged manifests", func(t *testing.T) {
		defer reset()
		pr := "apiVersion: gh-infra/v1\nkind: FileSet\nmetadata:\n  owner: org\nspec:\n  repositories:\n    - a\n  files:\n    - path: p.txt\n      content: p\n  via: pull_request\n  branch: sync\n"
		writeFile(t, filepath.Join(dir, "repos/pr1.yaml"), pr)
		git(t, dir, "add", "-A")
		git(t, dir, "commit", "-q", "-m", "pr1")
		writeFile(t, filepath.Join(dir, "repos/pr2.yaml"), pr) // untracked: changed
		_, _, err := parseChanged(context.Background(), paths, "HEAD", "", noRemote)
		if err == nil || !strings.Contains(err.Error(), "both open a pull request") {
			t.Errorf("expected the shared PR branch error, got %v", err)
		}
		git(t, dir, "rm", "-q", "repos/pr1.yaml")
		git(t, dir, "commit", "-q", "-m", "drop pr1")
	})

	t.Run("a repository declared twice, once in an unchanged manifest", func(t *testing.T) {
		defer reset()
		writeFile(t, filepath.Join(dir, "repos/a2.yaml"), repo("A"))
		_, _, err := parseChanged(context.Background(), paths, "HEAD", "", noRemote)
		if err == nil || !strings.Contains(err.Error(), "is declared twice") {
			t.Errorf("expected a duplicate repository error, got %v", err)
		}
	})
}

var errFetched = errors.New("remote source fetched")

func sprintf(format string, args ...any) string {
	return fmt.Sprintf(format, args...)
}

// With --changed-since, a changed FileSet that writes different content to a
// file that an unchanged FileSet writes still leaves the repository out of
// the plan, naming the unchanged one. An unchanged FileSet for another
// repository is not read.
func TestPlan_ChangedSinceComparesUnchangedFileSets(t *testing.T) {
	fileSet := func(name, repo, content string) string {
		return sprintf(`apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: o
  name: %s
spec:
  repositories:
    - %s
  files:
    - path: README.md
      content: %s
`, name, repo, content)
	}
	for _, tt := range []struct {
		name    string
		repo    string
		content string
		wantErr bool
	}{
		{"different content", "New", "changed", true},
		{"same content", "new", "same", false},
		{"another repository", "other", "changed", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := gitRepo(t, map[string]string{
				"shared.yaml": fileSet("shared", "new", "same"),
				"mine.yaml":   fileSet("mine", tt.repo, "old"),
			})
			writeFile(t, filepath.Join(dir, "mine.yaml"), fileSet("mine", tt.repo, tt.content))
			result, err := Plan(context.Background(), PlanOptions{
				Runner: missingReposRunner{"o/new", "o/other"}, Paths: []string{dir}, ChangedSince: "HEAD", DryRun: true, Output: OutputJSON,
			})
			if err != nil {
				t.Fatalf("Plan: %v", err)
			}
			if result.ChangedSince == nil || result.ChangedSince.Selected != 1 {
				t.Errorf("changed since = %+v, want 1 selected", result.ChangedSince)
			}
			if !tt.wantErr {
				if len(result.TargetErrors) != 0 {
					t.Errorf("errors = %v, want none", result.TargetErrors)
				}
				return
			}
			if len(result.TargetErrors) != 1 || len(result.FileChanges) != 0 {
				t.Fatalf("errors = %v, file changes = %+v, want the conflict and no changes", result.TargetErrors, result.FileChanges)
			}
			msg := result.TargetErrors[0].Err.Error()
			for _, want := range []string{`"o/shared" (`, "shared.yaml, document 1)", `"o/mine" (`, "two FileSets write different content to README.md: "} {
				if !strings.Contains(msg, want) {
					t.Errorf("error = %q, want it to contain %q", msg, want)
				}
			}
		})
	}
}

// Git quotes paths with non-ASCII or special characters unless told not to,
// and a file name may start or end with a space.
func TestChangedSince_SpecialPaths(t *testing.T) {
	names := []string{"日本語/repo.yaml", "quo\"te's.yaml", "new\nline.yaml", "tab\t.yaml", "back\\slash.yaml", " space.yaml "}
	files := make(map[string]string)
	for _, n := range names {
		files[n] = "a"
	}
	dir := gitRepo(t, files)
	git(t, dir, "config", "core.quotePath", "true")
	want := slices.Clone(names)
	for _, n := range names {
		writeFile(t, filepath.Join(dir, n), "b")
		untracked := filepath.Join("untracked", n)
		writeFile(t, filepath.Join(dir, untracked), "x")
		want = append(want, filepath.ToSlash(untracked))
	}
	sort.Strings(want)

	changes, err := changedSince(context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if got := changedList(t, changes); !slices.Equal(got, want) {
		t.Errorf("changed = %q, want %q", got, want)
	}
}

// decomposed is "が" as macOS keeps it for a file created so (NFD), and
// composed the same as git reports it there (NFC).
const decomposed, composed = "\u304b\u3099", "\u304c"

func TestGitChanges_ComparesUnicodeForms(t *testing.T) {
	top := filepath.Join(string(filepath.Separator), "no-such-dir")
	at := func(form, name string) string { return filepath.Join(top, form, name) }
	changes := &gitChanges{toplevel: top, paths: map[string]bool{at(composed, "a.yaml"): true}}

	for _, dep := range []string{at(decomposed, "a.yaml"), at(decomposed, ""), at(composed, "a.yaml")} {
		if !changes.touches(dep) {
			t.Errorf("%+q is not touched", dep)
		}
	}
	if changes.touches(at(decomposed, "b.yaml")) {
		t.Error("another file is touched")
	}
	sel := selectChanged(&manifest.ParseResult{RepositoryDocs: []*manifest.RepositoryDocument{{SourcePath: at(decomposed, "a.yaml")}}}, changes)
	if sel.empty() {
		t.Error("the manifest is not selected")
	}
}

// The whole way, from a directory created in the decomposed form.
func TestPlan_ChangedSinceDecomposedPath(t *testing.T) {
	manifests := filepath.Join(decomposed, "repo.yaml")
	dir := gitRepo(t, map[string]string{manifests: describedRepo("new")})
	writeFile(t, filepath.Join(dir, manifests), describedRepo("new")+"  homepage: y\n")
	result, err := Plan(context.Background(), PlanOptions{
		Runner: missingRepoRunner{repo: "o/new"}, Paths: []string{filepath.Join(dir, decomposed)}, ChangedSince: "HEAD", DryRun: true, Output: OutputJSON,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ChangedSince.Selected != 1 || !result.HasChanges {
		t.Errorf("changed since = %+v, changes = %v, want the manifest planned", result.ChangedSince, result.HasChanges)
	}
}
