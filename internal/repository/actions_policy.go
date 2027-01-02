package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/parallel"
)

// Actions policies are read and written through repos/{owner}/{repo}/actions/policies.
// The list does not carry a policy's conditions or rules, so each policy is
// read on its own. A PUT replaces the rules as a whole, so apply builds them
// from the current policy and changes only the rules the manifest declares.

// actionsPoliciesPageSize is the page size of the list; GitHub allows up to 100.
const actionsPoliciesPageSize = 100

func actionsPoliciesPath(owner, name string) string {
	return fmt.Sprintf("repos/%s/%s/actions/policies", owner, name)
}

// fetchActionsPolicies reads the Actions policies of the repository itself,
// by name. Policies that apply from the organization or the enterprise are
// not the repository's to manage and are left out. With a desired repository
// (strict) what cannot be read is an error, never "none"; import leaves
// the policies unread when GitHub does not offer them.
func (p *Processor) fetchActionsPolicies(ctx context.Context, owner, name string, strict bool) (map[string]*CurrentActionsPolicy, error) {
	const what = "actions policies"
	// unreadable is err for import (the policies are left unread), or an error.
	unreadable := func(err error, unreadOK bool) error {
		if !strict && unreadOK {
			return unreadSetting(err)
		}
		return fetchError(strict, what, owner, name, err)
	}

	var ids []int
	for page := 1; ; page++ {
		out, err := p.runner.Run(ctx, "api", fmt.Sprintf("%s?per_page=%d&page=%d", actionsPoliciesPath(owner, name), actionsPoliciesPageSize, page))
		if err != nil {
			return nil, unreadable(err, errors.Is(err, gh.ErrNotFound) || errors.Is(err, gh.ErrForbidden))
		}
		var list struct {
			TotalCount int `json:"total_count"`
			Policies   []struct {
				ID         int    `json:"id"`
				SourceType string `json:"source_type"`
			} `json:"policies"`
		}
		if err := json.Unmarshal(out, &list); err != nil {
			return nil, unreadable(fmt.Errorf("parse response: %w", err), true)
		}
		for _, item := range list.Policies {
			if item.SourceType != "Repository" {
				continue
			}
			ids = append(ids, item.ID)
		}
		// total_count counts every policy, including the ones left out above.
		if len(list.Policies) < actionsPoliciesPageSize || page*actionsPoliciesPageSize >= list.TotalCount {
			break
		}
	}

	type fetched struct {
		policy *CurrentActionsPolicy
		err    error
	}
	results := parallel.Map(ctx, ids, parallel.DefaultConcurrency, func(ctx context.Context, _ int, id int) fetched {
		policy, err := p.fetchActionsPolicy(ctx, owner, name, id)
		if err != nil {
			// A policy deleted since the list was read is not there.
			if errors.Is(err, gh.ErrNotFound) {
				return fetched{}
			}
			// Only what says the policy cannot be read leaves import without
			// the policies; a 5xx or a canceled run is an error.
			return fetched{err: unreadable(err, errors.Is(err, gh.ErrForbidden) || errors.Is(err, errUnparsablePolicy))}
		}
		return fetched{policy: policy}
	})

	result := make(map[string]*CurrentActionsPolicy, len(results))
	for _, f := range results {
		if f.err != nil {
			return nil, f.err
		}
		if f.policy == nil {
			continue
		}
		// Policies are matched by name, so two of one name cannot be told
		// apart: report it instead of comparing one and ignoring the other.
		if _, dup := result[f.policy.Name]; dup {
			err := fmt.Errorf("repository %s/%s has two Actions policies named %q: gh-infra matches policies by name, so rename one of them", owner, name, f.policy.Name)
			if !strict {
				return nil, unreadSetting(err)
			}
			return nil, err
		}
		result[f.policy.Name] = f.policy
	}
	return result, nil
}

