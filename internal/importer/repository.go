package importer

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/repository"
	"github.com/babarot/gh-infra/internal/yamledit"

	"github.com/babarot/go-yaml/v2"
)

// DiffInput holds the inputs for planning a single repository's import.
type DiffInput struct {
	Repos         []*manifest.RepositoryDocument
	Imported      *manifest.Repository
	ManifestBytes map[string][]byte
	// Unread is what could not be read from GitHub (CurrentState.Unread):
	// the manifest's value is kept for it.
	Unread map[string]error
	// DisabledActions is what GitHub has of Actions while it is disabled,
	// which Imported leaves out; nil when it is enabled or could not be read.
	DisabledActions *manifest.Actions
	// PlanLeaves reports whether plan would leave the repository as it is
	// for a manifest that has only spec. It compares the rulesets and the
	// Actions policies, where what a manifest leaves out, or names in
	// another way than import does, is not a difference.
	PlanLeaves func(spec manifest.RepositorySpec) bool
}

// disabledActions returns DiffInput.DisabledActions.
func disabledActions(current *repository.CurrentState) *manifest.Actions {
	c := current.Actions
	if _, unread := current.Unread["actions"]; unread || c.Enabled {
		return nil
	}
	a := &manifest.Actions{
		Enabled:                manifest.Ptr(false),
		CanApprovePullRequests: manifest.Ptr(c.CanApprovePullRequests),
	}
	if c.WorkflowPermissions != "" {
		a.WorkflowPermissions = manifest.Ptr(c.WorkflowPermissions)
	}
	if c.ForkPRApproval != "" {
		a.ForkPRApproval = manifest.Ptr(c.ForkPRApproval)
	}
	if w := c.ForkPRWorkflows; w != nil {
		a.ForkPRWorkflows = &manifest.ForkPRWorkflows{
			RunWorkflowsFromForkPullRequests:  manifest.Ptr(w.RunWorkflowsFromForkPullRequests),
			SendWriteTokensToWorkflows:        manifest.Ptr(w.SendWriteTokensToWorkflows),
			SendSecretsAndVariables:           manifest.Ptr(w.SendSecretsAndVariables),
			RequireApprovalForForkPRWorkflows: manifest.Ptr(w.RequireApprovalForForkPRWorkflows),
		}
	}
	return a
}

// DiffRepository compares local Repository spec vs GitHub-imported spec,
// generates FieldDiffs for display, and patches the YAML via yamledit.
func DiffRepository(input DiffInput) (RepoResult, error) {
	if len(input.Repos) == 0 {
		return RepoResult{}, nil
	}

	plan := RepoResult{ManifestEdits: make(map[string][]byte)}

	for _, doc := range input.Repos {
		local := doc.Resource.Spec
		imported := input.Imported.Spec

		keepLocalOnly(&imported, local, input.Unread)

		fullName := doc.Resource.Metadata.FullName()
		for _, w := range unreadWarnings(input.Unread) {
			w.Target = fullName
			w.SourcePath = doc.SourcePath
			plan.Warnings = append(plan.Warnings, w)
		}

		diffs := compareSpecs(local, imported)
		if len(diffs) == 0 {
			continue
		}

		for i := range diffs {
			diffs[i].Target = fullName
			diffs[i].SourcePath = doc.SourcePath
		}
		data, ok := input.ManifestBytes[doc.SourcePath]
		if !ok {
			return plan, fmt.Errorf("no manifest bytes for %s", doc.SourcePath)
		}

		plan.addEdit(input.ManifestBytes, patchReadable(repositoryPatchInput{
			Data:     data,
			DocIndex: doc.DocIndex,
			BasePath: "$.spec",
			Diffs:    diffs,
			Desired:  imported,
		}))
	}

	return plan, nil
}

// keepLocalOnly copies into the imported spec what GitHub cannot return, from
// local, so that import does not report it as removed: secrets (their values
// cannot be read), label_sync (a local policy), ruleset parameters GitHub
// accepts but may not return, environment secrets, and every field that could
// not be read. Both DiffRepository and DiffRepositorySet use it, so a new field
// of this kind is added here once.
func keepLocalOnly(imported *manifest.RepositorySpec, local manifest.RepositorySpec, unread map[string]error) {
	imported.Secrets = local.Secrets
	imported.LabelSync = local.LabelSync
	imported.Rulesets = preserveUnreturnedRulesetParams(local.Rulesets, imported.Rulesets)
	imported.Environments, imported.EnvironmentsSet = importedEnvironments(local, *imported)
	keepUnread(imported, local, unread)
}

// preserveUnreturnedRulesetParams carries local ruleset parameters over to
// the imported rulesets when GitHub accepted them but does not return them.
// GitHub may omit update_allows_fetch_and_merge from responses (e.g. on
// user-owned repositories); without this, import would rewrite the manifest
// and drop the local value. It returns a copy and does not modify imported.
func preserveUnreturnedRulesetParams(local, imported []manifest.Ruleset) []manifest.Ruleset {
	if len(local) == 0 || len(imported) == 0 {
		return imported
	}
	localByName := make(map[string]manifest.Ruleset, len(local))
	for _, rs := range local {
		localByName[rs.Name] = rs
	}
	result := slices.Clone(imported)
	for i, irs := range result {
		lrs, ok := localByName[irs.Name]
		if !ok {
			continue
		}
		keepRemovalForms(&result[i], lrs)
		keepMergeMethodsOrder(&result[i], lrs)
		keepOnCreateLeftOut(&result[i], lrs)
		if lrs.Rules.Update == nil || lrs.Rules.Update.AllowsFetchAndMerge == nil {
			continue
		}
		if enabled := lrs.Rules.Update.IsEnabled(); enabled == nil || !*enabled {
			continue
		}
		if irs.Rules.Update == nil || irs.Rules.Update.AllowsFetchAndMerge != nil {
			continue
		}
		update := *irs.Rules.Update
		update.AllowsFetchAndMerge = lrs.Rules.Update.AllowsFetchAndMerge
		result[i].Rules.Update = &update
	}
	return result
}

// keepRemovalForms keeps the local forms that say "this is absent" when
// GitHub matches them: `pull_request: false`, `required_status_checks:
// false`, and `bypass_actors: []`. GitHub returns nothing for these, so
// without this import would see a difference on every run and drop them
// from the manifest.
func keepRemovalForms(imported *manifest.Ruleset, local manifest.Ruleset) {
	if local.Rules.PullRequestDisabled() && imported.Rules.PullRequest == nil {
		imported.Rules.PullRequest = &manifest.RulesetPullRequest{Disabled: true}
	}
	if local.Rules.StatusChecksDisabled() && imported.Rules.RequiredStatusChecks == nil {
		imported.Rules.RequiredStatusChecks = &manifest.RulesetStatusChecks{Disabled: true}
	}
	if local.BypassActorsSet && len(local.BypassActors) == 0 && len(imported.BypassActors) == 0 {
		imported.BypassActorsSet = true
	}
}

// keepMergeMethodsOrder keeps the manifest's allowed_merge_methods when
// GitHub has the same methods in another order, since they are a set; without
// this import would rewrite the list on every run.
func keepMergeMethodsOrder(imported *manifest.Ruleset, local manifest.Ruleset) {
	if !local.Rules.PullRequestEnabled() || !imported.Rules.PullRequestEnabled() {
		return
	}
	lm, im := local.Rules.PullRequest.AllowedMergeMethods, imported.Rules.PullRequest.AllowedMergeMethods
	if lm == nil || slices.Equal(lm, im) || !stringSliceEqual(lm, im) {
		return
	}
	pr := *imported.Rules.PullRequest
	pr.AllowedMergeMethods = lm
	imported.Rules.PullRequest = &pr
}

// keepOnCreateLeftOut leaves do_not_enforce_on_create out when the manifest
// does and GitHub has it off, its default; without this import would add it
// to a manifest that already matches GitHub.
func keepOnCreateLeftOut(imported *manifest.Ruleset, local manifest.Ruleset) {
	if !local.Rules.StatusChecksEnabled() || !imported.Rules.StatusChecksEnabled() {
		return
	}
	onCreate := imported.Rules.RequiredStatusChecks.DoNotEnforceOnCreate
	if local.Rules.RequiredStatusChecks.DoNotEnforceOnCreate != nil || onCreate == nil || *onCreate {
		return
	}
	sc := *imported.Rules.RequiredStatusChecks
	sc.DoNotEnforceOnCreate = nil
	imported.Rules.RequiredStatusChecks = &sc
}

// DiffRepositorySet compares a RepositorySet-derived repo, computing the
// minimal override relative to defaults, and patches $.repositories[N].spec.
func DiffRepositorySet(input DiffInput) (RepoResult, error) {
	if len(input.Repos) == 0 {
		return RepoResult{}, nil
	}

	plan := RepoResult{ManifestEdits: make(map[string][]byte)}

	for _, doc := range input.Repos {
		if !doc.FromSet {
			continue
		}
		// A set without defaults applies its entries as written.
		var defaults manifest.RepositorySpec
		if doc.DefaultsSpec != nil {
			defaults = doc.DefaultsSpec.Spec
		}

		imported := input.Imported.Spec
		if imported.Actions == nil {
			imported.Actions = input.DisabledActions
		}
		// Against the merged spec, so that the entry's override is computed
		// back to what it is for what GitHub does not return.
		keepLocalOnly(&imported, doc.Resource.Spec, input.Unread)

		var entrySpec manifest.RepositorySpec
		if doc.OriginalEntrySpec != nil {
			entrySpec = *doc.OriginalEntrySpec
		}
		leaves := input.PlanLeaves
		if entrySpec.RulesetsSet && len(entrySpec.Rulesets) == 0 {
			leaves = leavesOptedOut(leaves, input.Unread)
		}
		newOverride := minimalOverride(defaults, entrySpec, imported, leaves)
		// The override of a list that differs from the defaults is the whole
		// merged list, so what could not be read is set back to the entry's
		// own: the entry is left as it is.
		keepUnread(&newOverride, entrySpec, input.Unread)
		unfilled := keepFilledVariables(&newOverride, entrySpec, defaults)
		// The merged spec put in place of what could not be read has every
		// default item (or none, with []), so it adds no missing-defaults
		// warning.
		missing := keepOptOuts(&newOverride, entrySpec, defaults, imported, missingDefaultsWarnings(defaults, imported))
		diffs := compareOverrides(defaults, entrySpec, newOverride)

		fullName := doc.Resource.Metadata.FullName()
		warnings := append(unreadWarnings(input.Unread), missing...)
		warnings = append(warnings, unfilled...)
		for _, w := range warnings {
			w.Target = fullName
			w.SourcePath = doc.SourcePath
			plan.Warnings = append(plan.Warnings, w)
		}

		if len(diffs) == 0 {
			continue
		}

		for i := range diffs {
			diffs[i].Target = fullName
			diffs[i].SourcePath = doc.SourcePath
		}
		yamlPath := fmt.Sprintf("$.repositories[%d].spec", doc.SetEntryIndex)

		data, ok := input.ManifestBytes[doc.SourcePath]
		if !ok {
			return plan, fmt.Errorf("no manifest bytes for %s", doc.SourcePath)
		}
		patch := repositoryPatchInput{
			Data:     data,
			DocIndex: doc.DocIndex,
			BasePath: yamlPath,
			Diffs:    diffs,
			Desired:  newOverride,
			InSet:    true,
		}
		if exists, err := repositorySetEntrySpecExists(data, doc.DocIndex, doc.SetEntryIndex); err == nil && !exists {
			entryPath := fmt.Sprintf("$.repositories[%d]", doc.SetEntryIndex)
			if updated, err := mergeNewSpec(data, doc.DocIndex, entryPath, newOverride); err == nil && manifest.CheckRepositories(updated, doc.DocIndex) == nil {
				plan.addEdit(input.ManifestBytes, patchedSpec{data: updated, written: diffs})
				continue
			}
			// The settings are written one at a time into an empty spec.
			if updated, err := yamledit.Merge(data, doc.DocIndex, entryPath, map[string]any{"spec": map[string]any{}}); err == nil {
				patch.Data = updated
			}
		}
		plan.addEdit(input.ManifestBytes, patchReadable(patch))
	}

	return plan, nil
}

