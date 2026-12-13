package infra

import (
	"bytes"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/ui"
)

// Autolinks print grouped, as labels do, and the document names each by its
// prefix. A change says that it deletes the autolink and creates it again.
func TestAutolinkPlanOutput(t *testing.T) {
	changes := []repository.Change{
		{Type: repository.ChangeDelete, Resource: manifest.ResourceAutolink, Name: "o/r", Field: "OLD-", OldValue: "https://old.example/<num>"},
		{Type: repository.ChangeUpdate, Resource: manifest.ResourceAutolink, Name: "o/r", Field: "JIRA-", Details: []repository.Change{
			{Type: repository.ChangeUpdate, Field: "url_template", OldValue: "https://a.example/<num>", NewValue: "https://b.example/<num>"},
		}},
		{Type: repository.ChangeCreate, Resource: manifest.ResourceAutolink, Name: "o/r", Field: "GH#", NewValue: "https://gh.example/<num> (numeric)"},
	}
	notes := map[string][]string{"o/r": repository.ChangeNotes(changes)}
	var buf bytes.Buffer
	printPlanWithNotes(ui.NewStandardPrinterWith(&buf, &buf), changes, nil, notes, nil, false)
	out := buf.String()
	for _, want := range []string{"autolinks", "OLD-", "JIRA-.url_template", "GH#", `autolink "JIRA-" is changed by deleting it and creating it again`} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}

	doc := (&PlanResult{RepoChanges: changes}).PlanDocument(false)
	var names []string
	for _, e := range doc.Changes {
		if e.Resource != manifest.ResourceAutolink || e.Field != "" {
			t.Errorf("entry = %+v, want an Autolink named by its prefix", e)
		}
		names = append(names, e.Name)
	}
	if strings.Join(names, ",") != "OLD-,JIRA-,GH#" {
		t.Errorf("names = %v", names)
	}
}
