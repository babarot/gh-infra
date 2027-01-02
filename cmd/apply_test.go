package cmd

import (
	"context"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/ui"
)

func TestBuildDiffEntries(t *testing.T) {
	changes := []fileset.Change{
		{Path: "a.txt", Target: "org/repo", Type: fileset.ChangeCreate, Desired: "new\n"},
		{Path: "b.txt", Target: "org/repo", Type: fileset.ChangeUpdate, Current: "old\n", Desired: "new\n"},
		{Path: "c.txt", Target: "org/repo", Type: fileset.ChangeNoOp},
		{Path: "e.txt", Target: "org/repo", Type: fileset.ChangeDelete, Current: "bye\n"},
	}

	entries := buildDiffEntries(shownChanges(changes))

	// Should filter out NoOp
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}

	// Check icons
	if entries[0].Icon != ui.IconAdd {
		t.Errorf("a.txt icon = %q, want %q", entries[0].Icon, ui.IconAdd)
	}
	if entries[1].Icon != ui.IconChange {
		t.Errorf("b.txt icon = %q, want %q", entries[1].Icon, ui.IconChange)
	}
	if entries[2].Icon != ui.IconRemove {
		t.Errorf("e.txt icon = %q, want %q", entries[2].Icon, ui.IconRemove)
	}

	// Check Target passthrough
	if entries[0].Target != "org/repo" {
		t.Errorf("a.txt Target = %q, want org/repo", entries[0].Target)
	}

	// Check Current/Desired passthrough
	if entries[1].Current != "old\n" || entries[1].Desired != "new\n" {
		t.Errorf("b.txt Current/Desired mismatch")
	}
}

func TestApplySkipSelections_NoSkip(t *testing.T) {
	changes := []fileset.Change{
		{Path: "a.txt", Target: "org/repo", Type: fileset.ChangeUpdate},
	}
	entries := []ui.DiffEntry{
		{Path: "a.txt", Target: "org/repo", Action: "apply"},
	}

	applySkipSelections(changes, shownChanges(changes), entries)

	if changes[0].Type != fileset.ChangeUpdate {
		t.Errorf("expected FileUpdate (unchanged), got %s", changes[0].Type)
	}
}

func TestApplySkipSelections_SkipMarked(t *testing.T) {
	changes := []fileset.Change{
		{Path: "a.txt", Target: "org/repo", Type: fileset.ChangeUpdate},
		{Path: "b.txt", Target: "org/repo", Type: fileset.ChangeCreate},
	}
	entries := []ui.DiffEntry{
		{Path: "a.txt", Target: "org/repo", Action: "skip"},
		{Path: "b.txt", Target: "org/repo", Action: "apply"},
	}

	applySkipSelections(changes, shownChanges(changes), entries)

	if changes[0].Type != fileset.ChangeNoOp {
		t.Errorf("a.txt: expected FileNoOp (skipped), got %s", changes[0].Type)
	}
	if changes[1].Type != fileset.ChangeCreate {
		t.Errorf("b.txt: expected FileCreate (not skipped), got %s", changes[1].Type)
	}
}

func TestApplySkipSelections_DifferentTargets(t *testing.T) {
	changes := []fileset.Change{
		{Path: "a.txt", Target: "org/repo-a", Type: fileset.ChangeUpdate},
		{Path: "a.txt", Target: "org/repo-b", Type: fileset.ChangeUpdate},
	}
	entries := []ui.DiffEntry{
		{Path: "a.txt", Target: "org/repo-a", Action: "skip"},
		{Path: "a.txt", Target: "org/repo-b", Action: "apply"},
	}

	applySkipSelections(changes, shownChanges(changes), entries)

	if changes[0].Type != fileset.ChangeNoOp {
		t.Errorf("repo-a: expected FileNoOp (skipped), got %s", changes[0].Type)
	}
	if changes[1].Type != fileset.ChangeUpdate {
		t.Errorf("repo-b: expected FileUpdate (not skipped), got %s", changes[1].Type)
	}
}

func TestRunApply_OutputValidation(t *testing.T) {
	if err := runApply(context.Background(), []string{"."}, applyCommandOptions{Output: "json"}); err == nil || !strings.Contains(err.Error(), "--auto-approve") {
		t.Errorf("json without --auto-approve: err = %v, want it to ask for --auto-approve", err)
	}
	if err := runApply(context.Background(), []string{"."}, applyCommandOptions{Output: "yaml", AutoApprove: true}); err == nil || !strings.Contains(err.Error(), "invalid output format") {
		t.Errorf("unknown format: err = %v, want invalid output format", err)
	}
	if err := runApply(context.Background(), []string{"."}, applyCommandOptions{Output: "markdown", AutoApprove: true}); err == nil || !strings.Contains(err.Error(), "invalid output format") {
		t.Errorf("markdown is for plan only: err = %v, want invalid output format", err)
	}
}
