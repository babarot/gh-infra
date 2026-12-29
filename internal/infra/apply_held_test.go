package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/ui"
)

const heldVisibility = "not applied: repository visibility failed"

// heldResult plans a visibility change, a variable and the archive of o/r,
// a pushed file and a pull request for it, and a file for o/other.
func heldResult(runner *stepsRunner, printer ui.Printer) *PlanResult {
	private := "private"
	archived := true
	repo := &manifest.Repository{
		Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec:     manifest.RepositorySpec{Visibility: &private, Archived: &archived, Variables: []manifest.Variable{{Name: "A", Value: "1"}}},
	}
	fs := func(name, via string, repos ...string) *manifest.FileSet {
		s := &manifest.FileSet{Metadata: manifest.FileSetMetadata{Owner: "o", Name: name}, Spec: manifest.FileSetSpec{Via: via}}
		for _, r := range repos {
			s.Spec.Repositories = append(s.Spec.Repositories, manifest.FileSetRepository{Name: r})
		}
		return s
	}
	internal, ci := fs("internal", manifest.ViaPush, "r", "other"), fs("ci", manifest.ViaPullRequest, "r")
	file := func(s *manifest.FileSet, target, path string) fileset.Change {
		return fileset.Change{FileSet: s, FileSetID: s.Identity(), Target: target, Path: path, Type: fileset.ChangeCreate, Desired: "x\n", Via: s.Spec.Via}
	}
	return &PlanResult{
		RepoChanges: []repository.Change{
			{Type: repository.ChangeUpdate, Resource: manifest.ResourceRepository, Name: "o/r", Field: "visibility", OldValue: "public", NewValue: "private"},
			{Type: repository.ChangeCreate, Resource: manifest.ResourceVariable, Name: "o/r", Field: "A", NewValue: "1"},
			{Type: repository.ChangeUpdate, Resource: manifest.ResourceRepository, Name: "o/r", Field: "archived", OldValue: false, NewValue: true},
		},
		FileChanges: []fileset.Change{
			file(internal, "o/r", "INTERNAL.md"), file(internal, "o/other", "INTERNAL.md"),
			file(ci, "o/r", "ci.yml"), file(ci, "o/r", "CODEOWNERS"),
		},
		TargetRepos: []*manifest.Repository{repo},
		Parsed:      &manifest.ParseResult{Repositories: []*manifest.Repository{repo}, FileSets: []*manifest.FileSet{internal, ci}},
		engine:      newEngine(runner, nil, printer),
	}
}

func applyHeld(t *testing.T, runner *stepsRunner, stream bool) (*PlanResult, *ApplyOutcome, string) {
	t.Helper()
	var out bytes.Buffer
	printer := ui.NewStandardPrinterWith(&out, &out)
	restore := ui.SetDefaultPrinter(printer)
	defer restore()
	result := heldResult(runner, printer)
	outcome, err := Apply(context.Background(), result, ApplyOptions{Stream: stream})
	if err == nil || err.Error() != "apply had errors" {
		t.Errorf("stream=%v: err = %v, want apply had errors", stream, err)
	}
	return result, outcome, out.String()
}

