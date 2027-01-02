package manifest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// parseDocs parses docs, each in a file of its own, and runs the checks that
// span them, as validate and plan do.
func parseDocs(t *testing.T, opts ParseOptions, docs ...string) (*ParseResult, error) {
	t.Helper()
	dir := t.TempDir()
	all := &ParseResult{}
	for i, doc := range docs {
		path := filepath.Join(dir, string(rune('a'+i))+".yaml")
		if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := ParseAll(path, opts)
		if err != nil {
			return nil, err
		}
		all.Merge(r)
	}
	return all, all.Validate()
}

func checkErr(t *testing.T, err error, want ...string) {
	t.Helper()
	if len(want) == 0 {
		if err != nil {
			t.Errorf("unexpected error: %v", err)
		}
		return
	}
	for _, w := range want {
		if err == nil || !strings.Contains(err.Error(), w) {
			t.Errorf("err = %v, want it to contain %q", err, w)
		}
	}
}

func indent(s string, n int) string {
	pad := strings.Repeat(" ", n)
	return pad + strings.ReplaceAll(s, "\n", "\n"+pad)
}

func repoDoc(owner, name, spec string) string {
	return "apiVersion: gh-infra/v1\nkind: Repository\nmetadata:\n  owner: " + owner + "\n  name: " + name +
		"\nspec:\n" + indent(spec, 2) + "\n"
}

// setDoc is a RepositorySet of org with one entry, r. entry is the entry's
// spec; "" leaves it out.
func setDoc(defaults, entry string) string {
	doc := "apiVersion: gh-infra/v1\nkind: RepositorySet\nmetadata:\n  owner: org\ndefaults:\n  spec:\n" +
		indent(defaults, 4) + "\nrepositories:\n  - name: r\n"
	if entry != "" {
		doc += "    spec:\n" + indent(entry, 6) + "\n"
	}
	return doc
}

func label(color string) string { return "labels:\n  - name: l\n    color: " + color }

func due(on string) string { return "milestones:\n  - title: m\n    due_on: " + on }

func reviews(n string) string {
	return "branch_protection:\n  - pattern: main\n    required_reviews: " + n
}

