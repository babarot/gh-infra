package fileset

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/ui"
)

// Plan reads whether a target with changes is archived and marks its
// changes, once per repository however many FileSets write to it. A target
// without changes is not read, a missing repository is not archived, and a
// target that cannot be read is left out with an error.
func TestPlan_ReadsArchived(t *testing.T) {
	for _, tt := range []struct {
		name      string
		remote    string // content of README.md on GitHub; empty means missing
		response  string
		err       error
		wantReads int
		want      []bool // Archived of each change; nil means left out
		wantErr   bool
	}{
		{name: "archived", response: "true", wantReads: 1, want: []bool{true, true}},
		{name: "not archived", response: "false", wantReads: 1, want: []bool{false, false}},
		{name: "no changes are not read", remote: "hi", err: gh.ErrForbidden, wantReads: 0, want: []bool{false, false}},
		{name: "missing repository", err: errors.New("GraphQL: Could not resolve to a Repository with the name 'owner/repo'. (repository)"), wantReads: 1, want: []bool{false, false}},
		{name: "unreadable", err: gh.ErrForbidden, wantReads: 1, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{Strict: true, Responses: map[string][]byte{}, Errors: map[string]error{}}
			// Two FileSets write the same file; the second spells the
			// repository differently. Either may read first.
			for _, repo := range []string{"owner/repo", "owner/Repo"} {
				key := "repo view " + repo + " --json isArchived --jq .isArchived"
				mock.Responses[key] = []byte(tt.response + "\n")
				if tt.err != nil {
					mock.Errors[key] = tt.err
				}
				if tt.remote == "" {
					mock.Errors[contentsKey(repo, "README.md")] = gh.ErrNotFound
				} else {
					mock.Responses[contentsKey(repo, "README.md")] = contentsJSON(tt.remote, "blob1")
				}
			}
			p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
			fileSets := append(makeFileSet("owner", "repo", []manifest.FileEntry{{Path: "README.md", Content: "hi"}}),
				makeFileSet("owner", "Repo", []manifest.FileEntry{{Path: "README.md", Content: "hi"}})...)
			tracker := &recordingTracker{}

			changes, err := p.Plan(context.Background(), fileSets, "", tracker)
			if err != nil {
				t.Fatalf("Plan: %v", err)
			}
			if n := countCalls(mock.Called, "repo view"); n != tt.wantReads {
				t.Errorf("reads = %d, want %d", n, tt.wantReads)
			}
			if tt.wantErr {
				if len(changes) != 0 || len(tracker.errors) == 0 {
					t.Errorf("changes = %+v, errors = %v, want the target left out with an error", changes, tracker.errors)
				}
				return
			}
			if len(tracker.errors) != 0 {
				t.Fatalf("errors = %v", tracker.errors)
			}
			var got []bool
			for _, c := range changes {
				got = append(got, c.Archived)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("changes = %+v, want %d", changes, len(tt.want))
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("Archived = %v, want %v", got, tt.want)
					break
				}
			}
		})
	}
}

func TestArchivedErrors(t *testing.T) {
	changes := []Change{
		{Target: "o/a", Path: "1", Type: ChangeCreate, Archived: true},
		{Target: "o/a", Path: "2", Type: ChangeUpdate, Archived: true},
		{Target: "o/a", Path: "3", Type: ChangeNoOp, Archived: true},
		{Target: "o/a", Path: "4", Type: ChangeDelete, Archived: true},
		{Target: "o/a", Path: "5", Type: ChangeCreate, Archived: true},
		{Target: "o/b", Path: "x", Type: ChangeCreate, Archived: true},
		{Target: "o/c", Path: "y", Type: ChangeCreate},
		{Target: "o/d", Path: "z", Type: ChangeNoOp, Archived: true},
	}
	errs := ArchivedErrors(changes, func(target string) bool { return target == "o/b" })
	if len(errs) != 1 || errs["o/a"] == nil {
		t.Fatalf("errors = %v, want one for o/a", errs)
	}
	if msg := errs["o/a"].Error(); !strings.Contains(msg, "not applied: 1, 2, 4 and 1 more;") {
		t.Errorf("error = %q, want the first three changed paths and the count of the rest", msg)
	}
	if errs := ArchivedErrors(changes, func(string) bool { return true }); errs != nil {
		t.Errorf("with every repository unarchived, errors = %v", errs)
	}
}
