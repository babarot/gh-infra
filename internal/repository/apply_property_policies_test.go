package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

// actionsPolicyPaths maps a planned Actions policy field to its state. A rule
// added or removed changes the rule itself, which is listed as "present".
var actionsPolicyPaths = map[string][]string{
	"enforcement":                                  {".enforcement"},
	"workflow_path.include":                        {".workflow_path.include"},
	"workflow_path.exclude":                        {".workflow_path.exclude"},
	"rules.restrict_action_events.allowed_events":  {".rules.restrict_action_events", ".rules.restrict_action_events.allowed_events"},
	"rules.restrict_actions_actors.allowed_actors": {".rules.restrict_actions_actors", ".rules.restrict_actions_actors.allowed_actors"},
}

// addActionsPolicyPaths adds the state an Actions policy change may change. A
// create or delete covers the whole policy.
func addActionsPolicyPaths(set pathSet, base string, c Change) {
	if c.Type == ChangeCreate || c.Type == ChangeDelete {
		set[base] = true
		set[base+"."] = true
		return
	}
	for _, d := range c.Details {
		for _, p := range actionsPolicyPaths[d.Field] {
			set[base+p] = true
		}
	}
}

// propPoliciesState extends propState with policies: one with both rules
// gh-infra models, one with a rule it cannot write (require_lockfile), and one
// of the organization that the list returns too.
func propPoliciesState() fakeState {
	s := propState()
	s.ActionsPolicies = []*fakeActionsPolicy{
		{ID: 1, Name: "main", Enforcement: "active", SourceType: "Repository",
			Conditions: map[string]any{"workflow_path": map[string]any{"include": []any{"~ALL"}, "exclude": []any{}}},
			Rules: []map[string]any{
				{"type": "restrict_actions_actors", "parameters": map[string]any{"allowed_actors": []any{
					map[string]any{"id": 1, "type": "User"}, map[string]any{"id": 4, "type": "RepositoryRole"},
				}}},
				{"type": "restrict_action_events", "parameters": map[string]any{"allowed_events": []any{"push", "pull_request"}}},
			}},
		{ID: 2, Name: "deploy", Enforcement: "evaluate", SourceType: "Repository",
			Conditions: map[string]any{"workflow_path": map[string]any{"include": []any{".github/workflows/deploy.yml"}, "exclude": []any{".github/workflows/deploy-*.yml"}}},
			Rules:      []map[string]any{{"type": "restrict_action_events", "parameters": map[string]any{"allowed_events": []any{"workflow_dispatch"}}}}},
		{ID: 3, Name: "org-wide", Enforcement: "active", SourceType: "Organization",
			Conditions: map[string]any{"workflow_path": map[string]any{"include": []any{"~ALL"}, "exclude": []any{}}},
			Rules:      []map[string]any{{"type": "require_lockfile"}}},
		// Set in the UI: the API reads this rule, and cannot write it.
		{ID: 4, Name: "locked", Enforcement: "active", SourceType: "Repository",
			Conditions: map[string]any{"workflow_path": map[string]any{"include": []any{"~ALL"}, "exclude": []any{}}},
			Rules:      []map[string]any{{"type": "require_lockfile"}}},
	}
	s.NextPolicyID = 4
	s.Org = fakeOrg{
		Users:       map[string]int{"alice": 1, "bob": 2, "renovate[bot]": 29139614},
		Teams:       map[string]int{"platform": 11},
		Apps:        map[string]int{"ci": 7},
		CustomRoles: map[string]int{"triage-plus": 99},
	}
	// The JSON round trip gives the numbers the types a GitHub response has.
	var c fakeState
	if err := json.Unmarshal(mustJSON(s), &c); err != nil {
		panic(err)
	}
	return c
}

