package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joho/godotenv"

	"github.com/babarot/gh-infra/internal/gh"
)

// fakeGitHub is a gh.Runner that answers the gh commands gh-infra uses for
// one repository and applies writes to its state, so a test can apply and
// then fetch again.
//
// The state is kept in the shapes of the GitHub API, not of CurrentState:
// copying fetch's reading would let fetch and apply agree on the same
// mistake. A command it does not know fails, so a wrong command fails the
// test instead of succeeding with no output.
//
// Behaviors of GitHub that gh-infra works around are reproduced here, each
// with the reason. What it cannot catch is a wrong assumption about GitHub
// shared by gh-infra and this fake.
type fakeGitHub struct {
	mu    sync.Mutex
	owner string
	name  string
	s     fakeState
	// writes records each command that changed the state, for failure output.
	writes []string
	// missing: the repository does not exist until gh repo create.
	missing bool
	// defaultLabels are the labels GitHub creates in a new repository; an
	// organization can change them.
	defaultLabels []fakeLabel
	// unknownWrites is how many writes after gh repo create are answered
	// with 404 and not made: GitHub does not know a new repository on every
	// endpoint for a few seconds (seen 2026-12, on Actions permissions).
	unknownWrites int
	created       bool
	// defaultLabelsAfter is how many label commands after gh repo create
	// come before GitHub makes the default labels (seen 2026-12: none right
	// after the create, all of them two to four seconds later). The fake makes
	// none if the repository has a label by then: GitHub made none after a
	// label with a default's name was created first (seen once, 2026-12; a
	// label with another name was not tried).
	defaultLabelsAfter int
	pendingLabels      []fakeLabel
	// unknownLabelReads is how many reads of the labels after gh repo create
	// are answered with 404.
	unknownLabelReads int
	// loseAnswers: a RunOnce write is made, but its answer does not come back.
	loseAnswers bool
	// loseResent does the same for the writes that are sent again, whose last
	// answer does not come back either.
	loseResent bool
	// lost records the writes whose answer was lost.
	lost []string
	// refuse, when set, is asked for each write: GitHub answers the ones it
	// returns true for with 403 and changes nothing. onRefuse is called then.
	refuse   func(cmd string) bool
	onRefuse func()
}

// labelTick counts a label command toward defaultLabelsAfter, and makes the
// default labels when it is reached.
func (f *fakeGitHub) labelTick() {
	if f.pendingLabels == nil {
		return
	}
	f.defaultLabelsAfter--
	if f.defaultLabelsAfter > 0 {
		return
	}
	if len(f.s.Labels) == 0 {
		f.s.Labels = f.pendingLabels
	}
	f.pendingLabels = nil
}

type fakeState struct {
	Repo fakeRepo
	// Single-value endpoints.
	ImmutableReleases             bool
	VulnerabilityAlerts           bool
	AutomatedSecurityFixes        bool
	PrivateVulnerabilityReporting bool
	// Secret scanning and its push protection are in the repository's
	// security_and_analysis, which GitHub returns only to admins (NotAdmin
	// is a token that is not an admin's), and leaves out where it does not
	// offer secret scanning: NoSecretScanning is an owner without GitHub
	// Secret Protection, which matters for a repository that is not public.
	SecretScanning               bool
	SecretScanningPushProtection bool
	NoSecretScanning             bool
	// CodeScanningDefaultSetup is CodeQL default setup as it is set, which
	// GitHub reports as not configured while Actions is disabled.
	// NoCodeScanning is an owner without GitHub Code Security, which matters
	// for a repository that is not public.
	CodeScanningDefaultSetup bool
	NoCodeScanning           bool
	// NoAutoMerge: GitHub answers 200 to allow_auto_merge and leaves it off,
	// as it does on some private repositories (#154).
	NoAutoMerge bool
	NotAdmin    bool
	// AppToken is a token with the Administration permission whose
	// permissions.admin GitHub reports as false: a GitHub App installation
	// token.
	AppToken bool

	Actions         fakeActions
	Workflow        fakeWorkflow
	SelectedActions fakeSelectedActions
	// ForkPRApproval is stored even for a private repository; GitHub does
	// not report it there.
	ForkPRApproval string
	// ForkPRWorkflows are the fork PR workflow settings, which GitHub has for
	// a repository that is not public only.
	ForkPRWorkflows fakeForkPRWorkflows

	// ActionsPolicies are the policies the list returns: the repository's
	// own, and the ones that apply from its organization.
	ActionsPolicies []*fakeActionsPolicy
	NextPolicyID    int

	Labels     []fakeLabel
	Secrets    map[string]string // name -> value; GitHub returns names only
	Variables  map[string]string
	Milestones []fakeMilestone

	Branches    []string
	Protections map[string]*fakeProtection
	// RulesetProtected are branches a ruleset protects. GitHub lists them
	// as protected too, though they may have no rule (observed).
	RulesetProtected []string
	Rulesets         []*fakeRuleset
	NextRulesetID    int
	Org              fakeOrg

	Environments     []*fakeEnvironment
	NextBranchRuleID int
	// Collaborators and TeamRepos are the users and teams who can read the
	// repository, besides its owner.
	Collaborators []string
	TeamRepos     []string

	// Pages is the GitHub Pages site, nil when there is none.
	Pages *fakePages

	Autolinks      []fakeAutolink
	NextAutolinkID int
	// NextMilestoneNumber is the last number given: GitHub does not give the
	// number of a deleted milestone again.
	NextMilestoneNumber int
}

// fakeRepo holds the repository fields under their REST names.
type fakeRepo struct {
	Description               string   `json:"description"`
	Homepage                  string   `json:"homepage"`
	Visibility                string   `json:"visibility"`
	Archived                  bool     `json:"archived"`
	Topics                    []string `json:"topics"`
	HasIssues                 bool     `json:"has_issues"`
	HasProjects               bool     `json:"has_projects"`
	HasWiki                   bool     `json:"has_wiki"`
	HasDiscussions            bool     `json:"has_discussions"`
	HasPullRequests           bool     `json:"has_pull_requests"`
	PullRequestCreationPolicy string   `json:"pull_request_creation_policy"`
	AllowMergeCommit          bool     `json:"allow_merge_commit"`
	AllowSquashMerge          bool     `json:"allow_squash_merge"`
	AllowRebaseMerge          bool     `json:"allow_rebase_merge"`
	AllowAutoMerge            bool     `json:"allow_auto_merge"`
	AllowUpdateBranch         bool     `json:"allow_update_branch"`
	DeleteBranchOnMerge       bool     `json:"delete_branch_on_merge"`
	MergeCommitTitle          string   `json:"merge_commit_title"`
	MergeCommitMessage        string   `json:"merge_commit_message"`
	SquashMergeCommitTitle    string   `json:"squash_merge_commit_title"`
	SquashMergeCommitMessage  string   `json:"squash_merge_commit_message"`
	DefaultBranch             string   `json:"default_branch"`
}

type fakeActions struct {
	Enabled            bool   `json:"enabled"`
	AllowedActions     string `json:"allowed_actions"`
	SHAPinningRequired bool   `json:"sha_pinning_required"`
}

type fakeWorkflow struct {
	DefaultWorkflowPermissions   string `json:"default_workflow_permissions"`
	CanApprovePullRequestReviews bool   `json:"can_approve_pull_request_reviews"`
}

type fakeForkPRWorkflows struct {
	Run             bool `json:"run_workflows_from_fork_pull_requests"`
	SendWriteTokens bool `json:"send_write_tokens_to_workflows"`
	SendSecrets     bool `json:"send_secrets_and_variables"`
	RequireApproval bool `json:"require_approval_for_fork_pr_workflows"`
}

