# RepositorySet

## Shape

```yaml
apiVersion: gh-infra/v1
kind: RepositorySet
metadata:
  owner: my-org
defaults:
  reconcile:
    rulesets: authoritative
    labels: additive
  spec:
    visibility: public
    features:
      wiki: false
    rulesets:
      - name: protect-main
repositories:
  - name: repo-a
    spec:
      description: "Repo A"
  - name: repo-b
    reconcile:
      rulesets: additive
```

## Merge Rules

- Scalars: replaced
- Simple lists: replaced entirely
- Keyed collections: merged by key
- Maps: merged by key
- Reconcile: merged by collection (per-repo overrides individual collections without resetting others)

Examples:

- `visibility`: scalar replace
- `reconcile.labels`, `reconcile.rulesets`, `reconcile.branch_protection`, `reconcile.actions_policies`, `reconcile.autolinks`: merged by collection
- `topics`, `milestones`: list replace
- `labels`, `branch_protection`, `rulesets`, `actions_policies`, `autolinks`, `secrets`, `variables`: merged by key (label names and autolink prefixes ignoring case: an entry's `Bug` replaces the defaults' `bug`)
- `environments`: merged by name ignoring case, field by field; `reviewers` and `deployment_branch_policy` are replaced as a whole; `variables` and `secrets` inside are merged by name
- any collection written as `[]` in an entry means none (the defaults are not inherited); omitted inherits; under authoritative reconcile, `[]` deletes every label / ruleset / branch protection rule / Actions policy / autolink on the repo (plan warns)
- an entry cannot drop a single default item (e.g. one of the defaults' labels); change the defaults or manage the repo as a standalone `Repository` (#215). `import --into` warns when a repo has only some of the defaults' items
- an entry cannot take back the defaults' branch protection `required_reviews` (`0` still requires a pull request, protection.md) or `require_status_checks`, only change their values; `import --into` warns
- `features`, `merge_strategy`, `actions`: map merge by key (individual fields like `enabled`, `allowed_actions` are independently overridable)
- `features.pull_requests`: map merge by key (`enabled` and `creation` are independently overridable; `false` in an entry drops the defaults' `creation`)
- `actions.selected_actions`: map merge by key
- `actions.selected_actions.patterns_allowed`: list replace
- `pages`: map merge by key; `pages.source` is replaced as a whole, and an entry with `build_type: workflow` drops the defaults' `source` (only legacy has one). An entry cannot drop the defaults' `pages` (gh-infra never disables a site); `import --into` warns when GitHub has no site

If a repo entry omits a field, the default value remains active.

## Validation

- a repository is declared once across all manifests read together (`Repository` documents and entries of every `RepositorySet`, ignoring case); twice fails `validate`/`plan`/`apply` with both places. Join them into one document or entry; put shared settings in `defaults`
- `defaults` is validated on its own (field values, required fields, each collection item; errors say `defaults.spec...`) even when every entry overrides the value or `repositories: []`
- each entry gets the same checks before the merge, so a duplicate key in an entry's list (e.g. two secrets named `B`) is an error, not folded by the merge
- Rules between fields (`actions.enabled` with other actions fields, `selected_actions` with `allowed_actions: selected`, `fork_pr_approval` / `fork_pr_workflows` with `visibility`, push protection with `secret_scanning`, `code_scanning_default_setup` with `actions.enabled`, `pages.source` with `build_type: legacy`, `prevent_self_review` with reviewers) are checked only after the merge, so they may be split between `defaults` and an entry
