package manifest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/babarot/gh-infra/internal/gh"
)

// ErrNameNotFound marks a name GitHub answered that it does not have, for the
// token that asked. A name that could not be looked up is another error.
var ErrNameNotFound = errors.New("not found")

// parseIDPrefix checks if s has the form "id:<number>" and returns the numeric ID.
// This is used to handle unresolvable entities (private apps, deleted teams, etc.)
// that were exported with a numeric fallback by import.
func parseIDPrefix(s string) (int, bool) {
	if !strings.HasPrefix(s, "id:") {
		return 0, false
	}
	id, err := strconv.Atoi(s[3:])
	if err != nil {
		return 0, false
	}
	return id, true
}

// Well-known built-in repository role IDs.
var roleIDs = map[string]int{
	"admin":    5,
	"write":    4,
	"maintain": 2,
}

// roleNames is the reverse mapping of roleIDs.
var roleNames = map[int]string{
	5: "admin",
	4: "write",
	2: "maintain",
}

// ResolvedBypassActor is a bypass actor with numeric IDs ready for the GitHub API.
type ResolvedBypassActor struct {
	ActorID    int
	ActorType  string
	BypassMode string
}

// ResolvedEnvironmentReviewer is an environment reviewer with the numeric ID
// the GitHub API takes.
type ResolvedEnvironmentReviewer struct {
	Type string // User or Team
	ID   int
}

// Environment reviewer types, as the GitHub API names them.
const (
	EnvironmentReviewerUser = "User"
	EnvironmentReviewerTeam = "Team"
)

// ResolvedStatusCheck is a status check with optional numeric App ID.
type ResolvedStatusCheck struct {
	Context       string
	IntegrationID int // 0 = any provider
}

// Resolver resolves human-readable names to GitHub API numeric IDs.
//
// Teams and custom roles belong to an organization, so names are resolved
// against the owner of the repository being planned: get a resolver for it
// with For. NewResolver returns one bound to no owner.
type Resolver struct {
	runner gh.Runner
	owner  string

	// What was resolved, shared by every resolver from For and kept from
	// plan to apply: apply sends the ID that plan compared, even when the
	// name means another team by then.
	apps  *idCache // by slug: App slugs are global
	teams *idCache // by owner/slug
	roles *idCache // custom roles by owner/name
}

// idCache maps names to IDs. It is used concurrently. The first ID put for a
// name stays.
type idCache struct {
	mu  sync.Mutex
	ids map[string]int
}

func (c *idCache) get(slug string) (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.ids[slug]
	return id, ok
}

// put returns the ID kept for slug.
func (c *idCache) put(slug string, id int) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kept, ok := c.ids[slug]; ok {
		return kept
	}
	c.ids[slug] = id
	return id
}

// slugOf returns the slug cached for id.
func (c *idCache) slugOf(id int) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for slug, cachedID := range c.ids {
		if cachedID == id {
			return slug, true
		}
	}
	return "", false
}

// NewResolver creates a Resolver bound to no owner; use For to get one for a
// repository's owner.
func NewResolver(runner gh.Runner) *Resolver {
	return &Resolver{
		runner: runner,
		apps:   &idCache{ids: make(map[string]int)},
		teams:  &idCache{ids: make(map[string]int)},
		roles:  &idCache{ids: make(map[string]int)},
	}
}

// For returns a resolver for names in owner's organization, sharing the
// caches. For on a nil resolver returns nil, so "no resolver" stays nil.
func (r *Resolver) For(owner string) *Resolver {
	if r == nil {
		return nil
	}
	of := *r
	of.owner = owner
	return &of
}

// ownedKey is the cache key of a name in the owner's organization. GitHub
// ignores the case of both.
func (r *Resolver) ownedKey(name string) string {
	return strings.ToLower(r.owner + "/" + name)
}

// requireOwner fails when an owner-scoped lookup runs on a resolver from
// NewResolver without For, instead of querying "orgs//...".
func (r *Resolver) requireOwner() error {
	if r.owner == "" {
		return fmt.Errorf("internal error: resolver has no owner (use Resolver.For)")
	}
	return nil
}