// keepFilledVariables sets the variables or environments of override back to
// the entry's when override leaves a variable empty that is empty in the
// defaults: the merged value cannot be empty, so the manifest would not be
// valid. It returns a warning for each it set back.
func keepFilledVariables(override *manifest.RepositorySpec, entry, defaults manifest.RepositorySpec) []RepoWarning {
	var warnings []RepoWarning
	warn := func(field, variable string) {
		warnings = append(warnings, RepoWarning{
			Field:   field,
			Message: fmt.Sprintf("could not be written (%s is empty in the defaults, so the entry has to set it); left as in the manifest", variable),
		})
	}
	if name, ok := unfilledVariable(defaults.Variables, override.Variables, override.VariablesSet); ok {
		override.Variables, override.VariablesSet = entry.Variables, entry.VariablesSet
		warn("variables", name)
	}
	if override.EnvironmentsSet && len(override.Environments) == 0 {
		return warnings // no environment of the defaults is left
	}
	for _, d := range defaults.Environments {
		var e manifest.Environment
		if i := slices.IndexFunc(override.Environments, func(e manifest.Environment) bool { return strings.EqualFold(e.Name, d.Name) }); i >= 0 {
			e = override.Environments[i]
		}
		if name, ok := unfilledVariable(d.Variables, e.Variables, e.VariablesSet); ok {
			override.Environments, override.EnvironmentsSet = entry.Environments, entry.EnvironmentsSet
			warn("environments", d.Name+"."+name)
			break
		}
	}
	return warnings
}

// unfilledVariable returns a variable that is empty in defaults and that an
// override leaves so. set is whether the override has the list: [] drops the
// defaults' variables.
func unfilledVariable(defaults, override []manifest.Variable, set bool) (string, bool) {
	if set && len(override) == 0 {
		return "", false
	}
	for _, d := range defaults {
		if d.Value == "" && !slices.ContainsFunc(override, func(v manifest.Variable) bool { return v.Name == d.Name }) {
			return d.Name, true
		}
	}
	return "", false
}

// patchedSpec is a manifest with the diffs that could be written into it,
// and those that could not.
type patchedSpec struct {
	data      []byte
	written   []FieldDiff
	unwritten []RepoWarning
}

func (p *RepoResult) addEdit(manifests map[string][]byte, e patchedSpec) {
	p.Warnings = append(p.Warnings, e.unwritten...)
	if len(e.written) == 0 {
		return
	}
	p.Diffs = append(p.Diffs, e.written...)
	path := e.written[0].SourcePath
	manifests[path] = e.data
	p.ManifestEdits[path] = e.data
}

// patchReadable writes the diffs. When they cannot all be written so that
// the manifest reads back as meant and is valid, it writes each setting on
// its own and leaves out the ones that cannot.
func patchReadable(input repositoryPatchInput) patchedSpec {
	if data, err := patchValid(input); err == nil {
		return patchedSpec{data: data, written: input.Diffs}
	}
	result := patchedSpec{data: input.Data}
	left := groupBySetting(input.Diffs)
	for {
		var refused [][]FieldDiff
		var reasons []error
		for _, diffs := range left {
			one := input
			one.Data, one.Diffs = result.data, diffs
			data, err := patchValid(one)
			if err != nil {
				refused, reasons = append(refused, diffs), append(reasons, err)
				continue
			}
			result.data = data
			result.written = append(result.written, diffs...)
		}
		// What was written can make room for the rest, as when it removed
		// the alias of a value, or a setting that another one rules out.
		if len(refused) > 0 && len(refused) < len(left) {
			left = refused
			continue
		}
		for i, diffs := range refused {
			result.unwritten = append(result.unwritten, RepoWarning{
				Target:     diffs[0].Target,
				SourcePath: diffs[0].SourcePath,
				Field:      settingOf(diffs[0]),
				Message:    fmt.Sprintf("could not be written (%s); left as in the manifest", editReason(reasons[i])),
			})
		}
		return result
	}
}

// patchValid is patchRepositorySpec, and for a RepositorySet an error too when
// the manifest parser refuses the result: a setting can be ruled out by
// another one that the defaults give and an entry cannot drop.
func patchValid(input repositoryPatchInput) ([]byte, error) {
	data, err := patchRepositorySpec(input)
	if err != nil || !input.InSet {
		return data, err
	}
	if err := manifest.CheckRepositories(data, input.DocIndex); err != nil {
		return nil, invalidError{err: err, target: input.Diffs[0].Target}
	}
	return data, nil
}

// invalidError is why the manifest parser refuses an edited manifest.
type invalidError struct {
	err    error
	target string // owner/repo
}

func (e invalidError) Error() string {
	_, name, _ := strings.Cut(e.target, "/")
	reason := strings.TrimPrefix(e.err.Error(), name+": ")
	reason, _, _ = strings.Cut(reason, " (") // how to fix it by hand
	return "the manifest would not be valid: " + reason
}

func (e invalidError) Unwrap() error { return e.err }

// settingOf is the key of spec a diff belongs to.
func settingOf(d FieldDiff) string {
	setting, _, _ := strings.Cut(d.Field, ".")
	return setting
}

// groupBySetting groups diffs by setting, in the order they come.
func groupBySetting(diffs []FieldDiff) [][]FieldDiff {
	var groups [][]FieldDiff
	at := map[string]int{}
	for _, d := range diffs {
		setting := settingOf(d)
		i, ok := at[setting]
		if !ok {
			i = len(groups)
			at[setting] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], d)
	}
	return groups
}

// editReason is why an edit was not made, in one line.
func editReason(err error) string {
	if e, ok := errors.AsType[*yamledit.EditError](err); ok {
		return e.Reason
	}
	line, _, _ := strings.Cut(err.Error(), "\n")
	return strings.TrimPrefix(line, "yamledit: ")
}

// mergeNewSpec writes spec as the entry's new spec. Marshaling the struct
// drops empty collections (omitempty), so the ones spec sets to [] are
// merged in afterwards.
func mergeNewSpec(data []byte, docIndex int, entryPath string, spec manifest.RepositorySpec) ([]byte, error) {
	var empty yaml.MapSlice
	for _, desc := range repositoryFieldDescriptors {
		if desc.isSet == nil || !desc.isSet(spec) {
			continue
		}
		var n int
		if desc.kind == fieldStringSlice {
			n = len(desc.sliceVal(spec))
		} else {
			n = reflect.ValueOf(desc.valueVal(spec)).Len()
		}
		if n == 0 {
			empty = append(empty, yaml.MapItem{Key: desc.key, Value: []any{}})
		}
	}

	patterns := patternsFromSelectedActions(spec.Actions)
	noPatterns := patterns != nil && len(patterns) == 0
	if len(empty) == 0 && !noPatterns {
		return yamledit.Merge(data, docIndex, entryPath, map[string]any{"spec": spec})
	}
	// Merging an empty struct would write "spec: {}" in flow style.
	b, err := yaml.Marshal(spec)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(b)) == "{}" {
		return yamledit.Merge(data, docIndex, entryPath, map[string]any{"spec": empty})
	}
	if data, err = yamledit.Merge(data, docIndex, entryPath, map[string]any{"spec": spec}); err != nil {
		return nil, err
	}
	if noPatterns {
		data, err = yamledit.Merge(data, docIndex, entryPath+".spec.actions.selected_actions", map[string]any{"patterns_allowed": []string{}})
		if err != nil || len(empty) == 0 {
			return data, err
		}
	}
	return yamledit.Merge(data, docIndex, entryPath+".spec", empty)
}

func repositorySetEntrySpecExists(data []byte, docIndex, entryIndex int) (bool, error) {
	specPath := fmt.Sprintf("$.repositories[%d].spec", entryIndex)
	return yamledit.Exists(data, docIndex, specPath)
}

type repositoryPatchInput struct {
	Data     []byte
	DocIndex int
	BasePath string
	Diffs    []FieldDiff
	Desired  manifest.RepositorySpec
	InSet    bool // the spec is a RepositorySet entry's, merged over defaults
}

func patchRepositorySpec(input repositoryPatchInput) ([]byte, error) {
	plan := newRepositoryPatchPlan(input.BasePath)
	plan.inSet = input.InSet
	for _, diff := range input.Diffs {
		applyRepositoryDescriptor(plan, diff.Field, input.Desired)
		// An empty patterns_allowed left behind has no diff of its own.
		if input.InSet && settingOf(diff) == "actions" && (input.Desired.Actions == nil || input.Desired.Actions.SelectedActions == nil) {
			plan.deletes = append(plan.deletes, input.BasePath+".actions.selected_actions")
		}
	}

	data := input.Data
	var err error
	if len(plan.rootMerge) > 0 {
		data, err = yamledit.Merge(data, input.DocIndex, input.BasePath, plan.rootMerge)
		if err != nil {
			return nil, err
		}
	}
	if len(plan.selectedActionsMerge) > 0 {
		if plan.nestedMerges["actions"] == nil {
			plan.nestedMerges["actions"] = map[string]any{}
		}
		plan.nestedMerges["actions"]["selected_actions"] = plan.selectedActionsMerge
	}
	if len(plan.forkPRWorkflowsMerge) > 0 {
		if plan.nestedMerges["actions"] == nil {
			plan.nestedMerges["actions"] = map[string]any{}
		}
		plan.nestedMerges["actions"]["fork_pr_workflows"] = plan.forkPRWorkflowsMerge
	}
	for _, nestedKey := range repositoryNestedMergeOrder {
		fields := plan.nestedMerges[nestedKey]
		if len(fields) == 0 {
			continue
		}
		data, err = mergeNestedObject(data, input.DocIndex, input.BasePath, nestedKey, fields)
		if err != nil {
			return nil, err
		}
	}
	for _, path := range plan.deletes {
		data, err = yamledit.Delete(data, input.DocIndex, path)
		if err != nil {
			return nil, err
		}
	}
	return data, nil
}