// A value GitHub does not accept is an error wherever a spec is written, and
// one it accepts is not.
func TestSpecValues(t *testing.T) {
	long := strings.Repeat("a", 51)
	var many, twenty []string
	for i := range 21 {
		many = append(many, "t"+string(rune('a'+i)))
	}
	twenty = many[:20]
	rs := func(fields string) string { return "rulesets:\n  - name: x\n" + indent(fields, 4) }
	refs := func(ref string) string { return "conditions: {ref_name: {include: ['" + ref + "']}}" }
	list := func(topics []string) string { return "topics: [" + strings.Join(topics, ", ") + "]" }

	for _, tt := range []struct{ name, spec, want string }{
		{"color", label("d73a4a"), ""},
		{"color uppercase", label("D73A4A"), ""},
		{"color digits", label("'000000'"), ""},
		{"color with #", label("'#d73a4a'"), ""},
		{"color with two #", label("'##d73a4a'"), "color"},
		{"color name", label("red"), `.labels[0].color "red" must be 6 hexadecimal digits`},
		{"color of 3 digits", label("fff"), "color"},
		{"color of 8 digits", label("d73a4aff"), "color"},
		{"color not hex", label("d73a4g"), "color"},

		{"due_on", due("'2026-06-01'"), ""},
		{"due_on unquoted", due("2026-06-01"), ""},
		{"due_on cleared", due("''"), ""},
		{"due_on words", due("June 1st"), `.milestones[0].due_on "June 1st" must be a date as YYYY-MM-DD`},
		{"due_on timestamp", due("'2026-06-01T00:00:00Z'"), "due_on"},
		{"due_on no such day", due("'2026-02-30'"), "due_on"},
		{"due_on short", due("'2026-6-1'"), "due_on"},

		{"topics", "topics: [go, 9lives, a-b, a-]", ""},
		{"topics cleared", "topics: []", ""},
		{"topic of 50", list([]string{long[:50]}), ""},
		{"20 topics", list(twenty), ""},
		{"21 topics", list(many), ".topics has 21 topics"},
		{"topic of 51", list([]string{long}), "topics"},
		{"topic with a space", "topics: ['has space']", `.topics: "has space" must be`},
		{"topic with a comma", "topics: ['a,b']", "topics"},
		{"topic with a dot", "topics: ['a.b']", "topics"},
		{"topic starting with -", "topics: ['-x']", "topics"},
		{"topic empty", "topics: ['']", "topics"},

		{"required_reviews 0", reviews("0"), ""},
		{"required_reviews 6", reviews("6"), ""},
		{"required_reviews 7", reviews("7"), ".branch_protection[0].required_reviews must be between 0 and 6"},
		{"required_reviews -3", reviews("-3"), "required_reviews"},

		{"ruleset reviews 0", rs("rules: {pull_request: {required_approving_review_count: 0}}"), ""},
		{"ruleset reviews 10", rs("rules: {pull_request: {required_approving_review_count: 10}}"), ""},
		{"ruleset reviews 11", rs("rules: {pull_request: {required_approving_review_count: 11}}"), ".rulesets[x].rules.pull_request.required_approving_review_count must be between 0 and 10"},
		{"ruleset reviews -1", rs("rules: {pull_request: {required_approving_review_count: -1}}"), ".rules.pull_request.required_approving_review_count must be between 0 and 10"},

		{"ruleset conditions", rs(refs("refs/heads/main")), ""},
		{"ruleset conditions without ref_name", rs("conditions: {}"), ".rulesets[x].conditions has no ref_name"},
		{"ruleset conditions with an empty ref_name", rs("conditions: {ref_name: {}}"), ".conditions.ref_name.include must not be empty"},
		{"ruleset org-admin false", rs("bypass_actors: [{org-admin: false, bypass_mode: always}]"), ".bypass_actors[0].org-admin must be true"},
		{"ruleset org-admin", rs("bypass_actors: [{org-admin: true, bypass_mode: exempt}]"), ""},
		{"ruleset ref not a full one", rs(refs("main")), `.conditions.ref_name.include: "main" must start with refs/heads/ or refs/tags/`},
		{"ruleset ref excluded, not a full one", rs("conditions: {ref_name: {include: [~ALL], exclude: [main]}}"), `.conditions.ref_name.exclude: "main" must start with`},
		{"ruleset tag ref, no target", rs(refs("refs/tags/v*")), ""},
		{"branch ruleset ref not a full one", rs("target: branch\n" + refs("main")), `"main" must be a full ref; write "refs/heads/main"`},
		{"branch ruleset with a tag ref", rs("target: branch\n" + refs("refs/tags/v1")), `"refs/tags/v1" does not start with refs/heads/`},
		{"branch ruleset with all branches", rs("target: branch\n" + refs("~ALL")), ""},
		{"branch ruleset bypassed by pull request", rs("target: branch\nbypass_actors: [{role: admin, bypass_mode: pull_request}]"), ""},
		{"tag ruleset with a branch ref", rs("target: tag\n" + refs("refs/heads/main")), `"refs/heads/main" does not start with refs/tags/`},
		{"tag ruleset with a branch ref excluded", rs("target: tag\nconditions: {ref_name: {include: [~ALL], exclude: [refs/heads/main]}}"), ".conditions.ref_name.exclude"},
		{"tag ruleset with the default branch", rs("target: tag\n" + refs("~DEFAULT_BRANCH")), ""},
		{"tag ruleset with pull_request", rs("target: tag\nrules: {pull_request: {required_approving_review_count: 1}}"), ".rules.pull_request is only supported for branch rulesets"},
		{"tag ruleset with pull_request off", rs("target: tag\nrules: {pull_request: false}"), ""},
		{"tag ruleset with status checks", rs("target: tag\nrules: {required_status_checks: {contexts: [{context: ci}]}, required_signatures: true}"), ""},
		{"tag ruleset bypassed by pull request", rs("target: tag\nbypass_actors: [{role: admin, bypass_mode: pull_request}]"), ".bypass_actors[0].bypass_mode: pull_request is only supported for branch rulesets"},

		{"variable", "variables:\n  - {name: _A1, value: v}", ""},
		{"variable with GITHUB inside", "variables:\n  - {name: MY_GITHUB_X, value: v}", ""},
		{"variable GITHUB", "variables:\n  - {name: GITHUB, value: v}", ""},
		{"variable with a space", "variables:\n  - {name: bad name, value: v}", `.variables[0].name "bad name" can only have letters, digits and _`},
		{"variable with a hyphen", "variables:\n  - {name: a-b, value: v}", "variables[0].name"},
		{"variable starting with a digit", "variables:\n  - {name: 1A, value: v}", "variables[0].name"},
		{"variable GITHUB_", "variables:\n  - {name: github_x, value: v}", "cannot start with GITHUB_"},
		{"variables of one name", "variables:\n  - {name: foo, value: v}\n  - {name: FOO, value: v}", `duplicate name "FOO"`},
		{"secret", "secrets:\n  - {name: TOKEN, value: '${ENV_T}'}", ""},
		{"secret -f-", "secrets:\n  - {name: -f-, value: '${ENV_T}'}", "secrets[0].name"},
		{"secret GITHUB_", "secrets:\n  - {name: GITHUB_X, value: '${ENV_T}'}", "cannot start with GITHUB_"},
		{"secrets of one name", "secrets:\n  - {name: a, value: '${ENV_T}'}\n  - {name: A, value: '${ENV_T}'}", `duplicate name "A"`},
		{"environment variable", "environments:\n  - name: e\n    variables:\n      - {name: 1A, value: v}", ".environments[e].variables[0].name"},
		{"environment variables of one name", "environments:\n  - name: e\n    variables:\n      - {name: a, value: v}\n      - {name: A, value: v}", `duplicate name "A"`},
		{"environment secret", "environments:\n  - name: e\n    secrets:\n      - {name: a-b, value: '${ENV_T}'}", ".environments[e].secrets[0].name"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for where, doc := range map[string]string{
				"Repository": repoDoc("org", "r", tt.spec),
				"defaults":   setDoc(tt.spec, ""),
				"entry":      setDoc("description: d", tt.spec),
			} {
				t.Run(where, func(t *testing.T) {
					_, err := parseDocs(t, ParseOptions{}, doc)
					if tt.want == "" {
						checkErr(t, err)
						return
					}
					checkErr(t, err, tt.want)
				})
			}
		})
	}
}