func TestApplyPropertiesActionsPolicies(t *testing.T) {
	bptr := manifest.Ptr[bool]
	authoritative := manifest.Ptr(manifest.CollectionReconcileAuthoritative)
	events := func(e ...string) *manifest.ActionsPolicyEvents {
		return &manifest.ActionsPolicyEvents{AllowedEvents: e}
	}
	actors := func(a ...manifest.ActionsPolicyActor) *manifest.ActionsPolicyActors {
		return &manifest.ActionsPolicyActors{AllowedActors: a}
	}
	for _, tt := range []struct {
		name   string
		state  func(*fakeState)
		spec   manifest.RepositorySpec
		recon  *manifest.RepositoryReconcile
		noPlan bool
	}{
		{name: "the same as GitHub, in another order", noPlan: true, spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "main", Enforcement: "active", Rules: manifest.ActionsPolicyRules{RestrictActionEvents: events("pull_request", "push")}},
			{Name: "deploy", Enforcement: "evaluate", WorkflowPath: &manifest.ActionsPolicyWorkflowPath{
				Include: []string{".github/workflows/deploy.yml"}, Exclude: []string{".github/workflows/deploy-*.yml"}}},
		}}},
		{name: "a new policy", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{
			Name: "release", Enforcement: "active",
			WorkflowPath: &manifest.ActionsPolicyWorkflowPath{Include: []string{".github/workflows/release-*.yml"}},
			Rules:        manifest.ActionsPolicyRules{RestrictActionEvents: events("push")},
		}}}},
		{name: "a new policy for every workflow", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{
			Name: "all", Enforcement: "disabled",
		}}}},
		{name: "enforcement only keeps the rules the manifest leaves out", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "main", Enforcement: "evaluate"},
		}}},
		{name: "allowed events keep the actor rule", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "main", Enforcement: "active", Rules: manifest.ActionsPolicyRules{RestrictActionEvents: events("push", "schedule")}},
		}}},
		// A policy with the lockfile rule, left out of the manifest, is left alone.
		{name: "a policy with the lockfile rule is not declared", noPlan: true, spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "deploy", Enforcement: "evaluate",
				WorkflowPath: &manifest.ActionsPolicyWorkflowPath{Include: []string{".github/workflows/deploy.yml"}, Exclude: []string{".github/workflows/deploy-*.yml"}}},
		}}},
		{name: "rules added to a policy without them", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "deploy", Enforcement: "evaluate", Rules: manifest.ActionsPolicyRules{RestrictActionsActors: actors(manifest.ActionsPolicyActor{Role: "write"})}},
		}}},
		{name: "workflow paths", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{
			Name: "deploy", Enforcement: "evaluate",
			WorkflowPath: &manifest.ActionsPolicyWorkflowPath{Include: []string{".github/workflows/*.yml"}, Exclude: []string{}},
		}}}},
		{name: "workflow path include only keeps exclude", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{
			Name: "deploy", Enforcement: "evaluate",
			WorkflowPath: &manifest.ActionsPolicyWorkflowPath{Include: []string{".github/workflows/build.yml"}},
		}}}},
		// GitHub requires include even when only exclude is declared; a new
		// policy gets include: [] (every workflow except the excluded ones).
		{name: "workflow path exclude only on a new policy", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{
			Name: "new", Enforcement: "evaluate",
			WorkflowPath: &manifest.ActionsPolicyWorkflowPath{Exclude: []string{".github/workflows/release.yml"}},
		}}}},
		{name: "workflow path exclude only keeps include", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{
			Name: "deploy", Enforcement: "evaluate",
			WorkflowPath: &manifest.ActionsPolicyWorkflowPath{Exclude: []string{".github/workflows/deploy-canary.yml"}},
		}}}},
		{name: "actors in another order and by name", noPlan: true, spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "main", Enforcement: "active", Rules: manifest.ActionsPolicyRules{RestrictActionsActors: actors(
				manifest.ActionsPolicyActor{Role: "write"}, manifest.ActionsPolicyActor{User: "id:1"})}},
		}}},
		{name: "actors replaced", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "main", Enforcement: "active", Rules: manifest.ActionsPolicyRules{RestrictActionsActors: actors(
				manifest.ActionsPolicyActor{User: "alice"}, manifest.ActionsPolicyActor{Team: "platform"},
				manifest.ActionsPolicyActor{AI: "ci"}, manifest.ActionsPolicyActor{Automation: "id:122930585"},
				manifest.ActionsPolicyActor{CustomRole: "triage-plus"}, manifest.ActionsPolicyActor{Type: "Bot", ID: 5})}},
		}}},
		// GitHub stores a bot written as user: as a Bot; plan must send it so.
		{name: "a bot as a user", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "main", Enforcement: "active", Rules: manifest.ActionsPolicyRules{RestrictActionsActors: actors(
				manifest.ActionsPolicyActor{User: "renovate[bot]"})}},
		}}},
		{name: "a bot as a user by ID", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "new", Enforcement: "active", Rules: manifest.ActionsPolicyRules{RestrictActionsActors: actors(
				manifest.ActionsPolicyActor{User: "id:29139614"}, manifest.ActionsPolicyActor{User: "alice"})}},
		}}},
		// import writes a user GitHub cannot name (deleted) as id:<number>;
		// plan takes it as a User, as before the lookup of its type.
		{name: "a user GitHub cannot find, by ID", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "main", Enforcement: "active", Rules: manifest.ActionsPolicyRules{RestrictActionsActors: actors(
				manifest.ActionsPolicyActor{User: "id:777"})}},
		}}},
		{name: "actors added to a policy without them", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "deploy", Enforcement: "evaluate", Rules: manifest.ActionsPolicyRules{RestrictActionsActors: actors(manifest.ActionsPolicyActor{Role: "admin"})}},
		}}},
		{name: "a new policy with actors", spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{
			{Name: "new", Enforcement: "active", Rules: manifest.ActionsPolicyRules{RestrictActionsActors: actors(manifest.ActionsPolicyActor{User: "bob"})}},
		}}},
		{name: "policies authoritative", recon: &manifest.RepositoryReconcile{ActionsPolicies: authoritative},
			spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{Name: "main", Enforcement: "active"}}}},
		{name: "policies authoritative and none declared", recon: &manifest.RepositoryReconcile{ActionsPolicies: authoritative},
			spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{}, ActionsPoliciesSet: true}},
		{name: "archive with a policy", spec: manifest.RepositorySpec{
			Archived:        bptr(true),
			ActionsPolicies: []manifest.ActionsPolicy{{Name: "main", Enforcement: "evaluate"}},
		}},
		{name: "unarchive with a policy", state: func(s *fakeState) {
			s.Repo.Archived = true
		}, spec: manifest.RepositorySpec{
			Archived:        bptr(false),
			ActionsPolicies: []manifest.ActionsPolicy{{Name: "main", Enforcement: "evaluate"}},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := propPoliciesState()
			if tt.state != nil {
				tt.state(&s)
			}
			checkApplyProperties(t, s, &manifest.Repository{
				Metadata:  manifest.RepositoryMetadata{Owner: "o", Name: "r"},
				Reconcile: tt.recon,
				Spec:      tt.spec,
			}, tt.noPlan)
		})
	}
}