type fieldKind int

const (
	fieldString fieldKind = iota
	fieldBool
	fieldStringSlice
	fieldCollection
)

type repositoryFieldDescriptor struct {
	diffField string
	key       string
	parentKey string
	kind      fieldKind
	stringVal func(spec manifest.RepositorySpec) *string
	boolVal   func(spec manifest.RepositorySpec) *bool
	sliceVal  func(spec manifest.RepositorySpec) []string
	valueVal  func(spec manifest.RepositorySpec) any
	// isSet reports the collection's Set flag: an empty collection that is
	// set is written as [] instead of removing the key.
	isSet  func(spec manifest.RepositorySpec) bool
	prefix string
}

type repositoryPatchPlan struct {
	basePath             string
	rootMerge            map[string]any
	nestedMerges         map[string]map[string]any
	selectedActionsMerge map[string]any
	forkPRWorkflowsMerge map[string]any
	deletes              []string
	inSet                bool
}

var repositoryNestedMergeOrder = []string{"features", "merge_strategy", "actions", "security", "pages"}

var repositoryFieldDescriptors = []repositoryFieldDescriptor{
	{
		diffField: "description",
		key:       "description",
		kind:      fieldString,
		stringVal: func(spec manifest.RepositorySpec) *string {
			return spec.Description
		},
	},
	{
		diffField: "homepage",
		key:       "homepage",
		kind:      fieldString,
		stringVal: func(spec manifest.RepositorySpec) *string {
			return spec.Homepage
		},
	},
	{
		diffField: "visibility",
		key:       "visibility",
		kind:      fieldString,
		stringVal: func(spec manifest.RepositorySpec) *string {
			return spec.Visibility
		},
	},
	{
		diffField: "archived",
		key:       "archived",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return spec.Archived
		},
	},
	{
		diffField: "release_immutability",
		key:       "release_immutability",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return spec.ReleaseImmutability
		},
	},
	{
		diffField: "security.vulnerability_alerts",
		parentKey: "security",
		key:       "vulnerability_alerts",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromSecurity(spec.Security, "vulnerability_alerts")
		},
	},
	{
		diffField: "security.automated_security_fixes",
		parentKey: "security",
		key:       "automated_security_fixes",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromSecurity(spec.Security, "automated_security_fixes")
		},
	},
	{
		diffField: "security.private_vulnerability_reporting",
		parentKey: "security",
		key:       "private_vulnerability_reporting",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromSecurity(spec.Security, "private_vulnerability_reporting")
		},
	},
	{
		diffField: "security.secret_scanning",
		parentKey: "security",
		key:       "secret_scanning",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromSecurity(spec.Security, "secret_scanning")
		},
	},
	{
		diffField: "security.secret_scanning_push_protection",
		parentKey: "security",
		key:       "secret_scanning_push_protection",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromSecurity(spec.Security, "secret_scanning_push_protection")
		},
	},
	{
		diffField: "security.code_scanning_default_setup",
		parentKey: "security",
		key:       "code_scanning_default_setup",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromSecurity(spec.Security, "code_scanning_default_setup")
		},
	},
	{
		diffField: "topics",
		key:       "topics",
		kind:      fieldStringSlice,
		sliceVal: func(spec manifest.RepositorySpec) []string {
			return spec.Topics
		},
		isSet: func(spec manifest.RepositorySpec) bool { return spec.TopicsSet },
	},
	{
		diffField: "features.issues",
		parentKey: "features",
		key:       "issues",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromFeatures(spec.Features, "issues")
		},
	},
	{
		diffField: "features.projects",
		parentKey: "features",
		key:       "projects",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromFeatures(spec.Features, "projects")
		},
	},
	{
		diffField: "features.wiki",
		parentKey: "features",
		key:       "wiki",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromFeatures(spec.Features, "wiki")
		},
	},
	{
		diffField: "features.discussions",
		parentKey: "features",
		key:       "discussions",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromFeatures(spec.Features, "discussions")
		},
	},
	{
		diffField: "merge_strategy.allow_merge_commit",
		parentKey: "merge_strategy",
		key:       "allow_merge_commit",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromMergeStrategy(spec.MergeStrategy, "allow_merge_commit")
		},
	},
	{
		diffField: "merge_strategy.allow_squash_merge",
		parentKey: "merge_strategy",
		key:       "allow_squash_merge",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromMergeStrategy(spec.MergeStrategy, "allow_squash_merge")
		},
	},
	{
		diffField: "merge_strategy.allow_rebase_merge",
		parentKey: "merge_strategy",
		key:       "allow_rebase_merge",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromMergeStrategy(spec.MergeStrategy, "allow_rebase_merge")
		},
	},
	{
		diffField: "merge_strategy.allow_auto_merge",
		parentKey: "merge_strategy",
		key:       "allow_auto_merge",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromMergeStrategy(spec.MergeStrategy, "allow_auto_merge")
		},
	},
	{
		diffField: "merge_strategy.allow_update_branch",
		parentKey: "merge_strategy",
		key:       "allow_update_branch",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromMergeStrategy(spec.MergeStrategy, "allow_update_branch")
		},
	},
	{
		diffField: "merge_strategy.auto_delete_head_branches",
		parentKey: "merge_strategy",
		key:       "auto_delete_head_branches",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromMergeStrategy(spec.MergeStrategy, "auto_delete_head_branches")
		},
	},
	{
		diffField: "merge_strategy.squash_merge_commit_title",
		parentKey: "merge_strategy",
		key:       "squash_merge_commit_title",
		kind:      fieldString,
		stringVal: func(spec manifest.RepositorySpec) *string {
			return stringPtrFromMergeStrategy(spec.MergeStrategy, "squash_merge_commit_title")
		},
	},
	{
		diffField: "merge_strategy.squash_merge_commit_message",
		parentKey: "merge_strategy",
		key:       "squash_merge_commit_message",
		kind:      fieldString,
		stringVal: func(spec manifest.RepositorySpec) *string {
			return stringPtrFromMergeStrategy(spec.MergeStrategy, "squash_merge_commit_message")
		},
	},
	{
		diffField: "merge_strategy.merge_commit_title",
		parentKey: "merge_strategy",
		key:       "merge_commit_title",
		kind:      fieldString,
		stringVal: func(spec manifest.RepositorySpec) *string {
			return stringPtrFromMergeStrategy(spec.MergeStrategy, "merge_commit_title")
		},
	},
	{
		diffField: "merge_strategy.merge_commit_message",
		parentKey: "merge_strategy",
		key:       "merge_commit_message",
		kind:      fieldString,
		stringVal: func(spec manifest.RepositorySpec) *string {
			return stringPtrFromMergeStrategy(spec.MergeStrategy, "merge_commit_message")
		},
	},
	{
		diffField: "actions.enabled",
		parentKey: "actions",
		key:       "enabled",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromActions(spec.Actions, "enabled")
		},
	},
	{
		diffField: "actions.allowed_actions",
		parentKey: "actions",
		key:       "allowed_actions",
		kind:      fieldString,
		stringVal: func(spec manifest.RepositorySpec) *string {
			return stringPtrFromActions(spec.Actions, "allowed_actions")
		},
	},
	{
		diffField: "actions.sha_pinning_required",
		parentKey: "actions",
		key:       "sha_pinning_required",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromActions(spec.Actions, "sha_pinning_required")
		},
	},
	{
		diffField: "actions.workflow_permissions",
		parentKey: "actions",
		key:       "workflow_permissions",
		kind:      fieldString,
		stringVal: func(spec manifest.RepositorySpec) *string {
			return stringPtrFromActions(spec.Actions, "workflow_permissions")
		},
	},
	{
		diffField: "actions.can_approve_pull_requests",
		parentKey: "actions",
		key:       "can_approve_pull_requests",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromActions(spec.Actions, "can_approve_pull_requests")
		},
	},
	{
		diffField: "actions.fork_pr_approval",
		parentKey: "actions",
		key:       "fork_pr_approval",
		kind:      fieldString,
		stringVal: func(spec manifest.RepositorySpec) *string {
			return stringPtrFromActions(spec.Actions, "fork_pr_approval")
		},
	},
	{
		diffField: "actions.fork_pr_workflows.run_workflows_from_fork_pull_requests",
		parentKey: "actions.fork_pr_workflows",
		key:       "run_workflows_from_fork_pull_requests",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromForkPRWorkflows(spec.Actions, "run_workflows_from_fork_pull_requests")
		},
	},
	{
		diffField: "actions.fork_pr_workflows.send_write_tokens_to_workflows",
		parentKey: "actions.fork_pr_workflows",
		key:       "send_write_tokens_to_workflows",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromForkPRWorkflows(spec.Actions, "send_write_tokens_to_workflows")
		},
	},
	{
		diffField: "actions.fork_pr_workflows.send_secrets_and_variables",
		parentKey: "actions.fork_pr_workflows",
		key:       "send_secrets_and_variables",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromForkPRWorkflows(spec.Actions, "send_secrets_and_variables")
		},
	},
	{
		diffField: "actions.fork_pr_workflows.require_approval_for_fork_pr_workflows",
		parentKey: "actions.fork_pr_workflows",
		key:       "require_approval_for_fork_pr_workflows",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromForkPRWorkflows(spec.Actions, "require_approval_for_fork_pr_workflows")
		},
	},
	{
		diffField: "actions.selected_actions.github_owned_allowed",
		parentKey: "actions.selected_actions",
		key:       "github_owned_allowed",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromSelectedActions(spec.Actions, "github_owned_allowed")
		},
	},
	{
		diffField: "actions.selected_actions.verified_allowed",
		parentKey: "actions.selected_actions",
		key:       "verified_allowed",
		kind:      fieldBool,
		boolVal: func(spec manifest.RepositorySpec) *bool {
			return boolPtrFromSelectedActions(spec.Actions, "verified_allowed")
		},
	},
	{
		diffField: "actions.selected_actions.patterns_allowed",
		parentKey: "actions.selected_actions",
		key:       "patterns_allowed",
		kind:      fieldStringSlice,
		sliceVal: func(spec manifest.RepositorySpec) []string {
			return patternsFromSelectedActions(spec.Actions)
		},
	},
	{
		prefix: "branch_protection.",
		key:    "branch_protection",
		kind:   fieldCollection,
		valueVal: func(spec manifest.RepositorySpec) any {
			return spec.BranchProtection
		},
		isSet: func(spec manifest.RepositorySpec) bool { return spec.BranchProtectionSet },
	},
	{
		prefix: "rulesets.",
		key:    "rulesets",
		kind:   fieldCollection,
		valueVal: func(spec manifest.RepositorySpec) any {
			return spec.Rulesets
		},
		isSet: func(spec manifest.RepositorySpec) bool { return spec.RulesetsSet },
	},
	{
		prefix: "actions_policies.",
		key:    "actions_policies",
		kind:   fieldCollection,
		valueVal: func(spec manifest.RepositorySpec) any {
			return spec.ActionsPolicies
		},
		isSet: func(spec manifest.RepositorySpec) bool { return spec.ActionsPoliciesSet },
	},
	{
		prefix: "variables.",
		key:    "variables",
		kind:   fieldCollection,
		valueVal: func(spec manifest.RepositorySpec) any {
			return spec.Variables
		},
		isSet: func(spec manifest.RepositorySpec) bool { return spec.VariablesSet },
	},
	{
		prefix: "environments.",
		key:    "environments",
		kind:   fieldCollection,
		valueVal: func(spec manifest.RepositorySpec) any {
			return spec.Environments
		},
		isSet: func(spec manifest.RepositorySpec) bool { return spec.EnvironmentsSet },
	},
	{
		prefix: "labels.",
		key:    "labels",
		kind:   fieldCollection,
		valueVal: func(spec manifest.RepositorySpec) any {
			return spec.Labels
		},
		isSet: func(spec manifest.RepositorySpec) bool { return spec.LabelsSet },
	},
	{
		prefix: "autolinks.",
		key:    "autolinks",
		kind:   fieldCollection,
		valueVal: func(spec manifest.RepositorySpec) any {
			return spec.Autolinks
		},
		isSet: func(spec manifest.RepositorySpec) bool { return spec.AutolinksSet },
	},
	{
		prefix: "milestones.",
		key:    "milestones",
		kind:   fieldCollection,
		valueVal: func(spec manifest.RepositorySpec) any {
			return spec.Milestones
		},
		isSet: func(spec manifest.RepositorySpec) bool { return spec.MilestonesSet },
	},
}

