# General

## Basic Fields

```yaml
spec:
  description: "My awesome project"
  homepage: "https://example.com"
  visibility: public
  archived: false
  topics: [go, cli]
```

- `visibility`: `public`, `private`, `internal`
- `archived`: reversible; set `false` to unarchive
- apply unarchives first and archives last (after the repo's other changes and its FileSets in the same run); if any of those fail, it does not archive and reports the archive as not applied
- gh-infra never changes an already archived repo except to unarchive it (even where GitHub would accept the write, e.g. secrets, topics): such changes fail that repo at plan (`repository is archived (read-only) ...`), like a fetch failure: left out, others proceed, exit 1. Set `archived: false` to change it. FileSet changes to it fail it the same way
- `security.code_scanning_default_setup` is not reported on an archived repo: setting it with `archived: false` fails that repo too; set it after the unarchive is applied (see `security.md`)
- `topics`: full list, not additive merge. Omitted leaves current topics unchanged; `[]` removes all. At most 20, each 1 to 50 letters, digits or hyphens, not starting with a hyphen (else validation fails); uppercase is read as lowercase, duplicates are dropped

## Creating a Repository

A manifest for a repository that does not exist plans `+ repository` and, under it, the rulesets, secrets, variables, labels and milestones; one apply creates it and applies all of them (settings, features, merge strategy, topics, security and Actions go with the create; `archived: true` last).

- GitHub's default labels (`bug`, `documentation`, ...; org-specific) exist in a new repository: a declared label with one of their names is updated, not created, and an omitted description stays as GitHub's
- with `reconcile.labels: authoritative`, the creating apply deletes undeclared default labels: the plan shows one `- GitHub's default labels not declared here` line, and apply waits (up to 20s) for GitHub to make them, then deletes and lists each; none found in 20s is not an error, still changing after 20s fails the change (apply again)
- branch protection and Pages need a branch, which a new repository (or one that exists without commits) lacks: the plan notes them, and the next plan after the branch exists adds them (rulesets don't need one)
- a new repository has no commits, so a `via: pull_request` FileSet for it is planned and applied as `push`
- these notes appear under the repository in the text plan and as `warnings` with a `target` in `-o json` / markdown

## Features

```yaml
spec:
  features:
    issues: true
    projects: false
    wiki: false
    discussions: false
    pull_requests: true
```

`pull_requests` accepts bool or object:

```yaml
# Object form with creation restriction (implicitly enables PRs)
pull_requests:
  creation: collaborators_only  # "all" (default) or "collaborators_only"
```

- `pull_requests: true` enables PRs (default behavior)
- `pull_requests: false` disables the PR feature entirely
- Object form implicitly enables PRs; there is no `enabled` field
- In RepositorySet defaults, `pull_requests.creation` is independently overridable; an entry with `pull_requests: false` does not inherit it

## Merge Strategy

```yaml
spec:
  merge_strategy:
    allow_merge_commit: false
    allow_squash_merge: true
    allow_rebase_merge: false
    allow_auto_merge: true
    allow_update_branch: true
    auto_delete_head_branches: true
    merge_commit_title: MERGE_MESSAGE
    merge_commit_message: PR_TITLE
    squash_merge_commit_title: PR_TITLE
    squash_merge_commit_message: COMMIT_MESSAGES
```

Validation traps (checked at `plan`, not `validate`, unless noted):
- At least one of `allow_merge_commit`, `allow_squash_merge`, `allow_rebase_merge` stays on. All three `false` in the manifest (for a set, after the merge) → `validate` fails; a method left out counts at its current value (on in a new repository), and `plan` fails when that leaves none on.
- Title + message pairs GitHub accepts. Merge: `MERGE_MESSAGE`+`PR_TITLE`, `PR_TITLE`+`PR_BODY`, `PR_TITLE`+`BLANK`. Squash: `COMMIT_OR_PR_TITLE`+`COMMIT_MESSAGES`, `PR_TITLE`+`PR_BODY`, `PR_TITLE`+`COMMIT_MESSAGES`, `PR_TITLE`+`BLANK`.
- Only one half set → checked with the repository's current other half; a new repository starts with `MERGE_MESSAGE`+`PR_TITLE` and `COMMIT_OR_PR_TITLE`+`COMMIT_MESSAGES`, so `merge_commit_title: PR_TITLE` alone fails there.
- The title and message of a method that is off (`allow_merge_commit: false`, `allow_squash_merge: false`) cannot be changed → plan fails; the values it already has are fine.

## Release Immutability

```yaml
spec:
  release_immutability: true
```

Use this to lock releases after publishing.

## Lifecycle

- Missing repository in GitHub: `plan` shows create, `apply` creates it
- Archiving is supported
- Deletion is not supported by gh-infra