// The list returns more than one page of policies, and the policies of the
// organization among them.
func TestFetchActionsPoliciesPages(t *testing.T) {
	s := propState()
	for i := 1; i <= 120; i++ {
		src := "Repository"
		if i%10 == 0 {
			src = "Organization" // 12 of them: not the repository's
		}
		s.ActionsPolicies = append(s.ActionsPolicies, &fakeActionsPolicy{
			ID: i, Name: fmt.Sprintf("p%d", i), Enforcement: "active", SourceType: src,
			Conditions: map[string]any{"workflow_path": map[string]any{"include": []any{"~ALL"}, "exclude": []any{}}},
			Rules:      []map[string]any{{"type": "require_lockfile"}},
		})
	}
	fake := newFakeGitHub("o", "r", s)
	p := NewProcessor(fake, manifest.NewResolver(fake))
	got, err := p.fetchActionsPolicies(context.Background(), "o", "r", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 108 {
		t.Errorf("read %d policies, want the repository's 108", len(got))
	}
}

// Two policies of one name cannot be told apart by a name, so plan reports it
// instead of comparing one of them.
func TestFetchActionsPoliciesDuplicateName(t *testing.T) {
	s := propState()
	for i := 1; i <= 2; i++ {
		s.ActionsPolicies = append(s.ActionsPolicies, &fakeActionsPolicy{
			ID: i, Name: "same", Enforcement: "active", SourceType: "Repository",
			Conditions: map[string]any{"workflow_path": map[string]any{"include": []any{"~ALL"}, "exclude": []any{}}},
			Rules:      []map[string]any{},
		})
	}
	fake := newFakeGitHub("o", "r", s)
	p := NewProcessor(fake, manifest.NewResolver(fake))
	_, err := p.fetchActionsPolicies(context.Background(), "o", "r", true)
	if err == nil || !strings.Contains(err.Error(), `two Actions policies named "same"`) {
		t.Fatalf("err = %v, want one about two policies of one name", err)
	}
}

// A name GitHub cannot resolve fails plan, not apply.
func TestActionsPolicyUnknownActorFailsPlan(t *testing.T) {
	fake := newFakeGitHub("o", "r", propPoliciesState())
	p := NewProcessor(fake, manifest.NewResolver(fake))
	repo := &manifest.Repository{
		Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{
			Name: "main", Enforcement: "active",
			Rules: manifest.ActionsPolicyRules{RestrictActionsActors: &manifest.ActionsPolicyActors{
				AllowedActors: []manifest.ActionsPolicyActor{{User: "nobody"}}}},
		}}},
	}
	_, _, err := p.Plan(context.Background(), []*manifest.Repository{repo}, PlanOptions{}, nil)
	if err == nil || !strings.Contains(err.Error(), "nobody") {
		t.Fatalf("err = %v, want the unknown user reported at plan", err)
	}
	if len(fake.writes) != 0 {
		t.Errorf("writes = %v", fake.writes)
	}
}