type fakeSelectedActions struct {
	GithubOwnedAllowed bool     `json:"github_owned_allowed"`
	VerifiedAllowed    bool     `json:"verified_allowed"`
	PatternsAllowed    []string `json:"patterns_allowed"`
}

type fakeLabel struct {
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
}

type fakeMilestone struct {
	Number      int     `json:"number"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	State       string  `json:"state"`
	DueOn       *string `json:"due_on"`
}

func newFakeGitHub(owner, name string, s fakeState) *fakeGitHub {
	if s.Secrets == nil {
		s.Secrets = map[string]string{}
	}
	if s.Variables == nil {
		s.Variables = map[string]string{}
	}
	if s.Repo.DefaultBranch == "" {
		s.Repo.DefaultBranch = "main"
	}
	if s.Protections == nil {
		s.Protections = map[string]*fakeProtection{}
	}
	for _, rs := range s.Rulesets {
		s.NextRulesetID = max(s.NextRulesetID, rs.ID)
	}
	for _, a := range s.Autolinks {
		s.NextAutolinkID = max(s.NextAutolinkID, a.ID)
	}
	for _, m := range s.Milestones {
		s.NextMilestoneNumber = max(s.NextMilestoneNumber, m.Number)
	}
	return &fakeGitHub{owner: owner, name: name, s: s}
}

// githubDefaultLabels are the labels GitHub creates in a new repository of a
// user (seen on a new repository, 2026-10).
var githubDefaultLabels = []fakeLabel{
	{Name: "bug", Color: "d73a4a", Description: "Something isn't working"},
	{Name: "accessibility", Color: "c5def5", Description: "Accessibility related issues"},
	{Name: "documentation", Color: "0075ca", Description: "Improvements or additions to documentation"},
	{Name: "duplicate", Color: "cfd3d7", Description: "This issue or pull request already exists"},
	{Name: "enhancement", Color: "a2eeef", Description: "New feature or request"},
	{Name: "good first issue", Color: "7057ff", Description: "Good for newcomers"},
	{Name: "help wanted", Color: "008672", Description: "Extra attention is needed"},
	{Name: "invalid", Color: "e4e669", Description: "This doesn't seem right"},
	{Name: "question", Color: "d876e3", Description: "Further information is requested"},
	{Name: "wontfix", Color: "ffffff", Description: "This will not be worked on"},
}

// newMissingFakeGitHub is a fake for a repository that does not exist yet.
// gh repo create makes it as GitHub does: empty, with no branch, the
// features and merge methods on, Actions allowed, and defaultLabels.
func newMissingFakeGitHub(owner, name string, defaultLabels []fakeLabel) *fakeGitHub {
	f := newFakeGitHub(owner, name, fakeState{})
	f.missing = true
	f.defaultLabels = defaultLabels
	return f
}

func (f *fakeGitHub) Run(_ context.Context, args ...string) ([]byte, error) {
	return f.handleResent(nil, args)
}

func (f *fakeGitHub) RunWithStdin(_ context.Context, body []byte, args ...string) ([]byte, error) {
	return f.handleResent(body, args)
}

func (f *fakeGitHub) RunOnce(_ context.Context, body []byte, args ...string) ([]byte, error) {
	writes := len(f.writes)
	out, err := f.handle(body, args)
	if f.loseAnswers && len(f.writes) > writes {
		f.lost = append(f.lost, f.writes[writes])
		return nil, &gh.OutcomeUnknownError{Err: errors.New("EOF")}
	}
	return out, err
}

// handleResent handles a command given to Run or RunWithStdin. GHRunner sends
// such a command again when GitHub's answer is lost, so every write is made
// twice here and answered with the second answer: a write that must go through
// RunOnce fails the test, by its second answer or by what it changed.
func (f *fakeGitHub) handleResent(body []byte, args []string) ([]byte, error) {
	writes := len(f.writes)
	out, err := f.handle(body, args)
	if err != nil || len(f.writes) == writes {
		return out, err
	}
	cmd := gh.CommandString(args)
	if secondAnswerNotKnown(body, args) {
		return nil, fmt.Errorf("fake GitHub: %s: how GitHub answers this a second time is not known: use RunOnce", cmd)
	}
	once := f.comparable()
	out, err = f.handle(body, args)
	f.writes = f.writes[:writes+1]
	if err != nil {
		return nil, fmt.Errorf("sent again after a lost answer: %w", err)
	}
	if f.loseResent {
		f.lost = append(f.lost, f.writes[writes])
		return nil, &gh.OutcomeUnknownError{Err: errors.New("EOF")} // as gh.WriteWatch returns it
	}
	if twice := f.comparable(); twice != once {
		return nil, fmt.Errorf("fake GitHub: %s: sent again, it changed the state again: use RunOnce\nonce:  %s\ntwice: %s", cmd, once, twice)
	}
	return out, nil
}

// secondAnswerNotKnown names the writes whose second answer was neither seen
// nor found in gh's source or GitHub's documentation: disabling a security
// setting or immutable releases, adding a deployment branch rule, and
// renaming a label by its old name.
func secondAnswerNotKnown(body []byte, args []string) bool {
	if len(args) < 2 || args[0] != "api" {
		return false
	}
	switch method, _ := fakeFlag(args, "--method"); method {
	case "DELETE":
		return slices.ContainsFunc([]string{"/immutable-releases", "/vulnerability-alerts", "/automated-security-fixes", "/private-vulnerability-reporting"},
			func(s string) bool { return strings.HasSuffix(args[1], s) })
	case "POST":
		return strings.HasSuffix(args[1], "/deployment-branch-policies")
	case "PATCH":
		return strings.Contains(args[1], "/labels/") && strings.Contains(string(body), `"new_name"`)
	}
	return false
}

// comparable returns the state without the times of the last update.
func (f *fakeGitHub) comparable() string {
	s := f.state()
	for _, rs := range s.Rulesets {
		rs.UpdatedAt = 0
	}
	for _, p := range s.ActionsPolicies {
		p.UpdatedAt = 0
	}
	return string(mustJSON(s))
}

// state returns a copy of the current state.
func (f *fakeGitHub) state() fakeState {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, _ := json.Marshal(f.s)
	var c fakeState
	_ = json.Unmarshal(data, &c)
	return c
}

func (f *fakeGitHub) handle(body []byte, args []string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cmd := strings.Join(args, " ")
	// GitHub makes an archived repository read-only, except unarchiving it.
	// Some of its APIs still accept writes (secrets, variables, topics,
	// Actions permissions), but gh-infra does not change an archived
	// repository, so the fake refuses every write: it holds gh-infra's rule,
	// not every detail of GitHub's. Writes change the state through pointers
	// too, so restore a deep copy.
	var before []byte
	readOnly := f.s.Repo.Archived && !strings.HasPrefix(cmd, "repo unarchive ")
	unknown := f.created && f.unknownWrites > 0 && f.aboutRepository(args)
	if readOnly || unknown || f.refuse != nil {
		before, _ = json.Marshal(f.s)
	}
	if f.missing && f.aboutRepository(args) && !strings.HasPrefix(cmd, "repo create ") {
		// gh repo view reports a missing repository through GraphQL, the
		// REST endpoints with 404.
		if strings.HasPrefix(cmd, "repo view ") {
			return nil, fmt.Errorf("GraphQL: Could not resolve to a Repository with the name '%s'. (repository)", f.fullName())
		}
		return nil, fakeStatus(gh.ErrNotFound, "Not Found")
	}
	out, wrote, err := f.dispatch(body, args)
	if unknown && wrote {
		f.unknownWrites--
		f.s = fakeState{}
		_ = json.Unmarshal(before, &f.s)
		return nil, fakeStatus(gh.ErrNotFound, "Not Found")
	}
	if readOnly && wrote {
		f.s = fakeState{}
		_ = json.Unmarshal(before, &f.s)
		return nil, fakeStatus(gh.ErrForbidden, "Repository was archived so is read-only")
	}
	if err == nil && wrote && f.refuse != nil && f.refuse(cmd) {
		wasMissing := strings.HasPrefix(cmd, "repo create ")
		f.s = fakeState{}
		_ = json.Unmarshal(before, &f.s)
		if wasMissing {
			f.missing, f.created = true, false
		}
		f.onRefuse()
		return nil, fakeStatus(gh.ErrForbidden, "Resource not accessible")
	}
	if err == nil && wrote {
		f.writes = append(f.writes, cmd)
	}
	if err != nil && !isStatusError(err) {
		return nil, fmt.Errorf("fake GitHub: %s: %w", cmd, err)
	}
	return out, err
}

// errUnknown marks a command the fake does not know; the test fails on it.
var errUnknown = fmt.Errorf("unknown command")

func isStatusError(err error) bool {
	for _, e := range []error{gh.ErrNotFound, gh.ErrValidation, gh.ErrConflict, gh.ErrForbidden} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

func fakeStatus(e error, msg string) error { return fmt.Errorf("%s: %w", msg, e) }

func (f *fakeGitHub) fullName() string { return f.owner + "/" + f.name }

// aboutRepository reports whether a command reads or writes the repository,
// as opposed to its owner (teams, apps, roles).
func (f *fakeGitHub) aboutRepository(args []string) bool {
	if len(args) > 1 && args[0] == "api" {
		return strings.HasPrefix(strings.TrimPrefix(args[1], "/"), "repos/")
	}
	return true
}

func (f *fakeGitHub) dispatch(body []byte, args []string) ([]byte, bool, error) {
	if len(args) == 1 && args[0] == "version" {
		return []byte("gh version 2.103.3 (2026-10-26)\nhttps://github.com/cli/cli/releases/tag/v2.103.3\n"), false, nil
	}
	if len(args) < 2 {
		return nil, false, errUnknown
	}
	switch args[0] {
	case "api":
		return f.api(body, args[1:])
	case "repo":
		return f.repoCmd(args[1:])
	case "label":
		return f.labelCmd(args[1:])
	case "secret":
		return f.secretCmd(body, args[1:])
	case "variable":
		return f.variableCmd(args[1:])
	}
	return nil, false, errUnknown
}

// fakeFlag returns the value after name, if present.
func fakeFlag(args []string, name string) (string, bool) {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

func (f *fakeGitHub) repoCmd(args []string) ([]byte, bool, error) {
	if len(args) < 2 || args[1] != f.fullName() {
		return nil, false, errUnknown
	}
	r := &f.s.Repo
	switch args[0] {
	case "view":
		fields, _ := fakeFlag(args, "--json")
		if slices.Contains(args, "--jq") {
			return nil, false, errUnknown
		}
		if fields != "description,homepageUrl,visibility,isArchived,repositoryTopics,hasIssuesEnabled,hasProjectsEnabled,hasWikiEnabled,hasDiscussionsEnabled,mergeCommitAllowed,squashMergeAllowed,rebaseMergeAllowed,deleteBranchOnMerge,defaultBranchRef" {
			return nil, false, errUnknown
		}
		topics := make([]map[string]string, 0, len(r.Topics))
		for _, t := range r.Topics {
			topics = append(topics, map[string]string{"name": t})
		}
		return mustJSON(map[string]any{
			"description":           r.Description,
			"homepageUrl":           r.Homepage,
			"visibility":            strings.ToUpper(r.Visibility),
			"isArchived":            r.Archived,
			"repositoryTopics":      topics,
			"hasIssuesEnabled":      r.HasIssues,
			"hasProjectsEnabled":    r.HasProjects,
			"hasWikiEnabled":        r.HasWiki,
			"hasDiscussionsEnabled": r.HasDiscussions,
			"mergeCommitAllowed":    r.AllowMergeCommit,
			"squashMergeAllowed":    r.AllowSquashMerge,
			"rebaseMergeAllowed":    r.AllowRebaseMerge,
			"deleteBranchOnMerge":   r.DeleteBranchOnMerge,
			"defaultBranchRef":      map[string]string{"name": r.DefaultBranch},
		}), false, nil
	case "create":
		if !f.missing {
			return nil, false, fakeStatus(gh.ErrValidation, "name already exists on this account")
		}
		visibility := ""
		for _, v := range []string{"private", "public", "internal"} {
			if slices.Contains(args, "--"+v) {
				visibility = v
			}
		}
		if visibility == "" {
			return nil, false, errUnknown
		}
		desc, _ := fakeFlag(args, "--description")
		f.s = fakeState{
			Repo: fakeRepo{
				Description: desc, Visibility: visibility,
				HasIssues: !slices.Contains(args, "--disable-issues"), HasProjects: true,
				HasWiki: !slices.Contains(args, "--disable-wiki"), HasPullRequests: true,
				AllowMergeCommit: true, AllowSquashMerge: true, AllowRebaseMerge: true,
				MergeCommitTitle: "MERGE_MESSAGE", MergeCommitMessage: "PR_TITLE",
				SquashMergeCommitTitle: "COMMIT_OR_PR_TITLE", SquashMergeCommitMessage: "COMMIT_MESSAGES",
				PullRequestCreationPolicy: "all",
			},
			VulnerabilityAlerts: false,
			// Seen on GitHub (2026-11, a public repository of a user): a new
			// public repository has secret scanning and push protection on.
			SecretScanning:               visibility == "public",
			SecretScanningPushProtection: visibility == "public",
			Actions:                      fakeActions{Enabled: true, AllowedActions: "all"},
			Workflow:                     fakeWorkflow{DefaultWorkflowPermissions: "read"},
			Labels:                       slices.Clone(f.defaultLabels),
			Org:                          f.s.Org, // the owner's, not the repository's
			NoSecretScanning:             f.s.NoSecretScanning,
			NoCodeScanning:               f.s.NoCodeScanning,
			NoAutoMerge:                  f.s.NoAutoMerge,
		}
		f.s = newFakeGitHub(f.owner, f.name, f.s).s
		if f.defaultLabelsAfter > 0 && len(f.s.Labels) > 0 {
			f.pendingLabels, f.s.Labels = f.s.Labels, nil
		}
		// A new repository has no commit, so no branch yet.
		f.s.Repo.DefaultBranch = ""
		f.missing = false
		f.created = true
		return nil, true, nil
	case "archive", "unarchive":
		if !slices.Contains(args, "--yes") {
			return nil, false, errUnknown
		}
		// gh reads the repository first: with nothing to do, it prints a
		// warning and exits with 0.
		if r.Archived == (args[0] == "archive") {
			return nil, false, nil
		}
		r.Archived = !r.Archived
		return nil, true, nil
	case "edit":
		return f.repoEdit(args[2:])
	}
	return nil, false, errUnknown
}

func (f *fakeGitHub) repoEdit(args []string) ([]byte, bool, error) {
	r := &f.s.Repo
	if len(args) == 0 {
		return nil, false, errUnknown
	}
	switch args[0] {
	case "--description":
		r.Description = args[1]
		return nil, true, nil
	case "--homepage":
		r.Homepage = args[1]
		return nil, true, nil
	case "--visibility":
		// gh refuses a visibility change without this flag.
		if !slices.Contains(args, "--accept-visibility-change-consequences") {
			return nil, false, errUnknown
		}
		// Reported, not seen (the Terraform provider handles this answer).
		if r.Visibility == args[1] {
			return nil, false, fakeStatus(gh.ErrValidation, "Visibility is already "+args[1]+".")
		}
		r.Visibility = args[1]
		return nil, true, nil
	}
	key, val, ok := strings.Cut(args[0], "=")
	if !ok {
		return nil, false, errUnknown
	}
	v, err := strconv.ParseBool(val)
	if err != nil {
		return nil, false, errUnknown
	}
	target := map[string]*bool{
		"--enable-issues":          &r.HasIssues,
		"--enable-projects":        &r.HasProjects,
		"--enable-wiki":            &r.HasWiki,
		"--enable-discussions":     &r.HasDiscussions,
		"--enable-merge-commit":    &r.AllowMergeCommit,
		"--enable-squash-merge":    &r.AllowSquashMerge,
		"--enable-rebase-merge":    &r.AllowRebaseMerge,
		"--delete-branch-on-merge": &r.DeleteBranchOnMerge,
	}[key]
	if target == nil {
		return nil, false, errUnknown
	}
	*target = v
	return nil, true, nil
}

func (f *fakeGitHub) api(body []byte, args []string) ([]byte, bool, error) {
	path, err := gh.MockAPIPath(strings.TrimPrefix(args[0], "/"))
	if err != nil {
		return nil, false, err
	}
	rest := args[1:]
	method, ok := fakeFlag(rest, "--method")
	if !ok {
		method, ok = fakeFlag(rest, "-X")
	}
	if !ok {
		method = "GET"
	}
	if slices.Contains(rest, "--input") {
		if v, _ := fakeFlag(rest, "--input"); v != "-" || body == nil {
			return nil, false, errUnknown
		}
	}

	if path == "graphql" {
		return f.apiGraphQL(rest)
	}

	if path == "search/issues" {
		if jq, _ := fakeFlag(rest, "--jq"); jq != `"\(.total_count) \(.items[0].updated_at // "")"` {
			return nil, false, errUnknown
		}
		return []byte("0 \n"), false, nil
	}

	if out, wrote, ok, err := f.apiAccount(path, method); ok {
		return out, wrote, err
	}
	if strings.HasPrefix(path, "apps/") || strings.HasPrefix(path, "orgs/") {
		return f.apiOrg(path, method)
	}

	prefix := "repos/" + f.fullName()
	if path != prefix && !strings.HasPrefix(path, prefix+"/") {
		return nil, false, errUnknown
	}
	sub := strings.TrimPrefix(strings.TrimPrefix(path, prefix), "/")

	switch {
	case sub == "":
		return f.apiRepo(method, body, rest)
	case sub == "immutable-releases":
		return f.toggle(method, &f.s.ImmutableReleases, func() []byte {
			return mustJSON(map[string]any{"enabled": f.s.ImmutableReleases, "enforced_by_owner": false})
		})
	case sub == "vulnerability-alerts":
		if method == "GET" {
			// 204 when enabled; 404 when disabled, and for a token that is
			// not an admin's too (observed).
			if f.s.NotAdmin || !f.s.VulnerabilityAlerts {
				return nil, false, fakeStatus(gh.ErrNotFound, "vulnerability alerts are disabled")
			}
			return nil, false, nil
		}
		out, wrote, err := f.toggle(method, &f.s.VulnerabilityAlerts, nil)
		// Dependabot security updates need the alerts; GitHub turns them
		// off with the alerts.
		if err == nil && !f.s.VulnerabilityAlerts {
			f.s.AutomatedSecurityFixes = false
		}
		return out, wrote, err
	case sub == "automated-security-fixes":
		// 404 for a token that is not an admin's, as for the alerts
		// (observed).
		if method == "GET" && f.s.NotAdmin {
			return nil, false, fakeStatus(gh.ErrNotFound, "Not Found")
		}
		// Seen 2026-12, on a new repository too.
		if method == "PUT" && !f.s.VulnerabilityAlerts {
			return nil, false, fakeStatus(gh.ErrValidation, "Vulnerability alerts must be enabled to configure automated security fixes.")
		}
		return f.toggle(method, &f.s.AutomatedSecurityFixes, func() []byte {
			return mustJSON(map[string]any{"enabled": f.s.AutomatedSecurityFixes, "paused": false})
		})
	case sub == "private-vulnerability-reporting":
		return f.toggle(method, &f.s.PrivateVulnerabilityReporting, func() []byte {
			return mustJSON(map[string]any{"enabled": f.s.PrivateVulnerabilityReporting})
		})
	case sub == "code-scanning/default-setup":
		return f.apiCodeScanningDefaultSetup(method, body)
	case sub == "pages":
		return f.apiPages(method, body)
	case sub == "topics" && method == "PUT":
		return f.putTopics(body)
	case strings.HasPrefix(sub, "actions/permissions"):
		return f.apiActions(strings.TrimPrefix(sub, "actions/permissions"), method, body)
	case strings.HasPrefix(sub, "branches"):
		return f.apiBranches(sub, method, body, rest)
	case sub == "environments" || strings.HasPrefix(sub, "environments/"):
		return f.apiEnvironments(sub, method, body, rest)
	case strings.HasPrefix(sub, "collaborators/"):
		return f.apiCollaborator(strings.TrimPrefix(sub, "collaborators/"), method)
	case sub == "commits/HEAD/check-runs" && method == "GET":
		// The apps that reported a check; the fake has every app of the
		// organization report one. The jq of the command is applied.
		var runs []map[string]any
		for _, slug := range fakeSortedKeysInt(f.s.Org.Apps) {
			runs = append(runs, map[string]any{"app": map[string]any{"id": f.s.Org.Apps[slug], "slug": slug}})
		}
		return mustJSON(runs), false, nil
	case sub == "rulesets" || strings.HasPrefix(sub, "rulesets/"):
		return f.apiRulesets(sub, method, body, rest)
	case sub == "actions/policies" || strings.HasPrefix(sub, "actions/policies?") || strings.HasPrefix(sub, "actions/policies/"):
		return f.apiActionsPolicies(sub, method, body)
	case sub == "labels?per_page=100":
		if method != "GET" || !slices.Contains(rest, "--paginate") {
			return nil, false, errUnknown
		}
		if jq, _ := fakeFlag(rest, "--jq"); jq != ".[].name" {
			return nil, false, errUnknown
		}
		f.labelTick()
		if f.unknownLabelReads > 0 {
			f.unknownLabelReads--
			return nil, false, fakeStatus(gh.ErrNotFound, "repository "+f.fullName())
		}
		names := make([]string, 0, len(f.s.Labels))
		for _, l := range f.s.Labels {
			names = append(names, l.Name)
		}
		return fakeLines(names), false, nil
	case sub == "labels" || strings.HasPrefix(sub, "labels/"):
		return f.apiLabel(strings.TrimPrefix(sub, "labels/"), method, body)
	case sub == "milestones?state=all&per_page=100" && method == "GET" && slices.Contains(rest, "--paginate"):
		return mustJSON(f.s.Milestones), false, nil
	case sub == "autolinks" || strings.HasPrefix(sub, "autolinks/"):
		return f.apiAutolinks(strings.TrimPrefix(strings.TrimPrefix(sub, "autolinks"), "/"), method, body)
	case sub == "milestones" || strings.HasPrefix(sub, "milestones/"):
		return f.apiMilestone(strings.TrimPrefix(sub, "milestones"), method, body)
	}
	return nil, false, errUnknown
}

// apiCodeScanningDefaultSetup answers CodeQL default setup as GitHub did
// (seen 2026-12, a public repository of a user, made private without GitHub
// Code Security and public again):
//   - 403 to a token that is not an admin's, and where GitHub does not offer
//     code scanning, for a GET and for any PATCH, a disable too. The setting
//     is kept, and reported again once the repository is public.
//   - 403 with the same message on an archived repository, public too. The
//     setting is kept, and reported again once it is unarchived.
//   - While Actions is disabled, a GET reports not-configured whatever the
//     setting is, an enable is refused with 422, and a disable is saved.
//   - An enable answers 202 with the CodeQL Setup run, also when default
//     setup is already configured; a disable answers 200 with {}.
func (f *fakeGitHub) apiCodeScanningDefaultSetup(method string, body []byte) ([]byte, bool, error) {
	if f.s.NotAdmin {
		return nil, false, fakeStatus(gh.ErrForbidden, "You are not authorized to read code scanning default setup.")
	}
	if f.s.Repo.Archived || f.s.Repo.Visibility != "public" && f.s.NoCodeScanning {
		return nil, false, fakeStatus(gh.ErrForbidden, "Code scanning is not enabled for this repository. Please enable code scanning in the repository settings.")
	}
	switch method {
	case "GET":
		state := "not-configured"
		if f.s.CodeScanningDefaultSetup && f.s.Actions.Enabled {
			state = "configured"
		}
		return mustJSON(map[string]any{"state": state, "languages": []string{}, "query_suite": "default"}), false, nil
	case "PATCH":
		var req map[string]any
		if err := json.Unmarshal(body, &req); err != nil || len(req) != 1 {
			return nil, false, errUnknown
		}
		switch req["state"] {
		case "configured":
			if !f.s.Actions.Enabled {
				return nil, false, fakeStatus(gh.ErrValidation, "Code scanning default setup can only be enabled if Actions is enabled.")
			}
			f.s.CodeScanningDefaultSetup = true
			return mustJSON(map[string]any{"run_id": 1, "run_url": ""}), true, nil
		case "not-configured":
			f.s.CodeScanningDefaultSetup = false
			return []byte("{}"), true, nil
		}
	}
	return nil, false, errUnknown
}

// toggle handles an endpoint that is enabled with PUT and disabled with
// DELETE; get renders its GET response.
func (f *fakeGitHub) toggle(method string, v *bool, get func() []byte) ([]byte, bool, error) {
	switch method {
	case "GET":
		if get == nil {
			return nil, false, errUnknown
		}
		return get(), false, nil
	case "PUT":
		*v = true
		return nil, true, nil
	case "DELETE":
		*v = false
		return nil, true, nil
	}
	return nil, false, errUnknown
}

// repoFields are the fields of PATCH repos/{o}/{r} the fake accepts.
var repoBoolFields = map[string]func(*fakeRepo) *bool{
	"has_projects":           func(r *fakeRepo) *bool { return &r.HasProjects },
	"has_discussions":        func(r *fakeRepo) *bool { return &r.HasDiscussions },
	"has_pull_requests":      func(r *fakeRepo) *bool { return &r.HasPullRequests },
	"allow_merge_commit":     func(r *fakeRepo) *bool { return &r.AllowMergeCommit },
	"allow_squash_merge":     func(r *fakeRepo) *bool { return &r.AllowSquashMerge },
	"allow_rebase_merge":     func(r *fakeRepo) *bool { return &r.AllowRebaseMerge },
	"allow_auto_merge":       func(r *fakeRepo) *bool { return &r.AllowAutoMerge },
	"allow_update_branch":    func(r *fakeRepo) *bool { return &r.AllowUpdateBranch },
	"delete_branch_on_merge": func(r *fakeRepo) *bool { return &r.DeleteBranchOnMerge },
}

var repoStringFields = map[string]func(*fakeRepo) *string{
	"homepage":                     func(r *fakeRepo) *string { return &r.Homepage },
	"pull_request_creation_policy": func(r *fakeRepo) *string { return &r.PullRequestCreationPolicy },
	"merge_commit_title":           func(r *fakeRepo) *string { return &r.MergeCommitTitle },
	"merge_commit_message":         func(r *fakeRepo) *string { return &r.MergeCommitMessage },
	"squash_merge_commit_title":    func(r *fakeRepo) *string { return &r.SquashMergeCommitTitle },
	"squash_merge_commit_message":  func(r *fakeRepo) *string { return &r.SquashMergeCommitMessage },
}

// putTopics replaces the topics of the repository. Seen on GitHub (2026-12):
// names are saved in lowercase, once each and in the order of their names, and
// a request with a name or a number of names it refuses changes nothing.
func (f *fakeGitHub) putTopics(body []byte) ([]byte, bool, error) {
	var req struct {
		Names []string `json:"names"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, false, errUnknown
	}
	if req.Names == nil {
		return nil, false, fakeStatus(gh.ErrValidation, "For 'properties/names', nil is not an array.")
	}
	topics := []string{}
	for _, t := range req.Names {
		t = strings.ToLower(t)
		if !fakeTopic.MatchString(t) {
			return nil, false, fakeStatus(gh.ErrValidation, "topic "+t)
		}
		if !slices.Contains(topics, t) {
			topics = append(topics, t)
		}
	}
	if len(topics) > 20 {
		return nil, false, fakeStatus(gh.ErrValidation, "a repository cannot have more than 20 topics")
	}
	slices.Sort(topics)
	f.s.Repo.Topics = topics
	return mustJSON(map[string]any{"names": topics}), true, nil
}

