package infra

import (
	"context"
	"errors"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
)

// --changed-since tells paths without manifests from manifests that did not
// change.
func TestPlan_ChangedSinceWithoutManifests(t *testing.T) {
	const repo = "apiVersion: gh-infra/v1\nkind: Repository\nmetadata: {name: a, owner: o}\n"
	for name, tt := range map[string]struct {
		file, content string
		none          bool
	}{
		"no manifests":        {"other.yaml", "- a\n", true},
		"unchanged manifests": {"repo.yaml", repo, false},
	} {
		t.Run(name, func(t *testing.T) {
			gitRepo(t, map[string]string{tt.file: tt.content})
			for _, output := range []string{OutputText, OutputJSON} {
				result, err := Plan(context.Background(), PlanOptions{Runner: &gh.MockRunner{}, DryRun: true, Output: output, ChangedSince: "HEAD"})
				if errors.Is(err, ErrNoResources) != tt.none || !tt.none && err != nil {
					t.Fatalf("err = %v", err)
				}
				if result.NoManifests != tt.none || result.ChangedSince == nil || result.ChangedSince.Selected != 0 {
					t.Errorf("NoManifests = %v, ChangedSince = %+v", result.NoManifests, result.ChangedSince)
				}
			}
		})
	}
}