func newRepositoryPatchPlan(basePath string) *repositoryPatchPlan {
	return &repositoryPatchPlan{
		basePath:             basePath,
		rootMerge:            map[string]any{},
		nestedMerges:         map[string]map[string]any{},
		selectedActionsMerge: map[string]any{},
		forkPRWorkflowsMerge: map[string]any{},
	}
}

func applyRepositoryDescriptor(plan *repositoryPatchPlan, field string, desired manifest.RepositorySpec) {
	// pull_requests is patched as a whole object to avoid scalar/map type
	// conflicts (e.g. pull_requests: true → pull_requests: {enabled: true, creation: ...}).
	if strings.HasPrefix(field, "features.pull_requests") {
		if desired.Features != nil && desired.Features.PullRequests != nil {
			if plan.nestedMerges["features"] == nil {
				plan.nestedMerges["features"] = map[string]any{}
			}
			plan.nestedMerges["features"]["pull_requests"] = desired.Features.PullRequests
		} else if path := plan.basePath + ".features.pull_requests"; !slices.Contains(plan.deletes, path) {
			plan.deletes = append(plan.deletes, path)
		}
		return
	}
	if field == "pages" || strings.HasPrefix(field, "pages.") {
		applyPagesDescriptor(plan, field, desired.Pages)
		return
	}
	for _, desc := range repositoryFieldDescriptors {
		if desc.matches(field) {
			desc.apply(plan, desired)
			return
		}
	}
}

// applyPagesDescriptor writes the Pages site: as a whole when the manifest
// has none or GitHub has none, otherwise the field that differs.
func applyPagesDescriptor(plan *repositoryPatchPlan, field string, desired *manifest.Pages) {
	pagesPath := plan.basePath + ".pages"
	del := func(path string) {
		if !slices.Contains(plan.deletes, path) {
			plan.deletes = append(plan.deletes, path)
		}
	}
	if desired == nil {
		del(pagesPath)
		return
	}
	if field == "pages" {
		plan.rootMerge["pages"] = desired
		return
	}
	merge := func(key string, v any) {
		if plan.nestedMerges["pages"] == nil {
			plan.nestedMerges["pages"] = map[string]any{}
		}
		plan.nestedMerges["pages"][key] = v
	}
	switch strings.TrimPrefix(field, "pages.") {
	case "build_type":
		if desired.BuildType == nil {
			del(pagesPath + ".build_type")
		} else {
			merge("build_type", *desired.BuildType)
		}
	case "source":
		if desired.Source == nil {
			del(pagesPath + ".source")
		} else {
			merge("source", map[string]any{"branch": desired.Source.Branch, "path": desired.Source.SourcePath()})
		}
	case "cname":
		if desired.CNAME == nil {
			del(pagesPath + ".cname")
		} else {
			merge("cname", *desired.CNAME)
		}
	case "https_enforced":
		if desired.HTTPSEnforced == nil {
			del(pagesPath + ".https_enforced")
		} else {
			merge("https_enforced", *desired.HTTPSEnforced)
		}
	}
}

func (d repositoryFieldDescriptor) matches(field string) bool {
	if d.diffField != "" {
		return d.diffField == field
	}
	// A collection as a whole (e.g. "labels: (defaults) -> []") or one item.
	return field == d.key || isPrefixedField(field, d.prefix)
}

func (d repositoryFieldDescriptor) apply(plan *repositoryPatchPlan, spec manifest.RepositorySpec) {
	switch d.kind {
	case fieldString:
		applyStringDescriptor(plan, d, d.stringVal(spec))
	case fieldBool:
		applyBoolDescriptor(plan, d, d.boolVal(spec))
	case fieldStringSlice:
		if d.isSet != nil && d.isSet(spec) && len(d.sliceVal(spec)) == 0 {
			plan.mergeTarget(d)[d.key] = []string{}
			return
		}
		applyStringSliceDescriptor(plan, d, d.sliceVal(spec))
	case fieldCollection:
		applyCollectionDescriptor(plan, d, d.valueVal(spec), d.isSet != nil && d.isSet(spec))
	}
}

func applyStringDescriptor(plan *repositoryPatchPlan, desc repositoryFieldDescriptor, value *string) {
	if value == nil {
		plan.deletes = append(plan.deletes, plan.pathFor(desc))
		return
	}
	plan.mergeTarget(desc)[desc.key] = *value
}

func applyBoolDescriptor(plan *repositoryPatchPlan, desc repositoryFieldDescriptor, value *bool) {
	if value == nil {
		plan.deletes = append(plan.deletes, plan.pathFor(desc))
		return
	}
	plan.mergeTarget(desc)[desc.key] = *value
}

func applyStringSliceDescriptor(plan *repositoryPatchPlan, desc repositoryFieldDescriptor, value []string) {
	// An entry without the list takes the defaults', so [] is written there.
	if len(value) == 0 && (value == nil || !plan.inSet) {
		plan.deletes = append(plan.deletes, plan.pathFor(desc))
		return
	}
	plan.mergeTarget(desc)[desc.key] = value
}

func applyCollectionDescriptor(plan *repositoryPatchPlan, desc repositoryFieldDescriptor, value any, set bool) {
	if reflect.ValueOf(value).Len() == 0 {
		if set {
			plan.rootMerge[desc.key] = []any{}
			return
		}
		plan.deletes = append(plan.deletes, plan.pathFor(desc))
		return
	}
	plan.rootMerge[desc.key] = value
}

func (p *repositoryPatchPlan) mergeTarget(desc repositoryFieldDescriptor) map[string]any {
	switch desc.parentKey {
	case "":
		return p.rootMerge
	case "actions.selected_actions":
		return p.selectedActionsMerge
	case "actions.fork_pr_workflows":
		return p.forkPRWorkflowsMerge
	default:
		if p.nestedMerges[desc.parentKey] == nil {
			p.nestedMerges[desc.parentKey] = map[string]any{}
		}
		return p.nestedMerges[desc.parentKey]
	}
}

func (p *repositoryPatchPlan) pathFor(desc repositoryFieldDescriptor) string {
	if desc.parentKey == "" {
		return p.basePath + "." + desc.key
	}
	return p.basePath + "." + desc.parentKey + "." + desc.key
}

func mergeNestedObject(data []byte, docIndex int, parentPath, key string, fields map[string]any) ([]byte, error) {
	childPath := parentPath + "." + key
	exists, err := yamledit.Exists(data, docIndex, childPath)
	if err != nil {
		return nil, err
	}
	if exists {
		return yamledit.Merge(data, docIndex, childPath, fields)
	}
	return yamledit.Merge(data, docIndex, parentPath, map[string]any{key: fields})
}

func isPrefixedField(field, prefix string) bool {
	return len(field) > len(prefix) && field[:len(prefix)] == prefix
}

func boolPtrFromSecurity(s *manifest.Security, field string) *bool {
	if s == nil {
		return nil
	}
	switch field {
	case "vulnerability_alerts":
		return s.VulnerabilityAlerts
	case "automated_security_fixes":
		return s.AutomatedSecurityFixes
	case "private_vulnerability_reporting":
		return s.PrivateVulnerabilityReporting
	case "secret_scanning":
		return s.SecretScanning
	case "secret_scanning_push_protection":
		return s.SecretScanningPushProtection
	case "code_scanning_default_setup":
		return s.CodeScanningDefaultSetup
	default:
		return nil
	}
}

func boolPtrFromFeatures(f *manifest.Features, field string) *bool {
	if f == nil {
		return nil
	}
	switch field {
	case "issues":
		return f.Issues
	case "projects":
		return f.Projects
	case "wiki":
		return f.Wiki
	case "discussions":
		return f.Discussions
	default:
		return nil
	}
}

func boolPtrFromMergeStrategy(m *manifest.MergeStrategy, field string) *bool {
	if m == nil {
		return nil
	}
	switch field {
	case "allow_merge_commit":
		return m.AllowMergeCommit
	case "allow_squash_merge":
		return m.AllowSquashMerge
	case "allow_rebase_merge":
		return m.AllowRebaseMerge
	case "allow_auto_merge":
		return m.AllowAutoMerge
	case "allow_update_branch":
		return m.AllowUpdateBranch
	case "auto_delete_head_branches":
		return m.AutoDeleteHeadBranches
	default:
		return nil
	}
}

func stringPtrFromMergeStrategy(m *manifest.MergeStrategy, field string) *string {
	if m == nil {
		return nil
	}
	switch field {
	case "squash_merge_commit_title":
		return m.SquashMergeCommitTitle
	case "squash_merge_commit_message":
		return m.SquashMergeCommitMessage
	case "merge_commit_title":
		return m.MergeCommitTitle
	case "merge_commit_message":
		return m.MergeCommitMessage
	default:
		return nil
	}
}

func boolPtrFromActions(a *manifest.Actions, field string) *bool {
	if a == nil {
		return nil
	}
	switch field {
	case "enabled":
		return a.Enabled
	case "sha_pinning_required":
		return a.SHAPinningRequired
	case "can_approve_pull_requests":
		return a.CanApprovePullRequests
	default:
		return nil
	}
}

func stringPtrFromActions(a *manifest.Actions, field string) *string {
	if a == nil {
		return nil
	}
	switch field {
	case "allowed_actions":
		return a.AllowedActions
	case "workflow_permissions":
		return a.WorkflowPermissions
	case "fork_pr_approval":
		return a.ForkPRApproval
	default:
		return nil
	}
}