func (f *fakeGitHub) apiRepo(method string, body []byte, rest []string) ([]byte, bool, error) {
	r := &f.s.Repo
	switch method {
	case "GET":
		jq, _ := fakeFlag(rest, "--jq")
		if jq == "{admin: .permissions.admin, security_and_analysis}" {
			return mustJSON(map[string]any{"admin": !f.s.NotAdmin && !f.s.AppToken, "security_and_analysis": f.securityAndAnalysis()}), false, nil
		}
		all := mustJSONMap(*r)
		// The pull request settings are returned to any token. The merge
		// settings are not read here: GET /repos answers null for them to a
		// token that cannot push (observed), so gh-infra reads them through
		// GraphQL (apiGraphQL).
		if jq != "{has_pull_requests,pull_request_creation_policy}" {
			return nil, false, errUnknown
		}
		return mustJSON(map[string]any{
			"has_pull_requests":            all["has_pull_requests"],
			"pull_request_creation_policy": all["pull_request_creation_policy"],
		}), false, nil
	case "PATCH":
		fields := map[string]any{}
		if body != nil {
			if err := json.Unmarshal(body, &fields); err != nil {
				return nil, false, errUnknown
			}
		}
		if len(fields) == 0 {
			return nil, false, errUnknown
		}
		if sa, ok := fields["security_and_analysis"]; ok {
			if len(fields) > 1 {
				return nil, false, errUnknown
			}
			if err := f.patchSecurityAndAnalysis(sa); err != nil {
				return nil, false, err
			}
			resp := mustJSONMap(*r)
			resp["security_and_analysis"] = f.securityAndAnalysis()
			return mustJSON(resp), true, nil
		}
		next := *r
		for k, v := range fields {
			if p, ok := repoBoolFields[k]; ok {
				b, ok := v.(bool)
				if _, isString := v.(string); isString && k == "has_pull_requests" {
					// Seen on GitHub (2026-12): 200, and the setting is on
					// whatever the string says, "false" too.
					b, ok = true, true
				}
				if !ok {
					return nil, false, errUnknown // not seen
				}
				*p(&next) = b
				continue
			}
			if p, ok := repoStringFields[k]; ok {
				s, ok := v.(string)
				if !ok {
					return nil, false, fakeStatus(gh.ErrValidation, k+" is not a string")
				}
				*p(&next) = s
				continue
			}
			return nil, false, errUnknown
		}
		if err := checkMergeSettings(*r, next); err != nil {
			return nil, false, err
		}
		if f.s.NoAutoMerge {
			next.AllowAutoMerge = false
		}
		*r = next
		return mustJSON(*r), true, nil
	}
	return nil, false, errUnknown
}

