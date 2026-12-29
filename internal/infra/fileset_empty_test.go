package infra

import (
	"context"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
)

// An override that empties a file plans that, and nothing once it is empty.
func TestPlan_EmptyOverrides(t *testing.T) {
	for name, override := range map[string]string{
		"content": `content: ""`,
		"source":  "source: ./empty",
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{
				"m.yaml": fileSetOf("{name: a, overrides: [{path: f, "+override+"}]}, b", "    - path: f\n      content: |\n        base\n"),
				"empty":  "",
			})
			runner := &filesRunner{files: map[string]string{"o/a/f": "base\n", "o/b/f": "base\n"}}
			plan := func() map[string]fileset.Change {
				t.Helper()
				changes := map[string]fileset.Change{}
				captureOutput(t, func() {
					res, err := Plan(context.Background(), PlanOptions{Paths: []string{dir}, DryRun: true, Runner: runner})
					if err != nil {
						t.Fatal(err)
					}
					if len(res.FailedTargets) > 0 {
						t.Fatalf("plan left out %v", res.FailedTargets)
					}
					for _, c := range res.FileChanges {
						changes[c.Target] = c
					}
				})
				return changes
			}

			changes := plan()
			if c := changes["o/a"]; c.Type != fileset.ChangeUpdate || c.Desired != "" {
				t.Errorf("a: %s to %q, want an update to an empty file", c.Type, c.Desired)
			}
			if c := changes["o/b"]; c.Type != fileset.ChangeNoOp {
				t.Errorf("b: %s, want no change", c.Type)
			}
			runner.files["o/a/f"] = changes["o/a"].Desired
			if c := plan()["o/a"]; c.Type != fileset.ChangeNoOp {
				t.Errorf("a once emptied: %s, want no change", c.Type)
			}
		})
	}
}