func boolPtrFromSelectedActions(a *manifest.Actions, field string) *bool {
	if a == nil || a.SelectedActions == nil {
		return nil
	}
	switch field {
	case "github_owned_allowed":
		return a.SelectedActions.GithubOwnedAllowed
	case "verified_allowed":
		return a.SelectedActions.VerifiedAllowed
	default:
		return nil
	}
}

func boolPtrFromForkPRWorkflows(a *manifest.Actions, field string) *bool {
	if a == nil || a.ForkPRWorkflows == nil {
		return nil
	}
	switch field {
	case "run_workflows_from_fork_pull_requests":
		return a.ForkPRWorkflows.RunWorkflowsFromForkPullRequests
	case "send_write_tokens_to_workflows":
		return a.ForkPRWorkflows.SendWriteTokensToWorkflows
	case "send_secrets_and_variables":
		return a.ForkPRWorkflows.SendSecretsAndVariables
	case "require_approval_for_fork_pr_workflows":
		return a.ForkPRWorkflows.RequireApprovalForForkPRWorkflows
	default:
		return nil
	}
}

func patternsFromSelectedActions(a *manifest.Actions) []string {
	if a == nil || a.SelectedActions == nil {
		return nil
	}
	return a.SelectedActions.PatternsAllowed
}

// compareSpecs compares two RepositorySpecs field by field and returns diffs.
// Covers scalar, list, and nested map fields (Phase 2a).
// Complex fields (branch_protection, rulesets) are handled separately (Phase 2c).
func compareSpecs(local, imported manifest.RepositorySpec) []FieldDiff {
	return append(compareSettings(local, imported), compareCollections(local, imported)...)
}

// compareSettings compares the settings an entry of a set overrides one by
// one, and topics.
func compareSettings(local, imported manifest.RepositorySpec) []FieldDiff {
	var diffs []FieldDiff

	// Scalar fields
	diffs = appendPtrDiff(diffs, "description", local.Description, imported.Description)
	diffs = appendPtrDiff(diffs, "homepage", local.Homepage, imported.Homepage)
	diffs = appendPtrDiff(diffs, "visibility", local.Visibility, imported.Visibility)
	diffs = appendBoolPtrDiff(diffs, "archived", local.Archived, imported.Archived)
	diffs = appendBoolPtrDiff(diffs, "release_immutability", local.ReleaseImmutability, imported.ReleaseImmutability)

	// List fields
	if !stringSliceEqual(local.Topics, imported.Topics) {
		diffs = append(diffs, FieldDiff{Field: "topics", Old: local.Topics, New: imported.Topics})
	}

	// Nested map: features
	diffs = append(diffs, compareFeatures(local.Features, imported.Features)...)

	// Nested map: merge_strategy
	diffs = append(diffs, compareMergeStrategy(local.MergeStrategy, imported.MergeStrategy)...)

	// Nested map: actions
	diffs = append(diffs, compareActions(local.Actions, imported.Actions)...)

	// Nested map: security
	diffs = append(diffs, compareSecurity(local.Security, imported.Security)...)

	// Nested map: pages
	diffs = append(diffs, comparePages(local.Pages, imported.Pages)...)

	return diffs
}

// compareCollections compares the lists of items with a key.
func compareCollections(local, imported manifest.RepositorySpec) []FieldDiff {
	var diffs []FieldDiff

	// Branch protection (Phase 2c)
	diffs = append(diffs, compareBranchProtection(local.BranchProtection, imported.BranchProtection)...)

	// Rulesets (Phase 2c)
	diffs = append(diffs, compareRulesets(local.Rulesets, imported.Rulesets)...)

	// Actions policies
	diffs = append(diffs, compareActionsPolicies(local.ActionsPolicies, imported.ActionsPolicies)...)

	// Variables (Phase 2d)
	diffs = append(diffs, compareVariables(local.Variables, imported.Variables)...)

	// Environments
	diffs = append(diffs, compareEnvironments(local.Environments, imported.Environments)...)

	// Labels
	diffs = append(diffs, compareLabels(local.Labels, imported.Labels)...)

	// Autolinks
	diffs = append(diffs, compareAutolinks(local.Autolinks, imported.Autolinks)...)

	// Milestones
	diffs = append(diffs, compareMilestones(local.Milestones, imported.Milestones)...)

	return diffs
}

// comparePages compares the Pages site. A site only one side has is one
// diff of the whole "pages"; otherwise its fields are compared, a source by
// its branch and path with the path "/" when left out.
func comparePages(local, imported *manifest.Pages) []FieldDiff {
	switch {
	case local == nil && imported == nil:
		return nil
	case local == nil:
		return []FieldDiff{{Field: "pages", Old: nil, New: pagesSummary(imported)}}
	case imported == nil:
		return []FieldDiff{{Field: "pages", Old: pagesSummary(local), New: nil}}
	}
	var diffs []FieldDiff
	diffs = appendPtrDiff(diffs, "pages.build_type", local.BuildType, imported.BuildType)
	if l, i := pagesSourceString(local.Source), pagesSourceString(imported.Source); l != i {
		diffs = append(diffs, FieldDiff{Field: "pages.source", Old: l, New: i})
	}
	diffs = appendPtrDiff(diffs, "pages.cname", local.CNAME, imported.CNAME)
	diffs = appendBoolPtrDiff(diffs, "pages.https_enforced", local.HTTPSEnforced, imported.HTTPSEnforced)
	return diffs
}

func pagesSourceString(s *manifest.PagesSource) string {
	if s == nil {
		return ""
	}
	return s.Branch + ":" + s.SourcePath()
}

func pagesSummary(p *manifest.Pages) string {
	parts := []string{"build_type: " + derefStr(p.BuildType)}
	if p.Source != nil {
		parts = append(parts, "source: "+pagesSourceString(p.Source))
	}
	if p.CNAME != nil && *p.CNAME != "" {
		parts = append(parts, "cname: "+*p.CNAME)
	}
	if p.HTTPSEnforced != nil {
		parts = append(parts, fmt.Sprintf("https_enforced: %t", *p.HTTPSEnforced))
	}
	return strings.Join(parts, ", ")
}

// compareSecurity compares Security fields.
func compareSecurity(local, imported *manifest.Security) []FieldDiff {
	if local == nil && imported == nil {
		return nil
	}
	var diffs []FieldDiff
	l := derefSecurity(local)
	i := derefSecurity(imported)
	diffs = appendBoolPtrDiff(diffs, "security.vulnerability_alerts", l.VulnerabilityAlerts, i.VulnerabilityAlerts)
	diffs = appendBoolPtrDiff(diffs, "security.automated_security_fixes", l.AutomatedSecurityFixes, i.AutomatedSecurityFixes)
	diffs = appendBoolPtrDiff(diffs, "security.private_vulnerability_reporting", l.PrivateVulnerabilityReporting, i.PrivateVulnerabilityReporting)
	diffs = appendBoolPtrDiff(diffs, "security.secret_scanning", l.SecretScanning, i.SecretScanning)
	diffs = appendBoolPtrDiff(diffs, "security.secret_scanning_push_protection", l.SecretScanningPushProtection, i.SecretScanningPushProtection)
	diffs = appendBoolPtrDiff(diffs, "security.code_scanning_default_setup", l.CodeScanningDefaultSetup, i.CodeScanningDefaultSetup)
	return diffs
}

func derefSecurity(s *manifest.Security) manifest.Security {
	if s == nil {
		return manifest.Security{}
	}
	return *s
}

// compareFeatures compares Features fields.
func compareFeatures(local, imported *manifest.Features) []FieldDiff {
	if local == nil && imported == nil {
		return nil
	}
	var diffs []FieldDiff
	l := derefFeatures(local)
	i := derefFeatures(imported)
	diffs = appendBoolPtrDiff(diffs, "features.issues", l.Issues, i.Issues)
	diffs = appendBoolPtrDiff(diffs, "features.projects", l.Projects, i.Projects)
	diffs = appendBoolPtrDiff(diffs, "features.wiki", l.Wiki, i.Wiki)
	diffs = appendBoolPtrDiff(diffs, "features.discussions", l.Discussions, i.Discussions)
	diffs = appendBoolPtrDiff(diffs, "features.pull_requests", l.PullRequests.IsEnabled(), i.PullRequests.IsEnabled())
	diffs = appendPtrDiff(diffs, "features.pull_requests.creation", l.PullRequests.GetCreation(), i.PullRequests.GetCreation())
	return diffs
}

func derefFeatures(f *manifest.Features) manifest.Features {
	if f == nil {
		return manifest.Features{}
	}
	return *f
}

// compareMergeStrategy compares MergeStrategy fields.
func compareMergeStrategy(local, imported *manifest.MergeStrategy) []FieldDiff {
	if local == nil && imported == nil {
		return nil
	}
	var diffs []FieldDiff
	l := derefMergeStrategy(local)
	i := derefMergeStrategy(imported)
	diffs = appendBoolPtrDiff(diffs, "merge_strategy.allow_merge_commit", l.AllowMergeCommit, i.AllowMergeCommit)
	diffs = appendBoolPtrDiff(diffs, "merge_strategy.allow_squash_merge", l.AllowSquashMerge, i.AllowSquashMerge)
	diffs = appendBoolPtrDiff(diffs, "merge_strategy.allow_rebase_merge", l.AllowRebaseMerge, i.AllowRebaseMerge)
	diffs = appendBoolPtrDiff(diffs, "merge_strategy.allow_auto_merge", l.AllowAutoMerge, i.AllowAutoMerge)
	diffs = appendBoolPtrDiff(diffs, "merge_strategy.allow_update_branch", l.AllowUpdateBranch, i.AllowUpdateBranch)
	diffs = appendBoolPtrDiff(diffs, "merge_strategy.auto_delete_head_branches", l.AutoDeleteHeadBranches, i.AutoDeleteHeadBranches)
	diffs = appendPtrDiff(diffs, "merge_strategy.squash_merge_commit_title", l.SquashMergeCommitTitle, i.SquashMergeCommitTitle)
	diffs = appendPtrDiff(diffs, "merge_strategy.squash_merge_commit_message", l.SquashMergeCommitMessage, i.SquashMergeCommitMessage)
	diffs = appendPtrDiff(diffs, "merge_strategy.merge_commit_title", l.MergeCommitTitle, i.MergeCommitTitle)
	diffs = appendPtrDiff(diffs, "merge_strategy.merge_commit_message", l.MergeCommitMessage, i.MergeCommitMessage)
	return diffs
}

func derefMergeStrategy(m *manifest.MergeStrategy) manifest.MergeStrategy {
	if m == nil {
		return manifest.MergeStrategy{}
	}
	return *m
}