// ResolveBypassActors converts name-based bypass actors to numeric ID form.
func (r *Resolver) ResolveBypassActors(ctx context.Context, actors []RulesetBypassActor) ([]ResolvedBypassActor, error) {
	var resolved []ResolvedBypassActor
	for _, a := range actors {
		ra, err := r.resolveBypassActor(ctx, a)
		if err != nil {
			return nil, err
		}
		resolved = append(resolved, ra)
	}
	return resolved, nil
}

func (r *Resolver) resolveBypassActor(ctx context.Context, a RulesetBypassActor) (ResolvedBypassActor, error) {
	switch {
	case a.Role != "":
		id, ok := roleIDs[strings.ToLower(a.Role)]
		if !ok {
			return ResolvedBypassActor{}, fmt.Errorf("unknown role %q (must be admin, write, or maintain)", a.Role)
		}
		return ResolvedBypassActor{ActorID: id, ActorType: "RepositoryRole", BypassMode: a.BypassMode}, nil

	case a.Team != "":
		id, err := r.resolveTeamID(ctx, a.Team)
		if err != nil {
			return ResolvedBypassActor{}, fmt.Errorf("resolve team %q: %w", a.Team, err)
		}
		return ResolvedBypassActor{ActorID: id, ActorType: "Team", BypassMode: a.BypassMode}, nil

	case a.App != "":
		id, err := r.ResolveAppID(ctx, a.App)
		if err != nil {
			return ResolvedBypassActor{}, fmt.Errorf("resolve app %q: %w", a.App, err)
		}
		return ResolvedBypassActor{ActorID: id, ActorType: "Integration", BypassMode: a.BypassMode}, nil

	case a.OrgAdmin != nil && *a.OrgAdmin:
		return ResolvedBypassActor{ActorID: 1, ActorType: "OrganizationAdmin", BypassMode: a.BypassMode}, nil

	case a.CustomRole != "":
		id, err := r.resolveCustomRoleID(ctx, a.CustomRole)
		if err != nil {
			return ResolvedBypassActor{}, fmt.Errorf("resolve custom role %q: %w", a.CustomRole, err)
		}
		return ResolvedBypassActor{ActorID: id, ActorType: "RepositoryRole", BypassMode: a.BypassMode}, nil

	default:
		return ResolvedBypassActor{}, fmt.Errorf("bypass actor must specify one of: role, team, app, org-admin, or custom-role")
	}
}

// ResolveEnvironmentReviewer converts a user login or team slug to the ID
// form the environments API takes.
func (r *Resolver) ResolveEnvironmentReviewer(ctx context.Context, rv EnvironmentReviewer) (ResolvedEnvironmentReviewer, error) {
	if rv.Team != "" {
		id, err := r.resolveTeamID(ctx, rv.Team)
		if err != nil {
			return ResolvedEnvironmentReviewer{}, fmt.Errorf("resolve team %q: %w", rv.Team, err)
		}
		return ResolvedEnvironmentReviewer{Type: EnvironmentReviewerTeam, ID: id}, nil
	}
	id, err := r.resolveUserID(ctx, rv.User)
	if err != nil {
		return ResolvedEnvironmentReviewer{}, fmt.Errorf("resolve user %q: %w", rv.User, err)
	}
	return ResolvedEnvironmentReviewer{Type: EnvironmentReviewerUser, ID: id}, nil
}

func (r *Resolver) resolveUserID(ctx context.Context, login string) (int, error) {
	out, err := r.runner.Run(ctx, "api", "users/"+gh.EscapeSegment(login))
	if err != nil {
		return 0, fmt.Errorf("fetch user %q: %w", login, err)
	}
	var user struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(out, &user); err != nil {
		return 0, fmt.Errorf("parse user %q response: %w", login, err)
	}
	return user.ID, nil
}

