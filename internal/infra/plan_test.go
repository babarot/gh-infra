package infra

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/ui"
)

func TestPlanResult_Printer_WithEngine(t *testing.T) {
	p := ui.NewStandardPrinter()
	r := &PlanResult{
		engine: &engine{printer: p},
	}
	if r.Printer() != p {
		t.Error("expected Printer() to return engine's printer")
	}
}

func TestPlanResult_Printer_NilEngine(t *testing.T) {
	r := &PlanResult{}
	p := r.Printer()
	if p == nil {
		t.Fatal("expected non-nil fallback printer")
	}
}

func TestUniqueStrings(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want int
	}{
		{"no duplicates", []string{"a", "b", "c"}, 3},
		{"with duplicates", []string{"a", "b", "a", "c", "b"}, 3},
		{"all same", []string{"x", "x", "x"}, 1},
		{"empty", []string{}, 0},
		{"nil", nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := uniqueStrings(tt.in)
			if len(got) != tt.want {
				t.Errorf("uniqueStrings(%v) = %d items, want %d", tt.in, len(got), tt.want)
			}
		})
	}
}

func TestUniqueStrings_PreservesOrder(t *testing.T) {
	got := uniqueStrings([]string{"c", "a", "b", "a", "c"})
	want := []string{"c", "a", "b"}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestFailedTargets(t *testing.T) {
	errs := []ui.TaskError{
		{Name: "owner/b", Err: errors.New("fetch secrets: HTTP 403")},
		{Name: "owner/a", Err: errors.New("fetch variables: HTTP 403")},
		{Name: "owner/b", Err: errors.New("fetch files: HTTP 403")},
	}
	got := failedTargets(errs)
	want := []string{"owner/b", "owner/a"}
	if len(got) != len(want) {
		t.Fatalf("failedTargets() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if got := failedTargets(nil); len(got) != 0 {
		t.Errorf("failedTargets(nil) = %v, want empty", got)
	}
}

func TestPlanResult_FailedTargetsError(t *testing.T) {
	var nilResult *PlanResult
	if err := nilResult.FailedTargetsError(); err != nil {
		t.Errorf("nil result: got %v, want nil", err)
	}
	if err := (&PlanResult{}).FailedTargetsError(); err != nil {
		t.Errorf("no failures: got %v, want nil", err)
	}

	r := &PlanResult{FailedTargets: []string{"owner/a", "owner/b"}}
	err := r.FailedTargetsError()
	if err == nil {
		t.Fatal("expected an error when targets failed")
	}
	for _, s := range []string{"2 repositories", "owner/a", "owner/b"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q does not contain %q", err, s)
		}
	}
}

// Plan (and so apply) rejects FileSets that would overwrite each other's PR
// branch before fetching anything from GitHub.
func TestPlan_RejectsSharedPRBranch(t *testing.T) {
	doc := `apiVersion: gh-infra/v1
kind: File
metadata:
  owner: org
  name: repo
spec:
  files:
    - path: a.txt
      content: a
  via: pull_request
`
	path := filepath.Join(t.TempDir(), "files.yaml")
	if err := os.WriteFile(path, []byte(doc+"---\n"+doc), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Plan(context.Background(), PlanOptions{Paths: []string{path}, DryRun: true})

	if err == nil || !strings.Contains(err.Error(), `from branch "gh-infra/sync-org-repo"`) {
		t.Fatalf("expected shared PR branch error, got %v", err)
	}
}

func writeManifest(t *testing.T, doc string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const brokenTemplateFileSet = `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories: [repo]
  commit_message: "sync <% .Broken"
  files:
    - path: a.txt
      content: a
`

// An error the progress display has shown for its target is marked, so the
// command does not print it again; machine output shows no progress, so it
// is left unmarked there.
func TestPlan_MarksReportedErrors(t *testing.T) {
	path := writeManifest(t, brokenTemplateFileSet)
	for _, tt := range []struct {
		output string
		marked bool
	}{
		{OutputText, true},
		{OutputJSON, false},
		{OutputMarkdown, false},
	} {
		_, err := Plan(context.Background(), PlanOptions{Runner: &gh.MockRunner{}, Paths: []string{path}, DryRun: true, Output: tt.output})
		if err == nil || !strings.Contains(err.Error(), "unclosed action") {
			t.Fatalf("output=%s: err = %v, want the template error", tt.output, err)
		}
		if got := errors.Is(err, ErrAlreadyReported); got != tt.marked {
			t.Errorf("output=%s: marked = %v, want %v", tt.output, got, tt.marked)
		}
	}
}

// Errors before planning (parsing, validation) are not shown by the
// progress display, so they are not marked.
func TestPlan_DoesNotMarkParseErrors(t *testing.T) {
	path := writeManifest(t, "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: [\n")
	_, err := Plan(context.Background(), PlanOptions{Runner: &gh.MockRunner{}, Paths: []string{path}, DryRun: true})
	if err == nil {
		t.Fatal("expected a parse error")
	}
	if errors.Is(err, ErrAlreadyReported) {
		t.Errorf("parse error was marked as reported: %v", err)
	}
}

// FileSet targets take the spelling of the repository's manifest, or of the
// first FileSet change for a repository without one.
func TestSpellTargetsAsManifests(t *testing.T) {
	repos := []*manifest.Repository{{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "my-repo"}}}
	changes := []fileset.Change{
		{Target: "o/My-Repo", Path: "a"},
		{Target: "O/MY-REPO", Path: "b"},
		{Target: "o/Other", Path: "c"},
		{Target: "o/other", Path: "d"},
		{Target: "o/third", Path: "e"},
	}
	spellTargetsAsManifests(changes, repos)
	want := []string{"o/my-repo", "o/my-repo", "o/Other", "o/Other", "o/third"}
	for i, c := range changes {
		if c.Target != want[i] {
			t.Errorf("%s: Target = %q, want %q", c.Path, c.Target, want[i])
		}
	}
}

// A repository declared twice stops plan before it reads anything, also when
// --repo selects another one.
func TestPlan_RejectsRepositoryDeclaredTwice(t *testing.T) {
	doc := "apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: org\n  name: r\nspec:\n  description: d\n"
	path := writeManifest(t, doc+"---\n"+strings.Replace(doc, "name: r", "name: R", 1)+"---\n"+strings.Replace(doc, "name: r", "name: other", 1))

	for _, filter := range []string{"", "org/other"} {
		_, err := Plan(context.Background(), PlanOptions{Paths: []string{path}, FilterRepo: filter, DryRun: true})

		if err == nil || !strings.Contains(err.Error(), "is declared twice") {
			t.Errorf("--repo %q: expected a duplicate repository error, got %v", filter, err)
		}
	}
}
