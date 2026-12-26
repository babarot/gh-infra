package infra

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/ui"
)

func init() {
	ui.DisableStyles()
}

// ---------------------------------------------------------------------------
// PrintPlan
// ---------------------------------------------------------------------------

func TestPrintPlan_RepoChanges(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoChanges := []repository.Change{
		{Type: repository.ChangeUpdate, Name: "org/repo", Field: "description", OldValue: "old", NewValue: "new"},
		{Type: repository.ChangeCreate, Name: "org/repo", Field: "homepage", NewValue: "https://example.com"},
	}

	printPlan(p, repoChanges, nil, false)
	out := buf.String()

	if !strings.Contains(out, "org/repo") {
		t.Errorf("expected repo name in output, got:\n%s", out)
	}
	if !strings.Contains(out, "description") {
		t.Errorf("expected field name in output, got:\n%s", out)
	}
	// One header line per repository, with its counts on the right.
	if strings.Count(out, "org/repo") != 1 || lineWith(out, "~ org/repo") == "" || !strings.HasSuffix(lineWith(out, "~ org/repo"), "1 to create · 1 to update") {
		t.Errorf("expected one header line with the counts, got:\n%s", out)
	}
}

func TestPrintPlan_HeaderCountsAddUpToSummary(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoChanges := []repository.Change{
		{Type: repository.ChangeCreate, Name: "org/new", Field: "repository", Resource: manifest.ResourceRepository, NewValue: "org/new"},
		{Type: repository.ChangeUpdate, Name: "org/a", Field: "description", OldValue: "old", NewValue: "new"},
		{Type: repository.ChangeDelete, Name: "org/a", Field: "homepage", OldValue: "https://example.com"},
		{Type: repository.ChangeNoOp, Name: "org/b", Field: "description"},
	}
	fileChanges := []fileset.Change{
		{Type: fileset.ChangeCreate, Target: "org/a", Path: "LICENSE", Desired: "x\n", Via: "push"},
		{Type: fileset.ChangeUpdate, Target: "org/a", Path: "README.md", Current: "a\n", Desired: "b\n", Via: "push"},
	}

	printPlan(p, repoChanges, fileChanges, false)
	out := buf.String()

	for header, right := range map[string]string{
		"+ org/new": "will be created",
		"~ org/a":   "1 to create · 2 to update · 1 to destroy",
	} {
		if line := lineWith(out, header); !strings.HasSuffix(line, right) {
			t.Errorf("header %q: got %q, want it to end with %q", header, line, right)
		}
	}
	if strings.Contains(out, "org/b") {
		t.Errorf("a repository without changes has no header:\n%s", out)
	}
	if got, want := (&PlanResult{RepoChanges: repoChanges, FileChanges: fileChanges}).ChangedRepoCount(), 2; got != want {
		t.Errorf("ChangedRepoCount = %d, want %d", got, want)
	}
}

func TestPrintPlan_OneBlankLineBeforeSummary(t *testing.T) {
	for _, showDiff := range []bool{false, true} {
		var buf bytes.Buffer
		p := ui.NewStandardPrinterWith(&buf, &buf)

		fileChanges := []fileset.Change{
			{Type: fileset.ChangeUpdate, Target: "org/a", Path: "a.txt", Current: "old\n", Desired: "new\n", Via: "push"},
			{Type: fileset.ChangeUpdate, Target: "org/b", Path: "b.txt", Current: "old\n", Desired: "new\n", Via: "push"},
		}
		printPlan(p, nil, fileChanges, showDiff)
		p.Summary("Plan: done")

		out := buf.String()
		if strings.Contains(out, "\n\n\n") {
			t.Errorf("showDiff=%v: two blank lines in a row:\n%s", showDiff, out)
		}
		if strings.Count(out, "\n\n") != 2 { // between the repositories, and before the summary
			t.Errorf("showDiff=%v: want 2 blank lines, got:\n%s", showDiff, out)
		}
		if !strings.HasSuffix(out, "\n\nPlan: done\n") {
			t.Errorf("showDiff=%v: want one blank line before the summary:\n%s", showDiff, out)
		}
	}
}

