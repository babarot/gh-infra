package cmd

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func runSkillCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newSkillCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestSkillCmd_ListsTheSkills(t *testing.T) {
	out, err := runSkillCmd(t)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(out, "\n") {
		if len(line) > skillListWidth {
			t.Errorf("line is longer than %d: %q", skillListWidth, line)
		}
	}
	for _, want := range []string{"\nrepository-manifest\n", "References: actions, autolinks", "gh infra skill <name> <reference>", "gh skill install babarot/gh-infra"} {
		if !strings.Contains(out, want) {
			t.Errorf("list does not contain %q:\n%s", want, out)
		}
	}
}

func TestSkillCmd_PrintsASkillUnchanged(t *testing.T) {
	out, err := runSkillCmd(t, "repository-manifest")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../skills/repository-manifest/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, string(want)) {
		t.Error("output does not start with SKILL.md as it is")
	}
	if !strings.HasSuffix(out, "Read one with: gh infra skill repository-manifest <reference>\n") {
		t.Errorf("output does not end with how to read a reference:\n%s", out[len(want):])
	}
}

func TestSkillCmd_PrintsAReference(t *testing.T) {
	out, err := runSkillCmd(t, "repository-manifest", "./references/labels.md")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../skills/repository-manifest/references/labels.md")
	if err != nil {
		t.Fatal(err)
	}
	if out != string(want) {
		t.Error("output differs from references/labels.md")
	}
}

func TestSkillCmd_PrintsEverythingWithAll(t *testing.T) {
	out, err := runSkillCmd(t, "--all")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"==> ci-cd/SKILL.md <==\n", "==> repository-manifest/references/labels.md <==\n", "==> gh-infra/references/commands.md <=="} {
		if !strings.Contains(out, want) {
			t.Errorf("--all does not contain %q", want)
		}
	}
	if _, err := runSkillCmd(t, "--all", "gh-infra"); err == nil {
		t.Error("--all with a name did not fail")
	}
}

func TestSkillCmd_RejectsUnknownNames(t *testing.T) {
	if _, err := runSkillCmd(t, "nope"); err == nil || !strings.Contains(err.Error(), "available:") {
		t.Errorf("unknown skill: %v", err)
	}
	if _, err := runSkillCmd(t, "gh-infra", "nope"); err == nil || !strings.Contains(err.Error(), "available: commands, patterns") {
		t.Errorf("unknown reference: %v", err)
	}
	if _, err := runSkillCmd(t, "a", "b", "c"); err == nil {
		t.Error("three arguments did not fail")
	}
}
