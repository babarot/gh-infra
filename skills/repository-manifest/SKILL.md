---
name: repository-manifest
description: >
  Complete YAML schema reference for Repository and RepositorySet resources.
  Use when writing or editing manifests for repo settings, labels, autolinks, actions,
  branch protection, rulesets, secrets, variables, environments, or repository
  defaults.
---

# Repository Manifest Reference

Use this skill when editing repository-side manifests. Keep the body small and load references only as needed.

## Core Rules

- All `spec` fields are optional. Omitted fields are left unchanged on GitHub.
- `Repository` manages one repository.
- `RepositorySet` manages many repositories with shared `defaults`.
- For new setups, prefer `rulesets` over classic `branch_protection`.
- Secret values must use `${ENV_*}` indirection, never literal secrets.

## Repository

```yaml
apiVersion: gh-infra/v1
kind: Repository
metadata:
  owner: my-org
  name: my-repo
reconcile:           # optional; controls collection reconciliation
  rulesets: additive # additive (default) | authoritative
  labels: additive
  actions_policies: additive
spec:
  # declare only managed fields
```

Read these references as needed:

- General settings and lifecycle: [references/general.md](./references/general.md)
- Labels and reconcile mode: [references/labels.md](./references/labels.md)
- Autolink references: [references/autolinks.md](./references/autolinks.md)
- Actions settings and validation traps: [references/actions.md](./references/actions.md)
- Rulesets and branch protection: [references/protection.md](./references/protection.md)
- Secrets and variables: [references/secrets-variables.md](./references/secrets-variables.md)
- Deployment environments: [references/environments.md](./references/environments.md)
- Security (Dependabot, vulnerability alerts): [references/security.md](./references/security.md)
- GitHub Pages (build type, source, domain, HTTPS): [references/pages.md](./references/pages.md)

## RepositorySet

Use `RepositorySet` when many repositories share defaults.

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
    merge_strategy:
      allow_squash_merge: true
      allow_rebase_merge: false
      auto_delete_head_branches: true
    rulesets:
      - name: protect-main
        target: branch
        enforcement: active
        conditions:
          ref_name:
            include: ["refs/heads/main"]
        rules:
          pull_request:
            required_approving_review_count: 1
          non_fast_forward: true

repositories:
  - name: repo-a
    spec:
      description: "Service A"
      topics: [go, api]

  - name: repo-b
    spec:
      description: "Service B"
      topics: [python, cli]
      features:
        wiki: true
```

Override behavior matters:

- Scalars are replaced
- Simple lists are replaced entirely
- Keyed collections are merged by key
- Maps are merged by key

This means `topics` replace the default list, while `labels` and `reconcile.labels` are merged by key/collection.

Read [references/repository-set.md](./references/repository-set.md) for the exact merge rules.

## High-Value Gotchas

- `actions.enabled` is required when setting any other `actions.*` field
- `actions.selected_actions` is valid only with `allowed_actions: selected`
- `reconcile.labels: authoritative`, `reconcile.rulesets: authoritative`, `reconcile.branch_protection: authoritative`, `reconcile.actions_policies: authoritative`, and `reconcile.autolinks: authoritative` delete undeclared remote entries; review `plan` carefully
- `reconcile` without a corresponding `spec` collection is no-op; a collection is managed only when it appears in `spec`
- `label_sync: mirror` is deprecated; use `reconcile.labels: authoritative`
- fields left out of the manifest are left as they are on GitHub (rulesets, branch protection, milestones, label descriptions, selected actions): to manage part of a ruleset, write only that part
- in a RepositorySet entry, `labels: []` (or `rulesets`, `branch_protection`, `actions_policies`, `autolinks`, `secrets`, `variables`, `topics`, `milestones`) means none: the defaults are not inherited; under `reconcile.<collection>: authoritative` it deletes every item on that repo. An entry cannot drop a single default item; change the defaults or use a standalone `Repository` (#215)
- label names are matched ignoring case, as on GitHub; changing only the case renames the label
- environments are never deleted; undeclared deployment branch patterns are deleted only with `reconcile.deployment_branch_policies: authoritative`
- for `gh infra import --into`, use the dedicated `import-into` skill
- Repository deletion is not supported
- an unquoted value in a text field is used as written (`value: 1.20` is `"1.20"`); v0.23.0 and earlier read it as a number first (`"1.2"`), and `validate` and `plan` warn about unquoted values YAML reads as numbers or booleans: quote them
- plan reads only the settings the manifest sets; a managed setting that cannot be read (403, 404, 422, or a response that does not parse) fails the repo instead of being treated as empty or at its default; a 403 says `cannot read ...` and the permission it needs (declared rulesets on GitHub Free private repos fail this way)
- an empty `labels`, `rulesets`, `branch_protection`, `actions_policies` or `autolinks` that is not authoritative is not read: it plans nothing whatever GitHub has, so `rulesets: []` that only opts out of the defaults never fails on an unreadable list
- Actions: a 404 or unparsable response of an Actions endpoint fails the repo only when the manifest sets a field that endpoint reads; `fork_pr_approval` on a private repository (GitHub answers 422) fails plan even without `visibility: private` in the manifest

## Verification

```bash
gh infra validate <path>
gh infra plan <path>
```