// Export writes the actors by name where GitHub can say them, and by ID
// where it cannot. A bot GitHub can name is written as user:, the form plan
// sends as a Bot, so import --into keeps a manifest that says it so; one it
// cannot stays type and id, since user: id:<number> would be sent as a User.
func TestExportActionsPolicyActors(t *testing.T) {
	fake := newFakeGitHub("o", "r", propPoliciesState())
	p := NewProcessor(fake, manifest.NewResolver(fake))
	cur, err := p.FetchRepository(context.Background(), "o", "r", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cur.ActionsPolicies["main"].Actors = append(cur.ActionsPolicies["main"].Actors,
		CurrentPolicyActor{ID: 11, Type: "Team"}, CurrentPolicyActor{ID: 7, Type: "App"},
		CurrentPolicyActor{ID: 55, Type: "IntegrationInstallation"}, CurrentPolicyActor{ID: 9, Type: "Bot"},
		CurrentPolicyActor{ID: 29139614, Type: "Bot"})
	got := ToManifest(context.Background(), cur, manifest.NewResolver(fake))
	var main manifest.ActionsPolicy
	for _, mp := range got.Spec.ActionsPolicies {
		if mp.Name == "main" {
			main = mp
		}
	}
	want := []manifest.ActionsPolicyActor{
		{User: "alice"}, {Role: "write"}, {Team: "platform"}, {AI: "ci"},
		{Automation: "id:55"}, {Type: "Bot", ID: 9}, {User: "renovate[bot]"},
	}
	if main.Rules.RestrictActionsActors == nil || !slices.Equal(main.Rules.RestrictActionsActors.AllowedActors, want) {
		t.Errorf("actors = %+v, want %+v", main.Rules.RestrictActionsActors, want)
	}
	for _, mp := range got.Spec.ActionsPolicies {
		if mp.Name == "org-wide" {
			t.Error("a policy of the organization was exported")
		}
	}
}

// The API cannot write require_lockfile, and a write without it removes the
// rule: updating a policy that has it is reported and the repository left out
// of the plan (not failing the run), naming the policy. A policy without it,
// and the delete of one with it, are planned.
func TestActionsPolicyWithLockfileIsNotUpdated(t *testing.T) {
	plan := func(spec manifest.RepositorySpec, recon *manifest.RepositoryReconcile) (changes []Change, planned int, err error) {
		fake := newFakeGitHub("o", "r", propPoliciesState())
		p := NewProcessor(fake, manifest.NewResolver(fake))
		repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"}, Reconcile: recon, Spec: spec}
		changes, targets, err := p.Plan(context.Background(), []*manifest.Repository{repo}, PlanOptions{}, nil)
		return changes, len(targets), err
	}
	// Left out, not failing the run: other repositories are still planned.
	changes, planned, err := plan(manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{Name: "locked", Enforcement: "evaluate"}}}, nil)
	if err != nil || len(changes) != 0 || planned != 0 {
		t.Errorf("update: changes = %s, planned = %d, err = %v; want the repository left out without failing the run", formatChanges(changes), planned, err)
	}
	// The error says which policy, and why.
	fake := newFakeGitHub("o", "r", propPoliciesState())
	p := NewProcessor(fake, manifest.NewResolver(fake))
	cur, err := p.FetchRepository(context.Background(), "o", "r", &manifest.Repository{Spec: manifest.RepositorySpec{
		ActionsPolicies: []manifest.ActionsPolicy{{Name: "locked", Enforcement: "evaluate"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	desired := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{Name: "locked", Enforcement: "evaluate"}}}}
	err = lockedActionsPolicyError(cur, Diff(context.Background(), desired, cur, DiffOptions{}))
	if err == nil || !strings.Contains(err.Error(), "require_lockfile") || !strings.Contains(err.Error(), `"locked"`) {
		t.Fatalf("err = %v, want the update of the policy with the lockfile rule refused", err)
	}
	// The same as GitHub: no change, so nothing to refuse.
	if changes, planned, err := plan(manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{Name: "locked", Enforcement: "active",
		WorkflowPath: &manifest.ActionsPolicyWorkflowPath{Include: []string{"~ALL"}}}}}, nil); err != nil || len(changes) != 0 || planned != 1 {
		t.Errorf("unchanged: changes = %s, planned = %d, err = %v", formatChanges(changes), planned, err)
	}
	// Deleting the policy is fine.
	if changes, planned, err := plan(manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{}, ActionsPoliciesSet: true},
		&manifest.RepositoryReconcile{ActionsPolicies: manifest.Ptr(manifest.CollectionReconcileAuthoritative)}); err != nil || planned != 1 || len(changes) == 0 {
		t.Errorf("delete: changes = %s, planned = %d, err = %v", formatChanges(changes), planned, err)
	}
}

