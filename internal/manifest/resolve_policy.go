package manifest

import (
	"context"
	"encoding/json"
	"fmt"
)

// Actor types of an Actions policy, as the GitHub API names them.
const (
	PolicyActorUser         = "User"
	PolicyActorRole         = "RepositoryRole"
	PolicyActorTeam         = "Team"
	PolicyActorApp          = "App"
	PolicyActorInstallation = "IntegrationInstallation"
)

// ResolvedPolicyActor is an actor of an Actions policy as the GitHub API takes it.
type ResolvedPolicyActor struct {
	ID   int
	Type string
}

// ResolveActionsPolicyActors converts the actors of a policy to numeric ID
// form, in order.
func (r *Resolver) ResolveActionsPolicyActors(ctx context.Context, actors []ActionsPolicyActor) ([]ResolvedPolicyActor, error) {
	resolved := make([]ResolvedPolicyActor, 0, len(actors))
	for _, a := range actors {
		ra, err := r.resolveActionsPolicyActor(ctx, a)
		if err != nil {
			return nil, err
		}
		resolved = append(resolved, ra)
	}
	return resolved, nil
}

func (r *Resolver) resolveActionsPolicyActor(ctx context.Context, a ActionsPolicyActor) (ResolvedPolicyActor, error) {
	if a.Type != "" {
		return ResolvedPolicyActor{ID: a.ID, Type: a.Type}, nil
	}
	if r == nil {
		return ResolvedPolicyActor{}, fmt.Errorf("no resolver to look up the actor's name")
	}
	switch {

	case a.User != "":
		if id, ok := parseIDPrefix(a.User); ok {
			return ResolvedPolicyActor{ID: id, Type: PolicyActorUser}, nil
		}
		id, err := r.resolveUserID(ctx, a.User)
		if err != nil {
			return ResolvedPolicyActor{}, fmt.Errorf("resolve user %q: %w", a.User, err)
		}
		return ResolvedPolicyActor{ID: id, Type: PolicyActorUser}, nil

	case a.Role != "":
		id, ok := roleIDs[a.Role]
		if !ok {
			return ResolvedPolicyActor{}, fmt.Errorf("unknown role %q (must be admin, write, or maintain)", a.Role)
		}
		return ResolvedPolicyActor{ID: id, Type: PolicyActorRole}, nil

	case a.CustomRole != "":
		id, err := r.resolveCustomRoleID(ctx, a.CustomRole)
		if err != nil {
			return ResolvedPolicyActor{}, fmt.Errorf("resolve custom role %q: %w", a.CustomRole, err)
		}
		return ResolvedPolicyActor{ID: id, Type: PolicyActorRole}, nil

	case a.Team != "":
		id, err := r.resolveTeamID(ctx, a.Team)
		if err != nil {
			return ResolvedPolicyActor{}, fmt.Errorf("resolve team %q: %w", a.Team, err)
		}
		return ResolvedPolicyActor{ID: id, Type: PolicyActorTeam}, nil

	case a.AI != "":
		id, err := r.ResolveAppID(ctx, a.AI)
		if err != nil {
			return ResolvedPolicyActor{}, fmt.Errorf("resolve ai %q: %w", a.AI, err)
		}
		return ResolvedPolicyActor{ID: id, Type: PolicyActorApp}, nil

	case a.Automation != "":
		id, ok := parseIDPrefix(a.Automation)
		if !ok {
			return ResolvedPolicyActor{}, fmt.Errorf("automation %q must be id:<number>", a.Automation)
		}
		return ResolvedPolicyActor{ID: id, Type: PolicyActorInstallation}, nil
	}
	return ResolvedPolicyActor{}, fmt.Errorf("actor has none of user, role, custom-role, team, ai, automation, or type with id")
}

// ReverseActionsPolicyActor converts a numeric actor back to name-based form
// for export. What cannot be named is written as "id:<number>", or as its
// type and ID for a type the name keys do not cover.
func (r *Resolver) ReverseActionsPolicyActor(ctx context.Context, id int, actorType, repo string) ActionsPolicyActor {
	idForm := fmt.Sprintf("id:%d", id)
	switch actorType {
	case PolicyActorUser:
		if login, err := r.reverseUserID(ctx, id); err == nil {
			return ActionsPolicyActor{User: login}
		}
		return ActionsPolicyActor{User: idForm}
	case PolicyActorRole:
		if name, ok := roleNames[id]; ok {
			return ActionsPolicyActor{Role: name}
		}
		return ActionsPolicyActor{CustomRole: idForm}
	case PolicyActorTeam:
		if slug, err := r.reverseTeamID(ctx, id); err == nil {
			return ActionsPolicyActor{Team: slug}
		}
		return ActionsPolicyActor{Team: idForm}
	case PolicyActorApp:
		if slug, err := r.reverseAppID(ctx, id, repo); err == nil {
			return ActionsPolicyActor{AI: slug}
		}
		return ActionsPolicyActor{AI: idForm}
	case PolicyActorInstallation:
		return ActionsPolicyActor{Automation: idForm}
	}
	return ActionsPolicyActor{Type: actorType, ID: id}
}

// reverseUserID returns the login of the user with the given ID.
func (r *Resolver) reverseUserID(ctx context.Context, id int) (string, error) {
	out, err := r.runner.Run(ctx, "api", fmt.Sprintf("user/%d", id))
	if err != nil {
		return "", err
	}
	var user struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(out, &user); err != nil || user.Login == "" {
		return "", fmt.Errorf("user ID %d has no login", id)
	}
	return user.Login, nil
}