// compareActions compares Actions fields.
func compareActions(local, imported *manifest.Actions) []FieldDiff {
	if local == nil && imported == nil {
		return nil
	}
	var diffs []FieldDiff
	l := derefActions(local)
	i := derefActions(imported)
	diffs = appendBoolPtrDiff(diffs, "actions.enabled", l.Enabled, i.Enabled)
	diffs = appendPtrDiff(diffs, "actions.allowed_actions", l.AllowedActions, i.AllowedActions)
	diffs = appendBoolPtrDiff(diffs, "actions.sha_pinning_required", l.SHAPinningRequired, i.SHAPinningRequired)
	diffs = appendPtrDiff(diffs, "actions.workflow_permissions", l.WorkflowPermissions, i.WorkflowPermissions)
	diffs = appendBoolPtrDiff(diffs, "actions.can_approve_pull_requests", l.CanApprovePullRequests, i.CanApprovePullRequests)
	diffs = appendPtrDiff(diffs, "actions.fork_pr_approval", l.ForkPRApproval, i.ForkPRApproval)
	// selected_actions
	ls := derefSelectedActions(l.SelectedActions)
	is := derefSelectedActions(i.SelectedActions)
	diffs = appendBoolPtrDiff(diffs, "actions.selected_actions.github_owned_allowed", ls.GithubOwnedAllowed, is.GithubOwnedAllowed)
	diffs = appendBoolPtrDiff(diffs, "actions.selected_actions.verified_allowed", ls.VerifiedAllowed, is.VerifiedAllowed)
	if !stringSliceEqual(ls.PatternsAllowed, is.PatternsAllowed) {
		diffs = append(diffs, FieldDiff{Field: "actions.selected_actions.patterns_allowed", Old: ls.PatternsAllowed, New: is.PatternsAllowed})
	}
	lf := derefForkPRWorkflows(l.ForkPRWorkflows)
	imf := derefForkPRWorkflows(i.ForkPRWorkflows)
	diffs = appendBoolPtrDiff(diffs, "actions.fork_pr_workflows.run_workflows_from_fork_pull_requests", lf.RunWorkflowsFromForkPullRequests, imf.RunWorkflowsFromForkPullRequests)
	diffs = appendBoolPtrDiff(diffs, "actions.fork_pr_workflows.send_write_tokens_to_workflows", lf.SendWriteTokensToWorkflows, imf.SendWriteTokensToWorkflows)
	diffs = appendBoolPtrDiff(diffs, "actions.fork_pr_workflows.send_secrets_and_variables", lf.SendSecretsAndVariables, imf.SendSecretsAndVariables)
	diffs = appendBoolPtrDiff(diffs, "actions.fork_pr_workflows.require_approval_for_fork_pr_workflows", lf.RequireApprovalForForkPRWorkflows, imf.RequireApprovalForForkPRWorkflows)
	return diffs
}

func derefForkPRWorkflows(f *manifest.ForkPRWorkflows) manifest.ForkPRWorkflows {
	if f == nil {
		return manifest.ForkPRWorkflows{}
	}
	return *f
}

func derefActions(a *manifest.Actions) manifest.Actions {
	if a == nil {
		return manifest.Actions{}
	}
	return *a
}

func derefSelectedActions(s *manifest.SelectedActions) manifest.SelectedActions {
	if s == nil {
		return manifest.SelectedActions{}
	}
	return *s
}

// compareBranchProtection compares branch protection rules by pattern.
func compareBranchProtection(local, imported []manifest.BranchProtection) []FieldDiff {
	if len(local) == 0 && len(imported) == 0 {
		return nil
	}

	localMap := make(map[string]manifest.BranchProtection)
	for _, bp := range local {
		localMap[bp.Pattern] = bp
	}
	importedMap := make(map[string]manifest.BranchProtection)
	for _, bp := range imported {
		importedMap[bp.Pattern] = bp
	}

	var diffs []FieldDiff

	// Check for changes and additions
	for pattern, ibp := range importedMap {
		lbp, exists := localMap[pattern]
		if !exists {
			diffs = append(diffs, branchProtectionCreateDiffs(pattern, ibp)...)
			continue
		}
		diffs = append(diffs, branchProtectionUpdateDiffs(pattern, lbp, ibp)...)
	}

	// Check for deletions (local has, GitHub doesn't)
	for pattern, lbp := range localMap {
		if _, exists := importedMap[pattern]; !exists {
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("branch_protection.%s.settings", pattern),
				Old:   formatBranchProtectionSummary(lbp),
				New:   nil,
			})
		}
	}

	return diffs
}

func branchProtectionCreateDiffs(pattern string, bp manifest.BranchProtection) []FieldDiff {
	var diffs []FieldDiff
	appendFieldCreate(&diffs, fmt.Sprintf("branch_protection.%s.required_reviews", pattern), bp.RequiredReviews)
	appendFieldCreate(&diffs, fmt.Sprintf("branch_protection.%s.dismiss_stale_reviews", pattern), bp.DismissStaleReviews)
	appendFieldCreate(&diffs, fmt.Sprintf("branch_protection.%s.require_code_owner_reviews", pattern), bp.RequireCodeOwnerReviews)
	appendFieldCreate(&diffs, fmt.Sprintf("branch_protection.%s.enforce_admins", pattern), bp.EnforceAdmins)
	appendFieldCreate(&diffs, fmt.Sprintf("branch_protection.%s.restrict_pushes", pattern), bp.RestrictPushes)
	appendFieldCreate(&diffs, fmt.Sprintf("branch_protection.%s.allow_force_pushes", pattern), bp.AllowForcePushes)
	appendFieldCreate(&diffs, fmt.Sprintf("branch_protection.%s.allow_deletions", pattern), bp.AllowDeletions)
	if bp.RequireStatusChecks != nil {
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("branch_protection.%s.require_status_checks.strict", pattern),
			Old:   nil,
			New:   bp.RequireStatusChecks.Strict,
		})
		if len(bp.RequireStatusChecks.Contexts) > 0 {
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("branch_protection.%s.require_status_checks.contexts", pattern),
				Old:   nil,
				New:   bp.RequireStatusChecks.Contexts,
			})
		}
	}
	if len(diffs) == 0 {
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("branch_protection.%s.settings", pattern),
			Old:   nil,
			New:   formatBranchProtectionSummary(bp),
		})
	}
	return diffs
}

func branchProtectionUpdateDiffs(pattern string, local, imported manifest.BranchProtection) []FieldDiff {
	var diffs []FieldDiff
	appendFieldUpdate(&diffs, fmt.Sprintf("branch_protection.%s.required_reviews", pattern), local.RequiredReviews, imported.RequiredReviews)
	appendFieldUpdate(&diffs, fmt.Sprintf("branch_protection.%s.dismiss_stale_reviews", pattern), local.DismissStaleReviews, imported.DismissStaleReviews)
	appendFieldUpdate(&diffs, fmt.Sprintf("branch_protection.%s.require_code_owner_reviews", pattern), local.RequireCodeOwnerReviews, imported.RequireCodeOwnerReviews)
	appendFieldUpdate(&diffs, fmt.Sprintf("branch_protection.%s.enforce_admins", pattern), local.EnforceAdmins, imported.EnforceAdmins)
	appendFieldUpdate(&diffs, fmt.Sprintf("branch_protection.%s.restrict_pushes", pattern), local.RestrictPushes, imported.RestrictPushes)
	appendFieldUpdate(&diffs, fmt.Sprintf("branch_protection.%s.allow_force_pushes", pattern), local.AllowForcePushes, imported.AllowForcePushes)
	appendFieldUpdate(&diffs, fmt.Sprintf("branch_protection.%s.allow_deletions", pattern), local.AllowDeletions, imported.AllowDeletions)

	switch {
	case local.RequireStatusChecks == nil && imported.RequireStatusChecks != nil:
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("branch_protection.%s.require_status_checks.strict", pattern),
			Old:   nil,
			New:   imported.RequireStatusChecks.Strict,
		})
		if len(imported.RequireStatusChecks.Contexts) > 0 {
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("branch_protection.%s.require_status_checks.contexts", pattern),
				Old:   nil,
				New:   imported.RequireStatusChecks.Contexts,
			})
		}
	case local.RequireStatusChecks != nil && imported.RequireStatusChecks == nil:
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("branch_protection.%s.require_status_checks", pattern),
			Old:   formatStatusChecksSummary(local.RequireStatusChecks),
			New:   nil,
		})
	case local.RequireStatusChecks != nil && imported.RequireStatusChecks != nil:
		if local.RequireStatusChecks.Strict != imported.RequireStatusChecks.Strict {
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("branch_protection.%s.require_status_checks.strict", pattern),
				Old:   local.RequireStatusChecks.Strict,
				New:   imported.RequireStatusChecks.Strict,
			})
		}
		// YAML reads no contexts back as [] where export may have nil.
		if !stringSliceEqual(local.RequireStatusChecks.Contexts, imported.RequireStatusChecks.Contexts) {
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("branch_protection.%s.require_status_checks.contexts", pattern),
				Old:   local.RequireStatusChecks.Contexts,
				New:   imported.RequireStatusChecks.Contexts,
			})
		}
	}
	return diffs
}

// compareRulesets compares rulesets by name.
func compareRulesets(local, imported []manifest.Ruleset) []FieldDiff {
	if len(local) == 0 && len(imported) == 0 {
		return nil
	}

	localMap := make(map[string]manifest.Ruleset)
	for _, rs := range local {
		localMap[rs.Name] = rs
	}
	importedMap := make(map[string]manifest.Ruleset)
	for _, rs := range imported {
		importedMap[rs.Name] = rs
	}

	var diffs []FieldDiff

	for name, irs := range importedMap {
		lrs, exists := localMap[name]
		if !exists {
			diffs = append(diffs, rulesetCreateDiffs(name, irs)...)
			continue
		}
		diffs = append(diffs, rulesetUpdateDiffs(name, lrs, irs)...)
	}

	for name, lrs := range localMap {
		if _, exists := importedMap[name]; !exists {
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("rulesets.%s.settings", name),
				Old:   formatRulesetSummary(lrs),
				New:   nil,
			})
		}
	}

	return diffs
}

func rulesetCreateDiffs(name string, rs manifest.Ruleset) []FieldDiff {
	var diffs []FieldDiff
	appendFieldCreate(&diffs, fmt.Sprintf("rulesets.%s.target", name), rs.Target)
	appendFieldCreate(&diffs, fmt.Sprintf("rulesets.%s.enforcement", name), rs.Enforcement)
	appendFieldCreate(&diffs, fmt.Sprintf("rulesets.%s.rules.non_fast_forward", name), rs.Rules.NonFastForward)
	appendFieldCreate(&diffs, fmt.Sprintf("rulesets.%s.rules.update", name), rs.Rules.Update.IsEnabled())
	if rs.Rules.Update != nil {
		appendFieldCreate(&diffs, fmt.Sprintf("rulesets.%s.rules.update.allows_fetch_and_merge", name), rs.Rules.Update.AllowsFetchAndMerge)
	}
	appendFieldCreate(&diffs, fmt.Sprintf("rulesets.%s.rules.deletion", name), rs.Rules.Deletion)
	appendFieldCreate(&diffs, fmt.Sprintf("rulesets.%s.rules.creation", name), rs.Rules.Creation)
	appendFieldCreate(&diffs, fmt.Sprintf("rulesets.%s.rules.required_linear_history", name), rs.Rules.RequiredLinearHistory)
	appendFieldCreate(&diffs, fmt.Sprintf("rulesets.%s.rules.required_signatures", name), rs.Rules.RequiredSignatures)
	if rs.Rules.PullRequestEnabled() {
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("rulesets.%s.rules.pull_request", name),
			Old:   nil,
			New:   "enabled",
		})
	}
	if rs.Rules.StatusChecksEnabled() {
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("rulesets.%s.rules.required_status_checks", name),
			Old:   nil,
			New:   "enabled",
		})
	}
	if len(rs.BypassActors) > 0 {
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("rulesets.%s.bypass_actors", name),
			Old:   nil,
			New:   fmt.Sprintf("%d actors", len(rs.BypassActors)),
		})
	}
	if rs.Conditions != nil && rs.Conditions.RefName != nil {
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("rulesets.%s.conditions", name),
			Old:   nil,
			New:   formatRulesetConditions(rs.Conditions),
		})
	}
	if len(diffs) == 0 {
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("rulesets.%s.settings", name),
			Old:   nil,
			New:   formatRulesetSummary(rs),
		})
	}
	return diffs
}