// GitHub has no empty variable. In a set only the merged value counts: the
// defaults may leave one for every entry to fill in.
func TestSpecValues_EmptyVariable(t *testing.T) {
	empty := "variables:\n  - {name: A, value: ''}"
	filled := "variables:\n  - {name: A, value: v}"
	env := func(vars string) string { return "environments:\n  - name: e\n" + indent(vars, 4) }
	for _, tt := range []struct{ name, doc, want string }{
		{"Repository", repoDoc("org", "r", empty), "spec.variables[A].value is empty"},
		{"value left out", repoDoc("org", "r", "variables:\n  - name: A"), "spec.variables[A].value is empty"},
		{"inherited", setDoc(empty, ""), "spec.variables[A].value is empty"},
		{"entry", setDoc(filled, empty), "spec.variables[A].value is empty"},
		{"defaults filled in", setDoc(empty, filled), ""},
		{"environment", repoDoc("org", "r", env(empty)), "spec.environments[e].variables[A].value is empty"},
		{"environment filled in", setDoc(env(empty), env(filled)), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseDocs(t, ParseOptions{}, tt.doc)
			if tt.want == "" {
				checkErr(t, err)
				return
			}
			checkErr(t, err, tt.want)
		})
	}
}

// Values GitHub stores in another form are read in that form, before a set
// merges them by name.
func TestSpecValues_Normalized(t *testing.T) {
	r, err := parseDocs(t, ParseOptions{}, setDoc(`topics: [Go]
variables:
  - {name: foo, value: defaults}
  - {name: BAR, value: bar}
secrets:
  - {name: token, value: "${ENV_A}"}
environments:
  - name: e
    variables:
      - {name: region, value: defaults}`, `topics: [Go, CLI, go]
labels:
  - {name: l, color: "#D73A4a"}
variables:
  - {name: FOO, value: entry}
secrets:
  - {name: Token, value: "${ENV_B}"}
environments:
  - name: e
    variables:
      - {name: Region, value: entry}
    secrets:
      - {name: deploy, value: "${ENV_C}"}`))
	if err != nil {
		t.Fatal(err)
	}
	s := r.Repositories[0].Spec
	for _, c := range []struct {
		name      string
		got, want any
	}{
		{"topics", s.Topics, []string{"go", "cli"}},
		{"color", s.Labels[0].Color, "D73A4a"},
		{"variables", s.Variables, []Variable{{"FOO", "entry"}, {"BAR", "bar"}}},
		{"secrets", s.Secrets, []Secret{{"TOKEN", "${ENV_B}"}}},
		{"environment variables", s.Environments[0].Variables, []Variable{{"REGION", "entry"}}},
		{"environment secrets", s.Environments[0].Secrets, []Secret{{"DEPLOY", "${ENV_C}"}}},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}

// creation only means something while pull requests are enabled, so an entry
// that disables them does not inherit it.
func TestMergePullRequests(t *testing.T) {
	features := func(v string) string { return "features:\n  pull_requests: " + v }
	for _, tt := range []struct {
		defaults, entry string
		enabled         bool
		creation        string
	}{
		{"{creation: collaborators_only}", "false", false, ""},
		{"{creation: collaborators_only}", "true", true, "collaborators_only"},
		{"{creation: collaborators_only}", "{creation: all}", true, "all"},
		{"false", "{creation: collaborators_only}", true, "collaborators_only"},
	} {
		t.Run(tt.defaults+" "+tt.entry, func(t *testing.T) {
			r, err := parseDocs(t, ParseOptions{}, setDoc(features(tt.defaults), features(tt.entry)))
			if err != nil {
				t.Fatal(err)
			}
			pr := r.Repositories[0].Spec.Features.PullRequests
			creation := ""
			if pr.Creation != nil {
				creation = *pr.Creation
			}
			if *pr.Enabled != tt.enabled || creation != tt.creation {
				t.Errorf("enabled %v, creation %q; want %v, %q", *pr.Enabled, creation, tt.enabled, tt.creation)
			}
		})
	}
}

func TestParseResultValidate_RepositoryDeclaredTwice(t *testing.T) {
	set := func(names ...string) string {
		return "apiVersion: gh-infra/v1\nkind: RepositorySet\nmetadata:\n  owner: org\nrepositories:\n  - name: " +
			strings.Join(names, "\n  - name: ") + "\n"
	}
	desc := "description: d"
	for _, tt := range []struct {
		name string
		docs []string
		want []string
	}{
		{"two files", []string{repoDoc("org", "r", desc), repoDoc("org", "r", desc)},
			[]string{"repository org/r is declared twice", "a.yaml, document 1)", "b.yaml, document 1)"}},
		{"two documents of a file", []string{repoDoc("org", "r", desc) + "---\n" + repoDoc("org", "r", desc)},
			[]string{"a.yaml, document 1)", "a.yaml, document 2)"}},
		{"names in another case", []string{repoDoc("org", "r", desc), repoDoc("Org", "R", desc)},
			[]string{"org/r (", "Org/R (", "declared twice"}},
		{"a set's entry", []string{repoDoc("org", "r", desc), set("x", "R")},
			[]string{"a.yaml, document 1)", "b.yaml, document 1, repositories[1])"}},
		{"two entries of a set", []string{set("r", "x", "r")},
			[]string{"a.yaml, document 1, repositories[0])", "a.yaml, document 1, repositories[2])"}},
		{"different repositories", []string{repoDoc("org", "r", desc), repoDoc("other", "r", desc), set("x", "y")}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseDocs(t, ParseOptions{}, tt.docs...)
			checkErr(t, err, tt.want...)
		})
	}
}

