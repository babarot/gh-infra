---
title: Actions
sidebar:
  order: 8
---

Manage GitHub Actions permissions, SHA pinning, workflow defaults, allowed actions, fork PR approval policies and workflow settings, and Actions policies (which events may start a workflow).

## Example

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
      verified_allowed: false
      patterns_allowed:
        - "actions/*"
        - "slackapi/slack-github-action@*"
    fork_pr_approval: first_time_contributors   # public repositories
    fork_pr_workflows:                          # private and internal repositories
      run_workflows_from_fork_pull_requests: true
      send_write_tokens_to_workflows: false
      send_secrets_and_variables: false
      require_approval_for_fork_pr_workflows: true
```

## Permissions

| Field | Type | Values | Description |
|-------|------|--------|-------------|
| `enabled` | bool | | Enable or disable Actions for this repository. `false` stops all workflows. Required when any other actions field is set, due to a GitHub API limitation |
| `allowed_actions` | string | `all`, `local_only`, `selected` | Which Actions are allowed to run |
| `sha_pinning_required` | bool | | Require actions to be pinned to a full commit SHA instead of tags or branches |

:::note
While `enabled: false`, gh-infra neither applies nor compares `allowed_actions`, `sha_pinning_required` or `selected_actions`: GitHub rejects `allowed_actions` for a repository with Actions disabled and stops reporting it. Values set there, including ones inherited from a `RepositorySet`'s defaults, take effect again once `enabled` is `true`.
:::

:::tip
`sha_pinning_required: true` is a strong supply-chain hardening default for repositories that use third-party actions.
:::

### `allowed_actions` values

| Value | Description |
|-------|-------------|
| `all` | Any action from any repository can be used |
| `local_only` | Only actions defined in the same repository or owner can be used |
| `selected` | Only actions matching `selected_actions` patterns can be used |

## Workflow Permissions

Control the default permissions granted to `GITHUB_TOKEN` in workflows.

| Field | Type | Values | Description |
|-------|------|--------|-------------|
| `workflow_permissions` | string | `read`, `write` | Default `GITHUB_TOKEN` scope. GitHub recommends `read` (least privilege) |
| `can_approve_pull_requests` | bool | | Allow workflows to create and approve pull request reviews |

:::caution
`write` + `can_approve_pull_requests: true` allows workflows to approve and merge their own PRs. Use `read` + `false` unless you have a specific need.
:::

## Selected Actions

Only applies when `allowed_actions: selected`. Specifying `selected_actions` without `allowed_actions: selected` is a validation error.

```yaml
spec:
  actions:
    enabled: true
    allowed_actions: selected
    selected_actions:
      github_owned_allowed: true
      verified_allowed: false
      patterns_allowed:
        - "actions/*"
        - "slackapi/slack-github-action@*"
        - "my-org/*"