func rulesetUpdateDiffs(name string, local, imported manifest.Ruleset) []FieldDiff {
	var diffs []FieldDiff
	appendFieldUpdate(&diffs, fmt.Sprintf("rulesets.%s.target", name), local.Target, imported.Target)
	appendFieldUpdate(&diffs, fmt.Sprintf("rulesets.%s.enforcement", name), local.Enforcement, imported.Enforcement)
	appendFieldUpdate(&diffs, fmt.Sprintf("rulesets.%s.rules.non_fast_forward", name), local.Rules.NonFastForward, imported.Rules.NonFastForward)
	appendFieldUpdate(&diffs, fmt.Sprintf("rulesets.%s.rules.update", name), local.Rules.Update.IsEnabled(), imported.Rules.Update.IsEnabled())
	var localAllowsFetchAndMerge, importedAllowsFetchAndMerge *bool
	if local.Rules.Update != nil {
		localAllowsFetchAndMerge = local.Rules.Update.AllowsFetchAndMerge
	}
	if imported.Rules.Update != nil {
		importedAllowsFetchAndMerge = imported.Rules.Update.AllowsFetchAndMerge
	}
	appendFieldUpdate(
		&diffs,
		fmt.Sprintf("rulesets.%s.rules.update.allows_fetch_and_merge", name),
		localAllowsFetchAndMerge,
		importedAllowsFetchAndMerge,
	)
	appendFieldUpdate(&diffs, fmt.Sprintf("rulesets.%s.rules.deletion", name), local.Rules.Deletion, imported.Rules.Deletion)
	appendFieldUpdate(&diffs, fmt.Sprintf("rulesets.%s.rules.creation", name), local.Rules.Creation, imported.Rules.Creation)
	appendFieldUpdate(&diffs, fmt.Sprintf("rulesets.%s.rules.required_linear_history", name), local.Rules.RequiredLinearHistory, imported.Rules.RequiredLinearHistory)
	appendFieldUpdate(&diffs, fmt.Sprintf("rulesets.%s.rules.required_signatures", name), local.Rules.RequiredSignatures, imported.Rules.RequiredSignatures)

	if !reflect.DeepEqual(local.Rules.PullRequest, imported.Rules.PullRequest) {
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("rulesets.%s.rules.pull_request", name),
			Old:   enabledSummary(local.Rules.PullRequestEnabled()),
			New:   enabledSummary(imported.Rules.PullRequestEnabled()),
		})
	}
	if !rulesetStatusChecksEqual(local.Rules.RequiredStatusChecks, imported.Rules.RequiredStatusChecks) {
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("rulesets.%s.rules.required_status_checks", name),
			Old:   enabledSummary(local.Rules.StatusChecksEnabled()),
			New:   enabledSummary(imported.Rules.StatusChecksEnabled()),
		})
	}
	if (len(local.BypassActors) > 0 || len(imported.BypassActors) > 0) && !reflect.DeepEqual(local.BypassActors, imported.BypassActors) {
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("rulesets.%s.bypass_actors", name),
			Old:   fmt.Sprintf("%d actors", len(local.BypassActors)),
			New:   fmt.Sprintf("%d actors", len(imported.BypassActors)),
		})
	}
	if !rulesetConditionsEqual(local.Conditions, imported.Conditions) {
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("rulesets.%s.conditions", name),
			Old:   formatRulesetConditions(local.Conditions),
			New:   formatRulesetConditions(imported.Conditions),
		})
	}
	return diffs
}

func rulesetConditionsEqual(a, b *manifest.RulesetConditions) bool {
	return stringSliceEqual(rulesetConditionInclude(a), rulesetConditionInclude(b)) &&
		stringSliceEqual(rulesetConditionExclude(a), rulesetConditionExclude(b))
}

func rulesetConditionInclude(c *manifest.RulesetConditions) []string {
	if c == nil || c.RefName == nil {
		return nil
	}
	return c.RefName.Include
}

func rulesetConditionExclude(c *manifest.RulesetConditions) []string {
	if c == nil || c.RefName == nil {
		return nil
	}
	return c.RefName.Exclude
}

// compareVariables compares variable lists.
func compareVariables(local, imported []manifest.Variable) []FieldDiff {
	if len(local) == 0 && len(imported) == 0 {
		return nil
	}

	localMap := make(map[string]string)
	for _, v := range local {
		localMap[v.Name] = v.Value
	}
	importedMap := make(map[string]string)
	for _, v := range imported {
		importedMap[v.Name] = v.Value
	}

	var diffs []FieldDiff

	for name, iv := range importedMap {
		lv, exists := localMap[name]
		if !exists || lv != iv {
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("variables.%s", name),
				Old:   lv,
				New:   iv,
			})
		}
	}

	for name, lv := range localMap {
		if _, exists := importedMap[name]; !exists {
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("variables.%s", name),
				Old:   lv,
				New:   nil,
			})
		}
	}

	return diffs
}

// compareLabels compares label lists.
// compareMilestones compares milestones by title. On a milestone both have,
// only the fields local sets are compared, as plan leaves the others as they
// are on GitHub.
func compareMilestones(local, imported []manifest.Milestone) []FieldDiff {
	localMap := make(map[string]manifest.Milestone, len(local))
	for _, m := range local {
		localMap[m.Title] = m
	}
	importedMap := make(map[string]manifest.Milestone, len(imported))
	for _, m := range imported {
		importedMap[m.Title] = m
	}

	var diffs []FieldDiff
	for _, im := range imported {
		lm, exists := localMap[im.Title]
		if exists && !milestoneDiffers(lm, im) {
			continue
		}
		var old any
		if exists {
			old = formatMilestoneSummary(lm)
		}
		diffs = append(diffs, FieldDiff{
			Field: fmt.Sprintf("milestones.%s", im.Title),
			Old:   old,
			New:   formatMilestoneSummary(im),
		})
	}
	for _, lm := range local {
		if _, exists := importedMap[lm.Title]; !exists {
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("milestones.%s", lm.Title),
				Old:   formatMilestoneSummary(lm),
				New:   nil,
			})
		}
	}
	return diffs
}

// milestoneDiffers reports whether a field local sets differs from imported.
// An empty value equals an absent one: export does not write "".
func milestoneDiffers(local, imported manifest.Milestone) bool {
	differs := func(l, i *string) bool { return l != nil && *l != derefStr(i) }
	return differs(local.State, imported.State) ||
		differs(local.Description, imported.Description) ||
		differs(local.DueOn, imported.DueOn)
}

func formatMilestoneSummary(m manifest.Milestone) string {
	var parts []string
	if m.State != nil {
		parts = append(parts, *m.State)
	}
	if v := derefStr(m.DueOn); v != "" {
		parts = append(parts, "due:"+v)
	}
	if v := derefStr(m.Description); v != "" {
		parts = append(parts, fmt.Sprintf("%q", v))
	}
	if len(parts) == 0 {
		return "(no fields)"
	}
	return strings.Join(parts, " ")
}

func compareLabels(local, imported []manifest.Label) []FieldDiff {
	if len(local) == 0 && len(imported) == 0 {
		return nil
	}

	type labelVal struct {
		Name        string
		Color       string
		Description string
	}

	// Labels are keyed by lowercase name, as GitHub matches them; a
	// difference only in case is a change of that label.
	localMap := make(map[string]labelVal)
	for _, l := range local {
		localMap[strings.ToLower(l.Name)] = labelVal{Name: l.Name, Color: l.Color, Description: derefStr(l.Description)}
	}
	importedMap := make(map[string]labelVal)
	for _, l := range imported {
		importedMap[strings.ToLower(l.Name)] = labelVal{Name: l.Name, Color: l.Color, Description: derefStr(l.Description)}
	}

	var diffs []FieldDiff

	for key, iv := range importedMap {
		lv, exists := localMap[key]
		if !exists || lv != iv {
			var old any
			newVal := formatLabelSummary(iv.Color, iv.Description)
			if exists {
				oldVal := formatLabelSummary(lv.Color, lv.Description)
				if lv.Name != iv.Name {
					oldVal = lv.Name + " " + oldVal
					newVal = iv.Name + " " + newVal
				}
				old = oldVal
			}
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("labels.%s", iv.Name),
				Old:   old,
				New:   newVal,
			})
		}
	}

	for key, lv := range localMap {
		if _, exists := importedMap[key]; !exists {
			diffs = append(diffs, FieldDiff{
				Field: fmt.Sprintf("labels.%s", lv.Name),
				Old:   formatLabelSummary(lv.Color, lv.Description),
				New:   nil,
			})
		}
	}

	return diffs
}

// autolinkVal is an autolink as import compares it: is_alphanumeric left
// out is GitHub's default, true.
type autolinkVal struct {
	KeyPrefix, URLTemplate string
	Alphanumeric           bool
}

func toAutolinkVal(a manifest.Autolink) autolinkVal {
	return autolinkVal{KeyPrefix: a.KeyPrefix, URLTemplate: a.URLTemplate, Alphanumeric: a.IsAlphanumeric == nil || *a.IsAlphanumeric}
}

func (v autolinkVal) summary() string {
	if !v.Alphanumeric {
		return v.URLTemplate + " (numeric)"
	}
	return v.URLTemplate
}

// compareAutolinks compares autolinks keyed by lowercase prefix, as GitHub
// matches them; a difference only in case is a change of that autolink.
func compareAutolinks(local, imported []manifest.Autolink) []FieldDiff {
	localMap := make(map[string]autolinkVal, len(local))
	for _, a := range local {
		localMap[strings.ToLower(a.KeyPrefix)] = toAutolinkVal(a)
	}
	var diffs []FieldDiff
	seen := make(map[string]bool, len(imported))
	for _, a := range imported {
		key := strings.ToLower(a.KeyPrefix)
		seen[key] = true
		iv := toAutolinkVal(a)
		lv, exists := localMap[key]
		if exists && lv == iv {
			continue
		}
		var old any
		newVal := iv.summary()
		if exists {
			old = lv.summary()
			if lv.KeyPrefix != iv.KeyPrefix {
				old = lv.KeyPrefix + " " + lv.summary()
				newVal = iv.KeyPrefix + " " + newVal
			}
		}
		diffs = append(diffs, FieldDiff{Field: "autolinks." + iv.KeyPrefix, Old: old, New: newVal})
	}
	for _, a := range local {
		if !seen[strings.ToLower(a.KeyPrefix)] {
			diffs = append(diffs, FieldDiff{Field: "autolinks." + a.KeyPrefix, Old: toAutolinkVal(a).summary(), New: nil})
		}
	}
	return diffs
}

