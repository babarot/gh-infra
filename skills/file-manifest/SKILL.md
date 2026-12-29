---
name: file-manifest
description: >
  Complete YAML schema reference for File and FileSet resources.
  Use when writing manifests to manage files (CODEOWNERS, LICENSE, CI workflows, etc.)
  in one or more repositories, including templating, patches, reconcile modes,
  delivery method, and import-into behavior.
---

# File Manifest Reference

Use this skill for file-distribution manifests. Keep the main body small and open references only when the request needs them.

## Core Rules

- `File` is parsed as a one-repo `FileSet` internally, but you still author the simpler shape
- Each file entry requires `path` and exactly one of `content` or `source` (`content: ""` for an empty file)
- `path` is from the repo root: no leading or trailing `/`, no empty, `.`, `..` or `.git` component (`a.txt`, not `./a.txt`); checked by `validate` and `plan`, also after templates are rendered, and for `moved_from` too. With a directory source it is the destination directory (`.` is the root)
- `via` defaults to `push`
- `reconcile` defaults to `additive`
- `patches` are applied after template expansion

## File

```yaml
apiVersion: gh-infra/v1
kind: File
metadata:
  owner: my-org
  name: my-repo
spec:
  files:
    - path: .github/CODEOWNERS
      content: |
        * @username
    - path: LICENSE
      source: ./templates/LICENSE
  via: push
  commit_message: "ci: sync managed files"
```

Key fields:

- `files`: required
- `via`: `push` or `pull_request`
- `commit_message`, `branch`, `pr_title`, `pr_body`: delivery controls. `commit_message`, `pr_title`, `pr_body` accept `<% .Repo.Name %>`, `<% .Repo.FullName %>`, `<% .Source.URL %>` (env `GH_INFRA_SOURCE_URL`, set in CI) and `.Files` (the changed file entries); see [references/reconcile-and-delivery.md](./references/reconcile-and-delivery.md)
- `files[].vars`: template variables
- `files[].patches`: unified diff patches
- `files[].reconcile`: `additive`, `authoritative`, `create_only`
- `files[].moved_from`: previous path, deleted in the same commit or PR that writes `path`; single files only
- `files[].executable`: `true` for mode 100755, `false` for 100644, omitted keeps the current mode
- `files[].description`: what the file does for the target repo; listed in the default PR body and in `.Files`. Write it from the target repo's point of view

Read these references as needed:

- Sources and templating: [references/sources-and-templating.md](./references/sources-and-templating.md)
- Reconcile and delivery: [references/reconcile-and-delivery.md](./references/reconcile-and-delivery.md)
- Patches: [references/patches.md](./references/patches.md)
- FileSet and overrides: [references/fileset.md](./references/fileset.md)
- Import-into behavior: use the dedicated `import-into` skill

## FileSet

Use `FileSet` to distribute shared files to many repositories.

```yaml
apiVersion: gh-infra/v1
kind: FileSet
metadata:
  owner: my-org
  name: shared-ci          # optional; names the FileSet, does not select repos

spec:
  repositories:
    - gomi                # simple string
    - enhancd
    - name: gh-infra      # struct with overrides
      overrides:
        - path: .github/CODEOWNERS
          content: |
            * @username @co-maintainer

  files:
    - path: .github/CODEOWNERS
      content: |
        * @username

    - path: LICENSE
      source: ./templates/LICENSE

  via: push
```

Each repository entry is either:

- a simple repo name string
- an object with `name` and optional `overrides`

Overrides replace the matching base entry by `path` for that repository only. For a directory entry, use the directory's `path`: without `content`/`source` the fields apply to every file; with a directory `source` the whole directory is replaced. An override matching no entry is an error.

## High-Value Gotchas

- Prefer patch files over inline patch blocks for files with tabs
- Patch context must match template-expanded content, not raw template source
- `github://` sources are import hard-skips because there is no local write target
- Content that several repositories receive defaults to the `patch` write action in `import --into`, stored for the imported repository only (in its `overrides` when the FileSet has several repositories)
- `create_only` affects apply behavior, but import can still update the local master template
- an unquoted template variable or inline `content` is used as written (`version: 1.20` is `"1.20"`); v0.23.0 and earlier read it as a number first (`"1.2"`), and `validate` and `plan` warn about unquoted values YAML reads as numbers or booleans: quote them

## Verification

```bash
gh infra validate <path>
gh infra plan <path>
```
