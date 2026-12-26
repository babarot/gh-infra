package importer

import "testing"

func TestReverseTemplateContent_SimplePlaceholder(t *testing.T) {
	template := "module github.com/<% .Repo.FullName %>\n\ngo 1.26.0\n"
	remote := "module github.com/hoge/fuga\n\ngo 1.27.0\n"

	trace, ok := prepareTemplateReverse(template, "hoge/fuga", nil)
	if !ok {
		t.Fatal("expected prepareTemplateReverse to succeed")
	}
	got, ok := reverseRenderedTemplate(trace, remote)
	if !ok {
		t.Fatal("expected reverseRenderedTemplate to succeed")
	}

	want := "module github.com/<% .Repo.FullName %>\n\ngo 1.27.0\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestReverseTemplateContent_UnsupportedControlSyntax(t *testing.T) {
	template := "<% if .Repo.Name %>enabled<% end %>\n"

	trace, ok := prepareTemplateReverse(template, "org/repo", nil)
	if ok {
		t.Fatalf("expected prepareTemplateReverse to reject unsupported syntax, got %+v", trace)
	}
}

func TestReverseTemplateContent_ConsecutivePlaceholders(t *testing.T) {
	template := "<% .Repo.Owner %><% .Repo.Name %>\n"
	remote := "babarotgh-infra\n"

	trace, ok := prepareTemplateReverse(template, "babarot/gh-infra", nil)
	if !ok {
		t.Fatal("expected prepareTemplateReverse to succeed")
	}
	got, ok := reverseRenderedTemplate(trace, remote)
	if !ok {
		t.Fatal("expected reverseRenderedTemplate to support consecutive placeholders")
	}
	if got != template {
		t.Fatalf("got %q, want %q", got, template)
	}
}

func TestReverseTemplateContent_ChangedVarsPlaceholderRejected(t *testing.T) {
	template := "GO_VERSION=<% .Vars.go_version %>\n"
	remote := "GO_VERSION=1.27.3\n"

	trace, ok := prepareTemplateReverse(template, "org/repo", map[string]string{"go_version": "1.26.1"})
	if !ok {
		t.Fatal("expected prepareTemplateReverse to succeed")
	}
	if _, ok := reverseRenderedTemplate(trace, remote); ok {
		t.Fatal("expected reverseRenderedTemplate to reject changed .Vars placeholders")
	}
}

func TestReverseRenderedTemplate_RejectsRigidLiteralRewrite(t *testing.T) {
	template := "PREFIX=<% .Repo.Name %>\n"
	remote := "TOTALLY_DIFFERENT=repo\n"

	trace, ok := prepareTemplateReverse(template, "owner/repo", nil)
	if !ok {
		t.Fatal("expected prepareTemplateReverse to succeed")
	}
	if _, ok := reverseRenderedTemplate(trace, remote); ok {
		t.Fatal("expected reverseRenderedTemplate to reject rigid literal rewrite")
	}
}

// A placeholder is put back only where it must have been: a wrong place looks
// right for the imported repository and is wrong for others.
func TestReverseRenderedTemplate_DoesNotGuess(t *testing.T) {
	for name, tt := range map[string]struct{ template, remote, want string }{ // want "" for a refusal
		"unchanged line that has the name":   {"# r notes\n- <% .Repo.Name %>\nend\n", "# r notes\n- r\nEND\n", "# r notes\n- <% .Repo.Name %>\nEND\n"},
		"changed line that has the name":     {"# r notes\n- <% .Repo.Name %>\n", "# r NOTES\n* r\n", "# r NOTES\n* <% .Repo.Name %>\n"},
		"line gone, another has the name":    {"# r notes\n- <% .Repo.Name %>\n", "# r NOTES\n", ""},
		"the name twice in the line":         {"/<% .Repo.Name %>\n", "r/r\n", ""},
		"two lines could be it":              {"/<% .Repo.Name %>\n", "r*\nr/\n", ""},
		"the same line added":                {"x\n<% .Repo.FullName %>\n", "x\no/r\no/r\n", ""},
		"a line that reads the same is gone": {"- r\n- <% .Repo.Name %>\nend\n", "- r\nend\n", ""},
		"a line that reads the same is kept": {"- r\n- <% .Repo.Name %>\nend\n", "- r\n- r\nEND\n", "- r\n- <% .Repo.Name %>\nEND\n"},
	} {
		t.Run(name, func(t *testing.T) {
			trace, ok := prepareTemplateReverse(tt.template, "o/r", nil)
			if !ok {
				t.Fatal("the template is not supported")
			}
			if got, ok := reverseRenderedTemplate(trace, tt.remote); got != tt.want || ok != (tt.want != "") {
				t.Errorf("got %q, %v, want %q", got, ok, tt.want)
			}
		})
	}
}
