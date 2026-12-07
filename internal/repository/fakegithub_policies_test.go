package repository

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/babarot/gh-infra/internal/gh"
)

// Actions policies in fakeGitHub. A PUT replaces the rules as a whole when it
// sends them, so what it leaves out is gone as on GitHub: apply must send
// back every rule it does not change, including the types gh-infra does not
// model.

// fakeActionsPolicy is a policy as GitHub stores it; rules and their
// parameters are kept as sent.
type fakeActionsPolicy struct {
	ID          int              `json:"id"`
	Name        string           `json:"name"`
	Enforcement string           `json:"enforcement"`
	SourceType  string           `json:"source_type"`
	Conditions  map[string]any   `json:"conditions"`
	Rules       []map[string]any `json:"rules"`
	UpdatedAt   int              `json:"updated_at"`
}

// fakePolicyRuleTypes are the rule types the fake accepts in a write. GitHub
// returns require_lockfile (set in its UI) but rejects it in a POST or PUT.
var fakePolicyRuleTypes = []string{"restrict_action_events", "restrict_actions_actors"}

// fakePolicyEvents are the events restrict_action_events takes, as the REST
// docs list them. Any other is a 422 (observed: "Invalid property /rules/0:
// data matches no possible input").
var fakePolicyEvents = []string{
	"branch_protection_rule", "check_run", "check_suite", "create", "delete",
	"deployment", "deployment_status", "discussion", "discussion_comment", "fork",
	"gollum", "image_version", "issue_comment", "issues", "label", "merge_group",
	"milestone", "page_build", "project", "project_card", "project_column",
	"public", "pull_request", "pull_request_review", "pull_request_review_comment",
	"pull_request_target", "push", "registry_package", "release",
	"repository_dispatch", "schedule", "status", "watch", "workflow_call",
	"workflow_dispatch", "workflow_run",
}

func (f *fakeGitHub) policyResponse(p *fakeActionsPolicy, full bool) map[string]any {
	out := map[string]any{
		"id":          p.ID,
		"name":        p.Name,
		"target":      "actions",
		"source_type": p.SourceType,
		"source":      f.fullName(),
		"enforcement": p.Enforcement,
		"node_id":     fmt.Sprintf("AP_%d", p.ID),
		"_links":      map[string]any{"self": map[string]string{"href": "https://api.github.com/repos/" + f.fullName() + "/actions/policies/" + strconv.Itoa(p.ID)}},
		"created_at":  "2026-12-04T00:00:00Z",
		"updated_at":  fmt.Sprintf("2026-12-04T00:00:%02dZ", p.UpdatedAt),
	}
	if p.SourceType == "Organization" {
		out["source"] = f.owner
	}
	// The list leaves out the conditions and the rules (observed); a single
	// policy has them.
	if full {
		out["conditions"] = p.Conditions
		out["rules"] = p.Rules
	}
	return out
}

