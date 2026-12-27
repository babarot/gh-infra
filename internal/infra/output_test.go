package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/babarot/gh-infra/internal/fileset"
	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/ui"
)

func testPlanResult() *PlanResult {
	return &PlanResult{
		RepoChanges: []repository.Change{
			{Type: repository.ChangeUpdate, Resource: manifest.ResourceRepository, Name: "o/a", Field: "description", OldValue: "old", NewValue: "new"},
			{Type: repository.ChangeNoOp, Resource: manifest.ResourceRepository, Name: "o/a", Field: "homepage"},
			{
				Type: repository.ChangeUpdate, Resource: manifest.ResourceRepository, Name: "o/a", Field: "features",
				Details: []repository.Change{{Type: repository.ChangeUpdate, Field: "wiki", OldValue: true, NewValue: false}},
			},
			{
				Type: repository.ChangeCreate, Resource: manifest.ResourceRuleset + "[main]", Name: "o/a", Field: "ruleset", NewValue: "main",
				Details: []repository.Change{{Type: repository.ChangeCreate, Field: "enforcement", NewValue: "active"}},
			},
			{Type: repository.ChangeCreate, Resource: manifest.ResourceSecret, Name: "o/a", Field: "TOKEN", NewValue: "(new)"},
			{Type: repository.ChangeDelete, Resource: manifest.ResourceLabel, Name: "o/b", Field: "old-label", OldValue: "#ffffff"},
		},
		FileChanges: []fileset.Change{
			{Type: fileset.ChangeUpdate, Target: "o/a", Path: "a.sh", Current: "x\n", Desired: "y\n", FileSetID: "o", Via: "push", Mode: fileset.ModeExecutable, CurrentMode: fileset.ModeFile},
			{Type: fileset.ChangeNoOp, Target: "o/a", Path: "same.txt"},
			{Type: fileset.ChangeCreate, Target: "o/c", Path: "new.txt", Desired: "hello\n", Via: "pull_request"},
		},
		TargetErrors: []ui.TaskError{{Name: "o/d", Err: errors.New("fetch secrets: forbidden (HTTP 403)")}},
		Warnings:     []string{"label_sync is deprecated"},
	}
}

func TestPlanDocument(t *testing.T) {
	doc := testPlanResult().PlanDocument(false)

	if doc.FormatVersion != 1 || doc.Command != "plan" {
		t.Fatalf("header = %d %q", doc.FormatVersion, doc.Command)
	}
	if doc.Summary.Create != 3 || doc.Summary.Update != 3 || doc.Summary.Delete != 1 {
		t.Errorf("summary = %+v, want create 3, update 3, delete 1", doc.Summary)
	}
	if got := len(doc.Changes); got != 7 {
		t.Fatalf("changes = %d, want 7 (noops dropped)", got)
	}

	// Order follows plan output: by target, repository changes before files.
	var order []string
	for _, c := range doc.Changes {
		order = append(order, c.Target+":"+c.Resource)
	}
	want := "o/a:Repository o/a:Repository o/a:Ruleset o/a:Secret o/a:File o/b:Label o/c:File"
	if strings.Join(order, " ") != want {
		t.Errorf("order = %s, want %s", strings.Join(order, " "), want)
	}

	features := doc.Changes[1]
	if len(features.Details) != 1 || features.Details[0].Field != "wiki" || features.Details[0].Before != true || features.Details[0].After != false {
		t.Errorf("features details = %+v", features.Details)
	}

	ruleset := doc.Changes[2]
	if ruleset.Resource != "Ruleset" || ruleset.Name != "main" || ruleset.Field != "" || ruleset.Before != nil {
		t.Errorf("ruleset entry = %+v, want resource Ruleset, name main, no field, no before", ruleset)
	}

	secret := doc.Changes[3]
	if secret.Name != "TOKEN" || secret.After != "(new)" {
		t.Errorf("secret entry = %+v, want only the placeholder", secret)
	}

	file := doc.Changes[4]
	if file.Path != "a.sh" || file.Field != "" || file.Lines == nil || *file.Lines != (Lines{Added: 1, Removed: 1}) {
		t.Errorf("file entry = %+v", file)
	}
	if file.Mode == nil || *file.Mode != (Mode{Before: "100644", After: "100755"}) {
		t.Errorf("file mode = %+v", file.Mode)
	}
	if file.Diff != "" {
		t.Errorf("diff should be empty without showDiff, got %q", file.Diff)
	}
	if doc.Changes[6].Mode != nil {
		t.Errorf("mode should be omitted when it does not change: %+v", doc.Changes[6].Mode)
	}

	if len(doc.Errors) != 1 || doc.Errors[0].Target != "o/d" || !strings.Contains(doc.Errors[0].Message, "HTTP 403") {
		t.Errorf("errors = %+v", doc.Errors)
	}
	if len(doc.Warnings) != 2 || doc.Warnings[0].Message != "label_sync is deprecated" || doc.Warnings[1].Target != "o/a" {
		t.Errorf("warnings = %+v, want the deprecation and the unsigned commit note for o/a", doc.Warnings)
	}
}

