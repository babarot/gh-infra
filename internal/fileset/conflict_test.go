package fileset

import (
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

func TestConflictError(t *testing.T) {
	a := &manifest.FileSet{Metadata: manifest.FileSetMetadata{Owner: "o", Name: "a"}}
	b := &manifest.FileSet{Metadata: manifest.FileSetMetadata{Owner: "o", Name: "b"}}
	c := &manifest.FileSet{Metadata: manifest.FileSetMetadata{Owner: "o", Name: "c"}}
	describe := func(fs *manifest.FileSet) string { return fs.Identity() }
	write := func(fs *manifest.FileSet, typ ChangeType, desired string) Change {
		return Change{FileSet: fs, Target: "o/r", Path: "f", Type: typ, Desired: desired}
	}
	for _, tt := range []struct {
		name    string
		changes []Change
		want    []string // substrings of the error; none for no error
	}{
		{"different content", []Change{write(a, ChangeNoOp, "x"), write(b, ChangeUpdate, "y")},
			[]string{"FileSets o/a and o/b write different content to f in o/r", "overrides"}},
		{"same content", []Change{write(a, ChangeCreate, "x\n"), write(b, ChangeCreate, "x")}, nil},
		{"same FileSet twice", []Change{write(a, ChangeCreate, "x"), write(a, ChangeCreate, "y")}, nil},
		{"other repository", []Change{write(a, ChangeCreate, "x"), {FileSet: b, Target: "o/s", Path: "f", Type: ChangeCreate, Desired: "y"}}, nil},
		{"delete against a write", []Change{write(a, ChangeNoOp, "x"), {FileSet: b, Target: "o/r", Path: "f", Type: ChangeDelete}},
			[]string{"FileSet o/b deletes f in o/r, which FileSet o/a writes"}},
		{"both delete", []Change{{FileSet: a, Target: "o/r", Path: "f", Type: ChangeDelete}, {FileSet: b, Target: "o/r", Path: "f", Type: ChangeDelete}}, nil},
		{"different executable", []Change{
			{FileSet: a, Target: "o/r", Path: "f", Type: ChangeNoOp, Desired: "x", Mode: ModeFile},
			{FileSet: b, Target: "o/r", Path: "f", Type: ChangeUpdate, Desired: "x", Mode: ModeExecutable},
		}, []string{"FileSets o/a and o/b set a different executable on f in o/r"}},
		{"executable left unset", []Change{
			{FileSet: a, Target: "o/r", Path: "f", Type: ChangeNoOp, Desired: "x"},
			{FileSet: b, Target: "o/r", Path: "f", Type: ChangeUpdate, Desired: "x", Mode: ModeExecutable},
		}, nil},
		{"create_only on a file that exists", []Change{
			{FileSet: a, Target: "o/r", Path: "f", Type: ChangeNoOp, createOnly: true},
			write(b, ChangeNoOp, "y"),
		}, nil},
		{"create_only on a missing file", []Change{
			{FileSet: a, Target: "o/r", Path: "f", Type: ChangeCreate, Desired: "x", createOnly: true},
			write(b, ChangeCreate, "y"),
		}, []string{"write different content"}},
		{"reported once per file", []Change{write(a, ChangeCreate, "x"), write(b, ChangeCreate, "y"), write(c, ChangeCreate, "z")},
			[]string{"o/a and o/b"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := ConflictError(tt.changes, describe)
			if len(tt.want) == 0 {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("err = nil, want %q", tt.want)
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err = %q, want it to contain %q", err, w)
				}
			}
			if n := strings.Count(err.Error(), "\n"); n != 0 {
				t.Errorf("err has %d more lines than one conflict: %q", n, err)
			}
		})
	}
}

// planCreateOnly marks both of its changes, so a file it leaves alone is not
// compared.
func TestPlanCreateOnly_MarksChanges(t *testing.T) {
	for _, exists := range []bool{false, true} {
		runner := &gh.MockRunner{Errors: map[string]error{"api repos/o/r/contents/f": gh.ErrNotFound}}
		if exists {
			runner = &gh.MockRunner{Responses: map[string][]byte{"api repos/o/r/contents/f": []byte(`{"content":"eQ==","encoding":"base64","sha":"s"}`)}}
		}
		p := &Processor{runner: runner}
		c, err := p.planCreateOnly(t.Context(), "o/a", "o/r", manifest.FileEntry{Path: "f", Content: "x"})
		if err != nil {
			t.Fatalf("exists=%v: %v", exists, err)
		}
		if !c.createOnly {
			t.Errorf("exists=%v: createOnly not set on %+v", exists, c)
		}
	}
}
