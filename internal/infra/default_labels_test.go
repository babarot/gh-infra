package infra

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/ui"
)

// defaultLabelsChange is the change repository plans under a create with
// authoritative label reconcile.
func defaultLabelsChange(t *testing.T) repository.Change {
	t.Helper()
	c := repository.DefaultLabelsDeletion("o/new")
	if !repository.IsDefaultLabelsDeletion(c) {
		t.Fatal("DefaultLabelsDeletion is not the deletion of the default labels")
	}
	return c
}

// The plan shows the deletion as one line in the labels, and the document
// names no label for it.
func TestDefaultLabels_Plan(t *testing.T) {
	c := defaultLabelsChange(t)
	changes := []repository.Change{
		{Type: repository.ChangeCreate, Resource: manifest.ResourceRepository, Name: "o/new", Field: "repository", NewValue: "o/new"},
		{Type: repository.ChangeCreate, Resource: manifest.ResourceLabel, Name: "o/new", Field: "kind/bug", NewValue: "#d73a4a"},
		c,
	}
	var buf bytes.Buffer
	printPlanWithNotes(ui.NewStandardPrinterWith(&buf, &buf), changes, nil, nil, nil, false)
	out := buf.String()
	if !strings.Contains(out, "- "+repository.DefaultLabelsField) {
		t.Errorf("plan lacks the deletion:\n%s", out)
	}
	if strings.Contains(out, "{}") || strings.Contains(out, "<nil>") {
		t.Errorf("plan shows the marker's value:\n%s", out)
	}
	// The long line does not push the label colors out.
	if !strings.Contains(out, "kind/bug  #d73a4a") {
		t.Errorf("label column is widened by the deletion:\n%s", out)
	}

	doc := (&PlanResult{RepoChanges: changes}).PlanDocument(false)
	for _, e := range doc.Changes {
		if e.Field == repository.DefaultLabelsField {
			if e.Name != "" || e.After != nil || e.Action != "delete" || e.Resource != manifest.ResourceLabel {
				t.Errorf("document entry = %+v, want a Label delete with no name or value", e)
			}
			return
		}
	}
	t.Errorf("document lacks the deletion: %+v", doc.Changes)
}

func TestDefaultLabels_ApplyResult(t *testing.T) {
	c := defaultLabelsChange(t)
	denied := errors.New("HTTP 403: Must have admin rights to Repository.")
	for _, tt := range []struct {
		name string
		r    repository.ApplyResult
		want []string
	}{
		{name: "deleted", r: repository.ApplyResult{Change: c, LabelDeletions: []repository.LabelDeletion{{Name: "bug"}, {Name: "good first issue"}}},
			want: []string{"✓ " + repository.DefaultLabelsField + "  deleted 2", "✓ bug               deleted", "✓ good first issue  deleted"}},
		{name: "none", r: repository.ApplyResult{Change: c},
			want: []string{repository.DefaultLabelsField + "  none found"}},
		{name: "one failed", r: repository.ApplyResult{Change: c, Err: errors.Join(errors.Join(denied)),
			LabelDeletions: []repository.LabelDeletion{{Name: "bug"}, {Name: "question", Err: denied}}},
			want: []string{"✗ " + repository.DefaultLabelsField + "  deleted 1; 1 failed", "✗ question", "Must have admin rights"}},
		{name: "unreadable", r: repository.ApplyResult{Change: c, Err: errors.New("read the labels of o/new: boom")},
			want: []string{"✗ " + repository.DefaultLabelsField + "  read the labels of o/new: boom"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			printApplyResults(ui.NewStandardPrinterWith(&buf, &buf), []repository.ApplyResult{tt.r}, nil)
			out := buf.String()
			for _, w := range tt.want {
				if !strings.Contains(out, w) {
					t.Errorf("output lacks %q:\n%s", w, out)
				}
			}
		})
	}
}