// ResolveStatusChecks converts name-based status checks to numeric ID form.
func (r *Resolver) ResolveStatusChecks(ctx context.Context, checks []RulesetStatusCheck) ([]ResolvedStatusCheck, error) {
	var resolved []ResolvedStatusCheck
	for _, c := range checks {
		rc := ResolvedStatusCheck{Context: c.Context}
		if c.App != "" {
			id, err := r.ResolveAppID(ctx, c.App)
			if err != nil {
				return nil, fmt.Errorf("resolve app %q for context %q: %w", c.App, c.Context, err)
			}
			rc.IntegrationID = id
		}
		resolved = append(resolved, rc)
	}
	return resolved, nil
}

// ResolveAppID resolves a GitHub App slug to its App ID.
// Accepts "id:<number>" form for private/unresolvable apps.
func (r *Resolver) ResolveAppID(ctx context.Context, slug string) (int, error) {
	if id, ok := parseIDPrefix(slug); ok {
		return id, nil
	}
	if id, ok := r.apps.get(slug); ok {
		return id, nil
	}
	out, err := r.runner.Run(ctx, "api", "apps/"+gh.EscapeSegment(slug))
	if errors.Is(err, gh.ErrNotFound) {
		return 0, fmt.Errorf("%w (GitHub does not show a private app by its slug; write id:<App ID> for one)", ErrNameNotFound)
	}
	if err != nil {
		return 0, fmt.Errorf("cannot read the app: %w", err)
	}
	var app struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(out, &app); err != nil {
		return 0, fmt.Errorf("parse app %q response: %w", slug, err)
	}
	if app.ID == 0 {
		return 0, fmt.Errorf("the response for app %q has no ID", slug)
	}
	return r.apps.put(slug, app.ID), nil
}

func (r *Resolver) resolveTeamID(ctx context.Context, slug string) (int, error) {
	if err := r.requireOwner(); err != nil {
		return 0, err
	}
	if id, ok := parseIDPrefix(slug); ok {
		return id, nil
	}
	if id, ok := r.teams.get(r.ownedKey(slug)); ok {
		return id, nil
	}
	out, err := r.runner.Run(ctx, "api", fmt.Sprintf("orgs/%s/teams/%s", r.owner, gh.EscapeSegment(slug)))
	if errors.Is(err, gh.ErrNotFound) {
		return 0, fmt.Errorf("%w in %s (no such team, or the token cannot see it)", ErrNameNotFound, r.owner)
	}
	if err != nil {
		return 0, fmt.Errorf("cannot read the team: %w", err)
	}
	var team struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(out, &team); err != nil {
		return 0, fmt.Errorf("parse team %q response: %w", slug, err)
	}
	if team.ID == 0 {
		return 0, fmt.Errorf("the response for team %q has no ID", slug)
	}
	return r.teams.put(r.ownedKey(slug), team.ID), nil
}

func (r *Resolver) resolveCustomRoleID(ctx context.Context, name string) (int, error) {
	if err := r.requireOwner(); err != nil {
		return 0, err
	}
	if id, ok := parseIDPrefix(name); ok {
		return id, nil
	}
	if id, ok := r.roles.get(r.ownedKey(name)); ok {
		return id, nil
	}
	// A 404 says that there is no list for this token, not that the role is
	// missing from it.
	out, err := r.runner.Run(ctx, "api", fmt.Sprintf("orgs/%s/custom-repository-roles", r.owner))
	if err != nil {
		return 0, fmt.Errorf("cannot read the custom roles of %s: %w", r.owner, err)
	}
	var resp struct {
		CustomRoles []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"custom_roles"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return 0, fmt.Errorf("parse custom roles response: %w", err)
	}
	for _, cr := range resp.CustomRoles {
		if cr.ID != 0 {
			r.roles.put(r.ownedKey(cr.Name), cr.ID)
		} else if strings.EqualFold(cr.Name, name) {
			return 0, fmt.Errorf("the response for custom role %q has no ID", name)
		}
	}
	if id, ok := r.roles.get(r.ownedKey(name)); ok {
		return id, nil
	}
	return 0, fmt.Errorf("%w in %s", ErrNameNotFound, r.owner)
}

// RoleNameFromID returns the role name for a known built-in RepositoryRole ID.
// Returns empty string for unknown IDs or non-RepositoryRole types.
func RoleNameFromID(actorID int, actorType string) string {
	if actorType != "RepositoryRole" {
		return ""
	}
	return roleNames[actorID]
}

