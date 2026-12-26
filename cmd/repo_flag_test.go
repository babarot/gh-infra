package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// --repo "$REPO" with an unset variable must not cover every repository. It
// is reported before anything is read; without the flag every repository is
// covered as before.
func TestRepoFlag_Empty(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\necho \"$@\" >> '"+calls+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	manifest := filepath.Join(dir, "repo.yaml")
	if err := os.WriteFile(manifest, []byte("apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: o\n  name: r\nspec:\n  description: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name string
		new  func() *cobra.Command
		args []string
	}{
		{"plan", newPlanCmd, nil},
		{"apply", newApplyCmd, []string{"--auto-approve"}},
	} {
		run := func(t *testing.T, args ...string) (called bool, err error) {
			t.Helper()
			_ = os.Remove(calls)
			cmd := c.new()
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetArgs(append(append([]string{manifest}, c.args...), args...))
			err = cmd.Execute()
			_, statErr := os.Stat(calls)
			return statErr == nil, err
		}
		for _, args := range [][]string{{"--repo", ""}, {"--repo="}, {"-r", ""}, {"--repo", " \t"}} {
			t.Run(c.name+" "+strings.Join(args, " "), func(t *testing.T) {
				called, err := run(t, args...)
				if err == nil || !strings.Contains(err.Error(), "--repo is empty; give it as owner/name, or leave the flag out") {
					t.Errorf("error = %v, want --repo reported as empty", err)
				}
				if called {
					t.Error("gh was called")
				}
			})
		}
		t.Run(c.name+" without --repo", func(t *testing.T) {
			if called, err := run(t); !called {
				t.Errorf("gh was not called, error = %v", err)
			}
		})
	}
}
