# Write Modes

## `write`

Use when the local source of truth should move to match GitHub.

- inline content: rewrite the YAML content block
- local source file: rewrite that local file
- `patches:` of the entry are removed, since the content on GitHub has them applied
- content that several repositories receive changes for all of them; choose `write` for one repository only, since `write` with different content for two, or `write` for one and `patch` for another, is refused with nothing written

## `patch`

Use when the drift is repository-specific and should not immediately rewrite a shared source.

This is the safest default for:

- content that several repositories receive (inline or local source)
- cases where the repo differs slightly from a common template
- existing `patches:`-based entries

Where it goes: the entry's `patches:` when its FileSet has one repository, else an entry with `path` and `patches` in the `overrides` of the imported repository. `patches:` of an entry in `files` apply to every repository of the FileSet.

## `skip`

Use when:

- the drift should not be imported yet
- you want to inspect manually first
- the file is `create_only` and should usually remain local-authoritative
- the file comes from a directory source that several repositories receive: it has no `patch` (below), so it is skipped by default; `Tab` to `write` rewrites the shared file

## Directory sources

A file expanded from a directory source (`path: policy, source: ./policy/`) has no `patch`: the patches of a directory entry apply to every file in it. Only `write` (rewrite the local file) and `skip`. With patches already on the directory entry, the file is hard-skipped (`expanded from directory source`).

Inline and patch write-back targets are the entry as written in the manifest (`spec.files[i]`, or the repository's `overrides[i]`), not positions after directory expansion.

`import` does not write the `patches: []` that drops the patches of the `files` entry an override applies to; when GitHub matches the content before those patches, the file is hard-skipped.

## Practical Rule

If changing the shared source would unintentionally affect other repositories, prefer `patch`.