func (f *fakeGitHub) findPolicy(id int) *fakeActionsPolicy {
	for _, p := range f.s.ActionsPolicies {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// apiActionsPolicies answers sub, the path after the repository's with its
// query: actions/policies, actions/policies?per_page=..&page=.., and
// actions/policies/{id}.
func (f *fakeGitHub) apiActionsPolicies(sub, method string, body []byte) ([]byte, bool, error) {
	path, query, _ := strings.Cut(sub, "?")
	if path == "actions/policies" {
		switch method {
		case "GET":
			q, err := url.ParseQuery(query)
			if err != nil {
				return nil, false, errUnknown
			}
			perPage, page := 30, 1
			if v := q.Get("per_page"); v != "" {
				if perPage, err = strconv.Atoi(v); err != nil || perPage < 1 || perPage > 100 {
					return nil, false, errUnknown
				}
			}
			if v := q.Get("page"); v != "" {
				if page, err = strconv.Atoi(v); err != nil || page < 1 {
					return nil, false, errUnknown
				}
			}
			// The list includes the policies that apply from the
			// organization (has_parents defaults to true).
			all := f.s.ActionsPolicies
			list := []map[string]any{}
			for i := (page - 1) * perPage; i < min(len(all), page*perPage); i++ {
				list = append(list, f.policyResponse(all[i], false))
			}
			return mustJSON(map[string]any{"total_count": len(all), "policies": list}), false, nil
		case "POST":
			p, err := f.parseFakePolicy(body, nil)
			if err != nil {
				return nil, false, err
			}
			f.s.NextPolicyID++
			p.ID = f.s.NextPolicyID
			p.SourceType = "Repository"
			f.s.ActionsPolicies = append(f.s.ActionsPolicies, p)
			return mustJSON(f.policyResponse(p, true)), true, nil
		}
		return nil, false, errUnknown
	}
	id, err := strconv.Atoi(strings.TrimPrefix(path, "actions/policies/"))
	if err != nil {
		return nil, false, errUnknown
	}
	p := f.findPolicy(id)
	if p == nil {
		return nil, false, fakeStatus(gh.ErrNotFound, "actions policy "+strconv.Itoa(id))
	}
	if method == "GET" {
		return mustJSON(f.policyResponse(p, true)), false, nil
	}
	// A policy of the organization is not changed through a repository.
	if p.SourceType != "Repository" {
		return nil, false, fakeStatus(gh.ErrNotFound, "actions policy "+strconv.Itoa(id)+" is not a repository policy")
	}
	switch method {
	case "PUT":
		next, err := f.parseFakePolicy(body, p)
		if err != nil {
			return nil, false, err
		}
		next.ID, next.SourceType, next.UpdatedAt = p.ID, p.SourceType, p.UpdatedAt+1
		*p = *next
		return mustJSON(f.policyResponse(p, true)), true, nil
	case "DELETE":
		f.s.ActionsPolicies = slices.DeleteFunc(f.s.ActionsPolicies, func(x *fakeActionsPolicy) bool { return x.ID == id })
		return nil, true, nil
	}
	return nil, false, errUnknown
}

// parseFakePolicy reads a POST body (current nil) or a PUT body. A field a
// PUT leaves out keeps its value; the name and the enforcement are required
// to create. A new policy applies to every workflow unless it says
// otherwise (documented, not observed). Observed on GitHub: include: []
// with an exclude list means every workflow except those; an include left out
// is a 422 (the fake stores the lists and does not match workflows).
func (f *fakeGitHub) parseFakePolicy(body []byte, current *fakeActionsPolicy) (*fakeActionsPolicy, error) {
	var in map[string]json.RawMessage
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, errUnknown
	}
	for key := range in {
		switch key {
		case "name", "enforcement", "conditions", "rules":
		default:
			return nil, fakeStatus(gh.ErrValidation, "unknown field "+key)
		}
	}
	p := &fakeActionsPolicy{
		Conditions: map[string]any{"workflow_path": map[string]any{"include": []any{"~ALL"}, "exclude": []any{}}},
		Rules:      []map[string]any{},
	}
	if current != nil {
		cp := *current
		p = &cp
	}
	if raw, ok := in["name"]; ok {
		if err := json.Unmarshal(raw, &p.Name); err != nil || p.Name == "" {
			return nil, fakeStatus(gh.ErrValidation, "name must be a non-empty string")
		}
	}
	if raw, ok := in["enforcement"]; ok {
		if err := json.Unmarshal(raw, &p.Enforcement); err != nil || !slices.Contains([]string{"active", "evaluate", "disabled"}, p.Enforcement) {
			return nil, fakeStatus(gh.ErrValidation, "enforcement must be active, evaluate or disabled")
		}
	}
	if current == nil {
		if _, ok := in["name"]; !ok {
			return nil, fakeStatus(gh.ErrValidation, "name is required")
		}
		if _, ok := in["enforcement"]; !ok {
			return nil, fakeStatus(gh.ErrValidation, "enforcement is required")
		}
	}
	if raw, ok := in["conditions"]; ok {
		conditions, err := parseFakePolicyConditions(raw)
		if err != nil {
			return nil, err
		}
		p.Conditions = conditions
	}
	if raw, ok := in["rules"]; ok {
		rules, err := f.parseFakePolicyRules(raw)
		if err != nil {
			return nil, err
		}
		p.Rules = rules
	}
	return p, nil
}

// parseFakePolicyConditions accepts what a repository policy takes: a
// workflow_path with at least one pattern, where ~ALL is alone in include.
func parseFakePolicyConditions(raw json.RawMessage) (map[string]any, error) {
	var in map[string]any
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fakeStatus(gh.ErrValidation, "conditions must be an object")
	}
	for key := range in {
		if key != "workflow_path" {
			return nil, fakeStatus(gh.ErrValidation, "a repository policy takes no condition "+key)
		}
	}
	wp, ok := in["workflow_path"].(map[string]any)
	if !ok {
		return map[string]any{}, nil
	}
	// Both lists are required: an include left out is a 422 (observed), and
	// the REST docs mark exclude required too. [] is how to say "none".
	lists := map[string][]string{}
	for _, key := range []string{"include", "exclude"} {
		lists[key] = []string{}
		v, ok := wp[key]
		if !ok || v == nil {
			return nil, fakeStatus(gh.ErrValidation, "Invalid property /conditions/workflow_path: "+key+" is required")
		}
		items, ok := v.([]any)
		if !ok {
			return nil, fakeStatus(gh.ErrValidation, "workflow_path."+key+" must be a list")
		}
		for _, item := range items {
			s, ok := item.(string)
			if !ok || s == "" {
				return nil, fakeStatus(gh.ErrValidation, "workflow_path."+key+" takes patterns")
			}
			lists[key] = append(lists[key], s)
		}
	}
	if len(lists["include"])+len(lists["exclude"]) == 0 {
		return nil, fakeStatus(gh.ErrValidation, "workflow_path needs at least one pattern")
	}
	if slices.Contains(lists["include"], "~ALL") && len(lists["include"]) > 1 {
		return nil, fakeStatus(gh.ErrValidation, "~ALL must be the only include pattern")
	}
	if slices.Contains(lists["exclude"], "~ALL") {
		return nil, fakeStatus(gh.ErrValidation, "~ALL is not an exclude pattern")
	}
	return map[string]any{"workflow_path": map[string]any{"include": toAnyList(lists["include"]), "exclude": toAnyList(lists["exclude"])}}, nil
}

