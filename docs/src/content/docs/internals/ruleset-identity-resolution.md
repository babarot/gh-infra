---
title: Ruleset Identity Resolution
---

GitHub Rulesets identify bypass actors and status check providers by numeric IDs internally. gh-infra abstracts this away — you write human-readable names in YAML, and gh-infra resolves them to numeric IDs when calling the GitHub API.

## Bypass Actors

Each bypass actor in a ruleset is one of five types. You specify the type by field name:

```yaml
bypass_actors:
  - role: admin                # Built-in repository role
    bypass_mode: always
  - team: maintainers          # Organization team (by slug)
    bypass_mode: pull_request
  - app: github-actions        # GitHub App (by slug)
    bypass_mode: always
  - org-admin: true            # Organization administrators
    bypass_mode: always
  - custom-role: reviewer      # Enterprise Cloud custom role (by name)
    bypass_mode: pull_request
```

Exactly one type field must be specified per entry. `bypass_mode` is required for all of them.

### How Each Type Resolves

```mermaid
flowchart TB
    subgraph resolve["YAML → GitHub API"]
        direction TB
        R1["role: admin"] -->|"hardcoded mapping"| R1out["actor_id: 5<br/>actor_type: RepositoryRole"]
        R2["team: maintainers"] -->|"GET /orgs/{org}/teams/{slug}"| R2out["actor_id: N<br/>actor_type: Team"]
        R3["app: github-actions"] -->|"GET /apps/{slug}"| R3out["actor_id: 15368<br/>actor_type: Integration"]
        R4["org-admin: true"] -->|"fixed value"| R4out["actor_id: 1<br/>actor_type: OrganizationAdmin"]
        R5["custom-role: reviewer"] -->|"GET /orgs/{org}/custom-repository-roles"| R5out["actor_id: N<br/>actor_type: RepositoryRole"]
    end
```

#### `role` — Built-in Repository Role

Maps to a hardcoded, stable numeric ID. No API call needed.

| Name | API actor_id | Description |
|------|-------------|-------------|
| `admin` | 5 | Full repository admin access |
| `write` | 4 | Push access, manage issues/PRs |
| `maintain` | 2 | Manage repo settings without admin |

These IDs are not officially documented by GitHub but are stable across GitHub.com, GHES, and all major IaC providers.

#### `team` — Organization Team

Resolved via `GET /orgs/{org}/teams/{slug}` → `.id`.

- Requires `read:org` scope (included in default `gh auth` scopes), or the organization permission Members (read) of a fine-grained or GitHub App token, for `plan` as well as `apply`
- Only available for organization-owned repositories
- Works for nested (child) teams

#### `app` — GitHub App

Resolved via `GET /apps/{slug}` → `.id`. This is a public, unauthenticated endpoint.

The resolved value is the **App ID** (globally unique to the app), not the Installation ID. For example, `github-actions` resolves to App ID `15368`.

#### `org-admin` — Organization Administrators

No resolution needed. GitHub ignores the `actor_id` for this type — the API accepts any value. gh-infra sends `1` by convention.

:::note
GitHub.com returns `null` (0 in Go) for OrganizationAdmin actor_id, while GHES returns `1`. gh-infra handles this by comparing only the actor type during diff, ignoring the numeric ID entirely. This prevents false drift.
:::

#### `custom-role` — Enterprise Cloud Custom Role

Resolved via `GET /orgs/{org}/custom-repository-roles` → matched by name → `.id`.

Only available on GitHub Enterprise Cloud organizations with custom repository roles configured. A fine-grained or GitHub App token needs the organization permission Custom repository roles (read), for `plan` as well as `apply`.

## Status Check App

The `app` field in `required_status_checks` identifies which GitHub App must provide the check:

```yaml
rules:
  required_status_checks:
    contexts:
      - context: "CI Gate"
        app: github-actions    # Only GitHub Actions can satisfy this check
      - context: "lint"        # Any provider accepted (app omitted)
```

### Resolution

**Forward (YAML → API):** Resolved via `GET /apps/{slug}` → `.id`, same as bypass actor apps. The resolved App ID is sent as `integration_id` in the API payload.

**Reverse (API → YAML on import):** Resolved via `GET /repos/{owner}/{repo}/commits/HEAD/check-runs`. Each check run includes the providing App's ID and slug, so gh-infra discovers the slug by matching the `integration_id` against check run results.

### Omission Behavior

| `app` field | API behavior |
|---|---|
| **Specified** (e.g., `app: github-actions`) | Only the named App can satisfy the check |
| **Omitted** | Any provider matching the context name satisfies the check |

For most users, omitting `app` is sufficient. Specify it only when you need to ensure a specific App provides the check — for example, to prevent a third-party app from satisfying a check by using the same name.

## Resolution Caching

Within a single `plan`, `apply`, or `import` execution, the ID of a team, app or custom role is kept once it is resolved, and is not looked up again. A lookup that failed is not kept.

`apply` sends the IDs its plan resolved. If a team is deleted between the two and another one gets its name, the new team is not let through; if GitHub refuses the ID of a deleted team, the change fails.

## Error Handling

`plan` resolves the names of every ruleset in the manifest, those to create included, before it compares anything. `apply` plans first, so it makes no change with a name that did not resolve.

- GitHub does not have the name (404 for a team or an app, or a custom role missing from the organization's list): the whole command stops, as for other mistakes in a manifest. GitHub answers 404 for a team the token cannot see too, and for a private app; write `id:<App ID>` for a private app.
- The name could not be looked up (the token lacks a permission, or GitHub does not answer): the repository is reported and left out, the others go on, and the command exits with `1`.

## Reverse Resolution on Import

When `gh infra import` exports a repository's rulesets, numeric IDs from the API are converted back to human-readable names:

| API response | Exported YAML |
|---|---|
| `actor_id: 5, actor_type: RepositoryRole` | `role: admin` |
| `actor_id: N, actor_type: Team` | `team: {slug}` (resolved via org teams API) |
| `actor_id: N, actor_type: Integration` | `app: {slug}` (resolved via check-runs API) |
| `actor_type: OrganizationAdmin` | `org-admin: true` |
| `integration_id: N` in status checks | `app: {slug}` (resolved via check-runs API) |

If reverse resolution fails, the export falls back to `app: "id:N"` format. This commonly happens with **private GitHub Apps** that are not publicly resolvable via `GET /apps/{slug}` and have no check-runs on the repository.

The `id:N` format is fully functional — `plan` and `apply` accept it as-is and resolve the numeric ID directly, bypassing slug lookup. No manual correction is required, though you may replace it with the actual slug for readability if you know it.