// --- Reverse resolution (ID → name) for export/import ---

// ReverseBypassActor converts a numeric bypass actor back to name-based form.
func (r *Resolver) ReverseBypassActor(ctx context.Context, actorID int, actorType, bypassMode, repo string) RulesetBypassActor {
	switch actorType {
	case "RepositoryRole":
		if name, ok := roleNames[actorID]; ok {
			return RulesetBypassActor{Role: name, BypassMode: bypassMode}
		}
		// Unknown ID — likely a custom role, but we don't have the name without API call.
		// Fall back to custom-role with the ID as placeholder.
		return RulesetBypassActor{CustomRole: fmt.Sprintf("id:%d", actorID), BypassMode: bypassMode}

	case "Team":
		// Team requires reverse lookup: ID → slug
		slug, err := r.reverseTeamID(ctx, actorID)
		if err != nil {
			return RulesetBypassActor{Team: fmt.Sprintf("id:%d", actorID), BypassMode: bypassMode}
		}
		return RulesetBypassActor{Team: slug, BypassMode: bypassMode}

	case "Integration":
		slug, err := r.reverseAppID(ctx, actorID, repo)
		if err != nil {
			return RulesetBypassActor{App: fmt.Sprintf("id:%d", actorID), BypassMode: bypassMode}
		}
		return RulesetBypassActor{App: slug, BypassMode: bypassMode}

	case "OrganizationAdmin":
		return RulesetBypassActor{OrgAdmin: Ptr(true), BypassMode: bypassMode}

	default:
		return RulesetBypassActor{Role: fmt.Sprintf("unknown:%s:%d", actorType, actorID), BypassMode: bypassMode}
	}
}

// ReverseStatusCheck converts a numeric status check back to name-based form.
func (r *Resolver) ReverseStatusCheck(ctx context.Context, context_ string, integrationID int, repo string) RulesetStatusCheck {
	if integrationID == 0 {
		return RulesetStatusCheck{Context: context_}
	}
	slug, err := r.reverseAppID(ctx, integrationID, repo)
	if err != nil {
		return RulesetStatusCheck{Context: context_, App: fmt.Sprintf("id:%d", integrationID)}
	}
	return RulesetStatusCheck{Context: context_, App: slug}
}

func (r *Resolver) reverseTeamID(ctx context.Context, id int) (string, error) {
	if err := r.requireOwner(); err != nil {
		return "", err
	}
	// List teams and find by ID
	out, err := r.runner.Run(ctx, "api", fmt.Sprintf("orgs/%s/teams", r.owner), "--paginate")
	if err != nil {
		return "", err
	}
	var teams []struct {
		ID   int    `json:"id"`
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal(out, &teams); err != nil {
		return "", err
	}
	for _, t := range teams {
		if t.ID == id {
			return t.Slug, nil
		}
	}
	return "", fmt.Errorf("team ID %d not found", id)
}

func (r *Resolver) reverseAppID(ctx context.Context, id int, repo string) (string, error) {
	// Check cache (reverse)
	if slug, ok := r.apps.slugOf(id); ok {
		return slug, nil
	}
	if err := r.requireOwner(); err != nil {
		return "", err
	}
	// Discover App slug from check-runs on the repo's default branch
	out, err := r.runner.Run(ctx, "api",
		fmt.Sprintf("repos/%s/%s/commits/HEAD/check-runs", r.owner, repo),
		"--jq", ".check_runs",
	)
	if err == nil {
		var checkRuns []struct {
			App struct {
				ID   int    `json:"id"`
				Slug string `json:"slug"`
			} `json:"app"`
		}
		if err := json.Unmarshal(out, &checkRuns); err == nil {
			for _, cr := range checkRuns {
				r.apps.put(cr.App.Slug, cr.App.ID)
				if cr.App.ID == id {
					return cr.App.Slug, nil
				}
			}
		}
	}
	return "", fmt.Errorf("app ID %d not found in check-runs for %s/%s", id, r.owner, repo)
}
