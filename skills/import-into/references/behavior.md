# Behavior

## Command Examples

```bash
gh infra import my-org/my-project --into=repos/my-project.yaml
gh infra import my-org/my-project --into=repos/
gh infra import my-org/my-project my-org/my-cli --into=repos/
```

## Resources Affected

- `Repository`: field-by-field YAML patch
- `RepositorySet`: the entry merged over the defaults is compared with GitHub, and only what differs is written to the entry
  - `false`, `""` and `[]` are written when the defaults or the entry set something else; an outdated value is removed when the defaults give what GitHub has; a value that repeats the defaults is left. The plan shows merged values (`true → false`)
  - rulesets, Actions policies and labels are compared as `plan` does (only what the manifest writes): a rule added on GitHub to a ruleset that only the defaults declare is not imported. To declare it, edit the defaults, or write a full copy of the ruleset into the entry
  - a collection the repo has none of while defaults have some (`labels`, `rulesets`, `branch_protection`, `variables`, `topics`, `milestones`, `environments`) is written as `[]`
  - an entry cannot drop single default items: if the repo has only some of the defaults' items, import warns (`cannot be fully imported`) and still writes the other differences; plan will create the missing items. Fix by changing defaults or using a standalone `Repository`
  - branch protection of a branch that does not require pull requests: `required_reviews`, `dismiss_stale_reviews` and `require_code_owner_reviews` are not written (and are removed from a `Repository` manifest). If the defaults set `required_reviews`, the entry cannot take it back: import warns on `branch_protection.<pattern>` and plan will require pull requests. If only the defaults' `true` settings require them, `false` is written in the entry
  - also warned, not written: `require_status_checks` of the defaults on a branch without status checks, `actions.selected_actions` while `allowed_actions` is not `selected`, `fork_pr_approval` on a private repo, `fork_pr_workflows` on a public one
  - an entry's `[]` is removed when GitHub has what the defaults give, and kept with a warning when GitHub has only some of the defaults' items
- inline `File` / `FileSet` entries: update manifest `content: |`
- local-source file entries: update the local source file
- content that several repositories receive: store a patch for the imported repository only; the others are not affected. In a FileSet with several repositories it goes to the `overrides` of the repository (`- repo` becomes `- name: repo` with `overrides:`), otherwise to the `patches:` of the entry
- a `path` with placeholders is rendered for the repository, and shown rendered

## Repositories That Cannot Be Read

- a file missing on GitHub (404): nothing to import
- a path that is a submodule, a directory, a symlink that leads to no file or a symlink to a file of 1 MB or more: only that file is skipped, with the reason (`skip: is a submodule on GitHub, not a file`)
- a repository or one of its files cannot be read otherwise (403 on contents, 5xx, rate limit that resets too late): the repository is reported and left out entirely (no settings, no files written); others are imported; `Some repositories were skipped due to errors above.` when nothing else changed. The exit code is 1, also for a repository in the manifests that is not on GitHub (not applied yet, or deleted)
- invalid token (401), or a 403 when reading a repository's settings: the import stops before writing anything
- a list or the Actions settings that cannot be read (403, 404, 422, or a response that does not parse; `labels`, `autolinks`, `variables`, `milestones`, `rulesets`, `branch_protection`, `environments`, `actions`, `actions_policies`, an environment's `variables` / `deployment_branch_policy`, a ruleset's `bypass_actors` (returned only to a token with write access to the ruleset; reported as `rulesets.<name>.bypass_actors`), and the settings read on their own: `pages`, `release_immutability`, each `security.*`, `features.pull_requests`, and `merge_strategy.allow_auto_merge`, `merge_strategy.allow_update_branch` with the commit message titles and messages): never read as none or at the default (e.g. a token without Administration no longer writes `security` as `false`). `import --into` keeps the manifest's value and shows `⚠ <key>  could not be read (HTTP 403); left as in the manifest`; plain `import` leaves it out of the YAML and prints `⚠ owner/repo  <keys> could not be read and are left out` on stderr. A list read empty still removes the manifest's. In a RepositorySet entry, the entry's override is kept as it is
- `fork_pr_approval` of a private repository and `fork_pr_workflows` of a public one (GitHub answers 422) are not available there, so they are left out without a warning

## Changes That Cannot Be Written

- each manifest edit is read back before it is written: the new values must be GitHub's, and all other values and documents unchanged
- a setting that fails this is left as in the manifest; the others are written: `⚠ <key>  could not be written (<reason>); left as in the manifest`. This alone leaves the exit code 0, so read the plan output
- a RepositorySet entry must also stay valid as a manifest: `the manifest would not be valid: <reason>` means a setting of the `defaults` rules the value out. Change the defaults
- in a RepositorySet entry, `variables` (or `environments`) is also left when GitHub lacks a variable that `defaults` has with an empty value: without the entry's value the manifest would not be valid
- inline content or a patch that fails is skipped: `skip: the content could not be written to the manifest: <reason>` (or `the patch`)
- inline content that another entry reads (`content: &name` and `content: *name`) is skipped on both entries: `spec.files[0].content is also read through an alias (*name)`. Edit the shared content by hand, or give the entries their own; an anchor nothing aliases is written as usual
- usual causes: a GitHub value that ends with spaces and a line break, or one that ends with a line break and would be the last of a document that another follows, an anchor, an alias or a merge key (`<<`). Fix the layout, or write the value by hand (a double-quoted string holds any value: `"line 1\nline 2"`)

## Interactive Viewer

When file changes exist, the import flow uses a diff viewer.

Keys:

- `j` / `k` or arrows: select file
- `Tab`: cycle `write` / `patch` / `skip`
- `d` / `u`: scroll diff
- `q` / `Esc`: return to confirmation

Repository setting changes are shown in normal plan output, not the diff viewer.

## Non-interactive

- the confirmation needs a TTY; in CI or as an agent use `gh infra import --into=<path> --auto-approve`
- `--auto-approve` writes with each file's default action (write / patch for shared content / skip); `reconcile: create_only` files without patches, and files of a directory source that several repositories receive, are skipped, not written
- without a TTY and without the flag, import fails before writing and suggests `--auto-approve`
- `--auto-approve` without `--into` is an error
