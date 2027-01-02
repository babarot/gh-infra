package repository

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// The real runner, with a gh that GitHub answers with a 502. A change whose
// write got no answer has an unknown outcome, although the write is one that is
// sent again. A change that failed while it was still reading is a plain
// failure.
func TestApply_UnansweredWrite(t *testing.T) {
	description := Change{Type: ChangeUpdate, Resource: "Repository", Name: "o/r", Field: "description", NewValue: "x"}
	merge := Change{Type: ChangeUpdate, Resource: "Repository", Name: "o/r", Field: "merge_strategy",
		Children: []Change{{Field: "merge_commit_title", NewValue: "PR_TITLE"}}}
	topics := Change{Type: ChangeUpdate, Resource: "Repository", Name: "o/r", Field: "topics", NewValue: []string{"x"}}
	for _, tt := range []struct {
		name    string
		change  Change
		unknown bool
		next    string
	}{
		{"write", description, true, "not applied: it is not known whether"},
		{"read before the write", merge, false, "not applied: "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			script := "#!/bin/sh\necho 'HTTP 502: Server Error (https://api.github.com/graphql)' >&2\nexit 1\n"
			if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			r := gh.NewRunner(false)
			r.MaxRetries = 1
			results := NewProcessor(r, nil).Apply(context.Background(), []Change{tt.change, topics},
				[]*manifest.Repository{newTestRepo("o", "r")}, nil)
			if len(results) != 2 {
				t.Fatalf("results = %+v", results)
			}
			if err := results[0].Err; err == nil || errors.Is(err, gh.ErrOutcomeUnknown) != tt.unknown || !strings.Contains(err.Error(), "Server Error (HTTP 502)") {
				t.Errorf("err = %v, want unknown = %v", err, tt.unknown)
			}
			if err := results[1].Err; err == nil || !strings.HasPrefix(err.Error(), tt.next) {
				t.Errorf("next change: %v, want %q", err, tt.next)
			}
			if got := strings.Contains(results[1].Err.Error(), "not known"); got != tt.unknown {
				t.Errorf("next change: %v", results[1].Err)
			}
		})
	}
}
