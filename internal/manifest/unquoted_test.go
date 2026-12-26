package manifest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// An unquoted value in a string field is used as written, even when YAML
// would read it as a number or a boolean written in another way.
// gh-infra v0.23.0 and earlier used the string form of that number or
// boolean ("1.1" for 1.10), so such values are warned about, and the values
// whose string form is their text (2024) are not.
func TestUnquotedScalars(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "repo.yaml")
	content := `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  description: 1.10
  branch_protection:
    - pattern: main
      require_status_checks:
        contexts: [True, TRUE, "1.0", 2024, go]
  labels:
    - name: 1.0
      color: "123456"
      description: 010 # leading zero
    - name: 0x1F
      color: abcdef
  milestones:
    - title: 007
  variables:
    - name: A
      value: .inf
    - name: B
      value: 1_000
    - name: C
      value: "1.20"
    - name: D
      value: 3
    - name: E
      value: 1.10
  environments:
    - name: prod
      wait_timer: 010
      variables:
        - name: F
          value: +1
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := ParseAll(path)
	if err != nil {
		t.Fatal(err)
	}
	spec := result.Repositories[0].Spec

	got := []string{*spec.Description}
	got = append(got, spec.BranchProtection[0].RequireStatusChecks.Contexts...)
	for _, l := range spec.Labels {
		got = append(got, l.Name, l.Color)
		if l.Description != nil {
			got = append(got, *l.Description)
		}
	}
	got = append(got, spec.Milestones[0].Title)
	for _, v := range spec.Variables {
		got = append(got, v.Value)
	}
	got = append(got, spec.Environments[0].Variables[0].Value)
	want := []string{
		"1.10",
		"True", "TRUE", "1.0", "2024", "go",
		"1.0", "123456", "010",
		"0x1F", "abcdef",
		"007",
		".inf", "1_000", "1.20", "3", "1.10",
		"+1",
	}
	if !slices.Equal(got, want) {
		t.Errorf("values = %q\nwant     %q", got, want)
	}

	// A number field reads a leading zero as decimal, as YAML 1.2 does;
	// v0.23.0 and earlier read 010 as octal 8.
	if got := *spec.Environments[0].WaitTimer; got != 10 {
		t.Errorf("wait_timer = %d, want 10", got)
	}

	var warned []string
	for _, w := range result.Warnings {
		if !strings.HasPrefix(w, path+": unquoted ") {
			t.Errorf("warning %q does not start with %q", w, path+": unquoted ")
			continue
		}
		warned = append(warned, strings.Fields(strings.TrimPrefix(w, path+": unquoted "))[0])
	}
	// 1.10 twice, warned once; 2024, 3 and the quoted values read the same.
	wantWarned := []string{"1.10", "1.0", "010", "0x1F", "007", "True", "TRUE", ".inf", "1_000", "+1"}
	if !slices.Equal(warned, wantWarned) {
		t.Errorf("warned = %q\nwant     %q", warned, wantWarned)
	}
	if len(result.Warnings) > 0 && !strings.Contains(result.Warnings[0], `uses it as the string "1.10"`) {
		t.Errorf("warning = %q, want it to say the string used", result.Warnings[0])
	}
}

// Each kind of manifest is checked: RepositorySet, File and FileSet as well
// as Repository.
func TestUnquotedScalarsInEveryKind(t *testing.T) {
	for _, tt := range []struct {
		kind    string
		content string
	}{
		{"RepositorySet", `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  spec:
    description: 1.10
repositories:
  - name: repo
`},
		{"File", `
apiVersion: v1
kind: File
metadata:
  owner: org
  name: repo
spec:
  files:
    - path: VERSION
      content: 1.10
`},
		{"FileSet", `
apiVersion: v1
kind: FileSet
metadata:
  owner: org
spec:
  repositories:
    - repo
  files:
    - path: VERSION
      content: x
      vars:
        version: 1.10
`},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "m.yaml")
			if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			result, err := ParseAll(path, fileOpts())
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "unquoted 1.10 ") {
				t.Errorf("warnings = %q, want one about 1.10", result.Warnings)
			}
		})
	}
}

// A !!str tag does not change what is warned about: v0.23.0 and earlier read
// !!str 1.0 as "1" too, while a quoted value under the tag read as written.
func TestUnquotedScalarsWithTag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repo.yaml")
	content := `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: repo
spec:
  branch_protection:
    - pattern: main
      require_status_checks:
        contexts: [!!str 1.0, &a !!str 010, !!str "1.20", *a]
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := ParseAll(path)
	if err != nil {
		t.Fatal(err)
	}
	contexts := result.Repositories[0].Spec.BranchProtection[0].RequireStatusChecks.Contexts
	if want := []string{"1.0", "010", "1.20", "010"}; !slices.Equal(contexts, want) {
		t.Errorf("contexts = %q, want %q", contexts, want)
	}
	var warned []string
	for _, w := range result.Warnings {
		warned = append(warned, strings.Fields(strings.TrimPrefix(w, path+": unquoted "))[0])
	}
	if want := []string{"1.0", "010"}; !slices.Equal(warned, want) {
		t.Errorf("warned = %q, want %q", warned, want)
	}
}