```

| Field | Type | Description |
|-------|------|-------------|
| `github_owned_allowed` | bool | Allow GitHub-owned actions (`actions/*`, `github/*`) |
| `verified_allowed` | bool | Allow actions by Marketplace verified creators |
| `patterns_allowed` | list | Glob patterns for allowed actions (e.g. `actions/*`, `owner/repo@*`). `[]` removes all patterns |

A field you leave out of `selected_actions` keeps its current value on GitHub, and `plan` compares only the fields you set.

## Fork PR Approval

Control when manual approval is required before running workflows on pull requests from forks.

| Field | Type | Values | Description |
|-------|------|--------|-------------|
| `fork_pr_approval` | string | See below | Approval policy for fork PR workflows |

| Value | Description |
|-------|-------------|
| `first_time_contributors_new_to_github` | Require approval only for brand-new GitHub accounts (default) |
| `first_time_contributors` | Require approval for first-time contributors to this repository |
| `all_external_contributors` | Require approval for all contributors without write access (most strict) |

:::tip
For open-source projects, `all_external_contributors` is the safest choice to prevent malicious `pull_request_target` attacks.
:::

`fork_pr_approval` is not available on private repositories. `validate` rejects it when the manifest sets `visibility: private`, and `plan` fails for the repository when GitHub reports the setting as unavailable.

## Fork PR Workflows

Control how workflows run for pull requests from forks of a **private or internal** repository. A public repository has [`fork_pr_approval`](#fork-pr-approval) instead; GitHub has one of the two for a repository, by its visibility.

```yaml
spec:
  visibility: private
  actions:
    enabled: true
    fork_pr_workflows:
      run_workflows_from_fork_pull_requests: true
      require_approval_for_fork_pr_workflows: true
```

| Field | Type | Description |
|-------|------|-------------|
| `run_workflows_from_fork_pull_requests` | bool | Run workflows for pull requests from forks |
| `send_write_tokens_to_workflows` | bool | Give those workflows a `GITHUB_TOKEN` with write permission |
| `send_secrets_and_variables` | bool | Give those workflows the repository's secrets and variables |
| `require_approval_for_fork_pr_workflows` | bool | Require approval before they run |

The fields are those of the GitHub API. Fields the manifest leaves out are left as they are; `apply` reads the current ones and sends all four, because GitHub requires `run_workflows_from_fork_pull_requests` in every request.

GitHub saves the last three as `false` while `run_workflows_from_fork_pull_requests` is `false`, and answers 204 to a request that sets them. Setting one of them to `true` there would show the same change after every `apply`, so it is an error: `validate` rejects it when the manifest sets both, and `plan` when it sets one and the repository has `run_workflows_from_fork_pull_requests: false` (or the manifest sets it to `false`). For a repository that does not exist yet, or that the same plan makes private or internal, GitHub has nothing to read, so the manifest has to set `run_workflows_from_fork_pull_requests: true` for `plan` to accept another field set to `true`.

Turning `run_workflows_from_fork_pull_requests` off turns the other three off with it. A field the manifest leaves out is left alone, so `plan` fails when the manifest sets `run_workflows_from_fork_pull_requests: false` and leaves out one that is `true`, or one GitHub has nothing to read for yet (a repository that does not exist yet, or that the same plan makes private or internal): set it to `false` as well. Otherwise it would be turned off without the manifest saying so, and stay `false` with nothing in any plan when `run_workflows_from_fork_pull_requests` is turned on again.

`fork_pr_workflows` is not available on public repositories, as `fork_pr_approval` is not on private ones. `validate` rejects it when the manifest sets `visibility: public`, and `plan` fails for a repository that is public. In a `RepositorySet`, put it in the entries of the private and internal repositories, not in the defaults: a public repository inheriting it fails.

A repository the same plan makes private or internal is planned with every field the manifest sets, since GitHub has none while it is public; `apply` changes the visibility first.

## Actions Policies

Actions policies (GitHub calls them workflow execution protections) decide which events and which actors may start a workflow in the repository. They are declared in `spec.actions_policies`, next to `actions`, and matched with the policies of the repository by `name`.

```yaml
reconcile:
  actions_policies: additive

spec:
  actions_policies:
    - name: Allow pull_request_target for auto-merge
      enforcement: active
      workflow_path:
        include:
          - ".github/workflows/auto-merge.yml"
      rules:
        restrict_action_events:
          allowed_events:
            - pull_request_target
        restrict_actions_actors:
          allowed_actors:
            - user: octocat
            - role: write
            - team: platform
    - name: Block everything but main
      enforcement: evaluate
      workflow_path:
        include:
          - "~ALL"
      rules:
        restrict_action_events:
          allowed_events:
            - push
```

| Field | Type | Values | Description |
|-------|------|--------|-------------|
| `name` | string | | Name of the policy. It is the key: policies are matched by name, and two policies of a repository cannot share one |
| `enforcement` | string | `active`, `evaluate`, `disabled` | `evaluate` records what the policy would block without blocking it |
| `workflow_path` | object | | The workflows the policy applies to. Left out, a new policy applies to every workflow and an existing one keeps its workflows |
| `rules` | object | | The rules of the policy, below |

`workflow_path` takes `include` and `exclude` lists of [fnmatch](https://docs.github.com/en/actions/how-tos/administer/control-workflow-execution) patterns on the path of the workflow (`.github/workflows/deploy.yml`, `.github/workflows/release-*.yml`, `.github/workflows/**`), or `"~ALL"` alone in `include` for every workflow. It needs at least one pattern. A list you leave out keeps its current value; `[]` clears it. `include: []` with an `exclude` list applies the policy to every workflow except those, so to exempt a few workflows write only `exclude` (a new policy gets `include: []`).

| Rule | Description |
|------|-------------|
| `restrict_action_events` | Only the events in `allowed_events` can start a workflow. `validate` rejects an event that is not one of [the API's](https://docs.github.com/en/rest/actions/policies) |
| `restrict_actions_actors` | Only the actors in `allowed_actors` can start a workflow |

A rule you leave out is left as it is on GitHub, including rules gh-infra does not manage: `apply` reads the policy and sends its rules back with only the ones you declare changed. `allowed_events` and `allowed_actors` are compared without regard to order, and the list you declare replaces the whole list, so an actor you leave out is removed. An empty list (`[]`) means nobody, or no event, can start a workflow; a key with no value is refused as a likely mistake.

`apply` updates or deletes the policy that `plan` read, by its ID. If the policy was deleted or created again on GitHub after the plan, the change fails and nothing is written, and the same for an update of a policy that was renamed; run the plan again.

Each actor takes exactly one of these keys:

| Key | Value |
|-----|-------|
| `user` | Login of a user or a bot (`renovate[bot]`). A bot is sent as a `Bot`, as GitHub stores it |
| `role` | `admin`, `write` or `maintain` |
| `custom-role` | Enterprise Cloud custom role name (resolved via API) |
| `team` | Team slug |
| `ai` | Slug of a GitHub App, or `id:<number>`: the "AI" tab of GitHub (agents such as Copilot are Apps) |
| `automation` | `id:<number>`: the "Automations" tab of GitHub (app installations such as Renovate). GitHub has no name for it, so only the ID is accepted |
| `type` and `id` | The type (`User`, `Bot`, `Team`, `BusinessTeam`, `EnterpriseTeam`, `IntegrationInstallation`, `App`, `RepositoryRole`) and ID GitHub uses, for what the keys above do not cover |

Names are resolved to IDs the way the actors of a [ruleset](../rulesets/) are, and a name GitHub cannot resolve fails `plan`. `id:<number>` is accepted where a name is.

Policies are not deleted unless `reconcile.actions_policies: authoritative` is set and `spec.actions_policies` is in the manifest, as for [rulesets](../rulesets/). `actions_policies: []` with authoritative reconcile deletes every policy of the repository.

:::note
Only the policies of the repository itself are managed. Policies that apply from the organization or the enterprise, and the default rule GitHub adds to public repositories that blocks `pull_request_target`, are neither read nor changed.
:::

:::caution
The `require_lockfile` rule (in preview on GitHub) cannot be managed: GitHub shows it in its UI and returns it from the API, but rejects it in a write, and a write without it removes it. A manifest that declares it is rejected. A policy that has it is read and left alone, but `plan` fails the repository if the manifest would change that policy, because applying the change would remove the rule. Change such a policy on GitHub, or leave it out of the manifest. `import` does not export the rule, and exports Actions policies; actors are written by name where GitHub can say them, and as `id:<number>` or `type` and `id` where it cannot.
:::

## What Is Not Managed

The following Actions settings are **not yet supported** by gh-infra:

- Artifact and log retention period
- Cache retention and storage limits
- OIDC subject claim customization
- Custom deployment protection rules of environments (GitHub Apps); environments themselves are managed under [Environments](./environments/)
- Self-hosted runner configuration
- Actions policies of organizations and enterprises
