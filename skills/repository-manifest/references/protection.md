# Protection

## Reconcile

Collections (`rulesets`, `branch_protection`) are additive by default. Use top-level `reconcile` to opt into authoritative mode, which deletes remote entries not declared in YAML.

```yaml
reconcile:
  rulesets: authoritative
  branch_protection: additive

spec:
  rulesets:
    - name: protect-main
      ...
```

Modes:

- `additive` (default): create/update declared entries; undeclared remote entries are left untouched
- `authoritative`: YAML is the source of truth; undeclared remote entries are deleted

Rules:

- `reconcile` without the corresponding `spec` collection is no-op; a collection is managed only when it appears in `spec`
- Use `spec.rulesets: []` with `reconcile.rulesets: authoritative` to delete all remote rulesets
- `rulesets: null` / `rulesets:` (explicit null) is invalid; use `[]` for empty managed collections
- `plan` output shows delete reason with the reconcile policy (e.g., `not declared; reconcile.rulesets=authoritative`)

## Rulesets

Prefer `rulesets` for new configurations.

```yaml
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
          include: ["refs/heads/main"]
      rules:
        pull_request:
          required_approving_review_count: 1
        required_status_checks:
          strict_required_status_checks_policy: true
          contexts:
            - context: "ci/test"
              app: github-actions
        non_fast_forward: true
```

### Toggle Rules

Simple on/off rules — set to `true` to enable:

- `non_fast_forward` — block force pushes
- `deletion` — block ref deletion
- `creation` — block ref creation
- `required_linear_history` — require linear commit history
- `required_signatures` — require signed commits

The `update` rule accepts either bool form or object form:

```yaml
update: true
```

```yaml
update:
  allows_fetch_and_merge: true
```

`allows_fetch_and_merge` is only supported for branch rulesets. With the bool form, gh-infra does not manage `allows_fetch_and_merge` (it neither sends nor compares it).

### Conditions

Use `fnmatch`-style patterns on full refs: `refs/heads/...` in a branch ruleset, `refs/tags/...` in a tag ruleset, in `include` and `exclude`. A bare name (`main`, `v*`) is an error. Special values: `~DEFAULT_BRANCH`, `~ALL`.

`conditions` without `ref_name` (or with an empty `include`) is an error; to keep the refs on GitHub, leave `conditions` out.

### Other Rules

- each ruleset `name` must be unique
- each bypass actor must set exactly one of `role`, `team`, `app`, `org-admin`, `custom-role`
- `org-admin: false` is an error; remove the entry
- `bypass_mode` is required for every actor, `org-admin` included: `always`, `pull_request` (branch rulesets only), `exempt` (the rules are not run for the actor)
- plan resolves `team`, `app` and `custom-role` names, and the `app` of a status check: one that GitHub does not have (404, also for a team the token cannot see or a private app; use `id:<App ID>` for the latter) stops the whole plan, one that cannot be looked up (403, 5xx) skips the repository; apply sends the IDs plan resolved
- `team` and `custom-role` are resolved in the organization that owns the repository (each repo its own), so manifests for several orgs can share a directory
- updating an existing ruleset changes only what the manifest sets; omitted `target`, `enforcement`, `bypass_actors`, `conditions`, rules (including types gh-infra does not model) and rule parameters keep their current values, and plan compares only what is set
- a tag ruleset takes no `pull_request` rule and no `bypass_mode: pull_request`; validate checks it when `target` is set, plan against the target on GitHub otherwise
- changing `target` updates the same ruleset in place, and what the manifest leaves out is kept and must fit too: change `conditions` with it when they name `refs/heads/...` or `refs/tags/...`, and set `pull_request: false` when going to `tag`; plan says what is in the way
- a push ruleset on GitHub: only `enforcement` and `bypass_actors` can be changed
- GitHub returns a ruleset's `bypass_actors` only to a token with write access to it (Administration: write) and leaves the key out otherwise, which is not "no actor": when the manifest sets `bypass_actors` for that ruleset `plan` fails the repository (`cannot read bypass_actors of ruleset "x" of org/repo`); when it leaves them out, plan works with a read-only token. `import` leaves them out and reports `rulesets.<name>.bypass_actors`, `import --into` keeps the manifest's with a warning
- remove with `bypass_actors: []`, a toggle or `update` set to `false`, `pull_request: false`, `required_status_checks: false`
- `pull_request` parameters left out are `0` / `false`, and `required_status_checks` ones are no checks / `false`, only when the rule is created
- `required_status_checks.do_not_enforce_on_create`: `true` lets a branch or tag be created when its commit has not passed the checks; left out, it is not sent (a new rule enforces them, an existing one keeps its value)
- `pull_request.required_approving_review_count`: 0 to 10 (validate); `required_reviews` of branch protection stops at 6
- `pull_request.allowed_merge_methods`: a non-empty list of `merge`, `squash`, `rebase`, each once; compared as a set; left out, it is not sent (a new rule allows all three, an existing one keeps its list)
- set `enforcement` explicitly to keep a ruleset enforced; a UI change to an omitted field is not reverted

## Classic Branch Protection

Use when you need classic settings rather than rulesets:

```yaml
spec:
  branch_protection:
    - pattern: main
      required_reviews: 1
      dismiss_stale_reviews: true
      require_code_owner_reviews: false
      require_status_checks:
        strict: true
        contexts: ["ci / test"]
      enforce_admins: false
      allow_force_pushes: false
      allow_deletions: false
```

Each `pattern` must be unique.

- updating a protected branch changes only what the manifest sets; omitted fields and settings gh-infra does not model (`require_last_push_approval`, dismissal restrictions, bypass and push allowances, `lock_branch`, ...) keep their current values, and plan compares only what is set
- `required_reviews` (0 to 6) with any value, `0` included, requires a pull request before merging (direct pushes are rejected, an admin's only with `enforce_admins: true`); so do `dismiss_stale_reviews: true` and `require_code_owner_reviews: true`. `false` for the last two does not. When it turns the requirement on, plan shows `+ pull_request  enabled` (not a manifest field)
- to not require pull requests, leave all three out; never write `required_reviews: 0` for that. gh-infra cannot turn an existing requirement off, and a RepositorySet entry cannot take back the defaults' `required_reviews`
- older versions of `import` wrote `required_reviews: 0` and the two `false` for branches that do not require pull requests: if plan shows an unwanted `+ pull_request  enabled`, remove the three lines (or `import --into`)
- `require_status_checks.contexts` left out keeps the current checks; written, it replaces them (and drops their app binding); `strict` is `false` when not written
- `restrict_pushes: true` adds a push restriction, `false` removes it (organization repositories only)
- GitHub lists protected branches to any token (a branch only a ruleset protects too) and answers 404 for a listed branch's rule both when it has none and to a token that does not administer the repo. A 404 is read as no rule only when the token can read `GET /repos/{owner}/{repo}/actions/permissions` (the same probe as the Dependabot settings, see security.md); otherwise the rules are unreadable: `plan` fails the repository (`cannot read branch protection of org/repo: ...`) instead of planning a create, `import` leaves `branch_protection` out and `import --into` keeps the manifest's rules with a warning
