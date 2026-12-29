---
title: Rulesets
sidebar:
  order: 5
---

Configure [GitHub repository rulesets](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/about-rulesets) — the modern replacement for classic branch protection rules, with richer controls and enforcement modes.

:::note
Rulesets and `branch_protection` are independent features. You can use either or both. Classic branch protection uses the [Branch Protection API](../branch-protection/), while rulesets use the [Repository Rulesets API](https://docs.github.com/en/rest/repos/rules).
:::

:::caution[GitHub Free plan limitation]
Repository rulesets are **not available** for private repositories on the GitHub Free plan. On Free plan private repos:

- **`import`** leaves rulesets out of the exported manifest with a warning that they could not be read (the Rulesets API returns HTTP 403), and `import --into` keeps the manifest's.
- **`plan`** fails for that repository with GitHub's message (`Upgrade to GitHub Pro or make this repository public to enable this feature.`) if your manifest declares rulesets for a Free plan private repo, or sets `rulesets: []` with `reconcile.rulesets: authoritative`. A `rulesets: []` that only opts out of the defaults' rulesets is not read, so it does not fail.

To use rulesets on private repositories, upgrade to GitHub Pro, GitHub Team, or GitHub Enterprise. Alternatively, use classic [`branch_protection`](../branch-protection/) on public repositories.
:::

## Example

```yaml
reconcile:
  rulesets: additive

spec:
  rulesets:
    - name: protect-main
      target: branch
      enforcement: active
      bypass_actors:
        - role: admin
          bypass_mode: always
      conditions:
        ref_name:
          include:
            - "refs/heads/main"
            - "refs/heads/release/*"
          exclude:
            - "refs/heads/sandbox/*"
      rules:
        pull_request:
          required_approving_review_count: 1
          dismiss_stale_reviews_on_push: true
          require_code_owner_review: false
          require_last_push_approval: false
          required_review_thread_resolution: false
          allowed_merge_methods: [squash, rebase]
        required_status_checks:
          strict_required_status_checks_policy: true
          contexts:
            - context: "ci/test"
              app: github-actions
        non_fast_forward: true
        update: false
        deletion: true
        creation: false
        required_linear_history: false
        required_signatures: false

    - name: protect-tags
      target: tag
      enforcement: evaluate
      conditions:
        ref_name:
          include: ["refs/tags/v*"]
      rules:
        deletion: true
        non_fast_forward: true
```

## Reconcile Mode

Rulesets are additive by default. gh-infra creates and updates rulesets listed in `spec.rulesets`, but it does not delete rulesets that exist on GitHub and are missing from YAML.

Set `reconcile.rulesets: authoritative` to make GitHub rulesets match YAML exactly:

```yaml
reconcile:
  rulesets: authoritative
spec:
  rulesets:
    - name: protect-main
      target: branch
      rules:
        non_fast_forward: true
```

With `authoritative`, any repository ruleset not declared in `spec.rulesets` is planned for deletion. To delete all repository rulesets:

```yaml
reconcile:
  rulesets: authoritative
spec:
  rulesets: []
```

`rulesets: null` and `rulesets:` are invalid. Use `[]` for an explicitly empty managed collection.

## Top-level Fields

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `name` | string | *required* | Ruleset name (must be unique within the repository) |
| `target` | string | `branch` on create | What the ruleset applies to: `branch` or `tag` |
| `enforcement` | string | `active` on create | `active` (enforced), `evaluate` (dry-run, logged but not enforced), or `disabled` |
| `bypass_actors` | list | `[]` on create | Actors who can bypass this ruleset. `[]` removes all actors from an existing ruleset |
| `conditions` | object | — | Which branches or tags the ruleset applies to |
| `rules` | object | *required* | The rules to enforce |

The defaults apply when a ruleset is created. See [Updating an existing ruleset](#updating-an-existing-ruleset) for what happens to settings you leave out afterwards.

## Updating an existing ruleset

GitHub replaces the whole ruleset on update, so gh-infra reads the current ruleset and changes only what the manifest sets. Everything the manifest leaves out keeps its current value:

- `target`, `enforcement`, `bypass_actors`, and `conditions`
- rules the manifest does not mention, including rule types gh-infra does not model (such as `merge_queue` or `commit_message_pattern`)
- parameters the manifest does not set, including ones gh-infra does not model (such as `pull_request.required_reviewers`)

`plan` compares only what the manifest sets, which is what `apply` changes.

`apply` updates the ruleset that `plan` read, by its ID. A changed `target` is an update of that ruleset, not a new one; change `conditions` with it when they name refs (`refs/heads/...` or `refs/tags/...`). If the ruleset was deleted, created again or renamed on GitHub after the plan, the update fails without changing anything; run the plan again.

To remove something, say so in the manifest:

```yaml
bypass_actors: []          # remove all bypass actors
rules:
  deletion: false          # toggle rules and update: false removes them
  pull_request: false      # remove the pull_request rule
  required_status_checks: false
```

Because settings you leave out are kept, a change made on GitHub to one of them stays and does not show up in `plan`. For example, a ruleset switched to `disabled` in the GitHub UI stays disabled if the manifest does not set `enforcement`. Set `enforcement` (and anything else you want enforced) explicitly. `reconcile.rulesets: authoritative` controls which rulesets exist, not the rules inside a ruleset you declare.

## Bypass Actors

Each entry allows a specific actor to bypass the ruleset. Specify the actor type by field name:

```yaml
bypass_actors:
  - role: admin              # Built-in role: admin, write, or maintain
    bypass_mode: always
  - team: maintainers        # Organization team by slug
    bypass_mode: pull_request
  - app: github-actions      # GitHub App by slug
    bypass_mode: always
  - org-admin: true          # Organization administrators
    bypass_mode: always
  - custom-role: reviewer    # Enterprise Cloud custom role by name
    bypass_mode: pull_request
```

| Field | Description |
|-------|-------------|
| `role` | Built-in repository role: `admin`, `write`, or `maintain` |
| `team` | Organization team slug (resolved via API) |
| `app` | GitHub App slug (resolved via API). Private apps that cannot be resolved are exported as `id:N` by `import`, which is accepted as-is by `plan` and `apply` |
| `org-admin` | `true` for organization administrators. `false` is an error: leave the entry out instead |
| `custom-role` | Enterprise Cloud custom role name (resolved via API) |
| `bypass_mode` | *required* `always` (pushes and PRs), `pull_request` (PRs only, branch rulesets only), or `exempt` (the rules are not run for the actor, and no bypass is recorded) |

Teams and custom roles are looked up in the organization that owns the repository, so one directory of manifests can manage repositories of several organizations.

Exactly one actor type field must be specified per entry. Names are automatically resolved to numeric IDs — see [Ruleset Identity Resolution](../../internals/ruleset-identity-resolution/) for details. `plan` resolves them, and stops when GitHub does not have a name.

### Reading the bypass actors

GitHub returns the bypass actors of a ruleset only to a token with write access to the ruleset (the Administration permission with write access), and leaves them out for any other, whether or not the ruleset has any. gh-infra does not read that as no actor:

- `plan` reports that the bypass actors cannot be read and leaves the repository out when the manifest sets `bypass_actors` for that ruleset, instead of planning them as a change. A token that only reads can plan a ruleset whose `bypass_actors` the manifest leaves out.
- `import` leaves `bypass_actors` out of that ruleset and says so, and `import --into` keeps the manifest's and warns that they could not be read.

## Conditions

Specify which branches or tags the ruleset targets using `fnmatch`-style patterns:

```yaml
conditions:
  ref_name:
    include:
      - "refs/heads/main"
      - "refs/heads/release/*"
    exclude:
      - "refs/heads/sandbox/*"
```

`ref_name` with at least one `include` pattern is required in `conditions`. To keep the refs a ruleset has on GitHub, leave `conditions` out.

A pattern is a full ref: `refs/heads/...` in a branch ruleset, `refs/tags/...` in a tag ruleset. GitHub does not accept a bare name such as `main` or `v*`. Special values: `~DEFAULT_BRANCH` matches the repository's default branch, `~ALL` matches all branches/tags.

## What fits the target

GitHub refuses some settings for the `target` of a ruleset. `validate` checks them when the manifest sets `target`; `plan` checks them against the target on GitHub when it does not.

- A tag ruleset takes no `pull_request` rule and no `bypass_mode: pull_request`, and only `refs/tags/...` patterns. A branch ruleset takes only `refs/heads/...` patterns.
- When `target` changes, what the manifest leaves out is kept and has to fit the new target too. For example, to turn a branch ruleset with a `pull_request` rule into a tag ruleset, set `pull_request: false` and new `conditions`; `plan` says what is in the way.
- gh-infra does not manage the rules of a push ruleset. It can change the `enforcement` and `bypass_actors` of one that exists on GitHub, but not its `target`, and `conditions` or a branch or tag rule in the manifest is an error.

## Rules

### `pull_request`

Require pull request reviews before merging:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `required_approving_review_count` | int | `0` | Number of required approving reviews (0–10) |
| `dismiss_stale_reviews_on_push` | bool | `false` | Dismiss approvals when new commits are pushed |
| `require_code_owner_review` | bool | `false` | Require review from code owners |
| `require_last_push_approval` | bool | `false` | Last pusher cannot self-approve |
| `required_review_thread_resolution` | bool | `false` | All review threads must be resolved |
| `allowed_merge_methods` | list | all three | Merge methods allowed for pull requests: `merge`, `squash`, `rebase` |

GitHub requires every parameter of this rule except `allowed_merge_methods`. When the rule is created, the ones you leave out are sent with the defaults above; `allowed_merge_methods` left out is not sent, and GitHub allows every method. On an existing rule, the ones you leave out keep their current values. Set `pull_request: false` to remove the rule.

`allowed_merge_methods` lists at least one method, each once. It is a set: `plan` does not show a change when GitHub has the same methods in another order.

### `required_status_checks`

Require specific CI checks to pass:

```yaml
rules:
  required_status_checks:
    strict_required_status_checks_policy: true
    do_not_enforce_on_create: true
    contexts:
      - context: "ci/test"
        app: github-actions
      - context: "ci/lint"
```

| Field | Type | Description |
|-------|------|-------------|
| `strict_required_status_checks_policy` | bool | Require branch to be up to date before merging |
| `do_not_enforce_on_create` | bool | Allow a branch or tag to be created when its commit has not passed the checks |
| `contexts[].context` | string | Name of the required status check |
| `contexts[].app` | string | *(optional)* GitHub App slug that must provide this check. Omit to accept any provider |

`plan` shows a check with its app, as in `ci/test (app: github-actions)`. An app on GitHub that this ruleset's `contexts` do not name is shown by its ID, as in `ci/test (app: id:15368)`.

GitHub requires both `contexts` and `strict_required_status_checks_policy`. When the rule is created, the ones you leave out are sent as no checks and `false`; `do_not_enforce_on_create` left out is not sent, and GitHub enforces the checks on creation. On an existing rule, leaving out any of them keeps the current value. Set `required_status_checks: false` to remove the rule.

### Toggle Rules

Simple on/off rules. Set to `true` to enable, `false` to remove; leaving one out keeps the current state:

| Field | Description |
|-------|-------------|
| `non_fast_forward` | Block force pushes to matching refs |
| `deletion` | Block deletion of matching refs |
| `creation` | Block creation of matching refs |
| `required_linear_history` | Require linear commit history (no merge commits) |
| `required_signatures` | Require signed commits |

### Update Rule

Set `update` to `true` to block updates to matching refs:

```yaml
update: true
```

For branch rulesets, use object form to control whether fork branches may pull
changes from their upstream repository:

```yaml
update:
  allows_fetch_and_merge: true
```

`allows_fetch_and_merge` maps to the REST API
`update_allows_fetch_and_merge` parameter and is not supported for tag rulesets.
GitHub may omit this parameter from API responses (for example, on user-owned
repositories). When it does, `plan` cannot detect drift for this field.

With the bool form (`update: true`), gh-infra does not manage
`allows_fetch_and_merge`: it neither compares nor changes the parameter, and an
existing value is kept.

## Rulesets vs Classic Branch Protection

| Feature | Classic `branch_protection` | `rulesets` |
|---------|----------------------------|------------|
| Multiple rules per branch | No (one rule per pattern) | Yes (rules stack) |
| Enforcement modes | On/off only | Active, evaluate (dry-run), disabled |
| Bypass control | Admin override only | Granular per role/team/app |
| Tag protection | No | Yes (`target: tag`) |
| Audit trail | No | Built-in version history |
| Merge queue | Separate config | Integrated as a rule type (Phase 2) |
| Metadata rules | No | Commit message patterns, etc. (Phase 2) |
