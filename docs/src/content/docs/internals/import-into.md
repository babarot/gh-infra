---
title: Import Into Manifests
sidebar:
  order: 5
---

This page documents the internal behavior of `gh infra import --into`.

It focuses on how gh-infra:

- matches manifest resources
- computes file and repository diffs
- decides whether a file is writable, patchable, or skipped
- handles template-backed files safely

## Overview

`import --into` is the reverse direction of `plan` / `apply`.

Instead of taking local manifests as the source of truth and pushing them to GitHub, it:

1. reads local manifests
2. fetches current GitHub state
3. compares local vs remote
4. writes approved changes back into local files and manifests

This is intentionally conservative. The goal is not to reproduce GitHub content at any cost. The goal is to update local source-of-truth files **only when gh-infra can explain and preserve their structure safely**.

## High-Level Flow

At a high level, `import --into` does the following:

1. parse all manifests under the requested path
2. match each `<owner/repo>` target to:
   - `Repository`
   - `RepositorySet`
   - `File`
   - `FileSet`
3. fetch current GitHub state
4. build a combined diff result
5. show a terminal plan
6. optionally open the diff viewer for file changes (skipped with `--auto-approve`, which keeps each file's default action)
7. write the selected changes back to local files

Repository-level changes and file-level changes are planned separately, then combined into one import result.

## File Write-Back Modes

File import planning works with four concrete write-back modes:

- `WriteSource`
  - overwrite the local source file referenced by `source: ./...`
- `WriteInline`
  - update an inline `content: |` block inside the manifest
- `WritePatch`
  - store the drift as a patch under `patches:`
- `WriteSkip`
  - do not write anything

The interactive diff viewer shows these as three user-facing actions:

- `write`
- `patch`
- `skip`

`write` is a user-facing abstraction. Internally it resolves to:

- `WriteSource` for source-backed entries
- `WriteInline` for inline entries

## Default Skip vs Hard Skip

There are two very different reasons a file may appear as skipped.

### Default skip

The file is still importable, but gh-infra chooses `skip` as the safest default for this run.

Typical examples:

- `reconcile: create_only`
- a file of a directory source that several repositories receive: it cannot be patched (see below), and writing it changes the shared file
- a file with a local source of its own (not a directory) whose remote content cannot be safely mapped back to the template, or has `<%` in it: it can only be patched

In this case:

- the file appears in the plan
- the diff viewer can still show it
- the user can press `Tab` to switch to `write` or `patch`

### Hard skip

gh-infra could not construct a safe local write-back result.

In this case:

- the file appears only in the terminal plan
- it does not appear in the diff viewer
- it cannot be toggled

Typical examples:

- `github://` source
- a path that is no readable file on GitHub: a submodule, a directory, a symlink that leads to no file, or a symlink to a file of 1 MB or more
- a template that cannot be rendered
- directory-expanded patch target that cannot be reconstructed
- a file of an override whose `files` entry has patches, when GitHub matches the content before those patches: `import` does not write the `patches: []` that would drop them
- inline content of one repository, or a file of a directory source, whose remote content cannot be safely mapped back to the template or has `<%` in it: there is no place for a patch
- inline content, or a patch, that the manifest would not hold correctly (see below), when no other write mode is left

## Where Changes Are Written

Inline content and patches are written to the entry as the manifest lists it: `spec.files[i]`, or `spec.repositories[r].overrides[i]` for a file an override applies to. Positions are counted before directory sources are expanded.

The `patches` of an entry in `spec.files` apply to every repository of the `FileSet`. When there are several, a patch for one is written to a new entry in the `overrides` of that repository, with only `path` and `patches`; content and source are inherited. The patch is made against the content before the entry's own patches, which it replaces.

Writing the content (`WriteSource`, `WriteInline`) of an entry that has `patches` removes them, since the content on GitHub has them applied.

A file expanded from a directory source has no patch target, since the `patches` of a directory entry apply to every file in it. It can only be written to its local file or skipped.

## Checking an Edit Before Writing It

An edit of a manifest is made in memory and read back before it is used. The result is accepted only when:

- the file has as many documents as before, counted the way the manifest parser splits them
- every document that was not edited has the values it had
- the edited document has its old values, with only the edited one changed to what GitHub has

Otherwise the edit is dropped, with a reason that names where the result differs. The repository settings are first written together. When that is refused, each key of `spec` is written on its own, and the ones that are refused become warnings in the plan. A write mode of a file whose edit is refused is no longer offered. A change that loses its default mode falls back to `skip`, never to another mode, since writing a shared source affects other repositories.

Inline content is replaced in the bytes of the file, so only the new content is read back, and every other document must be byte for byte as it was. Content with an anchor that an alias reads is not edited, since the edit would change what is read there too.

All of this happens before the plan is printed. When the changes are applied, every edit is made before the first file is written, so an edit that fails then leaves all files as they were.

For an entry of a `RepositorySet`, the edited document must also be valid as a manifest. An entry cannot drop every setting of the defaults, so a value that is right for GitHub can be ruled out by one of the defaults (`actions.selected_actions` with `allowed_actions: all`). Such a setting is left out in the same way.

## Entries of a RepositorySet

What an entry should say is worked out from three values of each setting: the defaults', the entry's and GitHub's.

| Situation | The entry |
|---|---|
| The entry merged over the defaults is what GitHub has | left as it is |
| Neither the defaults nor the entry has the setting, and GitHub has it off or empty | left as it is |
| The defaults give what GitHub has | loses its own value |
| Otherwise | gets GitHub's value, `false`, `""` and `[]` included |

For lists with a key (`rulesets`, `actions_policies`, `labels`, `autolinks`), this is decided for each item. An item counts as what GitHub has when `plan` would show no change for it, so a ruleset is not copied into the entry because GitHub returns fields the defaults leave out. For rulesets and Actions policies, import runs the comparison of `plan` itself.

An item the entry already has is removed only when the defaults hold all that GitHub has. The comparison of `plan` is not enough there: the entry may declare a rule that the defaults do not mention, and the declaration would be lost.

## Template-Backed File Import

Template-backed files are the most subtle part of `import --into`.

### The problem

A local file may contain placeholders such as:

- `<% .Repo.Name %>`
- `<% .Repo.Owner %>`
- `<% .Repo.FullName %>`

but GitHub only stores the rendered result, for example:

- `my-project`
- `babarot`
- `babarot/my-project`

So import cannot simply copy the remote file back into the local template source. Doing that would destroy the placeholders.

### Current strategy

gh-infra currently uses a trace-aware render and reverse-mapping flow for simple `.Repo.*` placeholders.

It works like this:

1. render the local template for the target repository
2. keep trace information about which rendered segments came from:
   - literals
   - placeholders
3. compare the rendered local content, with its patches applied, with the remote GitHub content; when they are equal there is no change
4. compare them line by line: a line that is the same keeps its template source
5. in the lines that changed, reconstruct updated template source by:
   - preserving the original placeholder source
   - allowing safe literal drift around those placeholders

This is why files like `go.mod` can be imported safely:

- `module github.com/<% .Repo.FullName %>` stays templated
- nearby literal lines such as `go 1.26.1` can still be updated from GitHub

### What is considered safe

The current implementation is intentionally conservative.

It can usually import cases where:

- the placeholder-backed line still exists in recognizable form
- the placeholder value itself is still present in the remote content
- literal drift happens around the placeholder or in nearby non-template lines

Examples:

- `module github.com/<% .Repo.FullName %>`
- `/<% .Repo.Name %>`

### What is considered unsafe

gh-infra does not write a template-backed file when the reverse mapping would be ambiguous or structurally risky. A placeholder in the wrong place would look right for the imported repository, and be wrong for the others.

Examples:

- the remote file removed the placeholder-backed line entirely
- the placeholder value could be in more than one place of the changed lines
- lines that render to the same text as the placeholder-backed line were removed
- the remote file rewrote the line into a different shape that no longer clearly corresponds to the template
- the template contains unsupported control flow such as:
  - `<% if %>`
  - `<% range %>`
  - `<% with %>`
- the remote change would require inventing a new placeholder or guessing how to rewrite the template

GitHub's content does not always tell where a placeholder was. When lines with the same text as a placeholder-backed line were added or moved, the placeholder can end up on the wrong one. Review the source after choosing `write` for a shared template.

This is why a heavily diverged `Makefile` may not be written back even when a simpler `go.mod` is.

A patch does not need the reverse mapping: it is made against the rendered content, which is also what `plan` applies it to. So `patch` stays available where the file shape allows it.

## Why Some Template Files Can Be Written Back and Others Cannot

The distinction is not “uses template syntax” vs “does not use template syntax”.

The real distinction is:

- **can gh-infra reconstruct template source safely?**

So:

- one template-backed file may be written back
- another may only be patched or skipped

For example:

- a `go.mod` file often keeps its placeholder-backed line intact, so gh-infra can preserve the placeholder and update literal lines
- a `Makefile` may have changed structure so much on GitHub that the placeholder-backed lines are no longer recoverable as template source

## Why `.Vars.*` Is More Restrictive

Simple `.Repo.*` placeholders are derived from repository identity, so they are stable and deterministic.

`.Vars.*` is different because its values come from manifest-managed variables.

At the moment, gh-infra does **not** treat changed `.Vars.*` values as safely reversible during import. If the remote file implies a changed `.Vars.*` value, import does not offer `write` rather than guess how the manifest variable should be rewritten.

This is an intentional safety choice.

## Shared Sources and Patches

When several files of repositories receive the same content (a local source, or the inline content of an entry), `import --into` prefers `patch` by default. It counts what each repository receives after overrides, so an entry counts once for each repository of its `FileSet`.

Why:

- writing the shared content directly would affect other repositories
- patching captures drift for just the current repository

So the planner distinguishes:

- a file that is directly writable
- a file that should default to `patch`
- a file that cannot be safely written at all

## Design Principle

The main design principle of `import --into` is:

> Preserve manifest intent, not just remote bytes.

That means:

- placeholders should stay placeholders
- shared sources should not be rewritten accidentally
- deprecated field names should not be normalized unnecessarily
- unrelated YAML formatting should not be churned

If gh-infra cannot preserve that intent confidently, it should hard-skip instead of guessing.