// checkMergeSettings refuses what GitHub refuses of a PATCH that makes next of
// cur (seen 2026-12, on a new private repository of a user): the pair of a
// title and a message is checked as it would be saved, so one half alone is
// checked with the other half's current value; a method that is off takes no
// other title or message than it has; and one method has to stay on. Not seen:
// one half alone as the first PATCH after the create, and a title or message
// changed in the PATCH that turns its method on; the fake takes both.
func checkMergeSettings(cur, next fakeRepo) error {
	if !next.AllowMergeCommit && !next.AllowSquashMerge && !next.AllowRebaseMerge {
		return fakeStatus(gh.ErrValidation, "no_merge_method")
	}
	type pair struct{ title, message string }
	for _, m := range []struct {
		on              bool
		cur, next       pair
		valid           []pair
		offErr, pairErr string
	}{
		{next.AllowMergeCommit,
			pair{cur.MergeCommitTitle, cur.MergeCommitMessage}, pair{next.MergeCommitTitle, next.MergeCommitMessage},
			[]pair{{"PR_TITLE", "PR_BODY"}, {"PR_TITLE", "BLANK"}, {"MERGE_MESSAGE", "PR_TITLE"}},
			"no_merge_strategy", "invalid_merge_commit_setting_combo"},
		{next.AllowSquashMerge,
			pair{cur.SquashMergeCommitTitle, cur.SquashMergeCommitMessage}, pair{next.SquashMergeCommitTitle, next.SquashMergeCommitMessage},
			[]pair{{"PR_TITLE", "PR_BODY"}, {"PR_TITLE", "BLANK"}, {"PR_TITLE", "COMMIT_MESSAGES"}, {"COMMIT_OR_PR_TITLE", "COMMIT_MESSAGES"}},
			"no_squash_merge_strategy", "invalid_squash_commit_setting_combo"},
	} {
		switch {
		case m.next == m.cur:
		case !m.on:
			return fakeStatus(gh.ErrValidation, m.offErr)
		case !slices.Contains(m.valid, m.next):
			return fakeStatus(gh.ErrValidation, m.pairErr)
		}
	}
	return nil
}

