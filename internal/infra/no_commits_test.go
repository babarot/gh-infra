package infra

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/ui"
)

// missingRepoRunner answers as GitHub does for a repository that does not
// exist, comparing its name without case, and succeeds with no output for
// anything else.
type missingRepoRunner struct{ repo string }

func (r missingRepoRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	cmd := strings.ToLower(strings.Join(args, " "))
	repo := strings.ToLower(r.repo)
	switch {
	case strings.HasPrefix(cmd, "repo view "+repo+" "):
		return nil, fmt.Errorf("GraphQL: Could not resolve to a Repository with the name '%s'. (repository)", r.repo)
	case strings.HasPrefix(cmd, "api repos/"+repo+"/"):
		return nil, gh.ErrNotFound
	}
	return nil, nil
}

func (r missingRepoRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r missingRepoRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.RunWithStdin(ctx, body, args...)
}

const pullRequestFileSet = `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: o
  name: files
spec:
  via: pull_request
  repositories:
    - new
  files:
    - path: README.md
      content: hi
`

const newRepoWithPullRequestFileSet = `apiVersion: gh-infra/v1
kind: Repository
metadata:
  owner: o
  name: new
spec:
  visibility: private
---
` + pullRequestFileSet

// A repository this apply creates has no commits when its FileSets write to
// it, so a pull_request FileSet is planned as a push, with the reason.
func TestPlan_PullRequestToNewRepoIsPush(t *testing.T) {
	path := writeManifest(t, newRepoWithPullRequestFileSet)
	result, err := Plan(context.Background(), PlanOptions{Runner: missingRepoRunner{repo: "o/new"}, Paths: []string{path}, DryRun: true, Output: OutputJSON})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(result.FailedTargets) != 0 {
		t.Fatalf("failed targets: %v", result.TargetErrors)
	}
	if len(result.FileChanges) != 1 {
		t.Fatalf("file changes = %+v", result.FileChanges)
	}
	if c := result.FileChanges[0]; c.Via != manifest.ViaPush || !c.NoCommits {
		t.Errorf("Via = %q, NoCommits = %v, want push and true", c.Via, c.NoCommits)
	}

	doc := result.PlanDocument(false)
	var warned bool
	for _, w := range doc.Warnings {
		warned = warned || (w.Target == "o/new" && w.Message == fileset.NoCommitsNote)
	}
	if !warned {
		t.Errorf("document warnings = %+v, want the no commits note for o/new", doc.Warnings)
	}
	for _, c := range doc.Changes {
		if c.Path == "README.md" && c.Via != manifest.ViaPush {
			t.Errorf("document via = %q, want push", c.Via)
		}
	}
}

// A FileSet that spells the created repository differently from its
// manifest still writes to a repository with no commits, and its changes
// take the manifest's spelling.
func TestPlan_PullRequestToNewRepoIsPushWhateverTheCase(t *testing.T) {
	path := writeManifest(t, strings.Replace(newRepoWithPullRequestFileSet, "    - new\n", "    - New\n", 1))
	result, err := Plan(context.Background(), PlanOptions{Runner: missingRepoRunner{repo: "o/new"}, Paths: []string{path}, DryRun: true, Output: OutputJSON})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(result.FileChanges) != 1 {
		t.Fatalf("file changes = %+v", result.FileChanges)
	}
	if c := result.FileChanges[0]; c.Target != "o/new" || c.Via != manifest.ViaPush || !c.NoCommits {
		t.Errorf("Target = %q, Via = %q, NoCommits = %v, want o/new, push and true", c.Target, c.Via, c.NoCommits)
	}
}

// A repository that is not created keeps the FileSet's via: apply fails on
// it rather than push to it.
func TestPlan_PullRequestToMissingRepoKeepsVia(t *testing.T) {
	path := writeManifest(t, pullRequestFileSet)
	result, err := Plan(context.Background(), PlanOptions{Runner: missingRepoRunner{repo: "o/new"}, Paths: []string{path}, DryRun: true, Output: OutputJSON})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(result.FileChanges) != 1 || result.FileChanges[0].Via != manifest.ViaPullRequest {
		t.Errorf("file changes = %+v, want pull_request", result.FileChanges)
	}
}

func TestPrintPlan_NoCommitsNote(t *testing.T) {
	change := fileset.Change{Target: "o/new", Path: "README.md", Type: fileset.ChangeCreate, Desired: "hi", Via: manifest.ViaPush, NoCommits: true}
	var buf bytes.Buffer
	printPlan(ui.NewStandardPrinterWith(&buf, &buf), []repository.Change{{
		Type: repository.ChangeCreate, Resource: manifest.ResourceRepository, Name: "o/new", Field: "repository", NewValue: "o/new",
	}}, []fileset.Change{change}, false)
	out := buf.String()
	if !strings.Contains(out, "via push") || !strings.Contains(out, fileset.NoCommitsNote) {
		t.Errorf("plan lacks via push and the note:\n%s", out)
	}
}