func TestFileSetValidate_RepositoryListedTwice(t *testing.T) {
	_, err := parseDocs(t, fileOpts(), fileSetDoc("", []string{"demo", "Demo"}))
	checkErr(t, err, `"demo" and "Demo" are the same repository on GitHub`)
	_, err = parseDocs(t, fileOpts(), fileSetDoc("", []string{"demo", "demo2"}))
	checkErr(t, err)
}

func TestFilePaths(t *testing.T) {
	for _, tt := range []struct{ path, want string }{
		{"a.txt", ""},
		{".github/workflows/ci.yml", ""},
		{".gitignore", ""},
		{"a..b/.hidden/...", ""},
		{"with space/日本.md", ""},
		{"<% .Repo.Name %>/../x", ""}, // checked once rendered
		{"/abs.txt", `path "/abs.txt" must not start with "/"; write "abs.txt"`},
		{"dir/", `path "dir/" must not end with "/"; write "dir"`},
		{"dir//x.txt", `path "dir//x.txt" must not have an empty component; write "dir/x.txt"`},
		{"./a.txt", `path "./a.txt" must not have a "." component; write "a.txt"`},
		{"../up.txt", `path "../up.txt" must not have a ".." component`},
		{"a/../b.txt", `must not have a ".." component; write "b.txt"`},
		{".git/config", `path ".git/config" must not have a ".git" component`},
		{"sub/.git", `".git" component`},
	} {
		t.Run(tt.path, func(t *testing.T) {
			fileSet := strings.Replace(fileSetDoc("", []string{"r"}), "path: a.txt", "path: '"+tt.path+"'", 1)
			file := strings.Replace(fileDoc("r"), "path: a.txt", "path: '"+tt.path+"'", 1)
			moved := strings.Replace(fileDoc("r"), "path: a.txt", "path: new.txt\n      moved_from: '"+tt.path+"'", 1)
			for kind, doc := range map[string]string{"FileSet": fileSet, "File": file, "moved_from": moved} {
				_, err := parseDocs(t, fileOpts(), doc)
				if tt.want == "" {
					checkErr(t, err)
					continue
				}
				want := tt.want
				if kind == "moved_from" {
					want = strings.Replace(want, "path ", "moved_from ", 1)
				}
				checkErr(t, err, want)
			}
		})
	}
}