// apiGraphQL answers the one query gh-infra sends with gh api graphql: the
// merge settings, which GitHub returns to any token that can read the
// repository, one without push access included (observed with a workflow
// token that has no permissions).
func (f *fakeGitHub) apiGraphQL(rest []string) ([]byte, bool, error) {
	fields := map[string]string{}
	for i, a := range rest {
		if a == "-f" && i+1 < len(rest) {
			k, v, _ := strings.Cut(rest[i+1], "=")
			fields[k] = v
		}
	}
	jq, _ := fakeFlag(rest, "--jq")
	if fields["query"] != mergeSettingsQuery || jq != ".data.repository" || len(fields) != 3 {
		return nil, false, errUnknown
	}
	if fields["owner"]+"/"+fields["name"] != f.fullName() {
		return nil, false, errUnknown
	}
	r := f.s.Repo
	return mustJSON(map[string]any{
		"autoMergeAllowed":         r.AllowAutoMerge,
		"allowUpdateBranch":        r.AllowUpdateBranch,
		"squashMergeCommitTitle":   r.SquashMergeCommitTitle,
		"squashMergeCommitMessage": r.SquashMergeCommitMessage,
		"mergeCommitTitle":         r.MergeCommitTitle,
		"mergeCommitMessage":       r.MergeCommitMessage,
	}), false, nil
}

