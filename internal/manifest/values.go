package manifest

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Rules GitHub has for single values of a manifest, and the form it stores
// some of them in.

const (
	topicsMax          = 20
	requiredReviewsMax = 6  // of branch protection
	rulesetReviewsMax  = 10 // of the pull_request rule of a ruleset
)

// ErrNoMergeMethod is a repository left without a merge method, which GitHub
// refuses (no_merge_method).
var ErrNoMergeMethod = errors.New("merge_strategy: allow_merge_commit, allow_squash_merge and allow_rebase_merge cannot all be false (GitHub requires at least one)")

func isFalse(b *bool) bool { return b != nil && !*b }

var (
	labelColor = regexp.MustCompile(`^[0-9A-Fa-f]{6}$`)
	topicName  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,49}$`)
	actionName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// normalizeValues rewrites the values GitHub accepts but stores in another
// form into that form, so that plan compares and shows what GitHub has. It
// runs as a spec is read, before a set merges specs by name. A value that is
// not valid is left as written for the error to quote.
func (s *RepositorySpec) normalizeValues() {
	for i, l := range s.Labels {
		if c := strings.TrimPrefix(l.Color, "#"); labelColor.MatchString(c) {
			s.Labels[i].Color = c
		}
	}
	var topics []string
	for _, t := range s.Topics {
		if lower := strings.ToLower(t); topicName.MatchString(lower) {
			t = lower
		}
		if !slices.Contains(topics, t) {
			topics = append(topics, t)
		}
	}
	if len(topics) > 0 { // keep [] apart from a list left out
		s.Topics = topics
	}
	normalizeNames(s.Secrets, s.Variables)
	for _, e := range s.Environments {
		normalizeNames(e.Secrets, e.Variables)
	}
}

// normalizeNames writes names in uppercase, as GitHub stores them.
func normalizeNames(secrets []Secret, variables []Variable) {
	upper := func(name string) string {
		if checkActionName(name) != nil {
			return name
		}
		return strings.ToUpper(name)
	}
	for i := range secrets {
		secrets[i].Name = upper(secrets[i].Name)
	}
	for i := range variables {
		variables[i].Name = upper(variables[i].Name)
	}
}

// checkActionName checks the name of a secret or variable, of a repository or
// an environment.
func checkActionName(name string) error {
	if !actionName.MatchString(name) {
		return fmt.Errorf("%q can only have letters, digits and _, and cannot start with a digit", name)
	}
	if strings.HasPrefix(strings.ToUpper(name), "GITHUB_") {
		return fmt.Errorf("%q cannot start with GITHUB_", name)
	}
	return nil
}

// checkSecretsAndVariables checks the elements of the secrets and variables
// at path, except for empty values of variables (checkVariableValues).
func checkSecretsAndVariables(path string, secrets []Secret, variables []Variable) error {
	for i, sec := range secrets {
		at := fmt.Sprintf("%s.secrets[%d]", path, i)
		if err := ValidateStruct(at, &sec); err != nil {
			return err
		}
		if err := checkActionName(sec.Name); err != nil {
			return fmt.Errorf("%s.name %w", at, err)
		}
	}
	for i, v := range variables {
		at := fmt.Sprintf("%s.variables[%d]", path, i)
		if err := ValidateStruct(at, &v); err != nil {
			return err
		}
		if err := checkActionName(v.Name); err != nil {
			return fmt.Errorf("%s.name %w", at, err)
		}
	}
	return nil
}

// checkVariableValues rejects empty variables, which GitHub does not have. It
// runs on the merged repository only: the defaults of a set may leave a value
// for every entry to fill in.
func checkVariableValues(spec string, s *RepositorySpec) error {
	check := func(path string, variables []Variable) error {
		for _, v := range variables {
			if v.Value == "" {
				return fmt.Errorf("%s.variables[%s].value is empty; GitHub does not accept an empty variable", path, v.Name)
			}
		}
		return nil
	}
	if err := check(spec, s.Variables); err != nil {
		return err
	}
	for _, e := range s.Environments {
		if err := check(fmt.Sprintf("%s.environments[%s]", spec, e.Name), e.Variables); err != nil {
			return err
		}
	}
	return nil
}

func checkTopics(path string, topics []string) error {
	for _, t := range topics {
		if !topicName.MatchString(t) {
			return fmt.Errorf("%s: %q must be 1 to 50 letters, digits or hyphens, starting with a letter or digit", path, t)
		}
	}
	if len(topics) > topicsMax {
		return fmt.Errorf("%s has %d topics; GitHub accepts at most %d", path, len(topics), topicsMax)
	}
	return nil
}

// checkDueOn checks a milestone's due date. "" clears it.
func checkDueOn(path string, due *string) error {
	if due == nil || *due == "" {
		return nil
	}
	if _, err := time.Parse(time.DateOnly, *due); err != nil {
		return fmt.Errorf(`%s %q must be a date as YYYY-MM-DD, or "" to clear it`, path, *due)
	}
	return nil
}

// CheckFilePath checks the path of a file in a repository, with its template
// rendered. GitHub refuses a tree with such a path.
func CheckFilePath(p string) error {
	problem := filePathProblem(p)
	if problem == "" {
		return nil
	}
	msg := fmt.Sprintf("%q must not %s", p, problem)
	if fixed := strings.Trim(path.Clean(p), "/"); filePathProblem(fixed) == "" {
		msg += fmt.Sprintf("; write %q", fixed)
	}
	return errors.New(msg)
}

func filePathProblem(p string) string {
	switch {
	case p == "":
		return "be empty"
	case strings.HasPrefix(p, "/"):
		return `start with "/"`
	case strings.HasSuffix(p, "/"):
		return `end with "/"`
	}
	for part := range strings.SplitSeq(p, "/") {
		switch part {
		case "":
			return "have an empty component"
		case ".", "..", ".git":
			return fmt.Sprintf("have a %q component", part)
		}
	}
	return ""
}

// checkFilePaths checks the paths of files whose sources are expanded. A path
// with a template is checked for each repository once it is rendered
// (fileset.CheckFiles). The path of a directory source is cleaned as its
// files are expanded, so one left unresolved (SkipRemoteSources) is skipped.
func checkFilePaths(files []FileEntry) error {
	for _, f := range files {
		if strings.HasPrefix(f.Source, githubScheme) && !f.Origin.Dir {
			// The path is what tells, not the source: it may end in @ref.
			if _, _, src, _, err := parseGitHubSource(f.Source); err == nil && strings.HasSuffix(src, "/") {
				continue
			}
		}
		if !strings.Contains(f.Path, "<%") {
			if err := CheckFilePath(f.Path); err != nil {
				return fmt.Errorf("spec.files: path %w", err)
			}
		}
		if f.MovedFrom != "" && !strings.Contains(f.MovedFrom, "<%") {
			if err := CheckFilePath(f.MovedFrom); err != nil {
				return fmt.Errorf("spec.files: moved_from %w", err)
			}
		}
	}
	return nil
}
