package infra

import (
	"slices"
	"strings"
	"testing"

	goyaml "github.com/babarot/go-yaml/v2"

	"github.com/babarot/gh-infra/internal/manifest"
)

func TestValidateImportFields(t *testing.T) {
	for _, field := range []string{"actions", "actions.enabled", "actions.selected_actions.patterns_allowed", "features.pull_requests.creation", "labels", "security.vulnerability_alerts", "pages.source", "pages.build_type"} {
		if _, err := validateImportFields([]string{field}); err != nil {
			t.Errorf("%q: %v", field, err)
		}
	}
	for _, field := range []string{"", " ", "actions.", ".actions", "actions..enabled", "unknown", "labels.name", "description.name", "actions.typo", "LabelsSet", "metadata.owner", "-", "pages.source.branch", "pages.source.path", "secrets", "label_sync"} {
		if _, err := validateImportFields([]string{field}); err == nil {
			t.Errorf("accepted %q", field)
		}
	}
}

func TestSelectUnread(t *testing.T) {
	unread := []string{"actions", "environments.prod.variables", "labels", "security.vulnerability_alerts"}
	for _, tt := range []struct {
		fields, want []string
	}{
		{nil, unread},
		{[]string{"description"}, nil},
		{[]string{"labels"}, []string{"labels"}},
		{[]string{"label"}, nil},
		{[]string{"actions.enabled"}, []string{"actions"}},
		{[]string{"environments"}, []string{"environments.prod.variables"}},
		{[]string{"security"}, []string{"security.vulnerability_alerts"}},
		{[]string{"security.secret_scanning"}, nil},
	} {
		if got := selectUnread(unread, tt.fields); !slices.Equal(got, tt.want) {
			t.Errorf("selectUnread(%v) = %v, want %v", tt.fields, got, tt.want)
		}
	}
}

func TestSelectImportFields(t *testing.T) {
	const header = "apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  name: r\n  owner: o\n"
	const spec = `spec:
  description: ""
  topics: []
  labels:
  - name: "1.10"
    color: "000000"
  features:
    pull_requests: false
  security:
    vulnerability_alerts: false
  actions:
    enabled: false
    sha_pinning_required: true
    selected_actions:
      patterns_allowed: []
  pages:
    build_type: legacy
    source:
      branch: main
      path: /docs
`
	for _, tt := range []struct {
		name   string
		fields []string
		want   string
	}{
		{"nested", []string{"actions.enabled", "security.vulnerability_alerts", "description"}, "spec:\n  description: \"\"\n  security:\n    vulnerability_alerts: false\n  actions:\n    enabled: false\n"},
		{"parent wins", []string{"actions.enabled", "actions", "actions"}, "spec:\n  actions:\n    enabled: false\n    sha_pinning_required: true\n    selected_actions:\n      patterns_allowed: []\n"},
		{"collection and quoting", []string{"labels", "topics"}, "spec:\n  topics: []\n  labels:\n  - name: \"1.10\"\n    color: \"000000\"\n"},
		{"deep", []string{"actions.selected_actions.patterns_allowed"}, "spec:\n  actions:\n    selected_actions:\n      patterns_allowed: []\n"},
		{"missing", []string{"security.secret_scanning", "homepage", "features.pull_requests.creation"}, "spec: {}\n"},
		{"pages source whole", []string{"pages.build_type", "pages.source"}, "spec:\n  pages:\n    build_type: legacy\n    source:\n      branch: main\n      path: /docs\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := selectImportFields([]byte(header+spec), tt.fields)
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(got)) != strings.TrimSpace(header+tt.want) {
				t.Errorf("got:\n%s\nwant:\n%s", got, header+tt.want)
			}
			var m manifest.Repository
			if err := goyaml.Unmarshal(got, &m); err != nil {
				t.Fatalf("invalid YAML: %v\n%s", err, got)
			}
		})
	}
}

func TestSelectImportFieldsPreservesMarshaledValues(t *testing.T) {
	description := "line one\nline two: ç\n\n"
	m := manifest.Repository{
		APIVersion: manifest.APIVersion,
		Kind:       manifest.KindRepository,
		Metadata:   manifest.RepositoryMetadata{Name: "r", Owner: "o"},
		Spec: manifest.RepositorySpec{
			Description: &description,
			Labels:      []manifest.Label{{Name: "1.10", Color: "000000"}},
			Variables:   []manifest.Variable{{Name: "A", Value: "false"}},
		},
	}
	data, err := goyaml.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := selectImportFields(data, []string{"description", "labels", "variables"})
	if err != nil {
		t.Fatal(err)
	}
	var imported manifest.Repository
	if err := goyaml.Unmarshal(got, &imported); err != nil {
		t.Fatal(err)
	}
	if imported.Spec.Description == nil || *imported.Spec.Description != description || len(imported.Spec.Labels) != 1 || imported.Spec.Labels[0].Name != "1.10" || imported.Spec.Labels[0].Color != "000000" || len(imported.Spec.Variables) != 1 || imported.Spec.Variables[0].Value != "false" {
		t.Errorf("exported values changed:\n%s\nfiltered:\n%s", data, got)
	}
}