// securityAndAnalysis is security_and_analysis as GitHub returns it, nil
// when it does not.
func (f *fakeGitHub) securityAndAnalysis() map[string]any {
	if f.s.NotAdmin || !f.secretScanningOffered() {
		return nil
	}
	status := func(enabled bool) map[string]string {
		if enabled {
			return map[string]string{"status": "enabled"}
		}
		return map[string]string{"status": "disabled"}
	}
	return map[string]any{
		"dependabot_security_updates":           status(f.s.AutomatedSecurityFixes),
		"secret_scanning":                       status(f.s.SecretScanning),
		"secret_scanning_non_provider_patterns": status(false),
		"secret_scanning_push_protection":       status(f.s.SecretScanningPushProtection),
		"secret_scanning_validity_checks":       status(false),
	}
}

// secretScanningOffered reports whether GitHub offers secret scanning on the
// repository: free on a public one.
func (f *fakeGitHub) secretScanningOffered() bool {
	return f.s.Repo.Visibility == "public" || !f.s.NoSecretScanning
}

// patchSecurityAndAnalysis applies a PATCH of security_and_analysis with one
// setting, as gh-infra sends them. Seen on GitHub (2026-11, a public
// repository of a user): enabling push protection while secret scanning is
// off answers 200 and saves nothing, and disabling secret scanning disables
// push protection too.
func (f *fakeGitHub) patchSecurityAndAnalysis(v any) error {
	features, ok := v.(map[string]any)
	if !ok || len(features) != 1 {
		return errUnknown
	}
	for name, v := range features {
		obj, ok := v.(map[string]any)
		if !ok || len(obj) != 1 {
			return errUnknown
		}
		var enabled bool
		switch obj["status"] {
		case "enabled":
			enabled = true
		case "disabled":
		default:
			return fakeStatus(gh.ErrValidation, name+".status must be enabled or disabled")
		}
		// Reported, not seen: where secret scanning is not available, GitHub
		// refuses a change of it, a disable too.
		if !f.secretScanningOffered() {
			return fakeStatus(gh.ErrValidation, "Secret scanning is not available for this repository")
		}
		switch name {
		case "secret_scanning":
			f.s.SecretScanning = enabled
			f.s.SecretScanningPushProtection = f.s.SecretScanningPushProtection && enabled
		case "secret_scanning_push_protection":
			f.s.SecretScanningPushProtection = enabled && f.s.SecretScanning
		default:
			return errUnknown
		}
	}
	return nil
}

