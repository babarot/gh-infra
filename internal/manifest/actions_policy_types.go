package manifest

import (
	"fmt"
	"slices"
	"strings"
)

// Actions policies (GitHub's "workflow execution protections") decide which
// events may start a workflow, and whether workflows must be locked. gh-infra
// manages the policies of a repository, matched by name; policies of the
// organization or the enterprise that apply to it are not read.

const (
	// Rule types, as the GitHub API names them.
	ActionsPolicyRuleRestrictActionEvents  = "restrict_action_events"
	ActionsPolicyRuleRestrictActionsActors = "restrict_actions_actors"
	// ActionsPolicyRuleRequireLockfile is read, never written (see ActionsPolicyRules).
	ActionsPolicyRuleRequireLockfile = "require_lockfile"

	// ActionsPolicyAllWorkflows is the workflow_path pattern that matches
	// every workflow. GitHub accepts it only alone in include.
	ActionsPolicyAllWorkflows = "~ALL"
)

// ActionsPolicy is one Actions policy of a repository.
//
// Rules are keyed by their type rather than listed, so a type cannot be
// declared twice. A rule type the manifest does not declare is left as it is
// on GitHub; that includes the types gh-infra does not model, and
// require_lockfile, which the API reads but cannot write.
type ActionsPolicy struct {
	Name         string                     `yaml:"name"                    validate:"required"`
	Enforcement  string                     `yaml:"enforcement"             validate:"required,oneof=active evaluate disabled"`
	WorkflowPath *ActionsPolicyWorkflowPath `yaml:"workflow_path,omitempty"`
	Rules        ActionsPolicyRules         `yaml:"rules,omitempty"`
}

// ActionsPolicyWorkflowPath selects the workflows a policy applies to, by
// fnmatch patterns on their path. Left out, a new policy applies to every
// workflow and an existing one keeps what it has.
type ActionsPolicyWorkflowPath struct {
	Include []string `yaml:"include,omitempty"`
	Exclude []string `yaml:"exclude,omitempty"`
}

// ActionsPolicyRules are the rules gh-infra manages.
type ActionsPolicyRules struct {
	// RestrictActionsActors allows only the listed actors to start a workflow.
	RestrictActionsActors *ActionsPolicyActors `yaml:"restrict_actions_actors,omitempty"`
	// RestrictActionEvents allows only the listed events to start a workflow.
	RestrictActionEvents *ActionsPolicyEvents `yaml:"restrict_action_events,omitempty"`
	// require_lockfile (a preview rule GitHub shows in its UI) is not here:
	// the API reads it but rejects it in a write, so gh-infra cannot manage it.
}

// ActionsPolicyActors is the parameters of the restrict_actions_actors rule.
type ActionsPolicyActors struct {
	AllowedActors []ActionsPolicyActor `yaml:"allowed_actors"`
}

// ActionsPolicyActor is an actor of a policy, written as one of the keys, or
// as the type and ID the GitHub API uses (for a type the keys do not cover).
// Names are resolved to IDs like the actors of a ruleset: "id:<number>" is
// accepted where a name is, for what cannot be resolved.
type ActionsPolicyActor struct {
	User       string `yaml:"user,omitempty"`                                                         // login
	Role       string `yaml:"role,omitempty"         validate:"omitempty,oneof=admin write maintain"` // built-in repository role
	CustomRole string `yaml:"custom-role,omitempty"`                                                  // custom repository role name
	Team       string `yaml:"team,omitempty"`                                                         // team slug
	AI         string `yaml:"ai,omitempty"`                                                           // GitHub App slug (the AI actors of GitHub)
	Automation string `yaml:"automation,omitempty"`                                                   // "id:<number>": an app installation (the automations of GitHub)
	// Type and ID are the API's own form, for a type the keys above do not cover.
	Type string `yaml:"type,omitempty" validate:"omitempty,oneof=User Bot Team BusinessTeam EnterpriseTeam IntegrationInstallation App RepositoryRole"`
	ID   int    `yaml:"id,omitempty"`
}

// ActionsPolicyEvents is the parameters of the restrict_action_events rule.
type ActionsPolicyEvents struct {
	AllowedEvents []string `yaml:"allowed_events"`
}

