package repository

import (
	"encoding/json"
	"time"
)

// LabelUsage holds usage statistics for a label (for mirror mode display).
type LabelUsage struct {
	Count    int
	LastUsed time.Time
}

// CurrentState represents the current state of a GitHub repository.
type CurrentState struct {
	Owner               string
	Name                string
	IsNew               bool // true if the repository does not exist yet
	NoCommits           bool // the repository exists and has no commits, so no branch
	Description         string
	Archived            bool
	Homepage            string
	Visibility          string
	Topics              []string
	Features            CurrentFeatures
	MergeStrategy       CurrentMergeStrategy
	ReleaseImmutability bool
	Security            CurrentSecurity

	BranchProtection map[string]*CurrentBranchProtection // pattern → protection
	Rulesets         map[string]*CurrentRuleset          // name → ruleset
	Secrets          []string                            // names only (values are opaque)
	Variables        map[string]string                   // name → value
	Labels           map[string]*CurrentLabel            // name → label
	Autolinks        map[string]*CurrentAutolink         // prefix as GitHub spells it → autolink; nil when not read
	Milestones       map[string]*CurrentMilestone        // title → milestone
	Environments     map[string]*CurrentEnvironment      // lowercase name → environment; nil when not read
	Actions          CurrentActions
	ActionsPolicies  map[string]*CurrentActionsPolicy // name → policy of the repository; nil when not read
	Pages            CurrentPages

	// Unread is what import (a fetch without a spec) could not read, by
	// its manifest key: "labels", "actions", or "environments.<name>.variables"
	// for a part of an environment. Such a setting is left unset (a nil
	// collection), not read as none, so import does not write it and
	// import --into keeps the manifest's. With a spec, a setting that cannot
	// be read is an error instead, and Unread is nil.
	Unread map[string]error
}

// CurrentEnvironment is a deployment environment as GitHub reports it.
type CurrentEnvironment struct {
	Name            string // as GitHub spells it
	CanAdminsBypass bool
	WaitTimer       int // 0 when there is no wait timer rule
	// HasReviewersRule: GitHub keeps prevent_self_review in the required
	// reviewers rule, so without the rule it cannot be read.
	HasReviewersRule  bool
	PreventSelfReview bool
	Reviewers         []CurrentEnvironmentReviewer
	BranchPolicy      string // manifest.DeploymentBranches*
	// BranchRules are the name patterns of a custom policy. They are read
	// only when the manifest sets deployment_branch_policy (or on import).
	BranchRules []CurrentBranchRule
	// Secrets (names only) and Variables are read only when the manifest
	// declares some for the environment (or on import).
	Secrets   []string
	Variables map[string]string
}

type CurrentEnvironmentReviewer struct {
	Type string // User or Team
	ID   int
	Name string // user login or team slug
}

type CurrentBranchRule struct {
	ID   int
	Name string
	Type string // branch or tag
}

// CurrentPages is the GitHub Pages site as GitHub reports it.
type CurrentPages struct {
	Enabled   bool // false when GitHub has no site (404)
	BuildType string
	// Source is reported for a workflow site too: the last one it had.
	Source CurrentPagesSource
	CNAME  string // "" when there is none
	// HTTPSEnforced and CertificateState: the state of the site's
	// certificate ("approved" once it is issued), "" when GitHub reports none.
	HTTPSEnforced    bool
	CertificateState string
	// SourceBranchExists is read only when the manifest builds the site
	// from a branch (legacy): whether its source branch exists.
	SourceBranchExists bool
}

type CurrentPagesSource struct {
	Branch string
	Path   string
}

func (r *CurrentState) FullName() string {
	return r.Owner + "/" + r.Name
}

type CurrentSecurity struct {
	VulnerabilityAlerts           bool
	AutomatedSecurityFixes        bool
	PrivateVulnerabilityReporting bool
	// SecretScanning and SecretScanningPushProtection are nil when GitHub
	// does not offer them on the repository, or they were not read.
	SecretScanning               *bool
	SecretScanningPushProtection *bool
	// CodeScanningDefaultSetup is nil when GitHub does not offer code
	// scanning on the repository, when the repository is archived (GitHub
	// does not report it then), or when it was not read.
	CodeScanningDefaultSetup *bool
	// ActionsDisabled is read by plan with CodeScanningDefaultSetup when
	// that is off: while GitHub Actions is disabled, GitHub reports default
	// setup as not configured whatever it is set to.
	ActionsDisabled bool
}

type CurrentFeatures struct {
	Issues              bool
	Projects            bool
	Wiki                bool
	Discussions         bool
	PullRequests        bool
	PullRequestCreation string // "all" or "collaborators_only"
}

type CurrentMergeStrategy struct {
	AllowMergeCommit         bool
	AllowSquashMerge         bool
	AllowRebaseMerge         bool
	AllowAutoMerge           bool
	AllowUpdateBranch        bool
	AutoDeleteHeadBranches   bool
	MergeCommitTitle         string
	MergeCommitMessage       string
	SquashMergeCommitTitle   string
	SquashMergeCommitMessage string
}