// The ID of the object an update changes is for apply only.
func TestPlanDocument_LeavesOutTheObjectID(t *testing.T) {
	change := repository.Change{
		Type: repository.ChangeUpdate, Resource: manifest.ResourceRuleset + "[main]", Name: "o/a", Field: "ruleset", NewValue: "main", ObjectID: 987654,
		Details: []repository.Change{{Type: repository.ChangeUpdate, Field: "target", OldValue: "tag", NewValue: "branch"}},
	}
	out, err := json.Marshal((&PlanResult{RepoChanges: []repository.Change{change}}).PlanDocument(false))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"tag"`) || strings.Contains(string(out), "987654") {
		t.Errorf("document = %s, want the change without its ObjectID", out)
	}
}

func TestPlanDocument_ShowDiff(t *testing.T) {
	doc := testPlanResult().PlanDocument(true)
	if !strings.Contains(doc.Changes[4].Diff, "+y") {
		t.Errorf("diff = %q, want the unified diff", doc.Changes[4].Diff)
	}
}

func TestPlanDocument_EmptyListsEncodeAsArrays(t *testing.T) {
	var buf bytes.Buffer
	if err := (&PlanResult{}).PlanDocument(false).Write(&buf); err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"changes", "warnings", "errors"} {
		if _, ok := raw[key].([]any); !ok {
			t.Errorf("%s = %v, want an empty array", key, raw[key])
		}
	}
	summary, _ := raw["summary"].(map[string]any)
	if _, ok := summary["applied"]; ok {
		t.Error("plan summary should not have applied")
	}
}

func TestApplyDocument(t *testing.T) {
	result := testPlanResult()
	outcome := &ApplyOutcome{
		RepoResults: []repository.ApplyResult{
			{Change: result.RepoChanges[0]},
			{Change: result.RepoChanges[2]},
			{Change: result.RepoChanges[3], Err: errors.New("validation failed (HTTP 422)")},
			{Change: result.RepoChanges[4]},
			{Change: result.RepoChanges[5]},
		},
		FileResults: []fileset.ApplyResult{
			{Change: result.FileChanges[0], Skipped: true},
			{Change: result.FileChanges[2], PRURL: "https://github.com/o/c/pull/1"},
		},
	}

	doc := result.ApplyDocument(outcome)
	if doc.Command != "apply" {
		t.Errorf("command = %q", doc.Command)
	}
	statuses := make([]string, len(doc.Changes))
	for i, c := range doc.Changes {
		statuses[i] = c.Status
	}
	want := "applied applied failed applied skipped applied applied"
	if strings.Join(statuses, " ") != want {
		t.Errorf("statuses = %s, want %s", strings.Join(statuses, " "), want)
	}
	if doc.Changes[2].Error != "validation failed (HTTP 422)" {
		t.Errorf("error = %q", doc.Changes[2].Error)
	}
	if doc.Changes[6].PRURL != "https://github.com/o/c/pull/1" {
		t.Errorf("pr_url = %q", doc.Changes[6].PRURL)
	}
	if *doc.Summary.Applied != 5 || *doc.Summary.Failed != 1 || *doc.Summary.Skipped != 1 {
		t.Errorf("summary = applied %d, failed %d, skipped %d", *doc.Summary.Applied, *doc.Summary.Failed, *doc.Summary.Skipped)
	}
}

func TestValidateOutput(t *testing.T) {
	for _, ok := range []string{"", "text", "json"} {
		if err := ValidateOutput(ok, OutputJSON); err != nil {
			t.Errorf("ValidateOutput(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"yaml", "markdown"} {
		if err := ValidateOutput(bad, OutputJSON); err == nil {
			t.Errorf("ValidateOutput(%q) should fail when only json is allowed", bad)
		}
	}
	if err := ValidateOutput("markdown", OutputJSON, OutputMarkdown); err != nil {
		t.Errorf("ValidateOutput(markdown) = %v", err)
	}
}

func TestDocument_ChangedSince(t *testing.T) {
	encode := func(t *testing.T, doc Document) map[string]any {
		t.Helper()
		var buf bytes.Buffer
		if err := doc.Write(&buf); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	if _, ok := encode(t, (&PlanResult{}).PlanDocument(false))["changed_since"]; ok {
		t.Error("changed_since should be omitted without --changed-since")
	}

	none := &PlanResult{ChangedSince: &ChangedSince{Ref: "origin/main", Selected: 0, Total: 77}}
	for name, doc := range map[string]Document{"plan": none.PlanDocument(false), "apply": none.ApplyDocument(nil)} {
		cs, ok := encode(t, doc)["changed_since"].(map[string]any)
		if !ok || cs["ref"] != "origin/main" || cs["selected"] != float64(0) || cs["total"] != float64(77) {
			t.Errorf("%s: changed_since = %v", name, cs)
		}
	}
}

func TestWriteMarkdown_ChangedSince(t *testing.T) {
	none := renderMarkdown(t, (&PlanResult{ChangedSince: &ChangedSince{Ref: "origin/<main>", Total: 77}}).PlanDocument(false))
	if !strings.HasPrefix(none, "### Plan: no manifests changed since <code>origin/&lt;main&gt;</code>\n") || strings.Contains(none, "no changes") {
		t.Errorf("nothing selected:\n%s", none)
	}

	some := renderMarkdown(t, (&PlanResult{ChangedSince: &ChangedSince{Ref: "HEAD", Selected: 5, Total: 77}}).PlanDocument(false))
	if !strings.HasPrefix(some, "### Plan: no changes\n\nPlanned 5 of 77 resources changed since <code>HEAD</code>.\n") {
		t.Errorf("selected, no changes:\n%s", some)
	}

	if out := renderMarkdown(t, (&PlanResult{}).PlanDocument(false)); out != "### Plan: no changes\n" {
		t.Errorf("without --changed-since: %q", out)
	}
}

type stubUsage struct{ gh.Runner }

func (stubUsage) Usage() gh.Usage { return gh.Usage{Calls: 412, Waited: time.Minute} }
func (stubUsage) RateLimits(context.Context) (gh.RateLimit, gh.RateLimit, bool) {
	reset := time.Date(2026, 1, 1, 10, 42, 0, 0, time.UTC)
	return gh.RateLimit{Remaining: 4588, Limit: 5000, Reset: reset}, gh.RateLimit{Remaining: 4990, Limit: 5000, Reset: reset}, true
}

func TestAPIUsage(t *testing.T) {
	u := apiUsage(stubUsage{})
	if got, want := formatAPIUsage(u), "GitHub API: 412 calls; remaining core 4,588/5,000, graphql 4,990/5,000; waited 1m0s for rate limits"; got != want {
		t.Errorf("line = %q\nwant  %q", got, want)
	}

	var buf bytes.Buffer
	if err := (&PlanResult{runner: stubUsage{}}).PlanDocument(false).Write(&buf); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	api, _ := doc["api"].(map[string]any)
	core, _ := api["remaining"].(map[string]any)["core"].(map[string]any)
	if api["calls"] != float64(412) || api["waited_seconds"] != float64(60) || core["reset"] != "2026-01-01T10:42:00Z" {
		t.Errorf("api = %v", api)
	}

	if apiUsage(nil) != nil {
		t.Error("a runner without usage has no api field")
	}
	if got := thousands(1234567); got != "1,234,567" {
		t.Errorf("thousands = %s", got)
	}
}

// Errors joined for one target are listed one by one; an error that wraps
// several with fmt.Errorf keeps its message.
func TestSplitJoined(t *testing.T) {
	a, b := errors.New("a"), errors.New("b")
	if got := splitJoined(errors.Join(a, b)); len(got) != 2 || got[0].Error() != "a" || got[1].Error() != "b" {
		t.Errorf("joined: %v", got)
	}
	wrapped := fmt.Errorf("both: %w and %w", a, b)
	if got := splitJoined(wrapped); len(got) != 1 || got[0].Error() != "both: a and b" {
		t.Errorf("wrapped: %v", got)
	}
	if got := splitJoined(a); len(got) != 1 || got[0].Error() != "a" {
		t.Errorf("single: %v", got)
	}
}