func toAnyList(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

// parseFakePolicyRules reads the rules array. restrict_action_events needs
// its allowed_events, each one GitHub knows; a type may appear once. GitHub
// stores a bot sent as a User actor as a Bot (observed), so the fake does too.
func (f *fakeGitHub) parseFakePolicyRules(raw json.RawMessage) ([]map[string]any, error) {
	var in []map[string]any
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fakeStatus(gh.ErrValidation, "rules must be a list of objects")
	}
	rules := []map[string]any{}
	seen := map[string]bool{}
	for _, rule := range in {
		typ, _ := rule["type"].(string)
		if !slices.Contains(fakePolicyRuleTypes, typ) {
			return nil, fakeStatus(gh.ErrValidation, fmt.Sprintf("unknown rule type %q", typ))
		}
		if seen[typ] {
			return nil, fakeStatus(gh.ErrValidation, "rule "+typ+" is listed twice")
		}
		seen[typ] = true
		if typ == "restrict_action_events" {
			params, _ := rule["parameters"].(map[string]any)
			events, ok := params["allowed_events"].([]any)
			if !ok {
				return nil, fakeStatus(gh.ErrValidation, "restrict_action_events requires allowed_events")
			}
			for _, e := range events {
				if s, _ := e.(string); !slices.Contains(fakePolicyEvents, s) {
					return nil, fakeStatus(gh.ErrValidation, "Invalid property /rules: data matches no possible input")
				}
			}
		}
		if typ == "restrict_actions_actors" {
			params, _ := rule["parameters"].(map[string]any)
			actors, _ := params["allowed_actors"].([]any)
			for _, a := range actors {
				actor, _ := a.(map[string]any)
				if actor["type"] != "User" {
					continue
				}
				if id, ok := actor["id"].(float64); ok && isFakeBot(f.userLogin(int(id))) {
					actor["type"] = "Bot"
				}
			}
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// flattenActionsPolicies lists the policies for the property tests: the
// repository's under actions_policies, the others (which apply cannot
// change) under inherited_actions_policies.
func flattenActionsPolicies(out map[string]string, policies []*fakeActionsPolicy) {
	for _, p := range policies {
		base := "actions_policies." + p.Name
		if p.SourceType != "Repository" {
			base = "inherited_actions_policies." + strconv.Itoa(p.ID)
		}
		out[base] = present
		out[base+".enforcement"] = p.Enforcement
		if wp, ok := p.Conditions["workflow_path"].(map[string]any); ok {
			out[base+".workflow_path.include"] = canonicalJSON(wp["include"])
			out[base+".workflow_path.exclude"] = canonicalJSON(wp["exclude"])
		}
		for _, rule := range p.Rules {
			rb := fmt.Sprintf("%s.rules.%v", base, rule["type"])
			out[rb] = present
			params, _ := rule["parameters"].(map[string]any)
			for k, v := range params {
				out[rb+"."+k] = canonicalJSON(v)
			}
		}
	}
}
