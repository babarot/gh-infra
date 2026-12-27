package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/infra"
)

const prFileSetYAML = `apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - repo
  files:
    - path: a.txt
      content: a
  via: pull_request
`

// The PR branch check spans path arguments, not just documents in one file.
func TestRunValidate_RejectsSharedPRBranchAcrossPaths(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"ci.yaml", "hooks.yaml"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(prFileSetYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}

	err := runValidate(context.Background(), paths, false)

	if err == nil || !strings.Contains(err.Error(), `from branch "gh-infra/sync-org-repo"`) {
		t.Fatalf("expected shared PR branch error, got %v", err)
	}
}

func TestRunValidate_RejectsBadMessageTemplate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fs.yaml")
	content := prFileSetYAML + "  commit_message: \"sync <% .Repo.Nme %>\"\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	err := runValidate(context.Background(), []string{path}, false)

	if err == nil || !strings.Contains(err.Error(), "commit_message for org/repo") {
		t.Fatalf("expected a commit_message template error, got %v", err)
	}
}

// .Files and descriptions are checked without planning, against every file
// of the FileSet.
func TestRunValidate_ChecksFilesAndDescriptions(t *testing.T) {
	for _, tt := range []struct {
		name, yaml, want string
	}{
		{"files ok", strings.Replace(prFileSetYAML, "content: a\n", "content: a\n      description: A file\n", 1) +
			"  pr_body: \"<% range .Files %><% .Action %> <% .Path %>: <% .Description %><% end %>\"\n", ""},
		{"files field", prFileSetYAML + "  pr_body: \"<% range .Files %><% .Nope %><% end %>\"\n", "pr_body for org/repo"},
		{"description", strings.Replace(prFileSetYAML, "content: a\n", "content: a\n      description: \"<% .Repo.Nme %>\"\n", 1), "description of a.txt"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fs.yaml")
			if err := os.WriteFile(path, []byte(tt.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			err := runValidate(context.Background(), []string{path}, false)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestRunValidate_RejectsOverrideMatchingNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fs.yaml")
	content := strings.Replace(prFileSetYAML, "    - repo\n", "    - name: repo\n      overrides:\n        - path: b.txt\n          content: b\n", 1)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	err := runValidate(context.Background(), []string{path}, false)

	if err == nil || !strings.Contains(err.Error(), "override b.txt for repo matches no entry in files") {
		t.Fatalf("expected an override error, got %v", err)
	}
}

// The form of a secret's reference is checked, not whether its variable is
// set.
func TestRunValidate_ChecksSecretReferences(t *testing.T) {
	for _, tt := range []struct{ name, value, wantErr string }{
		{"unset variable", "${ENV_UNSET_VAR_XYZ}", ""},
		{"unclosed", "${ENV_TOKEN", "without its closing }"},
		{"not ENV_", "${GH_TOKEN}", "only ${ENV_*} variables are allowed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "repo.yaml")
			content := "apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: org\n  name: repo\nspec:\n" +
				"  secrets:\n    - name: TOKEN\n      value: \"" + tt.value + "\"\n"
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			err := runValidate(context.Background(), []string{path}, false)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// A path is checked for each repository once its template is rendered.
func TestRunValidate_ChecksRenderedPaths(t *testing.T) {
	for _, tt := range []struct{ name, path, want string }{
		{"ok", "path: \"<% .Repo.Name %>/a.txt\"", ""},
		{"path", "path: \"<% .Repo.Name %>/../a.txt\"", `org/repo: path "repo/../a.txt" must not have a ".." component`},
		{"vars", "path: \"<% .Vars.dir %>/a.txt\"\n      vars:\n        dir: \"\"", `path "/a.txt" must not start with "/"`},
		{"moved_from", "path: a.txt\n      moved_from: \"./<% .Repo.Name %>\"", `moved_from "./repo" must not have a "." component`},
		{"template error", "path: \"<% .Repo.Nme %>\"", "template path"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fs.yaml")
			if err := os.WriteFile(path, []byte(strings.Replace(prFileSetYAML, "path: a.txt", tt.path, 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			err := runValidate(context.Background(), []string{path}, false)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

// Two paths may each declare the repository once.
func TestRunValidate_RejectsRepositoryDeclaredTwiceAcrossPaths(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"a.yaml", "b.yaml"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: org\n  name: r\nspec: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}

	err := runValidate(context.Background(), paths, false)

	if err == nil || !strings.Contains(err.Error(), "org/r is declared twice") {
		t.Fatalf("expected a duplicate repository error, got %v", err)
	}
}

// What a manifest says about its files that would not take effect as written
// stops validate and plan with the same error, which names the manifest, the
// FileSet and the file.
func TestValidateAndPlan_SameFileErrors(t *testing.T) {
	const one = "--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-a\n+b\n"
	files := map[string]string{
		"text.patch":  "not a patch\n",
		"two.patch":   one + strings.ReplaceAll(one, "a.txt", "b.txt"),
		"other.patch": strings.Replace(one, "-a\n", "-z\n", 1),
		"one.patch":   one,
		"empty.txt":   "",
	}
	for name, tt := range map[string]struct{ override, entry, want string }{
		"not a patch":      {"", "content: a\n      patches: [text.patch]", "patch a.txt for org/repo: patches[0]: has no change to apply"},
		"two files":        {"", "content: a\n      patches: [one.patch, two.patch]", "patch a.txt for org/repo: patches[1]: changes 2 files (b/a.txt, b/b.txt)"},
		"does not match":   {"", "content: a\n      patches: [other.patch]", "patch a.txt for org/repo: patches[0]: patch context does not match"},
		"override patch":   {"patches: [text.patch]", "content: a", "patch a.txt for org/repo: patches[0]: has no change to apply"},
		"emptied, patched": {"source: empty.txt", "content: a\n      patches: [one.patch]", "patch a.txt for org/repo: patches[0]: patch context does not match"},
		"content template": {"", "content: \"<% .Repo.Nme %>\"", "template a.txt for org/repo"},
		"no content":       {"", "description: x", "spec.files[0] (a.txt): content or source is required"},
		"override typo":    {"reconcile: create-only", "content: a", "spec.repositories[0].overrides[0] (a.txt): invalid reconcile"},
		"empty directory":  {"", "source: ./empty/", "a.txt: source ./empty/ has no files"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			if err := os.Mkdir(filepath.Join(dir, "empty"), 0o755); err != nil {
				t.Fatal(err)
			}
			repo := "repo"
			if tt.override != "" {
				repo = "name: repo\n      overrides:\n        - path: a.txt\n          " + tt.override
			}
			files["fs.yaml"] = "kind: FileSet\nmetadata: {owner: org, name: shared}\nspec:\n  repositories:\n    - " + repo + "\n  files:\n    - path: a.txt\n      " + tt.entry + "\n"
			for file, content := range files {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			validated := runValidate(context.Background(), []string{dir}, false)
			mock := &gh.MockRunner{}
			_, planned := infra.Plan(context.Background(), infra.PlanOptions{Paths: []string{dir}, DryRun: true, Output: infra.OutputJSON, Runner: mock})

			if validated == nil || planned == nil || validated.Error() != planned.Error() {
				t.Fatalf("validate: %v\nplan:     %v", validated, planned)
			}
			for _, want := range []string{"fs.yaml: FileSet \"org/shared\": ", tt.want} {
				if !strings.Contains(validated.Error(), want) {
					t.Errorf("err = %v, want %q", validated, want)
				}
			}
			if strings.Contains(tt.want, " for org/repo") && !strings.HasPrefix(validated.Error(), "~/fs.yaml: ") {
				t.Errorf("err = %v, want the manifest path shortened", validated)
			}
			if len(mock.Called) > 0 {
				t.Errorf("plan called gh: %v", mock.Called)
			}
		})
	}
}