// A failed change keeps the FileSets of its repository from being
// delivered, by push and by pull request alike: files meant for a private
// repository must not reach one that stayed public. Other repositories get
// theirs.
func TestApply_HoldsTheFileSetsOfAFailedRepository(t *testing.T) {
	for _, stream := range []bool{false, true} {
		runner := &stepsRunner{fail: []string{"repo edit o/r --visibility"}}
		result, outcome, out := applyHeld(t, runner, stream)

		for _, c := range runner.calls {
			if !strings.HasPrefix(c, "repo edit o/r --visibility") && strings.Contains(c, "o/r") && !strings.Contains(c, "o/other") {
				t.Errorf("stream=%v: ran %q after the failure", stream, c)
			}
		}
		if !slices.ContainsFunc(runner.calls, func(c string) bool { return strings.HasPrefix(c, "api repos/o/other/git/trees") }) {
			t.Errorf("stream=%v: o/other did not get its file: %q", stream, runner.calls)
		}

		doc := result.ApplyDocument(outcome)
		var got []string
		for _, c := range doc.Changes {
			got = append(got, c.Target+" "+c.Field+c.Name+c.Path+" "+c.Status)
			if c.Status == "not_applied" && c.Error != heldVisibility {
				t.Errorf("stream=%v: error = %q, want %q", stream, c.Error, heldVisibility)
			}
		}
		want := []string{
			"o/r visibility failed", "o/r A not_applied", "o/r archived not_applied", "o/r INTERNAL.md not_applied",
			"o/r ci.yml not_applied", "o/r CODEOWNERS not_applied", "o/other INTERNAL.md applied",
		}
		if !slices.Equal(got, want) {
			t.Errorf("stream=%v: statuses = %q, want %q", stream, got, want)
		}
		data, _ := json.Marshal(doc.Summary)
		if !strings.Contains(string(data), `"applied":1,"failed":1,"skipped":0,"not_applied":5`) {
			t.Errorf("stream=%v: summary = %s", stream, data)
		}
		if want := "Apply finished with errors: 1 applied, 1 failed, 5 not applied"; !strings.Contains(out, want) {
			t.Errorf("stream=%v: output lacks %q:\n%s", stream, want, out)
		}
		lines := []string{"○ A", "○ INTERNAL.md", "○ ci.yml", "○ CODEOWNERS", "○ archived", heldVisibility}
		if stream {
			lines = []string{
				"; 1 change " + heldVisibility, "o/r: Error after 0ms: 1 file " + heldVisibility,
				"o/r: Error after 0ms: 2 files " + heldVisibility, "o/r: Error after 0ms: 1 change " + heldVisibility,
			}
		}
		for _, l := range lines {
			if !strings.Contains(out, l) {
				t.Errorf("stream=%v: output lacks %q:\n%s", stream, l, out)
			}
		}
		// Nothing was delivered to o/r, so only o/other has a via line.
		if n := strings.Count(out, "via "); !stream && n != 1 {
			t.Errorf("%d via lines, want 1:\n%s", n, out)
		}
	}
}

// FileSets stay independent (ADR-008): one that fails does not hold the
// next one for the same repository, and holds only the archive.
func TestApply_AFailedFileSetHoldsOnlyTheArchive(t *testing.T) {
	for _, stream := range []bool{false, true} {
		runner := &stepsRunner{failOnce: []string{"repo view o/r --json defaultBranchRef"}}
		result, outcome, _ := applyHeld(t, runner, stream)
		var got []string
		for _, c := range result.ApplyDocument(outcome).Changes {
			if c.Target == "o/r" {
				got = append(got, c.Field+c.Name+c.Path+" "+c.Status)
			}
			if c.Field == "archived" && c.Error != "not applied: file INTERNAL.md failed" {
				t.Errorf("stream=%v: archive error = %q", stream, c.Error)
			}
		}
		want := []string{"visibility applied", "A applied", "archived not_applied", "INTERNAL.md failed", "ci.yml applied", "CODEOWNERS applied"}
		if !slices.Equal(got, want) {
			t.Errorf("stream=%v: statuses = %q, want %q", stream, got, want)
		}
	}
}

// Every held FileSet ends its own row, whatever its spelling of the
// repository, or the spinner would wait forever.
func TestApplyFileSets_HeldRowsEnd(t *testing.T) {
	printer := quietPrinter()
	result := serialPlan(newBranchRunner("o/r"), printer,
		serialFileSet{name: "one", via: manifest.ViaPush, repos: []string{"o/R"}, paths: []string{"one.txt"}},
		serialFileSet{name: "two", via: manifest.ViaPush, repos: []string{"o/r"}, paths: []string{"two.txt", "three.txt"}},
	)
	rows := newApplyRows(nil, map[string]int{"o/R": 1, "o/r": 2}, nil)
	held := map[string]error{"o/r": repository.ErrNotApplied}
	applyFileSets(context.Background(), result.engine, fileSetWorkOf(result), held, applyView{rows: rows})
	for name, want := range map[string]int{"o/R": 1, "o/r": 2} {
		row := rows.rows[name]
		if row == nil || row.notApplied != want || !row.errored {
			t.Errorf("%s: row = %+v, want %d not applied and ended", name, row, want)
		}
	}
}