func TestPlanSummary(t *testing.T) {
	tests := []struct {
		name                          string
		c, u, d, m, changed, upToDate int
		skipped                       int
		want                          string
	}{
		{name: "counts and repositories", c: 4, u: 9, changed: 3, upToDate: 1, skipped: 1,
			want: "Plan: + 4 to create   ~ 9 to update   - 0 to destroy\n      in 3 repositories · 1 up to date · 1 skipped"},
		{name: "moves", c: 1, d: 2, m: 3, changed: 2,
			want: "Plan: + 1 to create   ~ 0 to update   - 2 to destroy   ~ 3 to move\n      in 2 repositories"},
		{name: "zero up to date and skipped are left out", u: 1, changed: 1,
			want: "Plan: + 0 to create   ~ 1 to update   - 0 to destroy\n      in 1 repository"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := planSummary(tt.c, tt.u, tt.d, tt.m, tt.changed, tt.upToDate, tt.skipped); got != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestCountUpToDate(t *testing.T) {
	// o/a is both a repository and a FileSet target; o/b has changes; o/c
	// was skipped.
	planned := []string{"o/a", "o/b", "o/c", "o/d", "o/a"}
	if got := countUpToDate(planned, []string{"o/b"}, []string{"o/c"}); got != 2 {
		t.Errorf("got %d, want 2 (o/a once, o/d)", got)
	}
}

func TestConfirmTitle(t *testing.T) {
	one := &PlanResult{Updates: 1, RepoChanges: []repository.Change{{Type: repository.ChangeUpdate, Name: "o/a"}}}
	if got, want := one.ConfirmTitle(), "Apply 1 change to 1 repository?"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	many := &PlanResult{Creates: 4, Updates: 9, RepoChanges: []repository.Change{
		{Type: repository.ChangeUpdate, Name: "o/a"}, {Type: repository.ChangeCreate, Name: "o/b"},
	}, FileChanges: []fileset.Change{{Type: fileset.ChangeCreate, Target: "o/c"}, {Type: fileset.ChangeNoOp, Target: "o/d"}}}
	if got, want := many.ConfirmTitle(), "Apply 13 changes to 3 repositories?"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPrintPlan_FileChanges(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	fileChanges := []fileset.Change{
		{Type: fileset.ChangeCreate, Target: "org/repo", Path: ".github/ci.yml", Via: "push"},
		{Type: fileset.ChangeUpdate, Target: "org/repo", Path: ".github/lint.yml", Current: "old\n", Desired: "new\n", Via: "push"},
	}

	printPlan(p, nil, fileChanges, false)
	out := buf.String()

	if !strings.Contains(out, "org/repo") {
		t.Errorf("expected repo name in output, got:\n%s", out)
	}
	if !strings.Contains(out, "FileSet") {
		t.Errorf("expected FileSet label in output, got:\n%s", out)
	}
	if !strings.Contains(out, ".github/ci.yml") {
		t.Errorf("expected file path in output, got:\n%s", out)
	}
}

func TestPrintPlan_Mixed(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoChanges := []repository.Change{
		{Type: repository.ChangeUpdate, Name: "org/repo", Field: "visibility", OldValue: "private", NewValue: "public"},
	}
	fileChanges := []fileset.Change{
		{Type: fileset.ChangeCreate, Target: "org/repo", Path: "README.md"},
	}

	printPlan(p, repoChanges, fileChanges, false)
	out := buf.String()

	// Both repo and file changes should appear under same repo group
	if !strings.Contains(out, "visibility") {
		t.Errorf("expected repo field in output, got:\n%s", out)
	}
	if !strings.Contains(out, "README.md") {
		t.Errorf("expected file path in output, got:\n%s", out)
	}
}

func TestPrintPlan_AllNoOp(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoChanges := []repository.Change{
		{Type: repository.ChangeNoOp, Name: "org/repo"},
	}
	fileChanges := []fileset.Change{
		{Type: fileset.ChangeNoOp, Target: "org/repo"},
	}

	printPlan(p, repoChanges, fileChanges, false)

	if buf.Len() != 0 {
		t.Errorf("expected empty output for all no-op, got:\n%s", buf.String())
	}
}

func TestPrintPlan_Empty(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	printPlan(p, nil, nil, false)

	if buf.Len() != 0 {
		t.Errorf("expected empty output for nil changes, got:\n%s", buf.String())
	}
}

func TestPrintPlan_ChildChanges(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoChanges := []repository.Change{
		{
			Type:  repository.ChangeUpdate,
			Name:  "org/repo",
			Field: "features",
			Details: []repository.Change{
				{Type: repository.ChangeUpdate, Field: "issues", OldValue: true, NewValue: false},
				{Type: repository.ChangeUpdate, Field: "wiki", OldValue: false, NewValue: true},
			},
		},
	}

	printPlan(p, repoChanges, nil, false)
	out := buf.String()

	if !strings.Contains(out, "features") {
		t.Errorf("expected parent field in output, got:\n%s", out)
	}
	if !strings.Contains(out, "issues") {
		t.Errorf("expected child field 'issues' in output, got:\n%s", out)
	}
	if !strings.Contains(out, "wiki") {
		t.Errorf("expected child field 'wiki' in output, got:\n%s", out)
	}
}

// ---------------------------------------------------------------------------
// PrintApplyResults
// ---------------------------------------------------------------------------

func TestPrintApplyResults_Success(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoResults := []repository.ApplyResult{
		{Change: repository.Change{Type: repository.ChangeUpdate, Name: "org/repo", Field: "description"}, Err: nil},
	}

	printApplyResults(p, repoResults, nil)
	out := buf.String()

	if !strings.Contains(out, "✓") {
		t.Errorf("expected success icon in output, got:\n%s", out)
	}
	if !strings.Contains(out, "description") {
		t.Errorf("expected field name in output, got:\n%s", out)
	}
}

func TestPrintApplyResults_Error(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoResults := []repository.ApplyResult{
		{Change: repository.Change{Type: repository.ChangeUpdate, Name: "org/repo", Field: "description"}, Err: fmt.Errorf("forbidden")},
	}

	printApplyResults(p, repoResults, nil)
	out := buf.String()

	if !strings.Contains(out, "✗") {
		t.Errorf("expected error icon in output, got:\n%s", out)
	}
	if !strings.Contains(out, "forbidden") {
		t.Errorf("expected error message in output, got:\n%s", out)
	}
}

// A change to a named item shows the item's name, as the plan does, so two
// environments or rulesets created in one apply can be told apart.
func TestPrintApplyResults_NamedItems(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoResults := []repository.ApplyResult{
		{Change: repository.Change{Type: repository.ChangeCreate, Name: "org/repo", Resource: "Environment[production]", Field: "environment"}},
		{Change: repository.Change{Type: repository.ChangeCreate, Name: "org/repo", Resource: "Environment[staging]", Field: "environment"}},
		{Change: repository.Change{Type: repository.ChangeUpdate, Name: "org/repo", Resource: "Ruleset[main]", Field: "ruleset"}, Err: fmt.Errorf("forbidden")},
		{Change: repository.Change{Type: repository.ChangeUpdate, Name: "org/repo", Resource: "BranchProtection[main]", Field: "branch_protection"}},
		{Change: repository.Change{Type: repository.ChangeUpdate, Name: "org/repo", Resource: manifest.ResourceRepository, Field: "visibility", NewValue: "private"}},
	}

	printApplyResults(p, repoResults, nil)
	out := buf.String()

	for _, want := range []string{
		`environment "production"`,
		`environment "staging"`,
		`ruleset "main"`,
		`branch protection "main"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %s in output, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "visibility[") {
		t.Errorf("a change to an unnamed setting should show its field only, got:\n%s", out)
	}
}

func TestPrintApplyFollowUps_NamedItems(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	printApplyFollowUps(p, []repository.ApplyResult{
		{Change: repository.Change{Type: repository.ChangeCreate, Name: "org/repo", Resource: "Environment[production]", Field: "environment"}, Err: fmt.Errorf("forbidden")},
	}, nil)
	if out := buf.String(); !strings.Contains(out, `environment "production"`) {
		t.Errorf("expected the environment's name in output, got:\n%s", out)
	}
}

func TestPrintApplyResults_FileResults(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	fileResults := []fileset.ApplyResult{
		{Change: fileset.Change{Type: fileset.ChangeCreate, Target: "org/repo", Path: "a.txt"}, Via: "push"},
		{Change: fileset.Change{Type: fileset.ChangeUpdate, Target: "org/repo", Path: "b.txt"}, Via: "push"},
	}

	printApplyResults(p, nil, fileResults)
	out := buf.String()

	if !strings.Contains(out, "a.txt") {
		t.Errorf("expected file path a.txt in output, got:\n%s", out)
	}
	if !strings.Contains(out, "via push") {
		t.Errorf("expected delivery method in output, got:\n%s", out)
	}
}

func TestPrintApplyResults_FileResultsSkipped(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	fileResults := []fileset.ApplyResult{
		{Change: fileset.Change{Type: fileset.ChangeUpdate, Target: "org/repo", Path: "a.txt"}, Via: "push", Skipped: true},
	}

	printApplyResults(p, nil, fileResults)
	out := buf.String()

	if !strings.Contains(out, "skipped") {
		t.Errorf("expected skipped detail in output, got:\n%s", out)
	}
	if strings.Contains(out, "updated") {
		t.Errorf("skipped file should not be reported as updated, got:\n%s", out)
	}
	if strings.Contains(out, "via push") {
		t.Errorf("skipped file should not report a delivery method, got:\n%s", out)
	}
}

func TestPrintApplyResults_EachFileSetWithItsDelivery(t *testing.T) {
	first, second := &manifest.FileSet{}, &manifest.FileSet{Metadata: manifest.FileSetMetadata{Name: "second"}}
	result := func(fs *manifest.FileSet, path, via, prURL string) fileset.ApplyResult {
		return fileset.ApplyResult{Change: fileset.Change{FileSet: fs, Type: fileset.ChangeCreate, Target: "o/r", Path: path}, Via: via, PRURL: prURL}
	}
	const pr1, pr2 = "https://github.com/o/r/pull/1", "https://github.com/o/r/pull/2"
	failed := result(first, "a.txt", manifest.ViaPullRequest, "")
	failed.Err = errors.New("boom")
	skipped := result(first, "a.txt", manifest.ViaPush, "")
	skipped.Skipped = true

	for _, tt := range []struct {
		name    string
		results []fileset.ApplyResult
		want    []string // the lines under the repository, spaces collapsed
	}{
		{"pull request and push",
			[]fileset.ApplyResult{result(first, "a.txt", manifest.ViaPullRequest, pr1), result(first, "b.txt", manifest.ViaPullRequest, pr1), result(second, "c.txt", manifest.ViaPush, "")},
			[]string{"✓ a.txt created", "✓ b.txt created", "via pull_request → " + pr1, "✓ c.txt created", "via push"}},
		{"two pull requests",
			[]fileset.ApplyResult{result(first, "a.txt", manifest.ViaPullRequest, pr1), result(second, "c.txt", manifest.ViaPullRequest, pr2)},
			[]string{"✓ a.txt created", "via pull_request → " + pr1, "✓ c.txt created", "via pull_request → " + pr2}},
		{"one failed",
			[]fileset.ApplyResult{failed, result(second, "c.txt", manifest.ViaPush, "")},
			[]string{"✗ a.txt boom", "via pull_request", "✓ c.txt created", "via push"}},
		{"one skipped",
			[]fileset.ApplyResult{skipped, result(second, "c.txt", manifest.ViaPullRequest, pr2)},
			[]string{"✓ a.txt skipped (no content change on GitHub)", "✓ c.txt created", "via pull_request → " + pr2}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			printApplyResults(ui.NewStandardPrinterWith(&buf, &buf), nil, tt.results)
			var got []string
			for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n")[1:] {
				got = append(got, strings.Join(strings.Fields(line), " "))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
		})
	}
}

// ---------------------------------------------------------------------------
// repoFieldWidth / filePathWidth
// ---------------------------------------------------------------------------

func TestRepoFieldWidth(t *testing.T) {
	changes := []repository.Change{
		{Field: "description"},
		{Field: "homepage_url"},
	}
	w := repoFieldWidth(changes)
	if w != len("homepage_url") {
		t.Errorf("expected %d, got %d", len("homepage_url"), w)
	}
}

func TestRepoFieldWidth_Children(t *testing.T) {
	changes := []repository.Change{
		{
			Field: "features",
			Details: []repository.Change{
				{Field: "short"},
				{Field: "very_long_child_field_name"},
			},
		},
	}
	w := repoFieldWidth(changes)
	if w != len("very_long_child_field_name") {
		t.Errorf("expected %d, got %d", len("very_long_child_field_name"), w)
	}
}

func TestRepoFieldWidth_Empty(t *testing.T) {
	w := repoFieldWidth(nil)
	if w != 0 {
		t.Errorf("expected 0, got %d", w)
	}
}

func TestFilePathWidth(t *testing.T) {
	changes := []fileset.Change{
		{Path: "a.txt"},
		{Path: ".github/workflows/ci.yml"},
	}
	w := filePathWidth(changes)
	if w != len(".github/workflows/ci.yml") {
		t.Errorf("expected %d, got %d", len(".github/workflows/ci.yml"), w)
	}
}

func TestFilePathWidth_Empty(t *testing.T) {
	w := filePathWidth(nil)
	if w != 0 {
		t.Errorf("expected 0, got %d", w)
	}
}

// ---------------------------------------------------------------------------
// changeToDiffItem
// ---------------------------------------------------------------------------

func TestChangeToDiffItem(t *testing.T) {
	tests := []struct {
		name string
		c    repository.Change
		want ui.DiffItem
	}{
		{"create", repository.Change{Type: repository.ChangeCreate, Field: "homepage", NewValue: "https://example.com"},
			ui.DiffItem{Icon: ui.IconAdd, Field: "homepage", Value: "https://example.com"}},
		{"update", repository.Change{Type: repository.ChangeUpdate, Field: "description", OldValue: "old", NewValue: "new"},
			ui.DiffItem{Icon: ui.IconChange, Field: "description", Old: "old", New: "new"}},
		{"delete", repository.Change{Type: repository.ChangeDelete, Field: "topics", OldValue: []string{"go"}},
			ui.DiffItem{Icon: ui.IconRemove, Field: "topics", Value: []string{"go"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := changeToDiffItem(tt.c); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// fileChangeToItem
// ---------------------------------------------------------------------------

func TestFileChangeToItem_Create(t *testing.T) {
	c := fileset.Change{Type: fileset.ChangeCreate, Path: "README.md"}
	item := fileChangeToItem(c, 10, 0)

	if item.Icon != ui.IconAdd {
		t.Errorf("icon = %q, want %q", item.Icon, ui.IconAdd)
	}
	if item.Added != 10 {
		t.Errorf("added = %d, want 10", item.Added)
	}
}

func TestFileChangeToItem_Update(t *testing.T) {
	c := fileset.Change{Type: fileset.ChangeUpdate, Path: "ci.yml"}
	item := fileChangeToItem(c, 5, 3)

	if item.Icon != ui.IconChange {
		t.Errorf("icon = %q, want %q", item.Icon, ui.IconChange)
	}
	if item.Added != 5 || item.Removed != 3 {
		t.Errorf("added/removed = %d/%d, want 5/3", item.Added, item.Removed)
	}
}

func TestFileChangeToItem_Delete(t *testing.T) {
	c := fileset.Change{Type: fileset.ChangeDelete, Path: "old.txt"}
	item := fileChangeToItem(c, 0, 20)

	if item.Icon != ui.IconRemove {
		t.Errorf("icon = %q, want %q", item.Icon, ui.IconRemove)
	}
	if item.Removed != 20 {
		t.Errorf("removed = %d, want 20", item.Removed)
	}
}

// ---------------------------------------------------------------------------
// groupRepoChanges
// ---------------------------------------------------------------------------

func TestGroupRepoChanges_NoGroupable(t *testing.T) {
	changes := []repository.Change{
		{Resource: "Repository", Field: "description"},
		{Resource: "Repository", Field: "topics"},
	}
	groups := groupRepoChanges(changes)
	if len(groups) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(groups))
	}
	for _, g := range groups {
		if g.resource != "" {
			t.Errorf("expected empty resource for regular change, got %q", g.resource)
		}
	}
}

func TestGroupRepoChanges_ConsecutiveLabels(t *testing.T) {
	changes := []repository.Change{
		{Resource: manifest.ResourceLabel, Field: "bug"},
		{Resource: manifest.ResourceLabel, Field: "feature"},
	}
	groups := groupRepoChanges(changes)
	if len(groups) != 1 {
		t.Fatalf("expected 1 group, got %d", len(groups))
	}
	if groups[0].resource != manifest.ResourceLabel {
		t.Errorf("resource = %q, want %q", groups[0].resource, manifest.ResourceLabel)
	}
	if len(groups[0].changes) != 2 {
		t.Errorf("expected 2 changes in group, got %d", len(groups[0].changes))
	}
}

func TestGroupRepoChanges_PreservesOrder(t *testing.T) {
	changes := []repository.Change{
		{Resource: "Repository", Field: "description"},
		{Resource: manifest.ResourceLabel, Field: "bug"},
		{Resource: manifest.ResourceLabel, Field: "feature"},
		{Resource: manifest.ResourceMilestone, Field: "v1.0"},
		{Resource: "Actions", Field: "actions", Details: []repository.Change{{Field: "enabled"}}},
	}
	groups := groupRepoChanges(changes)
	if len(groups) != 4 {
		t.Fatalf("expected 4 groups, got %d", len(groups))
	}
	// Order: regular(description), labels(bug+feature), milestones(v1.0), regular(actions)
	if groups[0].resource != "" {
		t.Errorf("group[0] resource = %q, want empty", groups[0].resource)
	}
	if groups[1].resource != manifest.ResourceLabel {
		t.Errorf("group[1] resource = %q, want Label", groups[1].resource)
	}
	if len(groups[1].changes) != 2 {
		t.Errorf("group[1] should have 2 changes, got %d", len(groups[1].changes))
	}
	if groups[2].resource != manifest.ResourceMilestone {
		t.Errorf("group[2] resource = %q, want Milestone", groups[2].resource)
	}
	if groups[3].resource != "" {
		t.Errorf("group[3] resource = %q, want empty", groups[3].resource)
	}
}

func TestGroupRepoChanges_NonConsecutiveSameResource(t *testing.T) {
	changes := []repository.Change{
		{Resource: manifest.ResourceLabel, Field: "bug"},
		{Resource: "Repository", Field: "description"},
		{Resource: manifest.ResourceLabel, Field: "feature"},
	}
	groups := groupRepoChanges(changes)
	// Labels are split into two separate groups because they're not consecutive
	if len(groups) != 3 {
		t.Fatalf("expected 3 groups, got %d", len(groups))
	}
	if groups[0].resource != manifest.ResourceLabel || groups[0].changes[0].Field != "bug" {
		t.Errorf("group[0] unexpected: %+v", groups[0])
	}
	if groups[1].resource != "" {
		t.Errorf("group[1] resource = %q, want empty", groups[1].resource)
	}
	if groups[2].resource != manifest.ResourceLabel || groups[2].changes[0].Field != "feature" {
		t.Errorf("group[2] unexpected: %+v", groups[2])
	}
}

// ---------------------------------------------------------------------------
// groupIcon
// ---------------------------------------------------------------------------

func TestGroupIcon(t *testing.T) {
	tests := []struct {
		name    string
		changes []repository.Change
		want    string
	}{
		{"all creates", []repository.Change{
			{Type: repository.ChangeCreate},
			{Type: repository.ChangeCreate},
		}, ui.IconAdd},
		{"all deletes", []repository.Change{
			{Type: repository.ChangeDelete},
		}, ui.IconRemove},
		{"mixed", []repository.Change{
			{Type: repository.ChangeCreate},
			{Type: repository.ChangeUpdate},
		}, ui.IconChange},
		{"single update", []repository.Change{
			{Type: repository.ChangeUpdate},
		}, ui.IconChange},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := groupIcon(tt.changes)
			if got != tt.want {
				t.Errorf("groupIcon() = %q, want %q", got, tt.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// printPlan with grouped resources
// ---------------------------------------------------------------------------

func TestPrintPlan_GroupedLabelsAndMilestones(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoChanges := []repository.Change{
		{Type: repository.ChangeUpdate, Resource: "Repository", Name: "org/repo", Field: "description", OldValue: "old", NewValue: "new"},
		{Type: repository.ChangeCreate, Resource: manifest.ResourceLabel, Name: "org/repo", Field: "bug", NewValue: `#d73a4a "A bug"`},
		{Type: repository.ChangeCreate, Resource: manifest.ResourceLabel, Name: "org/repo", Field: "feature", NewValue: `#425df5`},
		{Type: repository.ChangeCreate, Resource: manifest.ResourceMilestone, Name: "org/repo", Field: "v1.0", NewValue: "open"},
	}

	printPlan(p, repoChanges, nil, false)
	out := buf.String()

	if !strings.Contains(out, "labels") {
		t.Errorf("expected 'labels' group header, got:\n%s", out)
	}
	if !strings.Contains(out, "milestones") {
		t.Errorf("expected 'milestones' group header, got:\n%s", out)
	}
	if !strings.Contains(out, "bug") {
		t.Errorf("expected label 'bug' in output, got:\n%s", out)
	}
	if !strings.Contains(out, "v1.0") {
		t.Errorf("expected milestone 'v1.0' in output, got:\n%s", out)
	}

	// Verify order: description before labels before milestones
	descIdx := strings.Index(out, "description")
	labelsIdx := strings.Index(out, "labels")
	msIdx := strings.Index(out, "milestones")
	if descIdx > labelsIdx {
		t.Errorf("description should appear before labels")
	}
	if labelsIdx > msIdx {
		t.Errorf("labels should appear before milestones")
	}
}

func TestPrintPlan_GroupedLabelUpdate(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoChanges := []repository.Change{
		{
			Type:     repository.ChangeUpdate,
			Resource: manifest.ResourceLabel,
			Name:     "org/repo",
			Field:    "bug",
			Details: []repository.Change{
				{Type: repository.ChangeUpdate, Field: "color", OldValue: "d73a4a", NewValue: "FF0000"},
			},
		},
	}

	printPlan(p, repoChanges, nil, false)
	out := buf.String()

	if !strings.Contains(out, "labels") {
		t.Errorf("expected 'labels' group header, got:\n%s", out)
	}
	// Children should be flattened with "name.field" prefix
	if !strings.Contains(out, "bug.color") {
		t.Errorf("expected 'bug.color' flattened field, got:\n%s", out)
	}
}

func TestPrintPlan_RulesetAndBranchProtectionHeaders(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoChanges := []repository.Change{
		{
			Type:     repository.ChangeUpdate,
			Resource: `Ruleset[main-protection]`,
			Name:     "org/repo",
			Field:    "ruleset",
			NewValue: "main-protection",
			Details: []repository.Change{
				{Type: repository.ChangeUpdate, Field: "enforcement", OldValue: "evaluate", NewValue: "active"},
			},
		},
		{
			Type:     repository.ChangeUpdate,
			Resource: `BranchProtection[main]`,
			Name:     "org/repo",
			Field:    "branch_protection",
			NewValue: "main",
			Details: []repository.Change{
				{Type: repository.ChangeUpdate, Field: "required_reviews", OldValue: 0, NewValue: 1},
			},
		},
	}

	printPlan(p, repoChanges, nil, false)
	out := buf.String()

	if !strings.Contains(out, `ruleset "main-protection"`) {
		t.Errorf("expected human ruleset header, got:\n%s", out)
	}
	if !strings.Contains(out, `branch protection "main"`) {
		t.Errorf("expected human branch protection header, got:\n%s", out)
	}
	if strings.Contains(out, "ruleset[") || strings.Contains(out, "branch_protection[") {
		t.Errorf("output contains raw collection header:\n%s", out)
	}
}

func TestPrintPlan_DeleteRulesetAndBranchProtectionWithChildren(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	repoChanges := []repository.Change{
		{
			Type:     repository.ChangeDelete,
			Resource: `Ruleset[old-ruleset]`,
			Name:     "org/repo",
			Field:    "ruleset",
			OldValue: 42,
			Details: []repository.Change{
				{Type: repository.ChangeDelete, Field: "target", OldValue: "branch"},
				{Type: repository.ChangeDelete, Field: "enforcement", OldValue: "active"},
			},
		},
		{
			Type:     repository.ChangeDelete,
			Resource: `BranchProtection[main]`,
			Name:     "org/repo",
			Field:    "branch_protection",
			OldValue: "main",
			Details: []repository.Change{
				{Type: repository.ChangeDelete, Field: "required_reviews", OldValue: 1},
				{Type: repository.ChangeDelete, Field: "enforce_admins", OldValue: false},
			},
		},
	}

	printPlan(p, repoChanges, nil, false)
	out := buf.String()

	for _, want := range []string{
		`ruleset "old-ruleset"`,
		"target",
		"enforcement",
		`branch protection "main"`,
		"required_reviews",
		"enforce_admins",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in output:\n%s", want, out)
		}
	}
	if strings.Contains(out, "branch_protection      main") {
		t.Errorf("expected grouped branch protection delete, got flat output:\n%s", out)
	}
}

// ---------------------------------------------------------------------------
// printPlan with ShowDiff
// ---------------------------------------------------------------------------

func TestPrintPlan_ShowDiff_Update(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	fileChanges := []fileset.Change{
		{
			Type:    fileset.ChangeUpdate,
			Target:  "org/repo",
			Path:    ".github/ci.yml",
			Current: "old line\n",
			Desired: "new line\n",
		},
	}

	printPlan(p, nil, fileChanges, true)
	out := buf.String()

	// Diff block should appear for update change
	if !strings.Contains(out, "-old line") {
		t.Errorf("expected removed line in diff output, got:\n%s", out)
	}
	if !strings.Contains(out, "+new line") {
		t.Errorf("expected added line in diff output, got:\n%s", out)
	}
}

func TestPrintPlan_ShowDiff_Create(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	fileChanges := []fileset.Change{
		{
			Type:    fileset.ChangeCreate,
			Target:  "org/repo",
			Path:    "README.md",
			Desired: "# Hello\n",
		},
	}

	printPlan(p, nil, fileChanges, true)
	out := buf.String()

	if !strings.Contains(out, "+# Hello") {
		t.Errorf("expected added content in diff output for create, got:\n%s", out)
	}
	if !strings.Contains(out, "--- README.md (current)") {
		t.Errorf("expected file header '---' in diff output, got:\n%s", out)
	}
	if !strings.Contains(out, "+++ README.md (desired)") {
		t.Errorf("expected file header '+++' in diff output, got:\n%s", out)
	}
	if !strings.Contains(out, "@@") {
		t.Errorf("expected hunk header '@@' in diff output, got:\n%s", out)
	}
}

func TestPrintPlan_ShowDiff_False(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	fileChanges := []fileset.Change{
		{
			Type:    fileset.ChangeUpdate,
			Target:  "org/repo",
			Path:    ".github/ci.yml",
			Current: "old line\n",
			Desired: "new line\n",
		},
	}

	printPlan(p, nil, fileChanges, false)
	out := buf.String()

	// No diff block when showDiff=false
	if strings.Contains(out, "-old line") || strings.Contains(out, "+new line") {
		t.Errorf("expected no diff output when showDiff=false, got:\n%s", out)
	}
	// But the file change line itself still appears
	if !strings.Contains(out, ".github/ci.yml") {
		t.Errorf("expected file path in output, got:\n%s", out)
	}
}

func TestPrintFileDiff_NoOp(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)
	c := fileset.Change{Type: fileset.ChangeNoOp, Path: "a.txt"}
	printFileDiff(p, c)
	if buf.Len() != 0 {
		t.Errorf("expected no output for NoOp, got: %q", buf.String())
	}
}

func TestPrintPlan_ShowDiff_Delete(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	fileChanges := []fileset.Change{
		{
			Type:    fileset.ChangeDelete,
			Target:  "org/repo",
			Path:    "old-config.yml",
			Current: "removed content\n",
		},
	}

	printPlan(p, nil, fileChanges, true)
	out := buf.String()

	if !strings.Contains(out, "-removed content") {
		t.Errorf("expected removed line in diff output for delete, got:\n%s", out)
	}
}

func TestPrintFileDiff_IdenticalContent(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)
	c := fileset.Change{
		Type:    fileset.ChangeUpdate,
		Path:    "same.yml",
		Current: "same content\n",
		Desired: "same content\n",
	}
	printFileDiff(p, c)
	if buf.Len() != 0 {
		t.Errorf("expected no output for identical content, got: %q", buf.String())
	}
}

func TestPrintPlan_ShowDiff_MultiFile(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	fileChanges := []fileset.Change{
		{
			Type:    fileset.ChangeUpdate,
			Target:  "org/repo",
			Path:    "a.yml",
			Current: "old-a\n",
			Desired: "new-a\n",
			Via:     "push",
		},
		{
			Type:    fileset.ChangeCreate,
			Target:  "org/repo",
			Path:    "b.yml",
			Desired: "content-b\n",
			Via:     "push",
		},
	}

	printPlan(p, nil, fileChanges, true)
	out := buf.String()

	if !strings.Contains(out, "-old-a") {
		t.Errorf("expected first file diff, got:\n%s", out)
	}
	if !strings.Contains(out, "+new-a") {
		t.Errorf("expected first file diff, got:\n%s", out)
	}
	if !strings.Contains(out, "+content-b") {
		t.Errorf("expected second file diff, got:\n%s", out)
	}
}

func TestPrintPlan_ShowDiff_Truncated(t *testing.T) {
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	var content strings.Builder
	for i := range 600 {
		fmt.Fprintf(&content, "line %d\n", i)
	}

	fileChanges := []fileset.Change{
		{
			Type:    fileset.ChangeCreate,
			Target:  "org/repo",
			Path:    "big-file.txt",
			Desired: content.String(),
		},
	}

	printPlan(p, nil, fileChanges, true)
	out := buf.String()

	if !strings.Contains(out, "lines truncated") {
		t.Errorf("expected truncation message for large diff, got:\n%s", out)
	}
}

func TestPrintPlan_ShowDiff_NoANSI(t *testing.T) {
	// Tests run with DisableStyles() via init(), simulating --ci mode.
	// Verify no ANSI escape sequences leak into output.
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)

	fileChanges := []fileset.Change{
		{
			Type:    fileset.ChangeUpdate,
			Target:  "org/repo",
			Path:    ".github/ci.yml",
			Current: "old line\n",
			Desired: "new line\n",
		},
	}

	printPlan(p, nil, fileChanges, true)
	out := buf.String()

	if strings.Contains(out, "\x1b[") {
		t.Errorf("expected no ANSI escape sequences in CI mode, got:\n%q", out)
	}
}

