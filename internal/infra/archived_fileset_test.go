package infra

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/repository"
)

// archivedRunner answers as GitHub does for o/r, a repository with the
// description "old" that is archived when archived is set; its files do not
// exist. Commands that start with one of fail fail. Names are compared
// without case, as GitHub compares them.
type archivedRunner struct {
	archived bool
	fail     []string
}

func (r archivedRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	cmd := strings.ToLower(strings.Join(args, " "))
	for _, f := range r.fail {
		if strings.HasPrefix(cmd, f) {
			return nil, gh.ErrForbidden
		}
	}
	switch {
	case strings.HasPrefix(cmd, "repo view o/r --json isarchived"):
		return fmt.Appendf(nil, "%t\n", r.archived), nil
	case strings.HasPrefix(cmd, "repo view o/r --json description"):
		return fmt.Appendf(nil, `{"description":"old","visibility":"PUBLIC","isArchived":%t,"defaultBranchRef":{"name":"main"}}`, r.archived), nil
	case strings.HasPrefix(cmd, "api repos/o/r/contents/"):
		return nil, gh.ErrNotFound
	}
	return nil, errors.New("unexpected command: " + cmd)
}

func (r archivedRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r archivedRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.RunWithStdin(ctx, body, args...)
}

const archivedRepoFileSet = `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: o
  name: files
spec:
  via: push
  repositories:
    - r
  files:
    - path: README.md
      content: hi
`

// repoManifest is a Repository manifest for o/r that changes its
// description and sets archived to archived, when it is not empty.
func repoManifest(archived string) string {
	m := "apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: o\n  name: r\nspec:\n  description: new\n"
	if archived != "" {
		m += "  archived: " + archived + "\n"
	}
	return m + "---\n"
}

func planArchived(t *testing.T, runner archivedRunner, manifests string) *PlanResult {
	t.Helper()
	path := writeManifest(t, manifests)
	result, err := Plan(context.Background(), PlanOptions{Runner: runner, Paths: []string{path}, DryRun: true, Output: OutputJSON})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return result
}

// wantLeftOut checks that o/r failed with an error containing each of want,
// and that none of its changes is planned.
func wantLeftOut(t *testing.T, result *PlanResult, want ...string) {
	t.Helper()
	if !slices.Equal(result.FailedTargets, []string{"o/r"}) {
		t.Errorf("failed targets = %v, want [o/r]", result.FailedTargets)
	}
	var msgs []string
	for _, e := range result.TargetErrors {
		msgs = append(msgs, e.Err.Error())
	}
	all := strings.Join(msgs, "\n")
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("errors do not say %q:\n%s", w, all)
		}
	}
	if len(result.RepoChanges) != 0 || len(result.FileChanges) != 0 || result.HasChanges {
		t.Errorf("planned changes to o/r: repository %+v, files %+v", result.RepoChanges, result.FileChanges)
	}
}

// A FileSet that would write to an archived repository fails it at plan,
// as a Repository change does, instead of failing at apply.
func TestPlan_FileSetToArchivedRepoFails(t *testing.T) {
	result := planArchived(t, archivedRunner{archived: true}, archivedRepoFileSet)
	wantLeftOut(t, result, "repository is archived (read-only)", "these FileSet changes are not applied: README.md")
}

// The same, with the FileSet spelling the repository differently.
func TestPlan_FileSetToArchivedRepoFailsWhateverTheCase(t *testing.T) {
	result := planArchived(t, archivedRunner{archived: true}, strings.Replace(archivedRepoFileSet, "    - r\n", "    - R\n", 1))
	if len(result.FileChanges) != 0 || len(result.FailedTargets) != 1 {
		t.Errorf("file changes = %+v, failed = %v, want o/r failed", result.FileChanges, result.FailedTargets)
	}
}

// A repository the same apply unarchives takes the FileSet's changes: the
// repository changes go first, so it is unarchived by then.
func TestPlan_FileSetToRepoUnarchivedFirst(t *testing.T) {
	for _, spelling := range []string{"r", "R"} {
		t.Run(spelling, func(t *testing.T) {
			fileSet := strings.Replace(archivedRepoFileSet, "    - r\n", "    - "+spelling+"\n", 1)
			result := planArchived(t, archivedRunner{archived: true}, repoManifest("false")+fileSet)
			if len(result.FailedTargets) != 0 {
				t.Fatalf("failed: %v", result.TargetErrors)
			}
			if len(result.RepoChanges) == 0 || !repository.IsUnarchive(result.RepoChanges[0]) {
				t.Errorf("repository changes = %+v, want the unarchive first", result.RepoChanges)
			}
			if len(result.FileChanges) != 1 || result.FileChanges[0].Path != "README.md" {
				t.Errorf("file changes = %+v, want README.md", result.FileChanges)
			}
		})
	}
}

// A repository that stays archived fails for its Repository changes and
// its FileSet changes alike, and neither is planned.
func TestPlan_ArchivedRepoFailsForBoth(t *testing.T) {
	result := planArchived(t, archivedRunner{archived: true}, repoManifest("")+archivedRepoFileSet)
	wantLeftOut(t, result, "these changes are not applied: repository description", "these FileSet changes are not applied: README.md")
}

// A repository whose FileSet target cannot be read is left out whole: the
// archive planned for it would otherwise go ahead without the files.
func TestPlan_UnreadableFileSetTargetLeavesOutTheArchive(t *testing.T) {
	result := planArchived(t, archivedRunner{fail: []string{"repo view o/r --json isarchived"}}, repoManifest("true")+archivedRepoFileSet)
	wantLeftOut(t, result, "read whether the repository is archived")
}

// A repository whose Repository plan fails is left out whole: its FileSet
// changes are not applied either.
func TestPlan_FailedRepositoryLeavesOutTheFileSet(t *testing.T) {
	result := planArchived(t, archivedRunner{fail: []string{"repo view o/r --json description"}}, repoManifest("")+archivedRepoFileSet)
	wantLeftOut(t, result, "fetch repo o/r")
}
