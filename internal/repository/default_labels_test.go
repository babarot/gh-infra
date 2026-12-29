package repository

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// labelsRunner answers the label reads of deleteDefaultLabels from reads, one
// per call (the last one repeats), and records the labels it deletes.
type labelsRunner struct {
	reads   [][]string // nil entry: 404
	failing map[string]bool
	n       int
	deleted []string
}

func (r *labelsRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	switch {
	case args[0] == "api" && strings.HasSuffix(args[1], "/labels?per_page=100"):
		i := min(r.n, len(r.reads)-1)
		r.n++
		if r.reads[i] == nil {
			return nil, fakeStatus(gh.ErrNotFound, "Not Found")
		}
		var live []string
		for _, n := range r.reads[i] {
			if !slices.Contains(r.deleted, n) {
				live = append(live, n)
			}
		}
		return fakeLines(live), nil
	case args[0] == "label" && args[1] == "delete":
		name := args[len(args)-1]
		if r.failing[name] {
			return nil, fakeStatus(gh.ErrForbidden, "Must have admin rights to Repository.")
		}
		r.deleted = append(r.deleted, name)
		return nil, nil
	}
	return nil, errUnknown
}

func (r *labelsRunner) RunWithStdin(context.Context, []byte, ...string) ([]byte, error) {
	return nil, errUnknown
}

func (r *labelsRunner) RunOnce(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return r.Run(ctx, args...)
}

func TestDeleteDefaultLabels(t *testing.T) {
	defaults := []string{"bug", "documentation", "question"}
	declaredBug := []manifest.Label{{Name: "Bug", Color: "ff0000"}}
	for _, tt := range []struct {
		name        string
		labels      []manifest.Label
		reads       [][]string
		failing     map[string]bool
		notNew      bool
		wantDeleted []string
		wantErr     string
		wantReads   int // 0: not checked
	}{
		// Declared as "Bug": GitHub's "bug" is the same label, not deleted.
		{name: "made before the first read", labels: declaredBug, reads: [][]string{defaults},
			wantDeleted: []string{"documentation", "question"}},
		{name: "not known, none, some, then all", reads: [][]string{nil, {}, {"bug"}, defaults},
			wantDeleted: defaults},
		// Only the declared label is there at first: it is not taken for
		// the defaults having arrived.
		{name: "the declared label alone does not settle", labels: declaredBug,
			reads:       [][]string{{"Bug"}, {"Bug"}, {"Bug"}, {"Bug"}, append([]string{"Bug"}, defaults[1:]...)},
			wantDeleted: []string{"documentation", "question"}},
		{name: "none in twenty seconds", labels: declaredBug, reads: [][]string{{"Bug"}},
			wantReads: defaultLabelsReads},
		// GitHub is still making them when the wait ends: what was read is
		// deleted, and the change fails so that apply is run again.
		{name: "still changing when the wait ends", reads: func() [][]string {
			var r [][]string
			for i := range defaultLabelsReads {
				r = append(r, defaults[:2-i%2])
			}
			return r
		}(), wantDeleted: []string{"bug", "documentation"}, wantErr: "still creating"},
		// Read once more after the deletion: a label made meanwhile is
		// deleted too.
		{name: "one more made during the deletion", reads: [][]string{defaults[:2], defaults[:2], defaults[:2], defaults},
			wantDeleted: defaults},
		{name: "one deletion fails", reads: [][]string{defaults}, failing: map[string]bool{"documentation": true},
			wantDeleted: []string{"bug", "question"}, wantErr: "documentation"},
		{name: "not a repository this apply created", notNew: true, reads: [][]string{defaults},
			wantErr: "only in a repository this apply created", wantReads: -1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &labelsRunner{reads: tt.reads, failing: tt.failing}
			p := NewProcessor(runner, nil)
			p.sleep = func(context.Context, time.Duration) error { return nil }
			ctx := context.Background()
			if !tt.notNew {
				ctx = withNewRepository(ctx)
			}
			repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Spec: manifest.RepositorySpec{Labels: tt.labels}}
			r := p.deleteDefaultLabels(ctx, DefaultLabelsDeletion("o/r"), repo)

			if !slices.Equal(runner.deleted, tt.wantDeleted) {
				t.Errorf("deleted %v, want %v", runner.deleted, tt.wantDeleted)
			}
			var reported []string
			for _, d := range r.LabelDeletions {
				reported = append(reported, d.Name)
			}
			for n := range tt.failing {
				if !slices.Contains(reported, n) {
					t.Errorf("the failed deletion of %s is not reported in %v", n, reported)
				}
			}
			switch {
			case tt.wantErr == "" && r.Err != nil:
				t.Errorf("err = %v", r.Err)
			case tt.wantErr != "" && (r.Err == nil || !strings.Contains(r.Err.Error(), tt.wantErr)):
				t.Errorf("err = %v, want %q", r.Err, tt.wantErr)
			}
			switch {
			case tt.wantReads > 0 && runner.n != tt.wantReads:
				t.Errorf("%d reads, want %d", runner.n, tt.wantReads)
			case tt.wantReads < 0 && runner.n != 0:
				t.Errorf("%d reads, want none", runner.n)
			}
		})
	}
}

// The change is planned only under the create, with authoritative label
// reconcile, after the label changes; its marker is not a label's name.
func TestDefaultLabelsDeletionPlanned(t *testing.T) {
	authoritative := manifest.Ptr(manifest.CollectionReconcileAuthoritative)
	labels := []manifest.Label{{Name: "bug", Color: "ff0000"}}
	for _, tt := range []struct {
		name  string
		recon *manifest.RepositoryReconcile
		spec  manifest.RepositorySpec
		want  bool
	}{
		{name: "authoritative", recon: &manifest.RepositoryReconcile{Labels: authoritative}, spec: manifest.RepositorySpec{Labels: labels}, want: true},
		{name: "authoritative, labels: []", recon: &manifest.RepositoryReconcile{Labels: authoritative}, spec: manifest.RepositorySpec{LabelsSet: true}, want: true},
		{name: "additive", spec: manifest.RepositorySpec{Labels: labels}},
		{name: "labels left out", recon: &manifest.RepositoryReconcile{Labels: authoritative}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Reconcile: tt.recon, Spec: tt.spec}
			changes := diffNew(context.Background(), repo, &CurrentState{IsNew: true}, DiffOptions{})
			i := slices.IndexFunc(changes, IsDefaultLabelsDeletion)
			if (i >= 0) != tt.want {
				t.Fatalf("planned: %v, want %v (%s)", i >= 0, tt.want, formatChanges(changes))
			}
			if i >= 0 && slices.ContainsFunc(changes[i+1:], func(c Change) bool { return c.Resource == manifest.ResourceLabel }) {
				t.Errorf("a label change comes after the deletion: %s", formatChanges(changes))
			}
			for _, n := range CreateNotes(repo) {
				if strings.Contains(n, "next plan") && strings.Contains(n, "label") {
					t.Errorf("the create still notes %q", n)
				}
			}
		})
	}
	// A label named like the marker, on an existing repository, is a label.
	named := Change{Type: ChangeDelete, Resource: manifest.ResourceLabel, Name: "o/r", Field: DefaultLabelsField, OldValue: "#ffffff"}
	if IsDefaultLabelsDeletion(named) {
		t.Error("a label named like the marker is taken for the deletion of the default labels")
	}
	if !hasLabelDeleteChanges([]Change{named}) || hasLabelDeleteChanges([]Change{DefaultLabelsDeletion("o/r")}) {
		t.Error("label usage is looked up for the marker, or not for a label")
	}
}