// The note is under the files of the pull_request FileSet it explains,
// whether another FileSet pushes to the repository before or after it.
func TestPrintPlan_NoCommitsNoteUnderItsFileSet(t *testing.T) {
	change := func(name, path string, noCommits bool) fileset.Change {
		fs := &manifest.FileSet{Metadata: manifest.FileSetMetadata{Owner: "o", Name: name}}
		return fileset.Change{FileSet: fs, Target: "o/new", Path: path, Type: fileset.ChangeCreate, Desired: "hi\n", Via: manifest.ViaPush, NoCommits: noCommits}
	}
	push, pr := change("push", "pushed.txt", false), change("pr", "pr.txt", true)
	const (
		pushed = "      ~ FileSet: 1 file, via push\n          + pushed.txt  +1\n"
		noted  = "      ~ FileSet: 1 file, via push\n          + pr.txt      +1\n      " + fileset.NoCommitsNote + "\n"
	)
	for _, tt := range []struct {
		name    string
		changes []fileset.Change
		want    string
	}{
		{"push first", []fileset.Change{push, pr}, pushed + noted},
		{"pull request first", []fileset.Change{pr, push}, noted + pushed},
	} {
		var buf bytes.Buffer
		printPlan(ui.NewStandardPrinterWith(&buf, &buf), nil, tt.changes, false)
		if _, body, _ := strings.Cut(buf.String(), "\n"); body != tt.want {
			t.Errorf("%s: got\n%s\nwant\n%s", tt.name, body, tt.want)
		}
	}
}

// Two manifests that write different content to one file leave the
// repository out of the plan, as one that could not be read: its error names
// both, even when they spell the repository differently, and the plan of
// other repositories goes on. The same content from both is planned.
func TestPlan_FileSetsWritingDifferentContentToOneFile(t *testing.T) {
	const fileForNew = `apiVersion: gh-infra/v1
kind: File
metadata:
  owner: o
  name: new
spec:
  files:
    - path: README.md
      content: %s
`
	const otherFileSet = `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: o
  name: others
spec:
  repositories:
    - other
  files:
    - path: README.md
      content: other
`
	fileSet := strings.Replace(pullRequestFileSet, "    - new\n", "    - New\n", 1)
	for _, tt := range []struct {
		content  string
		conflict bool
	}{
		{"hello", true},
		{"hi", false},
	} {
		path := writeManifest(t, fileSet+"---\n"+fmt.Sprintf(fileForNew, tt.content)+"---\n"+otherFileSet)
		result, err := Plan(context.Background(), PlanOptions{Runner: missingReposRunner{"o/new", "o/other"}, Paths: []string{path}, DryRun: true, Output: OutputJSON})
		if err != nil {
			t.Fatalf("content %q: Plan: %v", tt.content, err)
		}
		var targets []string
		for _, c := range result.FileChanges {
			targets = append(targets, c.Target)
		}
		if !tt.conflict {
			if len(result.FailedTargets) != 0 || !slices.Contains(targets, "o/New") {
				t.Errorf("content %q: failed %v, file changes to %v, want o/New planned", tt.content, result.TargetErrors, targets)
			}
			continue
		}
		if !slices.Equal(result.FailedTargets, []string{"o/New"}) {
			t.Fatalf("content %q: failed targets = %v, want o/New", tt.content, result.FailedTargets)
		}
		if !slices.Equal(targets, []string{"o/other"}) {
			t.Errorf("content %q: file changes to %v, want only o/other", tt.content, targets)
		}
		msg := result.TargetErrors[0].Err.Error()
		for _, want := range []string{`"o/files" (`, `"o/new" (`, "two FileSets write different content to README.md: ", "document 2", "overrides"} {
			if !strings.Contains(msg, want) {
				t.Errorf("content %q: error = %q, want it to contain %q", tt.content, msg, want)
			}
		}
		doc := result.PlanDocument(false)
		if len(doc.Errors) != 1 || !strings.Contains(doc.Errors[0].Message, "write different content") {
			t.Errorf("content %q: document errors = %+v, want the conflict", tt.content, doc.Errors)
		}
	}
}

// missingReposRunner is missingRepoRunner for several repositories.
type missingReposRunner []string

func (r missingReposRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	for _, repo := range r {
		if out, err := (missingRepoRunner{repo: repo}).Run(ctx, args...); out != nil || err != nil {
			return out, err
		}
	}
	return nil, nil
}

func (r missingReposRunner) RunWithStdin(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func (r missingReposRunner) RunOnce(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	return r.RunWithStdin(ctx, body, args...)
}

// Two conflicts in one repository are each listed in the plan document, so
// the markdown comment, which cuts each error, shows both files.
func TestPlan_TwoConflictsInOneRepositoryEachInTheDocument(t *testing.T) {
	const manifests = `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: o
  name: shared
spec:
  repositories:
    - new
  files:
    - path: CODEOWNERS
      content: a
    - path: LICENSE
      content: a
---
apiVersion: gh-infra/v1
kind: File
metadata:
  owner: o
  name: new
spec:
  files:
    - path: CODEOWNERS
      content: b
    - path: LICENSE
      content: b
`
	path := writeManifest(t, manifests)
	result, err := Plan(context.Background(), PlanOptions{Runner: missingRepoRunner{repo: "o/new"}, Paths: []string{path}, DryRun: true, Output: OutputMarkdown})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	var buf bytes.Buffer
	if err := result.PlanDocument(false).WriteMarkdown(&buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"different content to CODEOWNERS:", "different content to LICENSE:"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("markdown lacks %q:\n%s", want, buf.String())
		}
	}
}
