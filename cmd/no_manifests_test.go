package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/babarot/gh-infra/internal/infra"
	"github.com/babarot/gh-infra/internal/ui"
)

// With no manifests at the paths, machine-readable output is still a document,
// which says so, and the exit status is the same as with text output.
func TestNoManifests(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gh is a shell script here")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "infra")
	bin := filepath.Join(home, "bin")
	for path, content := range map[string]string{filepath.Join(bin, "gh"): "#!/bin/sh\nexit 1\n", filepath.Join(dir, "other.yaml"): "- a\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	const message = "No resources found in ~/infra"
	for _, tt := range []struct {
		name string
		cmd  func() *cobra.Command
		args []string
		code int
	}{
		{"plan", newPlanCmd, nil, 0},
		{"plan", newPlanCmd, []string{"--detailed-exitcode"}, 1},
		{"plan", newPlanCmd, []string{"-o", "json"}, 0},
		{"plan", newPlanCmd, []string{"-o", "json", "--detailed-exitcode"}, 1},
		{"plan", newPlanCmd, []string{"-o", "markdown"}, 0},
		{"plan", newPlanCmd, []string{"-o", "markdown", "--detailed-exitcode"}, 1},
		{"apply", newApplyCmd, nil, 0},
		{"apply", newApplyCmd, []string{"-o", "json", "--auto-approve"}, 0},
	} {
		t.Run(tt.name+" "+strings.Join(tt.args, " "), func(t *testing.T) {
			code := 0
			out := captureStdout(t, func() {
				defer ui.SetDefaultPrinter(ui.NewStandardPrinter())()
				c := tt.cmd()
				c.SetArgs(append([]string{dir}, tt.args...))
				c.SilenceErrors, c.SilenceUsage = true, true
				if err := c.ExecuteContext(context.Background()); err != nil {
					var ok bool
					if code, ok = ExitCode(err); !ok {
						t.Errorf("err = %v", err)
					}
				}
			})
			if code != tt.code {
				t.Errorf("exit status %d, want %d", code, tt.code)
			}
			switch format := strings.Join(tt.args, " "); {
			case strings.Contains(format, "json"):
				var doc infra.Document
				if err := json.Unmarshal(out, &doc); err != nil {
					t.Fatalf("stdout is not JSON: %v\n%s", err, out)
				}
				if !doc.NoManifests || doc.Command != tt.name || doc.Changes == nil || len(doc.Warnings) != 1 || doc.Warnings[0].Message != message {
					t.Errorf("document = %s", out)
				}
			case strings.Contains(format, "markdown"):
				if !strings.HasPrefix(string(out), "### Plan: no manifests found\n") {
					t.Errorf("stdout = %s", out)
				}
			default:
				if strings.TrimSpace(string(out)) != message {
					t.Errorf("stdout = %q, want %q", out, message)
				}
			}
		})
	}
}
