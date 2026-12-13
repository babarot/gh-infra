package manifest

import (
	"strings"
	"testing"
)

func autolinkRepo(autolinks string) string {
	return `
apiVersion: v1
kind: Repository
metadata:
  owner: org
  name: r
reconcile:
  autolinks: authoritative
spec:
  autolinks:` + autolinks
}

func TestAutolink_Parse(t *testing.T) {
	repos, err := parseSpecYAML(t, autolinkRepo(`
    - key_prefix: JIRA-
      url_template: https://jira.example.com/browse/JIRA-<num>
      is_alphanumeric: false
    - key_prefix: GH#
      url_template: https://example.com/<num>
`))
	if err != nil {
		t.Fatal(err)
	}
	s := repos[0].Spec
	if !s.ManagesAutolinks() || len(s.Autolinks) != 2 {
		t.Fatalf("autolinks = %+v", s.Autolinks)
	}
	if a := s.Autolinks[0]; a.KeyPrefix != "JIRA-" || a.URLTemplate != "https://jira.example.com/browse/JIRA-<num>" || a.IsAlphanumeric == nil || *a.IsAlphanumeric {
		t.Errorf("first = %+v", a)
	}
	if a := s.Autolinks[1]; a.IsAlphanumeric != nil {
		t.Errorf("is_alphanumeric left out = %v, want nil", *a.IsAlphanumeric)
	}
	if got := AutolinksReconcileMode(repos[0].Reconcile); got != CollectionReconcileAuthoritative {
		t.Errorf("reconcile = %q", got)
	}
}

func TestAutolink_EmptyAndNull(t *testing.T) {
	repos, err := parseSpecYAML(t, autolinkRepo(" []\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !repos[0].Spec.ManagesAutolinks() {
		t.Error("autolinks: [] is not managed")
	}
	if _, err := parseSpecYAML(t, autolinkRepo("\n")); err == nil || !strings.Contains(err.Error(), "autolinks must be a sequence") {
		t.Errorf("null autolinks: err = %v", err)
	}
	repos, err = parseSpecYAML(t, strings.Replace(autolinkRepo(" []\n"), "  autolinks: []\n", "  description: x\n", 1))
	if err != nil {
		t.Fatal(err)
	}
	if repos[0].Spec.ManagesAutolinks() {
		t.Error("autolinks left out is managed")
	}
}

// Validation rejects what GitHub refuses to create, as GitHub answered in
// December 2026.
func TestAutolink_Validate(t *testing.T) {
	for _, tt := range []struct {
		name, entries, want string
	}{
		{"no prefix", "\n    - url_template: https://e.com/<num>\n", "key_prefix"},
		{"no url", "\n    - key_prefix: A-\n", "url_template"},
		{"space", "\n    - key_prefix: A B\n      url_template: https://e.com/<num>\n", "must be 1 to 32 letters"},
		{"too long", "\n    - key_prefix: " + strings.Repeat("L", 33) + "\n      url_template: https://e.com/<num>\n", "must be 1 to 32 letters"},
		{"no num", "\n    - key_prefix: A-\n      url_template: https://e.com/\n", "must contain <num>"},
		{"relative", "\n    - key_prefix: A-\n      url_template: e.com/<num>\n", "absolute URL"},
		{"same", "\n    - key_prefix: A-\n      url_template: https://e.com/<num>\n    - key_prefix: A-\n      url_template: https://f.com/<num>\n", "overlaps"},
		{"case", "\n    - key_prefix: JIRA-\n      url_template: https://e.com/<num>\n    - key_prefix: jira-\n      url_template: https://f.com/<num>\n", "overlaps"},
		{"longer", "\n    - key_prefix: TICK\n      url_template: https://e.com/<num>\n    - key_prefix: ticket\n      url_template: https://f.com/<num>\n", "overlaps"},
		{"shorter", "\n    - key_prefix: TICKET\n      url_template: https://e.com/<num>\n    - key_prefix: TI\n      url_template: https://f.com/<num>\n", "overlaps"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseSpecYAML(t, autolinkRepo(tt.entries))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to say %q", err, tt.want)
			}
		})
	}
	if _, err := parseSpecYAML(t, autolinkRepo("\n    - key_prefix: "+strings.Repeat("L", 32)+"\n      url_template: https://e.com/x?q=<num>\n    - key_prefix: a.b_c+d=e:f/g#\n      url_template: http://e.com/<num>\n")); err != nil {
		t.Errorf("valid autolinks rejected: %v", err)
	}
}

func TestAutolink_RepositorySetMerge(t *testing.T) {
	set := `
apiVersion: v1
kind: RepositorySet
metadata:
  owner: org
defaults:
  reconcile:
    autolinks: authoritative
  spec:
    autolinks:
      - key_prefix: JIRA-
        url_template: https://old.example/<num>
repositories:
  - name: inherits
  - name: overrides
    spec:
      autolinks:
        - key_prefix: jira-
          url_template: https://new.example/<num>
        - key_prefix: OPS-
          url_template: https://ops.example/<num>
  - name: none
    spec:
      autolinks: []
`
	repos, err := parseSpecYAML(t, set)
	if err != nil {
		t.Fatal(err)
	}
	if got := repos[0].Spec.Autolinks; len(got) != 1 || got[0].URLTemplate != "https://old.example/<num>" {
		t.Errorf("inherits = %+v", got)
	}
	// The entry's jira- replaces the defaults' JIRA-: they are one autolink.
	if got := repos[1].Spec.Autolinks; len(got) != 2 || got[0].KeyPrefix != "jira-" || got[0].URLTemplate != "https://new.example/<num>" || got[1].KeyPrefix != "OPS-" {
		t.Errorf("overrides = %+v", got)
	}
	if !repos[2].Spec.AutolinksSet || len(repos[2].Spec.Autolinks) != 0 {
		t.Errorf("none = %+v, want [] declared", repos[2].Spec.Autolinks)
	}

	// An entry's prefix that overlaps the defaults' is refused once merged.
	overlap := strings.Replace(set, "- key_prefix: OPS-", "- key_prefix: JIRA-1", 1)
	if _, err := parseSpecYAML(t, overlap); err == nil || !strings.Contains(err.Error(), "overlaps") {
		t.Errorf("overlap with the defaults: err = %v", err)
	}
	// The same prefix twice in one entry is refused before merging folds it.
	twice := strings.Replace(set, "- key_prefix: OPS-", "- key_prefix: JIRA-", 1)
	if _, err := parseSpecYAML(t, twice); err == nil || !strings.Contains(err.Error(), "overlaps") {
		t.Errorf("same prefix twice: err = %v", err)
	}
}