// The path of a directory source is where its files go, and is cleaned when
// they are expanded, so it may be written in ways a file's path may not.
func TestFilePaths_DirectorySources(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"src/a.txt", "one.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("a"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	remote := errors.New("fetched")
	skip := NewSourceResolver(func(context.Context, ...string) ([]byte, error) { return nil, remote })
	skip.skipRemote = true
	for _, tt := range []struct {
		path, source string
		resolver     *SourceResolver
		want         string
	}{
		{".", "./src/", nil, ""},
		{"./dir", "./src/", nil, ""},
		{"dir/", "./src", nil, ""},
		{"..", "./src/", nil, `".." component`},
		{"dir/", "./one.txt", nil, `must not end with "/"`},
		{"dir/", "github://o/r/dir/", skip, ""},
		{"dir/", "github://o/r/dir/@v1", skip, ""},
		{"./a.txt", "github://o/r/a.txt@v1", skip, `"." component`},
	} {
		t.Run(tt.path+" "+tt.source, func(t *testing.T) {
			resolver := tt.resolver
			if resolver == nil {
				resolver = NewSourceResolver(nil)
			}
			path := filepath.Join(dir, "fs.yaml")
			doc := strings.Replace(fileSetDoc("", []string{"r"}), "path: a.txt\n      content: a", "path: '"+tt.path+"'\n      source: "+tt.source, 1)
			if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := ParseAll(path, ParseOptions{Resolver: resolver})
			if tt.want == "" {
				checkErr(t, err)
				return
			}
			checkErr(t, err, tt.want)
		})
	}
}