// validateActionsPolicy checks what GitHub would reject in p, so that plan
// does not find it out at apply. where names p in the error.
func validateActionsPolicy(where string, p ActionsPolicy) error {
	if err := ValidateStruct(where, &p); err != nil {
		return err
	}
	if wp := p.WorkflowPath; wp != nil {
		if len(wp.Include) == 0 && len(wp.Exclude) == 0 {
			return fmt.Errorf("%s (%s): workflow_path needs at least one include or exclude pattern (leave workflow_path out to apply to every workflow)", where, p.Name)
		}
		for _, pattern := range append(append([]string{}, wp.Include...), wp.Exclude...) {
			if strings.TrimSpace(pattern) == "" {
				return fmt.Errorf("%s (%s): workflow_path patterns must not be empty", where, p.Name)
			}
		}
		if slices.Contains(wp.Exclude, ActionsPolicyAllWorkflows) {
			return fmt.Errorf("%s (%s): workflow_path.exclude cannot be %s; it is only for include", where, p.Name, ActionsPolicyAllWorkflows)
		}
		for _, pattern := range wp.Include {
			if pattern == ActionsPolicyAllWorkflows && len(wp.Include) > 1 {
				return fmt.Errorf("%s (%s): %s must be the only pattern in workflow_path.include", where, p.Name, ActionsPolicyAllWorkflows)
			}
		}
	}
	// A key with no value is null, not []: it is almost always a mistake, and
	// it would stop every workflow. An explicit [] is allowed for that.
	if ac := p.Rules.RestrictActionsActors; ac != nil {
		if ac.AllowedActors == nil {
			return fmt.Errorf("%s (%s): rules.restrict_actions_actors.allowed_actors is empty; list the actors, or write [] to allow none", where, p.Name)
		}
		for i, a := range ac.AllowedActors {
			if err := validateActionsPolicyActor(a); err != nil {
				return fmt.Errorf("%s (%s): rules.restrict_actions_actors.allowed_actors[%d]: %w", where, p.Name, i, err)
			}
		}
	}
	if ev := p.Rules.RestrictActionEvents; ev != nil {
		if ev.AllowedEvents == nil {
			return fmt.Errorf("%s (%s): rules.restrict_action_events.allowed_events is empty; list the events, or write [] to allow none", where, p.Name)
		}
		seen := make(map[string]struct{}, len(ev.AllowedEvents))
		for _, e := range ev.AllowedEvents {
			if strings.TrimSpace(e) == "" {
				return fmt.Errorf("%s (%s): rules.restrict_action_events.allowed_events must not contain an empty event", where, p.Name)
			}
			if !slices.Contains(actionsPolicyEvents, e) {
				return fmt.Errorf("%s (%s): rules.restrict_action_events.allowed_events: unknown event %q; see https://docs.github.com/en/rest/actions/policies for the events GitHub takes", where, p.Name, e)
			}
			if _, dup := seen[e]; dup {
				return fmt.Errorf("%s (%s): rules.restrict_action_events.allowed_events lists %q twice", where, p.Name, e)
			}
			seen[e] = struct{}{}
		}
	}
	return nil
}

// actionsPolicyEvents are the events restrict_action_events takes, as the
// REST docs list them (https://docs.github.com/en/rest/actions/policies).
// GitHub rejects any other with a 422 at apply.
var actionsPolicyEvents = []string{
	"branch_protection_rule", "check_run", "check_suite", "create", "delete",
	"deployment", "deployment_status", "discussion", "discussion_comment", "fork",
	"gollum", "image_version", "issue_comment", "issues", "label", "merge_group",
	"milestone", "page_build", "project", "project_card", "project_column",
	"public", "pull_request", "pull_request_review", "pull_request_review_comment",
	"pull_request_target", "push", "registry_package", "release",
	"repository_dispatch", "schedule", "status", "watch", "workflow_call",
	"workflow_dispatch", "workflow_run",
}

// policyActorTypes are the actor types the API takes.
var policyActorTypes = []string{"User", "Bot", "Team", "BusinessTeam", "EnterpriseTeam", "IntegrationInstallation", "App", "RepositoryRole"}

func validateActionsPolicyActor(a ActionsPolicyActor) error {
	keys := 0
	for _, v := range []string{a.User, a.Role, a.CustomRole, a.Team, a.AI, a.Automation} {
		if v != "" {
			keys++
		}
	}
	raw := a.Type != "" || a.ID != 0
	switch {
	case keys == 0 && !raw:
		return fmt.Errorf("must specify one of: user, role, custom-role, team, ai, automation, or type with id")
	case keys > 1 || (keys == 1 && raw):
		return fmt.Errorf("must specify exactly one of: user, role, custom-role, team, ai, automation, or type with id")
	case raw && (a.Type == "" || a.ID <= 0):
		return fmt.Errorf("type and id go together, and id is a positive number")
	case a.Role != "" && !slices.Contains([]string{"admin", "write", "maintain"}, a.Role):
		return fmt.Errorf("invalid role %q: must be admin, write, or maintain (a custom role is custom-role)", a.Role)
	case a.Type != "" && !slices.Contains(policyActorTypes, a.Type):
		return fmt.Errorf("invalid type %q: must be one of %s", a.Type, strings.Join(policyActorTypes, ", "))
	}
	if a.Automation != "" {
		if _, ok := parseIDPrefix(a.Automation); !ok {
			return fmt.Errorf("automation must be id:<number>: an automation has no name GitHub resolves")
		}
	}
	return nil
}
