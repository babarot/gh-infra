# Actions

## Basic Shape

```yaml
spec:
  actions:
    enabled: true
    allowed_actions: selected
    sha_pinning_required: true
    workflow_permissions: read
    can_approve_pull_requests: false
    selected_actions:
      github_owned_allowed: true
      patterns_allowed:
        - "actions/*"
    fork_pr_approval: all_external_contributors   # public repos only
    fork_pr_workflows:                            # private / internal repos only
      run_workflows_from_fork_pull_requests: true
      send_write_tokens_to_workflows: false
      send_secrets_and_variables: false
      require_approval_for_fork_pr_workflows: true
```

- `selected_actions` fields left out keep their current values; `patterns_allowed: []` removes all patterns
- With `enabled: false`, `allowed_actions`, `sha_pinning_required` and `selected_actions` are neither sent nor compared (GitHub rejects `allowed_actions` while Actions is disabled)

## Validation Traps

- If any `actions.*` field other than `enabled` is set, `enabled` must also be set
- `selected_actions` requires `allowed_actions: selected`
- `fork_pr_workflows` is for private / internal repos only: `validate` rejects it with `visibility: public`; `plan` fails a repo that is public. `fork_pr_approval` is the reverse. In a RepositorySet put it in the private entries, not in defaults (a public entry inheriting it fails)
- `fork_pr_workflows`: GitHub saves `send_write_tokens_to_workflows`, `send_secrets_and_variables` and `require_approval_for_fork_pr_workflows` as `false` while `run_workflows_from_fork_pull_requests` is `false` (answering 204), so `true` for them there never converges: `validate` rejects it when the manifest sets both, `plan` when the effective run (manifest, else GitHub) is `false`, or, for a new repo or one made private in the same plan, when the manifest does not set run to `true`. Turning run off also fails `plan` when the manifest leaves out one of the other three that is `true`, or that GitHub has nothing to read for yet (new repo, or made private in the same plan): set it to `false` too, since a field left out is never changed unasked

## Important Fields

- `allowed_actions`: `all`, `local_only`, `selected`
- `sha_pinning_required`: require full SHA pinning for actions
- `workflow_permissions`: `read` or `write`
- `can_approve_pull_requests`: allow workflows to approve PRs
- `fork_pr_approval`: `first_time_contributors_new_to_github`, `first_time_contributors`, `all_external_contributors`; not available on private repositories (validate rejects it with `visibility: private`; otherwise plan fails the repo on GitHub's 422)
- `fork_pr_workflows.*`: four bools, API names; left-out fields keep their value; `apply` reads the current four and PUTs all of them (`run_workflows_from_fork_pull_requests` is required in every PUT), then reads again and fails if GitHub did not keep them. A repo the same plan makes private is planned with every field the manifest sets

Prefer `workflow_permissions: read` and `can_approve_pull_requests: false` unless the repo needs stronger automation.

## Actions Policies

`spec.actions_policies` (workflow execution protections), matched with the repository's own policies by `name`. Policies of the organization or enterprise, and GitHub's default `pull_request_target` block for public repos, are neither read nor changed.

```yaml
reconcile:
  actions_policies: additive     # authoritative deletes undeclared policies
spec:
  actions_policies:
    - name: Allow pull_request_target for auto-merge
      enforcement: active        # required: active | evaluate | disabled
      workflow_path:             # optional; left out: new = every workflow, existing = kept
        include: [".github/workflows/auto-merge.yml"]   # fnmatch patterns, or ["~ALL"] alone
        exclude: []              # [] clears; a list left out keeps its value. include: [] + exclude = every workflow except those
      rules:
        restrict_action_events:
          allowed_events: [pull_request_target]   # compared without regard to order
        restrict_actions_actors:
          allowed_actors:        # replaces the whole list; order ignored
            - user: octocat      # exactly one key per actor
            - role: write        # admin | write | maintain
            - team: platform     # also: custom-role, ai (slug or id:N), automation (id:N only)
            - {type: Bot, id: 5} # the API's own form, for any other type
```

- `rules` is keyed by rule type: `restrict_action_events` and `restrict_actions_actors` only; `require_lockfile` is rejected (the API reads it but rejects it in a write). A rule left out is left alone, including rules gh-infra does not model: `apply` reads the policy and PUTs the full rules array with only the declared rules changed
- `validate` rejects: a missing or unknown `enforcement`; `workflow_path` with no pattern; `~ALL` mixed with other `include` patterns or in `exclude`; empty, repeated or unknown events (only the 36 the REST API lists, e.g. `pull_request`, not `pull_requests`)
- A policy's conditions and rules are not in the list API, so `plan` reads each policy on its own; two policies with one name fail the repo (matched by name). `apply` updates or deletes the policy `plan` read, by ID: one deleted, created again or (for an update) renamed since fails the change; run plan again
- `evaluate` is accepted on a user-owned public repo (the docs say Enterprise only; observed to work)
- Actor names resolve like ruleset bypass actors; an unresolvable name fails `plan`. `user:` (login or `id:N`) is looked up for its type: a bot (`renovate[bot]`) is sent as `Bot`, since GitHub stores it so and a `User` would never converge. `automation` (the "Automations" tab) has no name, so it is `id:N` only; `validate` rejects an actor with no key or more than one
- A policy that has `require_lockfile` (set in the GitHub UI) is read and left alone, but changing it fails `plan` (a write cannot carry the rule and without it the rule is removed); delete is fine. `import` does not export the rule
- Exported by `import` (actors by name where possible, a bot as `user: <login>`, else `id:N` or `type`+`id`). A `user: id:N` GitHub cannot find (deleted user) is sent as a `User` without failing `plan`
