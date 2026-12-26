package infra

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// countingRunner is missingReposRunner that counts the calls.
type countingRunner struct {
	missingReposRunner
	calls atomic.Int32
}

func (r *countingRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	r.calls.Add(1)
	return r.missingReposRunner.Run(ctx, args...)
}

func (r *countingRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r *countingRunner) RunOnce(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func describedRepo(name string) string {
	return "apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: o\n  name: " + name + "\nspec:\n  description: x\n"
}

func fileSetManifest(source string, repos ...string) string {
	return "apiVersion: gh-infra/v1\nkind: FileSet\nmetadata:\n  owner: o\nspec:\n  repositories: [" + strings.Join(repos, ", ") +
		"]\n  files:\n    - path: x.txt\n      " + source + "\n"
}

// planned returns the repositories a plan has settings and file changes for.
func planned(r *PlanResult) (repos, files []string) {
	for _, c := range r.RepoChanges {
		repos = append(repos, strings.ToLower(c.Name))
	}
	for _, c := range r.FileChanges {
		files = append(files, strings.ToLower(c.Target))
	}
	slices.Sort(repos)
	slices.Sort(files)
	return slices.Compact(repos), slices.Compact(files)
}

// --repo compares names as GitHub does, without case, for repositories and
// FileSet targets alike, and is an error when it is in no manifest. plan and
// apply select the same.
func TestPlan_FilterRepo(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "all", "demo.yaml"), describedRepo("demo"))
	writeFile(t, filepath.Join(dir, "all", "other.yaml"), describedRepo("other"))
	writeFile(t, filepath.Join(dir, "all", "files.yaml"), fileSetManifest("content: x", "Demo", "only-files"))
	writeFile(t, filepath.Join(dir, "none", "README.md"), "no manifests")

	for _, tt := range []struct {
		name, path, repo string
		repos, files     string
		wantErr          string // the end of the error
	}{
		{"as in the Repository", "all", "o/demo", "o/demo", "o/demo", ""},
		{"as in the FileSet", "all", "o/Demo", "o/demo", "o/demo", ""},
		{"owner in another case", "all", "O/DEMO", "o/demo", "o/demo", ""},
		{"FileSet target only", "all", "o/Only-Files", "", "o/only-files", ""},
		{"typo", "all", "o/dmeo", "", "", "--repo o/dmeo matches no repository in the manifests in " + filepath.Join(dir, "all")},
		{"name only", "all", "DEMO", "", "", "; did you mean o/demo?"},
		{"another owner", "all", "x/demo", "", "", "; did you mean o/demo?"},
		{"unknown name only", "all", "dmeo", "", "", "; give it as owner/name"},
		{"no manifests", "none", "o/demo", "", "", "matches no repository in the manifests in " + filepath.Join(dir, "none")},
	} {
		for _, dryRun := range []bool{true, false} {
			verb := map[bool]string{true: "plan", false: "apply"}[dryRun]
			t.Run(verb+"/"+tt.name, func(t *testing.T) {
				runner := &countingRunner{missingReposRunner: missingReposRunner{"o/demo", "o/other", "o/only-files"}}
				result, err := Plan(context.Background(), PlanOptions{
					Runner: runner, Paths: []string{filepath.Join(dir, tt.path)}, FilterRepo: tt.repo, DryRun: dryRun, Output: OutputJSON,
				})
				if tt.wantErr != "" {
					if err == nil || !strings.HasSuffix(err.Error(), tt.wantErr) {
						t.Errorf("error = %v, want it to end with %q", err, tt.wantErr)
					}
					if n := runner.calls.Load(); n != 0 {
						t.Errorf("%d gh calls, want none", n)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				repos, files := planned(result)
				if got := strings.Join(repos, " "); got != tt.repos {
					t.Errorf("settings planned for %q, want %q", got, tt.repos)
				}
				if got := strings.Join(files, " "); got != tt.files {
					t.Errorf("files planned for %q, want %q", got, tt.files)
				}
			})
		}
	}
}

// With --changed-since, --repo has to be in the manifests, but its manifests
// need not have changed. A wrong --repo is reported before the github://
// sources of the changed manifests are fetched.
func TestPlan_FilterRepoWithChangedSince(t *testing.T) {
	dir := gitRepo(t, map[string]string{
		"demo.yaml":   describedRepo("demo"),
		"other.yaml":  describedRepo("other"),
		"remote.yaml": fileSetManifest("source: github://o/src/x.txt", "third"),
	})
	plan := func(repo string) (*PlanResult, int, error) {
		runner := &countingRunner{missingReposRunner: missingReposRunner{"o/demo", "o/other"}}
		result, err := Plan(context.Background(), PlanOptions{
			Runner: runner, Paths: []string{dir}, FilterRepo: repo, ChangedSince: "HEAD", DryRun: true,
		})
		return result, int(runner.calls.Load()), err
	}
	wantNoMatch := func(t *testing.T) {
		t.Helper()
		_, calls, err := plan("o/typo")
		if err == nil || !strings.Contains(err.Error(), "--repo o/typo matches no repository") {
			t.Errorf("error = %v, want --repo reported", err)
		}
		if calls != 0 {
			t.Errorf("%d gh calls, want none", calls)
		}
	}

	t.Run("nothing changed", wantNoMatch)

	writeFile(t, filepath.Join(dir, "other.yaml"), describedRepo("other")+"  homepage: y\n")
	var result *PlanResult
	var calls int
	var err error
	out, _ := captureOutput(t, func() { result, calls, err = plan("O/demo") })
	if err != nil {
		t.Fatalf("a repository that did not change: %v", err)
	}
	if want := "No manifests for O/demo changed since HEAD."; !strings.Contains(out, want) {
		t.Errorf("output = %q, want %q", out, want)
	}
	if result.HasChanges || calls != 0 {
		t.Errorf("changes = %v with %d gh calls, want nothing planned", result.HasChanges, calls)
	}
	if cs := result.ChangedSince; cs == nil || cs.Selected != 1 || cs.Total != 3 {
		t.Errorf("changed since = %+v, want 1 of 3, as without --repo", cs)
	}

	writeFile(t, filepath.Join(dir, "remote.yaml"), fileSetManifest("source: github://o/src/y.txt", "third"))
	t.Run("a changed manifest has a remote source", wantNoMatch)
}