func formatLabelSummary(color, description string) string {
	if description != "" {
		return fmt.Sprintf("#%s %q", color, description)
	}
	return "#" + color
}

func formatBranchProtectionSummary(bp manifest.BranchProtection) string {
	var parts []string
	if bp.RequiredReviews != nil {
		parts = append(parts, fmt.Sprintf("reviews: %d", *bp.RequiredReviews))
	}
	if bp.DismissStaleReviews != nil {
		parts = append(parts, fmt.Sprintf("dismiss_stale: %t", *bp.DismissStaleReviews))
	}
	if bp.RequireCodeOwnerReviews != nil {
		parts = append(parts, fmt.Sprintf("codeowners: %t", *bp.RequireCodeOwnerReviews))
	}
	if bp.RequireStatusChecks != nil {
		parts = append(parts, "status_checks: yes")
	}
	if bp.EnforceAdmins != nil {
		parts = append(parts, fmt.Sprintf("enforce_admins: %t", *bp.EnforceAdmins))
	}
	if bp.AllowForcePushes != nil {
		parts = append(parts, fmt.Sprintf("force_push: %t", *bp.AllowForcePushes))
	}
	if bp.AllowDeletions != nil {
		parts = append(parts, fmt.Sprintf("deletions: %t", *bp.AllowDeletions))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("pattern: %s", bp.Pattern)
	}
	return strings.Join(parts, ", ")
}

func formatRulesetSummary(rs manifest.Ruleset) string {
	var parts []string
	if rs.Target != nil {
		parts = append(parts, fmt.Sprintf("target: %s", *rs.Target))
	}
	if rs.Enforcement != nil {
		parts = append(parts, fmt.Sprintf("enforcement: %s", *rs.Enforcement))
	}
	if len(rs.BypassActors) > 0 {
		parts = append(parts, fmt.Sprintf("bypass_actors: %d", len(rs.BypassActors)))
	}
	if len(parts) == 0 {
		return rs.Name
	}
	return strings.Join(parts, ", ")
}

func appendFieldCreate[T any](diffs *[]FieldDiff, field string, value *T) {
	if value == nil {
		return
	}
	*diffs = append(*diffs, FieldDiff{Field: field, Old: nil, New: *value})
}

func appendFieldUpdate[T comparable](diffs *[]FieldDiff, field string, local, imported *T) {
	if ptrEqualValue(local, imported) {
		return
	}
	*diffs = append(*diffs, FieldDiff{
		Field: field,
		Old:   valueOfPtr(local),
		New:   valueOfPtr(imported),
	})
}

func ptrEqualValue[T comparable](a, b *T) bool {
	switch {
	case a == nil && b == nil:
		return true
	case a == nil || b == nil:
		return false
	default:
		return *a == *b
	}
}

func valueOfPtr[T any](v *T) any {
	if v == nil {
		return nil
	}
	return *v
}

func formatStatusChecksSummary(s *manifest.StatusChecks) string {
	if s == nil {
		return "(none)"
	}
	return fmt.Sprintf("strict: %t, contexts: %d", s.Strict, len(s.Contexts))
}

func enabledSummary(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

func formatRulesetConditions(c *manifest.RulesetConditions) string {
	if c == nil || c.RefName == nil {
		return "(none)"
	}
	var parts []string
	if len(c.RefName.Include) > 0 {
		parts = append(parts, "include: "+strings.Join(c.RefName.Include, ","))
	}
	if len(c.RefName.Exclude) > 0 {
		parts = append(parts, "exclude: "+strings.Join(c.RefName.Exclude, ","))
	}
	if len(parts) == 0 {
		return "(none)"
	}
	return strings.Join(parts, "; ")
}

// missingDefaultsWarnings names the default items a repository does not have
// on GitHub. A RepositorySet entry cannot drop single default items, so
// import cannot write this and plan will add them back.
func missingDefaultsWarnings(defaults, imported manifest.RepositorySpec) []RepoWarning {
	var warnings []RepoWarning
	check := func(field string, defaultKeys, importedKeys []string) {
		if len(importedKeys) == 0 {
			return // written as [] instead
		}
		have := make(map[string]bool, len(importedKeys))
		for _, k := range importedKeys {
			have[k] = true
		}
		var missing []string
		for _, k := range defaultKeys {
			if !have[k] {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			warnings = append(warnings, RepoWarning{
				Field: field,
				Message: fmt.Sprintf("in defaults but not on GitHub: %s (an entry cannot drop default items, so plan will create them)",
					strings.Join(missing, ", ")),
			})
		}
	}
	keys := func(n int, key func(int) string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = key(i)
		}
		return out
	}
	check("branch_protection",
		keys(len(defaults.BranchProtection), func(i int) string { return defaults.BranchProtection[i].Pattern }),
		keys(len(imported.BranchProtection), func(i int) string { return imported.BranchProtection[i].Pattern }))
	for _, dbp := range defaults.BranchProtection {
		for _, ibp := range imported.BranchProtection {
			if dbp.Pattern == ibp.Pattern && dbp.RequiredReviews != nil && !ibp.RequiresPullRequest() {
				warnings = append(warnings, RepoWarning{
					Field:   fmt.Sprintf("branch_protection.%s", ibp.Pattern),
					Message: "pull requests are not required on GitHub, but the defaults set required_reviews, which an entry cannot drop (plan will require them)",
				})
			}
			if dbp.Pattern == ibp.Pattern && dbp.RequireStatusChecks != nil && ibp.RequireStatusChecks == nil {
				warnings = append(warnings, RepoWarning{
					Field:   fmt.Sprintf("branch_protection.%s", ibp.Pattern),
					Message: "status checks are not required on GitHub, but the defaults set require_status_checks, which an entry cannot drop (plan will require them)",
				})
			}
		}
	}
	check("rulesets",
		keys(len(defaults.Rulesets), func(i int) string { return defaults.Rulesets[i].Name }),
		keys(len(imported.Rulesets), func(i int) string { return imported.Rulesets[i].Name }))
	check("actions_policies",
		keys(len(defaults.ActionsPolicies), func(i int) string { return defaults.ActionsPolicies[i].Name }),
		keys(len(imported.ActionsPolicies), func(i int) string { return imported.ActionsPolicies[i].Name }))
	check("variables",
		keys(len(defaults.Variables), func(i int) string { return defaults.Variables[i].Name }),
		keys(len(imported.Variables), func(i int) string { return imported.Variables[i].Name }))
	// Environment and label names and autolink prefixes are matched ignoring
	// case, as GitHub does.
	check("autolinks",
		keys(len(defaults.Autolinks), func(i int) string { return strings.ToLower(defaults.Autolinks[i].KeyPrefix) }),
		keys(len(imported.Autolinks), func(i int) string { return strings.ToLower(imported.Autolinks[i].KeyPrefix) }))
	check("environments",
		keys(len(defaults.Environments), func(i int) string { return strings.ToLower(defaults.Environments[i].Name) }),
		keys(len(imported.Environments), func(i int) string { return strings.ToLower(imported.Environments[i].Name) }))
	for _, de := range defaults.Environments {
		for _, ie := range imported.Environments {
			if !strings.EqualFold(de.Name, ie.Name) {
				continue
			}
			check(fmt.Sprintf("environments.%s.variables", ie.Name),
				keys(len(de.Variables), func(i int) string { return de.Variables[i].Name }),
				keys(len(ie.Variables), func(i int) string { return ie.Variables[i].Name }))
			if selfReviewWithoutReviewers(de, ie) {
				warnings = append(warnings, RepoWarning{
					Field:   fmt.Sprintf("environments.%s.reviewers", ie.Name),
					Message: "none on GitHub, but the defaults set prevent_self_review, which needs reviewers and an entry cannot drop (plan will add the defaults' reviewers)",
				})
			}
		}
	}
	if defaults.Pages != nil && imported.Pages == nil {
		warnings = append(warnings, RepoWarning{
			Field:   "pages",
			Message: "in defaults but GitHub Pages is not enabled (an entry cannot drop the defaults' pages, so plan will enable it)",
		})
	}
	check("labels",
		keys(len(defaults.Labels), func(i int) string { return strings.ToLower(defaults.Labels[i].Name) }),
		keys(len(imported.Labels), func(i int) string { return strings.ToLower(imported.Labels[i].Name) }))
	return warnings
}

// labelsEqual compares labels by value; Description is a pointer.
func labelsEqual(a, b manifest.Label) bool {
	return a.Name == b.Name && a.Color == b.Color && derefStr(a.Description) == derefStr(b.Description)
}

// falseIfOn returns false for a setting that is on, and nil otherwise.
func falseIfOn(b *bool) *bool {
	if b == nil || !*b {
		return nil
	}
	return manifest.Ptr(false)
}

// --- helpers ---

func appendPtrDiff(diffs []FieldDiff, field string, local, imported *string) []FieldDiff {
	if ptrEqual(local, imported) {
		return diffs
	}
	return append(diffs, FieldDiff{Field: field, Old: derefStr(local), New: derefStr(imported)})
}

func appendBoolPtrDiff(diffs []FieldDiff, field string, local, imported *bool) []FieldDiff {
	if boolPtrEqual(local, imported) {
		return diffs
	}
	return append(diffs, FieldDiff{Field: field, Old: derefBool(local), New: derefBool(imported)})
}

func ptrEqual(a, b *string) bool {
	return derefStr(a) == derefStr(b)
}

func boolPtrEqual(a, b *bool) bool {
	return derefBool(a) == derefBool(b)
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefBool(p *bool) bool {
	if p == nil {
		return false
	}
	return *p
}

func stringSliceEqual(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	if len(a) != len(b) {
		return false
	}
	// Compare sorted copies
	sa := make([]string, len(a))
	copy(sa, a)
	sort.Strings(sa)
	sb := make([]string, len(b))
	copy(sb, b)
	sort.Strings(sb)
	for i := range sa {
		if sa[i] != sb[i] {
			return false
		}
	}
	return true
}

// rulesetStatusChecksEqual compares required status checks, treating no
// contexts as nil or empty alike: YAML reads `contexts: []` back as empty
// where export may have nil.
func rulesetStatusChecksEqual(a, b *manifest.RulesetStatusChecks) bool {
	norm := func(sc *manifest.RulesetStatusChecks) *manifest.RulesetStatusChecks {
		if sc == nil || len(sc.Contexts) > 0 {
			return sc
		}
		c := *sc
		c.Contexts = nil
		return &c
	}
	return reflect.DeepEqual(norm(a), norm(b))
}