func TestRepoChangesToDiffGroups_OnlyFieldGroupsArePaths(t *testing.T) {
	changes := []repository.Change{
		{Type: repository.ChangeUpdate, Resource: manifest.ResourceRepository, Name: "o/r", Field: "features",
			Details: []repository.Change{{Type: repository.ChangeUpdate, Field: "wiki", OldValue: true, NewValue: false}}},
		{Type: repository.ChangeUpdate, Resource: "Ruleset[main]", Name: "o/r", Field: "ruleset", NewValue: "main",
			Details: []repository.Change{{Type: repository.ChangeUpdate, Field: "enforcement", OldValue: "evaluate", NewValue: "active"}}},
		{Type: repository.ChangeUpdate, Resource: "BranchProtection[main]", Name: "o/r", Field: "branch_protection", NewValue: "main",
			Details: []repository.Change{{Type: repository.ChangeUpdate, Field: "required_reviews", OldValue: 1, NewValue: 2}}},
		{Type: repository.ChangeUpdate, Resource: manifest.ResourceLabel, Name: "o/r", Field: "bug",
			Details: []repository.Change{{Type: repository.ChangeUpdate, Field: "color", OldValue: "ee0701", NewValue: "d73a4a"}}},
	}
	want := map[string]bool{"features": true, `ruleset "main"`: false, `branch protection "main"`: false, "labels": false}
	for _, g := range repoChangesToDiffGroups(changes) {
		path, ok := want[g.Header]
		if !ok {
			t.Errorf("unexpected group %q", g.Header)
			continue
		}
		if g.Path != path {
			t.Errorf("group %q: Path = %v, want %v", g.Header, g.Path, path)
		}
	}
}