// A policy GitHub returns with a rule without parameters is read, not failed.
func TestParseActionsPolicyRuleWithoutParameters(t *testing.T) {
	got, err := parseActionsPolicy([]byte(`{"id":1,"name":"p","enforcement":"active","conditions":{"workflow_path":{"include":["~ALL"],"exclude":[]}},"rules":[{"type":"restrict_action_events"},{"type":"restrict_actions_actors"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !got.HasEventsRule || !got.HasActorsRule || len(got.AllowedEvents) != 0 || len(got.Actors) != 0 {
		t.Errorf("policy = %+v", got)
	}
}

// Import leaves the policies unread, instead of failing the repository, when
// two share a name.
func TestFetchActionsPoliciesDuplicateNameOnImport(t *testing.T) {
	s := propState()
	for i := 1; i <= 2; i++ {
		s.ActionsPolicies = append(s.ActionsPolicies, &fakeActionsPolicy{ID: i, Name: "ci", Enforcement: "active", SourceType: "Repository",
			Conditions: map[string]any{"workflow_path": map[string]any{"include": []any{"~ALL"}, "exclude": []any{}}}})
	}
	fake := newFakeGitHub("o", "r", s)
	p := NewProcessor(fake, manifest.NewResolver(fake))
	cur, err := p.FetchRepository(context.Background(), "o", "r", nil, nil)
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	if _, unread := cur.Unread["actions_policies"]; !unread {
		t.Errorf("unread = %v, want actions_policies", cur.Unread)
	}
}

// An all-workflows policy that GitHub reports with empty lists is exported
// without a workflow_path, which validate would reject.
func TestExportActionsPolicyEmptyWorkflowPath(t *testing.T) {
	cur := &CurrentState{Owner: "o", Name: "r", ActionsPolicies: map[string]*CurrentActionsPolicy{
		"p": {Name: "p", Enforcement: "active", WorkflowPath: &CurrentActionsPolicyPaths{Include: []string{}, Exclude: []string{}}},
	}}
	got := exportActionsPolicies(context.Background(), cur, nil)
	if len(got) != 1 || got[0].WorkflowPath != nil {
		t.Errorf("exported = %+v", got)
	}
}

// Two spellings of one actor are caught at plan; a failed read of one policy
// is an error on import, not "unread".
func TestActionsPolicyActorListedTwice(t *testing.T) {
	fake := newFakeGitHub("o", "r", propPoliciesState())
	p := NewProcessor(fake, manifest.NewResolver(fake))
	repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{Name: "main", Enforcement: "active",
			Rules: manifest.ActionsPolicyRules{RestrictActionsActors: &manifest.ActionsPolicyActors{AllowedActors: []manifest.ActionsPolicyActor{
				{Role: "admin"}, {Type: "RepositoryRole", ID: 5}}}}}}}}
	_, _, err := p.Plan(context.Background(), []*manifest.Repository{repo}, PlanOptions{}, nil)
	if err == nil || !strings.Contains(err.Error(), "listed twice") {
		t.Errorf("err = %v, want the repeated actor reported", err)
	}
}

// On import, a policy that cannot be read for want of permission leaves the
// policies unread; any other failure (a 5xx) is an error, not a silent skip.
func TestImportActionsPolicyReadErrors(t *testing.T) {
	for _, tt := range []struct {
		name       string
		err        error
		wantUnread bool
		wantErr    bool
	}{
		{name: "forbidden", err: forbidden("no"), wantUnread: true},
		{name: "server error", err: fmt.Errorf("HTTP 502: Bad Gateway"), wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeGitHub("o", "r", propPoliciesState())
			runner := &unreadableRunner{Runner: fake, cmd: "api repos/o/r/actions/policies/1", err: tt.err}
			cur, err := NewProcessor(runner, manifest.NewResolver(fake)).FetchRepository(context.Background(), "o", "r", nil, nil)
			if tt.wantErr {
				if err == nil {
					t.Fatal("import skipped the policies on a server error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, unread := cur.Unread["actions_policies"]; unread != tt.wantUnread {
				t.Errorf("unread = %v", cur.Unread)
			}
		})
	}
}

// require_lockfile set on GitHub between plan and apply: the PUT would drop
// it without a word, so apply refuses and the policy keeps the rule.
func TestActionsPolicyGainsLockfileAfterPlan(t *testing.T) {
	ctx := context.Background()
	fake := newFakeGitHub("o", "r", propPoliciesState())
	p := NewProcessor(fake, manifest.NewResolver(fake))
	repo := &manifest.Repository{Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec: manifest.RepositorySpec{ActionsPolicies: []manifest.ActionsPolicy{{Name: "deploy", Enforcement: "active"}}}}
	changes, targets, err := p.Plan(ctx, []*manifest.Repository{repo}, PlanOptions{}, nil)
	if err != nil || len(changes) == 0 {
		t.Fatalf("plan: changes = %s, err = %v", formatChanges(changes), err)
	}
	for _, cp := range fake.s.ActionsPolicies {
		if cp.Name == "deploy" {
			cp.Rules = append(cp.Rules, map[string]any{"type": "require_lockfile"})
		}
	}
	failed := false
	for _, r := range p.Apply(ctx, changes, targets, nil) {
		if r.Err != nil && strings.Contains(r.Err.Error(), "require_lockfile") {
			failed = true
		}
	}
	if !failed {
		t.Error("apply did not refuse a policy that gained require_lockfile")
	}
	for _, cp := range fake.s.ActionsPolicies {
		if cp.Name == "deploy" && (cp.Enforcement != "evaluate" || len(cp.Rules) != 2) {
			t.Errorf("deploy = %+v, want it untouched", cp)
		}
	}
}