func (f *fakeGitHub) apiActions(sub, method string, body []byte) ([]byte, bool, error) {
	private := f.s.Repo.Visibility == "private"
	switch sub {
	case "":
		switch method {
		case "GET":
			// Only an admin can read it: 403 for any other token (observed).
			if f.s.NotAdmin {
				return nil, false, fakeStatus(gh.ErrForbidden, "Resource not accessible by integration")
			}
			out := map[string]any{"enabled": f.s.Actions.Enabled}
			// GitHub does not report allowed_actions while Actions is disabled.
			if f.s.Actions.Enabled {
				out["allowed_actions"] = f.s.Actions.AllowedActions
				out["sha_pinning_required"] = f.s.Actions.SHAPinningRequired
			}
			return mustJSON(out), false, nil
		case "PUT":
			var p map[string]any
			if err := json.Unmarshal(body, &p); err != nil {
				return nil, false, errUnknown
			}
			enabled, ok := p["enabled"].(bool)
			if !ok {
				return nil, false, fakeStatus(gh.ErrValidation, "enabled is required")
			}
			// While Actions is disabled GitHub rejects allowed_actions
			// (applyActionsPermissions).
			if !enabled && (p["allowed_actions"] != nil || p["sha_pinning_required"] != nil) {
				return nil, false, fakeStatus(gh.ErrConflict, "actions are disabled")
			}
			f.s.Actions.Enabled = enabled
			if v, ok := p["allowed_actions"].(string); ok {
				f.s.Actions.AllowedActions = v
			}
			if v, ok := p["sha_pinning_required"].(bool); ok {
				f.s.Actions.SHAPinningRequired = v
			}
			return nil, true, nil
		}
	case "/workflow":
		switch method {
		case "GET":
			return mustJSON(f.s.Workflow), false, nil
		case "PUT":
			var p map[string]any
			if err := json.Unmarshal(body, &p); err != nil {
				return nil, false, errUnknown
			}
			if v, ok := p["default_workflow_permissions"].(string); ok {
				f.s.Workflow.DefaultWorkflowPermissions = v
			}
			if v, ok := p["can_approve_pull_request_reviews"].(bool); ok {
				f.s.Workflow.CanApprovePullRequestReviews = v
			}
			return nil, true, nil
		}
	case "/selected-actions":
		// Only while allowed_actions is "selected".
		if !f.s.Actions.Enabled || f.s.Actions.AllowedActions != "selected" {
			return nil, false, fakeStatus(gh.ErrConflict, "allowed_actions is not selected")
		}
		switch method {
		case "GET":
			return mustJSON(f.s.SelectedActions), false, nil
		case "PUT":
			// A PUT replaces the settings.
			var p fakeSelectedActions
			if err := json.Unmarshal(body, &p); err != nil {
				return nil, false, errUnknown
			}
			f.s.SelectedActions = p
			return nil, true, nil
		}
	case "/fork-pr-workflows-private-repos":
		if f.s.Repo.Visibility == "public" {
			return nil, false, fakeStatus(gh.ErrValidation, "Fork PR workflow settings is not allowed for public repositories.")
		}
		switch method {
		case "GET":
			return mustJSON(f.s.ForkPRWorkflows), false, nil
		case "PUT":
			var p map[string]bool
			if err := json.Unmarshal(body, &p); err != nil {
				return nil, false, errUnknown
			}
			// Observed: run_workflows_from_fork_pull_requests is required,
			// the other keys are optional and a key left out keeps its value.
			run, ok := p["run_workflows_from_fork_pull_requests"]
			if !ok {
				return nil, false, fakeStatus(gh.ErrValidation, "object is missing required key: run_workflows_from_fork_pull_requests")
			}
			next := f.s.ForkPRWorkflows
			next.Run = run
			if v, ok := p["send_write_tokens_to_workflows"]; ok {
				next.SendWriteTokens = v
			}
			if v, ok := p["send_secrets_and_variables"]; ok {
				next.SendSecrets = v
			}
			if v, ok := p["require_approval_for_fork_pr_workflows"]; ok {
				next.RequireApproval = v
			}
			// Observed: while it is false GitHub answers 204 and saves the
			// other three as false.
			if !next.Run {
				next = fakeForkPRWorkflows{}
			}
			f.s.ForkPRWorkflows = next
			return nil, true, nil
		}
	case "/fork-pr-contributor-approval":
		// Not available on a private repository.
		if private {
			return nil, false, fakeStatus(gh.ErrValidation, "not available for private repositories")
		}
		switch method {
		case "GET":
			return mustJSON(map[string]string{"approval_policy": f.s.ForkPRApproval}), false, nil
		case "PUT":
			var p map[string]string
			if err := json.Unmarshal(body, &p); err != nil || p["approval_policy"] == "" {
				return nil, false, errUnknown
			}
			f.s.ForkPRApproval = p["approval_policy"]
			return nil, true, nil
		}
	}
	return nil, false, errUnknown
}

// findLabel finds a label by name, ignoring case as GitHub does.
func (f *fakeGitHub) findLabel(name string) int {
	for i, l := range f.s.Labels {
		if strings.EqualFold(l.Name, name) {
			return i
		}
	}
	return -1
}

func (f *fakeGitHub) apiLabel(escaped, method string, body []byte) ([]byte, bool, error) {
	if method != "PATCH" {
		return nil, false, errUnknown
	}
	name, err := url.PathUnescape(escaped)
	if err != nil {
		return nil, false, errUnknown
	}
	i := f.findLabel(name)
	if i < 0 {
		return nil, false, fakeStatus(gh.ErrNotFound, "label "+name)
	}
	var p map[string]string
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, false, errUnknown
	}
	l := &f.s.Labels[i]
	if v, ok := p["new_name"]; ok {
		l.Name = v
	}
	if v, ok := p["color"]; ok {
		if !fakeColor.MatchString(v) {
			return nil, false, fakeStatus(gh.ErrValidation, "color "+v)
		}
		l.Color = v
	}
	if v, ok := p["description"]; ok {
		l.Description = v
	}
	return mustJSON(*l), true, nil
}

// ghLabelFlags are the flags of gh label's subcommands, by the name they are
// read under. A value flag takes the next argument, whatever it starts with.
var (
	ghLabelValueFlags = map[string]string{
		"--repo": "--repo", "-R": "--repo", "--color": "--color", "-c": "--color",
		"--description": "--description", "-d": "--description", "--json": "--json", "--limit": "--limit",
	}
	ghLabelBoolFlags = map[string]string{"--yes": "--yes", "--force": "--force", "-f": "--force", "--help": "--help"}
)

// parseGHLabel reads the arguments of a gh label subcommand as gh does: one
// that starts with a hyphen is a flag wherever it stands, unless it is the
// value of the flag before it or comes after "--".
func parseGHLabel(args []string) (flags map[string]string, names []string, err error) {
	flags = map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return flags, append(names, args[i+1:]...), nil
		}
		if name, ok := ghLabelValueFlags[a]; ok {
			i++
			if i == len(args) {
				return nil, nil, fmt.Errorf("flag needs an argument: %s", a)
			}
			flags[name] = args[i]
			continue
		}
		if name, ok := ghLabelBoolFlags[a]; ok {
			flags[name] = "true"
			continue
		}
		if len(a) > 1 && a[0] == '-' {
			return nil, nil, fmt.Errorf("unknown flag: %s", a)
		}
		names = append(names, a)
	}
	return flags, names, nil
}

