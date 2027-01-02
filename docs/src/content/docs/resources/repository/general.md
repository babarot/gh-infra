---
title: General Settings
sidebar:
  order: 1
---

General settings cover the repository's basic properties, feature toggles, and pull request merge behavior.

## Basic Settings

```yaml
spec:
  description: "My awesome project"
  homepage: "https://example.com"
  visibility: public          # public | private | internal
  archived: false

  topics:
    - go
    - cli
    - github
```

| Field | Type | Description |
|-------|------|-------------|
| `description` | string | Repository description |
| `homepage` | string | URL displayed on the repo page |
| `visibility` | string | `public`, `private`, or `internal` (GitHub Enterprise) |
| `archived` | bool | `true` to archive (read-only). Reversible — set to `false` to unarchive |
| `topics` | list | GitHub topics for discoverability. Omit it to leave the current topics unchanged; `[]` removes all topics. At most 20, each of up to 50 letters, digits and hyphens, not starting with a hyphen; uppercase letters are read as lowercase, as GitHub stores them |

### Archiving

Set `archived: true` to mark a repository as read-only:

```yaml
spec:
  archived: true
```

This is reversible — set it back to `false` to unarchive.

An archived repository refuses every other change, so `apply` unarchives before the repository's other changes and archives after all of them, including FileSets for the repository in the same run. If any of those fail, the repository is not archived and the archive is reported as [not applied](../../../commands/apply/#after-a-failure), so the next `apply` can still fix them.

To change a repository that is already archived, set `archived: false` in the same manifest; it is unarchived first. gh-infra does not change an archived repository otherwise, with its settings or with FileSets: `plan` reports the repository as an error, leaves it out of the plan, and exits with `1`; the other repositories are still planned and applied. GitHub makes an archived repository read-only, and while a few of its APIs (such as secrets and topics) still accept writes, gh-infra does not rely on them.

GitHub does not report `security.code_scanning_default_setup` while a repository is archived, so set it only once `archived: false` is applied (see [Code Scanning Default Setup](../security/#code-scanning-default-setup)).

## Features

Toggle repository features on or off:

```yaml
spec:
  features:
    issues: true
    projects: false
    wiki: false
    discussions: false
    pull_requests: true
```

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `issues` | bool | `true` | Enable Issues tab |
| `projects` | bool | `true` | Enable Projects tab |
| `wiki` | bool | `true` | Enable Wiki tab |
| `discussions` | bool | `false` | Enable Discussions tab |
| `pull_requests` | bool or object | `true` | Enable Pull Requests and optionally restrict creation |

### Pull Request Permissions

The `pull_requests` field accepts either a simple boolean or an object:

```yaml
# Simple form — enable or disable pull requests
spec:
  features:
    pull_requests: true     # or false to disable

# Object form — restrict who can create PRs
spec:
  features:
    pull_requests:
      creation: collaborators_only  # all | collaborators_only
```

Using the object form implicitly enables pull requests — there is no `enabled` field to set.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `creation` | string | `all` | `all` — anyone can create PRs; `collaborators_only` — only collaborators can create PRs |

## Merge Strategy

Control how pull requests can be merged:

```yaml
spec:
  merge_strategy:
    allow_merge_commit: false
    allow_squash_merge: true
    allow_rebase_merge: false
    allow_auto_merge: true
    allow_update_branch: true
    auto_delete_head_branches: true
    merge_commit_title: MERGE_MESSAGE            # MERGE_MESSAGE | PR_TITLE
    merge_commit_message: PR_TITLE               # PR_TITLE | PR_BODY | BLANK
    squash_merge_commit_title: PR_TITLE          # PR_TITLE | COMMIT_OR_PR_TITLE
    squash_merge_commit_message: COMMIT_MESSAGES # COMMIT_MESSAGES | PR_BODY | BLANK
```

| Field | Type | Description |
|-------|------|-------------|
| `allow_merge_commit` | bool | Allow merge commits |
| `allow_squash_merge` | bool | Allow squash merging |
| `allow_rebase_merge` | bool | Allow rebase merging |
| `allow_auto_merge` | bool | Allow auto-merge on pull requests |
| `allow_update_branch` | bool | Always suggest updating pull request branches that are behind their base branch |
| `auto_delete_head_branches` | bool | Automatically delete head branches after merge |
| `merge_commit_title` | string | Title format for merge commits |
| `merge_commit_message` | string | Message format for merge commits |
| `squash_merge_commit_title` | string | Title format for squash merges |
| `squash_merge_commit_message` | string | Message format for squash merges |

GitHub requires at least one merge method. `validate` fails when the manifest sets all three to `false`. `plan` fails when it turns off the ones that are on and the one left out is already off on GitHub.

GitHub accepts only some combinations of a title and a message, and `plan` fails for the others:

| | Title | Message |
|---|---|---|
| Merge commits | `MERGE_MESSAGE` | `PR_TITLE` |
| Merge commits | `PR_TITLE` | `PR_BODY` or `BLANK` |
| Squash merges | `COMMIT_OR_PR_TITLE` | `COMMIT_MESSAGES` |
| Squash merges | `PR_TITLE` | `PR_BODY`, `COMMIT_MESSAGES` or `BLANK` |

When the manifest sets only one of the two, the other is the repository's current value; a repository that does not exist yet has the first combination of each. The title and message of a merge method that is off cannot be changed, so `plan` fails for that as well.

## Release Immutability

Prevent releases and their assets from being modified or deleted after publishing:

```yaml
spec:
  release_immutability: true
```

| Field | Type | Description |
|-------|------|-------------|
| `release_immutability` | bool | `true` to lock releases after publishing. Once enabled, release assets and metadata cannot be edited or deleted |