type CurrentBranchProtection struct {
	Pattern             string
	PullRequest         *CurrentPullRequestRule // nil: pull requests are not required
	RequireStatusChecks *CurrentStatusChecks
	EnforceAdmins       bool
	RestrictPushes      bool // push restrictions are configured
	AllowForcePushes    bool
	AllowDeletions      bool
}

// CurrentPullRequestRule is "Require a pull request before merging" of a
// branch protection rule. It can be on with 0 required reviews, which is not
// the same as off: a branch with it takes no direct push.
type CurrentPullRequestRule struct {
	RequiredReviews         int
	DismissStaleReviews     bool
	RequireCodeOwnerReviews bool
}

type CurrentStatusChecks struct {
	Strict   bool
	Contexts []string
}

// CurrentRuleset represents the current state of a GitHub repository ruleset.
type CurrentRuleset struct {
	ID           int
	Name         string
	Target       string
	Enforcement  string
	BypassActors []CurrentRulesetBypassActor
	// BypassActorsUnread is set when GitHub did not return bypass_actors,
	// which it returns only to a token with write access to the ruleset:
	// BypassActors is then not known to be empty.
	BypassActorsUnread bool
	Conditions         *CurrentRulesetConditions
	Rules              CurrentRulesetRules
}

type CurrentRulesetBypassActor struct {
	ActorID    int
	ActorType  string
	BypassMode string
}

type CurrentRulesetConditions struct {
	RefName *CurrentRulesetRefCondition
}

type CurrentRulesetRefCondition struct {
	Include []string
	Exclude []string
}

type CurrentRulesetRules struct {
	PullRequest           *CurrentRulesetPullRequest
	RequiredStatusChecks  *CurrentRulesetStatusChecks
	NonFastForward        bool
	Update                *CurrentRulesetUpdate
	Deletion              bool
	Creation              bool
	RequiredLinearHistory bool
	RequiredSignatures    bool
}

type CurrentRulesetUpdate struct {
	AllowsFetchAndMerge *bool
}

type CurrentRulesetPullRequest struct {
	RequiredApprovingReviewCount   int
	DismissStaleReviewsOnPush      bool
	RequireCodeOwnerReview         bool
	RequireLastPushApproval        bool
	RequiredReviewThreadResolution bool
	AllowedMergeMethods            []string // nil when GitHub does not return it
}

type CurrentRulesetStatusChecks struct {
	StrictRequiredStatusChecksPolicy bool
	DoNotEnforceOnCreate             bool
	Contexts                         []CurrentRulesetStatusCheck
}

type CurrentRulesetStatusCheck struct {
	Context       string
	IntegrationID int
}

type CurrentLabel struct {
	Name        string
	Description string
	Color       string
}

type CurrentMilestone struct {
	Number      int
	Title       string
	Description string
	State       string
	DueOn       string // normalized to YYYY-MM-DD or empty
}

type CurrentActions struct {
	Enabled                bool
	AllowedActions         string
	SHAPinningRequired     bool
	WorkflowPermissions    string
	CanApprovePullRequests bool
	SelectedActions        *CurrentSelectedActions // nil when allowed_actions != "selected"
	ForkPRApproval         string                  // empty on user-owned repos
	ForkPRWorkflows        *CurrentForkPRWorkflows // nil on a public repository, which has ForkPRApproval
}

type CurrentForkPRWorkflows struct {
	RunWorkflowsFromForkPullRequests  bool
	SendWriteTokensToWorkflows        bool
	SendSecretsAndVariables           bool
	RequireApprovalForForkPRWorkflows bool
}

type CurrentSelectedActions struct {
	GithubOwnedAllowed bool
	VerifiedAllowed    bool
	PatternsAllowed    []string
}

// CurrentActionsPolicy is an Actions policy of the repository as GitHub
// reports it. Rules keeps every rule as GitHub has it, so that an update
// sends back the ones the manifest leaves out, and the types gh-infra does not model.
type CurrentActionsPolicy struct {
	ID          int
	Name        string
	Enforcement string
	// WorkflowPath is the workflow_path condition; nil when GitHub reports
	// none.
	WorkflowPath *CurrentActionsPolicyPaths
	Rules        []CurrentActionsPolicyRule

	// What gh-infra models of Rules.
	AllowedEvents   []string // restrict_action_events; nil without the rule
	HasEventsRule   bool
	Actors          []CurrentPolicyActor // restrict_actions_actors; nil without the rule
	HasActorsRule   bool
	RequireLockfile bool
}

// CurrentPolicyActor is an allowed actor of a policy: an ID and the type
// that says what the ID is.
type CurrentPolicyActor struct {
	ID   int
	Type string
}

// CurrentActionsPolicyPaths are the workflow_path patterns of a policy.
type CurrentActionsPolicyPaths struct {
	Include []string
	Exclude []string
}

// CurrentActionsPolicyRule is a rule as GitHub reports it.
type CurrentActionsPolicyRule struct {
	Type       string
	Parameters json.RawMessage // empty for a rule without parameters
}