func (f *fakeGitHub) labelCmd(args []string) ([]byte, bool, error) {
	flags, names, err := parseGHLabel(args[1:])
	if err != nil {
		return nil, false, err
	}
	if flags["--help"] != "" {
		return []byte("USAGE\n"), false, nil // exits with 0
	}
	// Without --repo, gh takes the repository of the current directory.
	if flags["--repo"] != f.fullName() {
		return nil, false, errUnknown
	}
	want := 1
	if args[0] == "list" {
		want = 0
	}
	if len(names) != want {
		return nil, false, fmt.Errorf("got the names %q, want %d", names, want)
	}
	f.labelTick()
	switch args[0] {
	case "list":
		if flags["--json"] != "name,color,description" {
			return nil, false, errUnknown
		}
		// gh prints nothing, not [], when there are no labels
		// (https://github.com/cli/cli/issues/15066).
		if len(f.s.Labels) == 0 {
			return nil, false, nil
		}
		return mustJSON(f.s.Labels), false, nil
	case "create":
		name := names[0]
		if f.findLabel(name) >= 0 {
			return nil, false, fakeStatus(gh.ErrValidation, "label "+name+" already exists")
		}
		color := strings.TrimPrefix(flags["--color"], "#") // gh drops it
		if !fakeColor.MatchString(color) {
			return nil, false, fakeStatus(gh.ErrValidation, "color "+color)
		}
		desc := flags["--description"]
		f.s.Labels = append(f.s.Labels, fakeLabel{Name: name, Color: color, Description: desc})
		return nil, true, nil
	case "delete":
		i := f.findLabel(names[0])
		if i < 0 || flags["--yes"] == "" {
			return nil, false, fakeStatus(gh.ErrNotFound, "label "+names[0])
		}
		f.s.Labels = append(f.s.Labels[:i], f.s.Labels[i+1:]...)
		return nil, true, nil
	}
	return nil, false, errUnknown
}

// What GitHub accepts as a label's color and as a topic.
var (
	fakeColor = regexp.MustCompile(`^[0-9A-Fa-f]{6}$`)
	fakeTopic = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,49}$`)
	fakeName  = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
)

// fakeStoredName is the name GitHub stores a secret or variable under: in
// uppercase, whatever case it is set with.
func fakeStoredName(name string) (string, error) {
	name = strings.ToUpper(name)
	if !fakeName.MatchString(name) || strings.HasPrefix(name, "GITHUB_") {
		return "", fakeStatus(gh.ErrValidation, "name "+name)
	}
	return name, nil
}

// ghStdinValue is the value gh secret set reads from stdin: without --body it
// drops every newline at the end.
func ghStdinValue(body []byte) string { return strings.TrimRight(string(body), "\r\n") }

func (f *fakeGitHub) secretCmd(body []byte, args []string) ([]byte, bool, error) {
	if repo, _ := fakeFlag(args, "--repo"); repo != f.fullName() {
		return nil, false, errUnknown
	}
	secrets, err := f.envValues(args, f.s.Secrets, func(e *fakeEnvironment) *map[string]string { return &e.Secrets })
	if err != nil {
		return nil, false, err
	}
	switch args[0] {
	case "list":
		if jq, _ := fakeFlag(args, "--jq"); jq != ".[].name" {
			return nil, false, errUnknown
		}
		names := make([]string, 0, len(secrets))
		for n := range secrets {
			names = append(names, n)
		}
		sort.Strings(names)
		return fakeLines(names), false, nil
	case "set":
		// A value in the arguments can be read by other users (ps) and gets
		// into logs, so only stdin is accepted.
		if _, ok := fakeFlag(args, "--body"); ok {
			return nil, false, errors.New("a secret's value in the arguments")
		}
		if body == nil {
			return nil, false, errors.New("no value on stdin")
		}
		if file, ok := fakeFlag(args, "--env-file"); ok {
			if file != "-" {
				return nil, false, errUnknown
			}
			// The parser gh uses, and its version: how it reads quotes and
			// escapes differs from version to version.
			values, err := godotenv.UnmarshalBytes(body)
			if err != nil {
				return nil, false, err
			}
			for name, v := range values {
				if name, err = fakeStoredName(name); err != nil {
					return nil, false, err
				}
				secrets[name] = v
			}
			return nil, true, nil
		}
		name, err := fakeStoredName(args[1])
		if err != nil {
			return nil, false, err
		}
		secrets[name] = ghStdinValue(body)
		return nil, true, nil
	}
	return nil, false, errUnknown
}

func (f *fakeGitHub) variableCmd(args []string) ([]byte, bool, error) {
	if repo, _ := fakeFlag(args, "--repo"); repo != f.fullName() {
		return nil, false, errUnknown
	}
	vars, err := f.envValues(args, f.s.Variables, func(e *fakeEnvironment) *map[string]string { return &e.Variables })
	if err != nil {
		return nil, false, err
	}
	switch args[0] {
	case "list":
		if j, _ := fakeFlag(args, "--json"); j != "name,value" {
			return nil, false, errUnknown
		}
		var out []map[string]string
		for _, n := range fakeSortedKeys(vars) {
			out = append(out, map[string]string{"name": n, "value": vars[n]})
		}
		return mustJSON(out), false, nil
	case "set":
		v, ok := fakeFlag(args, "--body")
		if !ok {
			return nil, false, errUnknown
		}
		name, err := fakeStoredName(args[1])
		if err != nil {
			return nil, false, err
		}
		if v == "" {
			return nil, false, fakeStatus(gh.ErrValidation, "Variable value cannot be empty")
		}
		vars[name] = v
		return nil, true, nil
	}
	return nil, false, errUnknown
}

func (f *fakeGitHub) apiMilestone(sub, method string, body []byte) ([]byte, bool, error) {
	var p map[string]any
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, false, errUnknown
	}
	apply := func(m *fakeMilestone) error {
		for k, v := range p {
			switch k {
			case "title", "description", "state":
				s, ok := v.(string)
				if !ok {
					return fakeStatus(gh.ErrValidation, k+" is not a string")
				}
				switch k {
				case "title":
					m.Title = s
				case "description":
					m.Description = s
				case "state":
					m.State = s
				}
			case "due_on":
				if v == nil {
					m.DueOn = nil // null clears
					continue
				}
				s, ok := v.(string)
				if !ok {
					return fakeStatus(gh.ErrValidation, "due_on is not a string")
				}
				if _, err := time.Parse(time.RFC3339, s); err != nil {
					return fakeStatus(gh.ErrValidation, "due_on is not a timestamp")
				}
				m.DueOn = &s
			default:
				return errUnknown
			}
		}
		return nil
	}
	switch {
	case sub == "" && method == "POST":
		m := fakeMilestone{Number: f.s.NextMilestoneNumber + 1, State: "open"}
		if err := apply(&m); err != nil {
			return nil, false, err
		}
		if slices.ContainsFunc(f.s.Milestones, func(x fakeMilestone) bool { return x.Title == m.Title }) {
			return nil, false, fakeStatus(gh.ErrValidation, "Milestone.title: already_exists")
		}
		f.s.NextMilestoneNumber = m.Number
		f.s.Milestones = append(f.s.Milestones, m)
		return mustJSON(m), true, nil
	case strings.HasPrefix(sub, "/") && method == "PATCH":
		n, err := strconv.Atoi(sub[1:])
		if err != nil {
			return nil, false, errUnknown
		}
		for i := range f.s.Milestones {
			if f.s.Milestones[i].Number == n {
				if err := apply(&f.s.Milestones[i]); err != nil {
					return nil, false, err
				}
				return mustJSON(f.s.Milestones[i]), true, nil
			}
		}
		return nil, false, fakeStatus(gh.ErrNotFound, "milestone "+sub[1:])
	}
	return nil, false, errUnknown
}

func mustJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

func mustJSONMap(v any) map[string]any {
	var m map[string]any
	if err := json.Unmarshal(mustJSON(v), &m); err != nil {
		panic(err)
	}
	return m
}

func fakeLines(ss []string) []byte {
	if len(ss) == 0 {
		return nil
	}
	return []byte(strings.Join(ss, "\n") + "\n")
}

func fakeSortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