// errUnparsablePolicy marks a policy response that does not parse.
var errUnparsablePolicy = errors.New("unparsable Actions policy")

func (p *Processor) fetchActionsPolicy(ctx context.Context, owner, name string, id int) (*CurrentActionsPolicy, error) {
	out, err := p.runner.Run(ctx, "api", fmt.Sprintf("%s/%d", actionsPoliciesPath(owner, name), id))
	if err != nil {
		return nil, err
	}
	policy, err := parseActionsPolicy(out)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUnparsablePolicy, err)
	}
	return policy, nil
}

func parseActionsPolicy(data []byte) (*CurrentActionsPolicy, error) {
	var raw struct {
		ID          int    `json:"id"`
		Name        string `json:"name"`
		Enforcement string `json:"enforcement"`
		Conditions  struct {
			WorkflowPath *struct {
				Include []string `json:"include"`
				Exclude []string `json:"exclude"`
			} `json:"workflow_path"`
		} `json:"conditions"`
		Rules []struct {
			Type       string          `json:"type"`
			Parameters json.RawMessage `json:"parameters"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse actions policy: %w", err)
	}
	policy := &CurrentActionsPolicy{ID: raw.ID, Name: raw.Name, Enforcement: raw.Enforcement}
	if wp := raw.Conditions.WorkflowPath; wp != nil {
		policy.WorkflowPath = &CurrentActionsPolicyPaths{Include: wp.Include, Exclude: wp.Exclude}
	}
	for _, r := range raw.Rules {
		policy.Rules = append(policy.Rules, CurrentActionsPolicyRule{Type: r.Type, Parameters: r.Parameters})
		switch r.Type {
		case manifest.ActionsPolicyRuleRestrictActionEvents:
			var params struct {
				AllowedEvents []string `json:"allowed_events"`
			}
			if err := unmarshalRuleParameters(r.Parameters, &params); err != nil {
				return nil, fmt.Errorf("parse actions policy %q rule %s: %w", raw.Name, r.Type, err)
			}
			policy.HasEventsRule = true
			policy.AllowedEvents = params.AllowedEvents
		case manifest.ActionsPolicyRuleRestrictActionsActors:
			var params struct {
				AllowedActors []struct {
					ID   int    `json:"id"`
					Type string `json:"type"`
				} `json:"allowed_actors"`
			}
			if err := unmarshalRuleParameters(r.Parameters, &params); err != nil {
				return nil, fmt.Errorf("parse actions policy %q rule %s: %w", raw.Name, r.Type, err)
			}
			policy.HasActorsRule = true
			for _, a := range params.AllowedActors {
				policy.Actors = append(policy.Actors, CurrentPolicyActor{ID: a.ID, Type: a.Type})
			}
		case manifest.ActionsPolicyRuleRequireLockfile:
			policy.RequireLockfile = true
		}
	}
	return policy, nil
}

// unmarshalRuleParameters reads the parameters of a rule; a rule without any
// has none, which is not an error.
func unmarshalRuleParameters(data json.RawMessage, into any) error {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	return json.Unmarshal(data, into)
}

// diffActionsPolicies compares the declared policies with the repository's by
// name. On an existing policy only what the manifest declares is compared:
// the rest, including rules gh-infra does not model, is kept by apply.
func diffActionsPolicies(ctx context.Context, name string, desired *manifest.Repository, current *CurrentState, resolver *manifest.Resolver) []Change {
	if !desired.Spec.ManagesActionsPolicies() {
		return nil
	}

	var changes []Change
	desiredNames := make(map[string]struct{}, len(desired.Spec.ActionsPolicies))

	for _, dp := range desired.Spec.ActionsPolicies {
		desiredNames[dp.Name] = struct{}{}
		resource := fmt.Sprintf("%s[%s]", manifest.ResourceActionsPolicy, dp.Name)
		cp, exists := current.ActionsPolicies[dp.Name]

		if !exists {
			children := []Change{
				{Type: ChangeCreate, Field: "name", NewValue: dp.Name},
				{Type: ChangeCreate, Field: "enforcement", NewValue: dp.Enforcement},
			}
			if wp := dp.WorkflowPath; wp != nil {
				if len(wp.Include) > 0 {
					children = append(children, Change{Type: ChangeCreate, Field: "workflow_path.include", NewValue: wp.Include})
				}
				if len(wp.Exclude) > 0 {
					children = append(children, Change{Type: ChangeCreate, Field: "workflow_path.exclude", NewValue: wp.Exclude})
				}
			}
			if ev := dp.Rules.RestrictActionEvents; ev != nil {
				children = append(children, Change{Type: ChangeCreate, Field: "rules.restrict_action_events.allowed_events", NewValue: ev.AllowedEvents})
			}
			if ac := dp.Rules.RestrictActionsActors; ac != nil {
				actors, err := resolver.ResolveActionsPolicyActors(ctx, ac.AllowedActors)
				children = append(children, Change{Type: ChangeCreate, Field: actorsField, NewValue: formatDesiredActors(actors, err)})
			}
			changes = append(changes, Change{
				Type:     ChangeCreate,
				Resource: resource,
				Name:     name,
				Field:    "actions_policy",
				NewValue: dp.Name,
				Details:  children,
			})
			continue
		}

		var fieldChanges []Change
		if cp.Enforcement != dp.Enforcement {
			fieldChanges = append(fieldChanges, Change{Type: ChangeUpdate, Field: "enforcement", OldValue: cp.Enforcement, NewValue: dp.Enforcement})
		}
		if wp := dp.WorkflowPath; wp != nil {
			var curInclude, curExclude []string
			if cp.WorkflowPath != nil {
				curInclude, curExclude = cp.WorkflowPath.Include, cp.WorkflowPath.Exclude
			}
			// A list the manifest leaves out is kept; one declared, even
			// empty, is set.
			if wp.Include != nil && !sameStringSet(wp.Include, curInclude) {
				fieldChanges = append(fieldChanges, Change{Type: ChangeUpdate, Field: "workflow_path.include", OldValue: curInclude, NewValue: wp.Include})
			}
			if wp.Exclude != nil && !sameStringSet(wp.Exclude, curExclude) {
				fieldChanges = append(fieldChanges, Change{Type: ChangeUpdate, Field: "workflow_path.exclude", OldValue: curExclude, NewValue: wp.Exclude})
			}
		}
		if ev := dp.Rules.RestrictActionEvents; ev != nil {
			switch {
			case !cp.HasEventsRule:
				fieldChanges = append(fieldChanges, Change{Type: ChangeCreate, Field: "rules.restrict_action_events.allowed_events", NewValue: ev.AllowedEvents})
			case !sameStringSet(ev.AllowedEvents, cp.AllowedEvents):
				fieldChanges = append(fieldChanges, Change{Type: ChangeUpdate, Field: "rules.restrict_action_events.allowed_events", OldValue: cp.AllowedEvents, NewValue: ev.AllowedEvents})
			}
		}
		if ac := dp.Rules.RestrictActionsActors; ac != nil {
			actors, err := resolver.ResolveActionsPolicyActors(ctx, ac.AllowedActors)
			switch {
			case !cp.HasActorsRule:
				fieldChanges = append(fieldChanges, Change{Type: ChangeCreate, Field: actorsField, NewValue: formatDesiredActors(actors, err)})
			case err != nil || !sameActors(actors, cp.Actors):
				fieldChanges = append(fieldChanges, Change{Type: ChangeUpdate, Field: actorsField, OldValue: formatCurrentActors(cp.Actors), NewValue: formatDesiredActors(actors, err)})
			}
		}

		if len(fieldChanges) > 0 {
			changes = append(changes, Change{
				Type:     ChangeUpdate,
				Resource: resource,
				Name:     name,
				Field:    "actions_policy",
				NewValue: dp.Name,
				ObjectID: cp.ID,
				Details:  fieldChanges,
			})
		}
	}

	if manifest.ActionsPoliciesReconcileMode(desired.Reconcile) == manifest.CollectionReconcileAuthoritative {
		for _, cp := range sortedActionsPolicies(current.ActionsPolicies) {
			if _, ok := desiredNames[cp.Name]; ok {
				continue
			}
			changes = append(changes, Change{
				Type:     ChangeDelete,
				Resource: fmt.Sprintf("%s[%s]", manifest.ResourceActionsPolicy, cp.Name),
				Name:     name,
				Field:    "actions_policy",
				OldValue: cp.ID,
				NewValue: "not declared; reconcile.actions_policies=authoritative",
				Details:  actionsPolicyDeleteChildren(cp),
			})
		}
	}

	return changes
}

// actionsPolicyDeleteChildren shows what a policy that is deleted had, so the
// plan names it as it does a deleted ruleset.
func actionsPolicyDeleteChildren(cp *CurrentActionsPolicy) []Change {
	children := []Change{{Type: ChangeDelete, Field: "enforcement", OldValue: cp.Enforcement}}
	if cp.WorkflowPath != nil && len(cp.WorkflowPath.Include) > 0 {
		children = append(children, Change{Type: ChangeDelete, Field: "workflow_path.include", OldValue: cp.WorkflowPath.Include})
	}
	if cp.WorkflowPath != nil && len(cp.WorkflowPath.Exclude) > 0 {
		children = append(children, Change{Type: ChangeDelete, Field: "workflow_path.exclude", OldValue: cp.WorkflowPath.Exclude})
	}
	if cp.HasEventsRule {
		children = append(children, Change{Type: ChangeDelete, Field: "rules.restrict_action_events.allowed_events", OldValue: cp.AllowedEvents})
	}
	if cp.HasActorsRule {
		children = append(children, Change{Type: ChangeDelete, Field: actorsField, OldValue: formatCurrentActors(cp.Actors)})
	}
	return children
}

// actorsField is the plan's name for the allowed actors of a policy.
const actorsField = "rules.restrict_actions_actors.allowed_actors"

func actorKey(a manifest.ResolvedPolicyActor) string { return fmt.Sprintf("%s:%d", a.Type, a.ID) }

// sameActors compares the actors without regard to order.
func sameActors(want []manifest.ResolvedPolicyActor, have []CurrentPolicyActor) bool {
	w := make([]string, 0, len(want))
	for _, a := range want {
		w = append(w, actorKey(a))
	}
	h := make([]string, 0, len(have))
	for _, a := range have {
		h = append(h, actorKey(manifest.ResolvedPolicyActor{ID: a.ID, Type: a.Type}))
	}
	return sameStringSet(w, h)
}

// formatCurrentActors and formatDesiredActors show both sides as Type:ID, so
// the plan compares like with like; a name that could not be resolved is an
// error that plan reports (checkActionsPolicies).
func formatCurrentActors(actors []CurrentPolicyActor) []string {
	out := make([]string, 0, len(actors))
	for _, a := range actors {
		out = append(out, actorKey(manifest.ResolvedPolicyActor{ID: a.ID, Type: a.Type}))
	}
	return out
}

func formatDesiredActors(actors []manifest.ResolvedPolicyActor, err error) []string {
	if err != nil {
		return []string{"(unresolved)"}
	}
	out := make([]string, 0, len(actors))
	for _, a := range actors {
		out = append(out, actorKey(a))
	}
	return out
}

func sortedActionsPolicies(m map[string]*CurrentActionsPolicy) []*CurrentActionsPolicy {
	out := make([]*CurrentActionsPolicy, 0, len(m))
	for _, p := range m {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b *CurrentActionsPolicy) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// sameStringSet compares two lists without regard to order: GitHub does not
// promise to keep the order of what it was sent.
func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// applyActionsPolicy creates, updates or deletes the policy c is for.
func (p *Processor) applyActionsPolicy(ctx context.Context, c Change, repo *manifest.Repository) error {
	owner := repo.Metadata.Owner
	name := repo.Metadata.Name
	policyName, _ := actionsPolicyChangeName(c)
	target := "actions_policy:" + policyName
	base := actionsPoliciesPath(owner, name)

	if c.Type == ChangeDelete {
		id, ok := c.OldValue.(int)
		if !ok || id == 0 {
			return fmt.Errorf("actions policy %q delete change is missing the policy ID", policyName)
		}
		_, err := p.runner.RunOnce(ctx, nil, "api", fmt.Sprintf("%s/%d", base, id), "--method", "DELETE")
		return wrapError(err, owner+"/"+name, target)
	}

	var dp *manifest.ActionsPolicy
	for i := range repo.Spec.ActionsPolicies {
		if repo.Spec.ActionsPolicies[i].Name == policyName {
			dp = &repo.Spec.ActionsPolicies[i]
			break
		}
	}
	if dp == nil {
		return fmt.Errorf("actions policy %q not found in desired state", policyName)
	}

	// The names of the actors belong to the organization of the repository.
	var actors []manifest.ResolvedPolicyActor
	if ac := dp.Rules.RestrictActionsActors; ac != nil && c.Type != ChangeDelete {
		var err error
		if actors, err = p.resolver.For(owner).ResolveActionsPolicyActors(ctx, ac.AllowedActors); err != nil {
			return fmt.Errorf("actions policy %q: %w", policyName, err)
		}
	}

	switch c.Type {
	case ChangeCreate:
		payload := map[string]any{
			"name":        dp.Name,
			"enforcement": dp.Enforcement,
			"rules":       actionsPolicyRules(nil, dp.Rules, actors),
		}
		if wp := dp.WorkflowPath; wp != nil {
			payload["conditions"] = map[string]any{"workflow_path": workflowPathPayload(wp, nil)}
		}
		return p.sendActionsPolicy(ctx, owner, name, target, base, "POST", payload)

	case ChangeUpdate:
		if c.ObjectID == 0 {
			return fmt.Errorf("actions policy %q update change is missing the policy ID", policyName)
		}
		// The PUT replaces the rules as a whole, so build them from the
		// current policy: what the manifest leaves out must keep its value.
		current, err := p.currentActionsPolicy(ctx, owner, name, policyName, c.ObjectID)
		if err != nil {
			return err
		}
		// The plan refused a policy with require_lockfile, but it can be set
		// between plan and apply; the PUT would drop it without a word.
		if current.RequireLockfile {
			return fmt.Errorf("actions policy %q gained the require_lockfile rule after plan, which the API cannot write: changing the policy would remove it. Change it on GitHub, or leave it out of the manifest", policyName)
		}
		payload := map[string]any{
			"enforcement": dp.Enforcement,
			"rules":       actionsPolicyRules(current.Rules, dp.Rules, actors),
		}
		if wp := dp.WorkflowPath; wp != nil {
			payload["conditions"] = map[string]any{"workflow_path": workflowPathPayload(wp, current.WorkflowPath)}
		}
		return p.sendActionsPolicy(ctx, owner, name, target, fmt.Sprintf("%s/%d", base, c.ObjectID), "PUT", payload)
	}
	return nil
}

// currentActionsPolicy reads the policy an update is about to change, by the
// ID the plan read. As in currentRuleset, one that is gone or renamed since
// fails the update: another policy of that name is not the one the plan shows.
func (p *Processor) currentActionsPolicy(ctx context.Context, owner, repo, name string, id int) (*CurrentActionsPolicy, error) {
	current, err := p.fetchActionsPolicy(ctx, owner, repo, id)
	if errors.Is(err, gh.ErrNotFound) {
		return nil, fmt.Errorf("actions policy %q (ID %d) no longer exists on %s/%s: it was deleted or created again after the plan read it; run plan again: %w", name, id, owner, repo, err)
	}
	if err != nil {
		return nil, wrapError(err, owner+"/"+repo, "actions_policy:"+name)
	}
	if current.Name != name {
		return nil, fmt.Errorf("actions policy %q (ID %d) was renamed to %q after the plan read it; run plan again", name, id, current.Name)
	}
	return current, nil
}

func (p *Processor) sendActionsPolicy(ctx context.Context, owner, name, target, path, method string, payload map[string]any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal actions policy payload: %w", err)
	}
	send := p.runner.RunWithStdin
	if method == "POST" {
		send = p.runner.RunOnce
	}
	_, err = send(ctx, body,
		"api", path,
		"--method", method,
		"--header", "Accept: application/vnd.github+json",
		"--header", "Content-Type: application/json",
		"--input", "-",
	)
	return wrapError(err, owner+"/"+name, target)
}

// workflowPathPayload is the workflow_path condition: the patterns the
// manifest declares, and for a list it leaves out, the current one.
func workflowPathPayload(wp *manifest.ActionsPolicyWorkflowPath, current *CurrentActionsPolicyPaths) map[string]any {
	include, exclude := wp.Include, wp.Exclude
	if current != nil {
		if include == nil {
			include = current.Include
		}
		if exclude == nil {
			exclude = current.Exclude
		}
	}
	if include == nil {
		include = []string{}
	}
	if exclude == nil {
		exclude = []string{}
	}
	return map[string]any{"include": include, "exclude": exclude}
}

// actionsPolicyRules builds the rules to send: the current ones, in their
// order and as GitHub has them, with the rules the manifest declares changed
// or added. A require_lockfile rule is not sent: the API rejects it, and
// plan refuses to update a policy that has it (lockedActionsPolicyError).
func actionsPolicyRules(current []CurrentActionsPolicyRule, want manifest.ActionsPolicyRules, actors []manifest.ResolvedPolicyActor) []map[string]any {
	rules := make([]map[string]any, 0, len(current)+3)
	hasEvents, hasActors := false, false
	for _, r := range current {
		switch r.Type {
		case manifest.ActionsPolicyRuleRestrictActionEvents:
			hasEvents = true
			if ev := want.RestrictActionEvents; ev != nil {
				rules = append(rules, eventsRule(ev))
				continue
			}
		case manifest.ActionsPolicyRuleRestrictActionsActors:
			hasActors = true
			if want.RestrictActionsActors != nil {
				rules = append(rules, actorsRule(actors))
				continue
			}
		case manifest.ActionsPolicyRuleRequireLockfile:
			continue
		}
		rule := map[string]any{"type": r.Type}
		if len(r.Parameters) > 0 && string(r.Parameters) != "null" {
			rule["parameters"] = r.Parameters
		}
		rules = append(rules, rule)
	}
	if ev := want.RestrictActionEvents; ev != nil && !hasEvents {
		rules = append(rules, eventsRule(ev))
	}
	if want.RestrictActionsActors != nil && !hasActors {
		rules = append(rules, actorsRule(actors))
	}
	return rules
}

func actorsRule(actors []manifest.ResolvedPolicyActor) map[string]any {
	list := make([]map[string]any, 0, len(actors))
	for _, a := range actors {
		list = append(list, map[string]any{"id": a.ID, "type": a.Type})
	}
	return map[string]any{
		"type":       manifest.ActionsPolicyRuleRestrictActionsActors,
		"parameters": map[string]any{"allowed_actors": list},
	}
}

func eventsRule(ev *manifest.ActionsPolicyEvents) map[string]any {
	events := ev.AllowedEvents
	if events == nil {
		events = []string{}
	}
	return map[string]any{
		"type":       manifest.ActionsPolicyRuleRestrictActionEvents,
		"parameters": map[string]any{"allowed_events": events},
	}
}

// actionsPolicyChangeName returns the policy a change is about.
func actionsPolicyChangeName(c Change) (string, bool) {
	rest, ok := strings.CutPrefix(c.Resource, manifest.ResourceActionsPolicy+"[")
	if !ok {
		return "", false
	}
	return strings.TrimSuffix(rest, "]"), true
}

// lockedActionsPolicyError returns an error when a change would update a
// policy that has the require_lockfile rule. The API cannot write that rule,
// and a write without it removes it, so the change would fail or silently
// drop the rule. The rule is set on GitHub, so this reports the repository
// and leaves it out, as archivedChangesError does, instead of failing the run.
func lockedActionsPolicyError(current *CurrentState, changes []Change) error {
	for _, c := range changes {
		name, ok := actionsPolicyChangeName(c)
		if !ok || c.Type != ChangeUpdate {
			continue
		}
		if cp := current.ActionsPolicies[name]; cp != nil && cp.RequireLockfile {
			return fmt.Errorf("actions policy %q has the require_lockfile rule, which the API cannot write: changing the policy would remove the rule. Change it on GitHub, or leave it out of the manifest", name)
		}
	}
	return nil
}

// checkActionsPolicies fails plan for a name in an Actions policy that GitHub
// cannot resolve, so that it is not found at apply.
func (p *Processor) checkActionsPolicies(ctx context.Context, desired *manifest.Repository, resolver *manifest.Resolver) error {
	for _, dp := range desired.Spec.ActionsPolicies {
		ac := dp.Rules.RestrictActionsActors
		if ac == nil {
			continue
		}
		actors, err := resolver.ResolveActionsPolicyActors(ctx, ac.AllowedActors)
		if err != nil {
			return fmt.Errorf("actions policy %q: %w", dp.Name, err)
		}
		// Two spellings of one actor are one actor on GitHub, so the next plan
		// would show the list as changed after every apply.
		seen := make(map[string]bool, len(actors))
		for _, a := range actors {
			if seen[actorKey(a)] {
				return fmt.Errorf("actions policy %q: an actor is listed twice (%s)", dp.Name, actorKey(a))
			}
			seen[actorKey(a)] = true
		}
	}
	return nil
}

// exportActionsPolicies converts the policies read from GitHub to manifest
// form, by name. The IDs of the actors are reverse-resolved to names where
// GitHub allows; what it does not is written as id:<number>, or as its type
// and ID.
func exportActionsPolicies(ctx context.Context, r *CurrentState, resolver *manifest.Resolver) []manifest.ActionsPolicy {
	var policies []manifest.ActionsPolicy
	for _, cp := range sortedActionsPolicies(r.ActionsPolicies) {
		mp := manifest.ActionsPolicy{Name: cp.Name, Enforcement: cp.Enforcement}
		if wp := cp.WorkflowPath; wp != nil && len(wp.Include)+len(wp.Exclude) > 0 {
			mp.WorkflowPath = &manifest.ActionsPolicyWorkflowPath{Include: wp.Include, Exclude: wp.Exclude}
		}
		if cp.HasEventsRule {
			mp.Rules.RestrictActionEvents = &manifest.ActionsPolicyEvents{AllowedEvents: cp.AllowedEvents}
		}
		if cp.HasActorsRule {
			actors := make([]manifest.ActionsPolicyActor, 0, len(cp.Actors))
			for _, a := range cp.Actors {
				if resolver != nil {
					actors = append(actors, resolver.ReverseActionsPolicyActor(ctx, a.ID, a.Type, r.Name))
				} else {
					actors = append(actors, manifest.ActionsPolicyActor{Type: a.Type, ID: a.ID})
				}
			}
			mp.Rules.RestrictActionsActors = &manifest.ActionsPolicyActors{AllowedActors: actors}
		}
		policies = append(policies, mp)
	}
	return policies
}
