---
name: import-into
description: >
  Use when pulling live GitHub state back into existing gh-infra manifests with
  `gh infra import --into`, especially for write/patch/skip decisions, shared
  file sources, template-backed files, and import safety rules.
---

# Import Into

Use this skill for `gh infra import --into=...`.

This workflow is different from normal `import`, `plan`, and `apply`:

- it updates local manifests from live GitHub state
- it may rewrite YAML, local source files, or manifest patches
- it has file-level write modes and skip safety rules

## When To Use

Use this skill when the user wants to:

- pull GitHub state back into existing manifests
- reconcile drift from GitHub UI into local YAML
- decide between `write`, `patch`, and `skip`
- understand why a file was skipped during import
- update shared templates safely after repository-side drift

## Command

```bash
gh infra import <owner/repo> [owner/repo ...] --into=<path>
gh infra import --into=<path> --auto-approve   # CI / agents: no prompt
```

`<path>` may be a file or a directory of manifests. Without repositories, every repository in the manifests is imported.

When running as an agent or in CI, use `--auto-approve`: the confirmation needs a TTY, and without one import fails before writing (the error suggests the flag). `--auto-approve` writes each file with its default action (below), the same as confirming without opening the viewer; `reconcile: create_only` files without patches are skipped. It requires `--into`. Import only edits local files: review with `git diff`, then commit or open a pull request yourself.

## How It Works

1. Parse local manifests
2. Match target repositories against `Repository`, `RepositorySet`, and `FileSet`
3. Fetch live state from GitHub
4. Diff local vs remote
5. Show plan output
6. For file changes, open the interactive diff viewer (not with `--auto-approve`)
7. Write approved local changes

## File Write Modes

- `write`: update the normal local target
- `patch`: store the drift under `patches:`, for the imported repository only
- `skip`: ignore for this run

Typical defaults:

- inline content of one repository: `write`
- single-use local source: `write`
- content that several repositories receive (inline or local source): `patch`, for the imported repository only (see `references/write-modes.md` for where it goes)
- file of a directory source that several repositories receive: `skip`
- existing `patches:` entry: `patch`
- many `create_only` entries: `skip`

## Safety Rules

There are two skip modes:

- default skip: safe enough to import, but skipped by default
- hard skip: cannot be written back safely

Hard-skip cases include:

- `github://` sources
- files of a directory source, and inline content of one repository, that cannot be written back safely (placeholders cannot be reverse-mapped, or GitHub's content has `<%` in it)
- inline content or patches that the manifest would not hold correctly after the edit (`could not be written to the manifest`)

## Template-Backed Files

For templates such as `<% .Repo.Name %>` and `<% .Repo.FullName %>`, gh-infra compares:

1. rendered local template
2. remote GitHub file

If they are equal there is no change. Otherwise `write` tries to reconstruct updated local template source while preserving placeholders, and is not offered when that is ambiguous. `patch` is made against the rendered content and does not need it.

Use `write` only when you want to update the underlying shared source. Use `patch` when drift should stay repository-specific.

## What Gets Updated

- repository settings: patched into YAML
- inline file content: written back into the manifest
- local `source: ./...` files: written back to the source file
- shared content: stored as patches by default

## What Does Not Get Imported

- secrets, of the repository and of its environments: GitHub does not return secret values; the manifest's are kept
- `github://` sources: no local write target
- files of a directory source, and inline content of one repository, that cannot be written back safely

## Read Next

- Examples and detailed behavior: [references/behavior.md](./references/behavior.md)
- Diff-viewer decisions: [references/write-modes.md](./references/write-modes.md)
- Template safety: [references/template-safety.md](./references/template-safety.md)
