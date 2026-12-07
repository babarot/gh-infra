package importer

import (
	"fmt"
	"sort"
	"strings"

	"github.com/babarot/gh-infra/internal/manifest"
)

// compareActionsPolicies compares the Actions policies by name. A policy
// that the manifest has and GitHub does not is reported as a whole; for the
// others, each field that differs.
func compareActionsPolicies(local, imported []manifest.ActionsPolicy) []FieldDiff {
	if len(local) == 0 && len(imported) == 0 {
		return nil
	}
	localMap := make(map[string]manifest.ActionsPolicy, len(local))
	for _, p := range local {
		localMap[p.Name] = p
	}
	importedMap := make(map[string]manifest.ActionsPolicy, len(imported))
	for _, p := range imported {
		importedMap[p.Name] = p
	}

	var diffs []FieldDiff
	for _, name := range sortedPolicyNames(importedMap) {
		ip := importedMap[name]
		lp, exists := localMap[name]
		if !exists {
			diffs = append(diffs, policyFieldDiffs(name, manifest.ActionsPolicy{}, ip, true)...)
			continue
		}
		diffs = append(diffs, policyFieldDiffs(name, lp, ip, false)...)
	}
	for _, name := range sortedPolicyNames(localMap) {
		if _, exists := importedMap[name]; !exists {
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("actions_policies.%s.settings", name),
				Old:   formatPolicySummary(localMap[name]),
				New:   nil,
			})
		}
	}
	return diffs
}

func sortedPolicyNames(m map[string]manifest.ActionsPolicy) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// policyFieldDiffs lists what differs between local and imported. For a
// policy that is new to the manifest (create), every field it has is listed.
func policyFieldDiffs(name string, local, imported manifest.ActionsPolicy, create bool) []FieldDiff {
	var diffs []FieldDiff
	field := func(f string) string { return fmt.Sprintf("actions_policies.%s.%s", name, f) }
	add := func(f string, old, new any) {
		diffs = append(diffs, FieldDiff{Field: field(f), Old: old, New: new})
	}

	if create {
		add("enforcement", nil, imported.Enforcement)
	} else if local.Enforcement != imported.Enforcement {
		add("enforcement", local.Enforcement, imported.Enforcement)
	}

	// A workflow_path the manifest leaves out is not compared, as plan does.
	var lw, iw manifest.ActionsPolicyWorkflowPath
	if local.WorkflowPath != nil {
		lw = *local.WorkflowPath
	}
	if imported.WorkflowPath != nil {
		iw = *imported.WorkflowPath
	}
	if (create || local.WorkflowPath != nil) && !stringSliceEqual(lw.Include, iw.Include) {
		add("workflow_path.include", oldList(create, lw.Include), iw.Include)
	}
	if (create || local.WorkflowPath != nil) && !stringSliceEqual(lw.Exclude, iw.Exclude) {
		add("workflow_path.exclude", oldList(create, lw.Exclude), iw.Exclude)
	}

	le, ie := local.Rules.RestrictActionEvents, imported.Rules.RestrictActionEvents
	switch {
	case ie != nil && (le == nil || !stringSliceEqual(le.AllowedEvents, ie.AllowedEvents)):
		var old any
		if le != nil {
			old = le.AllowedEvents
		}
		add("rules.restrict_action_events.allowed_events", old, ie.AllowedEvents)
	case ie == nil && le != nil:
		add("rules.restrict_action_events.allowed_events", le.AllowedEvents, nil)
	}

	la, ia := local.Rules.RestrictActionsActors, imported.Rules.RestrictActionsActors
	switch {
	case ia != nil && (la == nil || !sameActors(la.AllowedActors, ia.AllowedActors)):
		var old any
		if la != nil {
			old = formatActors(la.AllowedActors)
		}
		add("rules.restrict_actions_actors.allowed_actors", old, formatActors(ia.AllowedActors))
	case ia == nil && la != nil:
		add("rules.restrict_actions_actors.allowed_actors", formatActors(la.AllowedActors), nil)
	}

	return diffs
}

func oldList(create bool, list []string) any {
	if create {
		return nil
	}
	return list
}

// sameActors compares the actors as written, without regard to order.
func sameActors(a, b []manifest.ActionsPolicyActor) bool {
	if len(a) != len(b) {
		return false
	}
	count := make(map[manifest.ActionsPolicyActor]int, len(a))
	for _, x := range a {
		count[x]++
	}
	for _, x := range b {
		count[x]--
	}
	for _, n := range count {
		if n != 0 {
			return false
		}
	}
	return true
}

func formatActors(actors []manifest.ActionsPolicyActor) []string {
	out := make([]string, 0, len(actors))
	for _, a := range actors {
		switch {
		case a.User != "":
			out = append(out, "user:"+a.User)
		case a.Role != "":
			out = append(out, "role:"+a.Role)
		case a.CustomRole != "":
			out = append(out, "custom-role:"+a.CustomRole)
		case a.Team != "":
			out = append(out, "team:"+a.Team)
		case a.AI != "":
			out = append(out, "ai:"+a.AI)
		case a.Automation != "":
			out = append(out, "automation:"+a.Automation)
		default:
			out = append(out, fmt.Sprintf("%s:%d", a.Type, a.ID))
		}
	}
	return out
}

func formatPolicySummary(p manifest.ActionsPolicy) string {
	parts := []string{"enforcement: " + p.Enforcement}
	if p.Rules.RestrictActionsActors != nil {
		parts = append(parts, fmt.Sprintf("actors: %d", len(p.Rules.RestrictActionsActors.AllowedActors)))
	}
	if p.Rules.RestrictActionEvents != nil {
		parts = append(parts, fmt.Sprintf("events: %d", len(p.Rules.RestrictActionEvents.AllowedEvents)))
	}
	return p.Name + " (" + strings.Join(parts, ", ") + ")"
}

// minimalActionsPolicies returns only the policies that are new or different
// from the defaults'.
func minimalActionsPolicies(defaults, imported []manifest.ActionsPolicy) []manifest.ActionsPolicy {
	if len(imported) == 0 {
		return nil
	}
	defaultMap := make(map[string]manifest.ActionsPolicy, len(defaults))
	for _, p := range defaults {
		defaultMap[p.Name] = p
	}
	var result []manifest.ActionsPolicy
	for _, p := range imported {
		if dp, ok := defaultMap[p.Name]; !ok || len(policyFieldDiffs(p.Name, dp, p, false)) > 0 {
			result = append(result, p)
		}
	}
	return result
}