// After the spinner, the changes not applied are one line per repository.
func TestPrintApplyFollowUps_NotApplied(t *testing.T) {
	runner := &stepsRunner{fail: []string{"repo edit o/r --visibility"}}
	_, outcome, _ := applyHeld(t, runner, false)
	for i, r := range outcome.FileResults {
		if r.Change.Path == "INTERNAL.md" && r.Change.Target == "o/r" {
			outcome.FileResults[i].Change.Target = "O/R" // a FileSet's own spelling
		}
	}
	var buf bytes.Buffer
	printApplyFollowUps(ui.NewStandardPrinterWith(&buf, &buf), outcome.RepoResults, outcome.FileResults)
	out := buf.String()
	if strings.Count(out, "○") != 1 || !strings.Contains(out, "○ 5 changes") || !strings.Contains(out, heldVisibility) {
		t.Errorf("want one line for the 5 changes not applied:\n%s", out)
	}
	if strings.Contains(out, "INTERNAL.md") {
		t.Errorf("lists a change that was not tried:\n%s", out)
	}
}

func TestDefaultLabelsDeletion_NotApplied(t *testing.T) {
	var buf bytes.Buffer
	printApplyResults(ui.NewStandardPrinterWith(&buf, &buf), []repository.ApplyResult{
		{Change: defaultLabelsChange(t), Err: repository.NotApplied("label \"bug\"", nil)},
	}, nil)
	if want := "○ " + repository.DefaultLabelsField + "  not applied: label \"bug\" failed"; !strings.Contains(buf.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, buf.String())
	}
}

// In a canceled apply, what follows the interrupted command is not applied
// because of the interrupt, not because the command failed.
func TestApplyRepos_CanceledHoldsNothing(t *testing.T) {
	ctx, runner := newCancelingRunner(t)
	result := heldResult(&stepsRunner{}, quietPrinter())
	eng := newEngine(runner, nil, quietPrinter())
	work := applyWorkOf(result)
	rows := newApplyRows(nil, work.totals, nil)
	repos, files := applySteps(ctx, eng, result, work, applyView{rows: rows})
	if len(repos) != 3 || len(files) != 4 || rows.rows["o/r"].notApplied != 5 || rows.rows["o/other"].notApplied != 1 {
		t.Fatalf("results = %+v, %+v; want one for every change", repos, files)
	}
	for _, r := range repos[1:] {
		if got := fmt.Sprint(r.Err); got != "not applied: interrupted" {
			t.Errorf("%s: %s", r.Change.Field, got)
		}
	}
	for _, r := range files {
		if got := fmt.Sprint(r.Err); got != "not applied: interrupted" {
			t.Errorf("%s in %s: %s", r.Change.Path, r.Change.Target, got)
		}
	}
}

// What waits for the first commit of a repository is said even when the plan
// has no changes for it.
func TestPrintNotesOfUnchanged(t *testing.T) {
	repo, _ := newRepoWithNotes()
	deferred := func(string) []string { return []string{"branch protection for main waits"} }
	description := []repository.Change{{Type: repository.ChangeUpdate, Resource: manifest.ResourceRepository, Name: "o/new", Field: "description"}}
	for _, tt := range []struct {
		name    string
		changes []repository.Change
		want    int // the plan body shows the notes of a repository with changes
	}{{"no changes", nil, 1}, {"changes", description, 0}} {
		var buf bytes.Buffer
		notes := planNotes(tt.changes, []*manifest.Repository{repo}, deferred)
		printNotesOfUnchanged(ui.NewStandardPrinterWith(&buf, &buf), &PlanResult{RepoChanges: tt.changes, Notes: notes})
		if n := strings.Count(buf.String(), "branch protection for main waits"); n != tt.want {
			t.Errorf("%s: printed %d times, want %d:\n%s", tt.name, n, tt.want, buf.String())
		}
	}
}