// A moved_from rename shows as one line, with a diff only when the content
// changes, and repositories with the same move are grouped.
func TestPrintPlan_MovedFrom(t *testing.T) {
	mock := &gh.MockRunner{Responses: map[string][]byte{}, Errors: map[string]error{}}
	for _, repo := range []string{"o/a", "o/b", "o/c"} {
		mock.Errors["api repos/"+repo+"/contents/new.yml"] = gh.ErrNotFound
	}
	for repo, old := range map[string]string{"o/a": "x\n", "o/b": "x\n", "o/c": "y\n"} {
		mock.Responses["api repos/"+repo+"/contents/old.yml"] = []byte(fmt.Sprintf(`{"content":%q,"sha":"s","encoding":"base64"}`, base64.StdEncoding.EncodeToString([]byte(old))))
	}
	fs := &manifest.FileSet{
		Metadata: manifest.FileSetMetadata{Owner: "o", Name: "s"},
		Spec: manifest.FileSetSpec{
			Repositories: []manifest.FileSetRepository{{Name: "a"}, {Name: "b"}, {Name: "c"}},
			Files:        []manifest.FileEntry{{Path: "new.yml", Content: "x\n", MovedFrom: "old.yml"}},
			Via:          "push",
		},
	}
	changes, err := fileset.NewProcessor(mock, nil).Plan(t.Context(), []*manifest.FileSet{fs}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	p := ui.NewStandardPrinterWith(&buf, &buf)
	printPlan(p, nil, changes, true)
	out := buf.String()
	for _, want := range []string{"2 repositories", "1 to move", "old.yml → new.yml (moved)", "-y", "+x"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "to create") || strings.Contains(out, "to destroy") || strings.Count(out, "+++ new.yml") != 1 {
		t.Errorf("want one diff, for o/c only, and no create or delete:\n%s", out)
	}
}

// A repository header counts a move beside unrelated creates and deletes.
func TestChangeCounts_MoveWithOtherChanges(t *testing.T) {
	shown := []fileset.Change{
		{Type: fileset.ChangeMove, Path: "new", From: "old"},
		{Type: fileset.ChangeCreate, Path: "a"},
		{Type: fileset.ChangeDelete, Path: "b"},
	}
	if got, want := changeCounts(nil, shown), "1 to create · 1 to destroy · 1 to move"; got != want {
		t.Errorf("changeCounts = %q, want %q", got, want)
	}
}
