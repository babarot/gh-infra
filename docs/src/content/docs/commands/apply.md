---
title: apply
sidebar:
  order: 3
---

Apply changes to GitHub. By default, requires interactive confirmation before proceeding.

```bash
gh infra apply [path...]
```

## Path

One or more paths can be given. When multiple paths are provided, manifests from all paths are collected and applied together.

| Argument | Example | Behavior |
|----------|---------|----------|
| *(none)* or `.` | `gh infra apply` | All `*.yaml` / `*.yml` in the current directory |
| File | `gh infra apply repos/my-cli.yaml` | That file only |
| Directory | `gh infra apply repos/` | All `*.yaml` / `*.yml` directly under it (subdirectories are ignored) |
| Multiple | `gh infra apply repos/ files/` | Manifests from all listed paths combined |

Overlapping paths (e.g., `.` and `./repos/`) are rejected to prevent duplicate processing.

YAML files that are not gh-infra manifests are silently skipped, whether they hold a mapping, a list or something else. A list with a gh-infra manifest in it is an error, since a manifest is a document of its own. Use `--fail-on-unknown` to treat every such file as an error.

## Flags

| Flag | Description |
|------|-------------|
| `-r, --repo <owner/repo>` | Target one repository, as in [`plan`](../plan/#one-repository). Only the variables its own secrets reference have to be set |
| `--auto-approve` | Skip confirmation prompt |
| `--force-secrets` | Re-set all secrets (even existing ones) |
| `--changed-since <ref>` | Only the manifests changed since a git ref, and those that read a changed local file. See [Only what changed](../../patterns/ci-cd/#only-what-changed) |
| `--fail-on-unknown` | Error on YAML files with unknown Kind (default: silently skip) |
| `--concurrency <n>` | Maximum number of `gh` processes (GitHub API calls) at once, across the whole command. Default `8`, or `GH_INFRA_CONCURRENCY`. Lower it if you hit GitHub's secondary rate limit or network timeouts |
| `-o, --output <format>` | `text` (default) or `json`; `json` requires `--auto-approve`. See [JSON output](../json-output/) |

## Exit status

`apply` exits with `1` if any change fails, or if the current state of a repository could not be fetched. Repositories that could not be fetched are left out of the plan and are not applied; the other repositories are still applied. It also exits with `1`, before anything is applied, if `--repo` is empty or in no manifest.

### After a failure

When a change to a repository fails, `apply` does not try the changes after it for that repository: its remaining settings, its FileSets (by push and by pull request) and its archiving. They may count on the change that failed, as a file meant for a private repository does on `visibility: private`. Each is reported as not applied, with the change that failed, and the other repositories are applied as planned:

```
  ✗ babarot/my-cli
      ✗ visibility   no permission to edit babarot/my-cli visibility: ...
      ○ topics       not applied: repository visibility failed
      ○ INTERNAL.md  not applied: repository visibility failed

Apply finished with errors: 1 applied, 1 failed, 2 not applied
```

FileSets are independent of each other: one that fails keeps only the archiving of its repository from being applied.

What was not applied is still in the next `plan`. Fix the cause and run `apply` again, with the same flags: `--force-secrets` sets existing secrets again only in the run that has it, so a secret that was not applied needs the flag again.

### Outcome unknown

When the connection is lost after a change was sent, GitHub does not answer within 5 minutes, or it answers with a 5xx error, GitHub may have made the change even though `apply` did not get its answer. `apply` does not send a create or delete again then, since a second try would fail with `already exists` or `Not Found`. Other changes, such as a new description, it sends again, and some of them still get no answer. It reports both as failed:

```
✗ flaky  update babarot/my-cli label:flaky: outcome unknown: GitHub may have made this change; run plan to check (Post "https://api.github.com/repos/babarot/my-cli/labels": EOF)
```

The changes after it are not applied, as after any [failure](#after-a-failure). Run `plan`: a change that it no longer shows was made. Then run `apply` again for the rest. For a pull request, whose changes `plan` shows until it is merged, run `apply` again: it finds the open pull request or opens it. See [Retrying network errors](../../internals/concurrency/#retrying-network-errors).

### Interrupting

Ctrl+C, SIGINT or SIGTERM stops the run. Interrupted while planning or at the prompt, nothing is applied. Interrupted while changes are being applied, `apply` starts no new ones, sends nothing more to GitHub, and reports every change of the plan before it exits:

```
  ✗ babarot/my-cli
      ✓ visibility   updated
      ✗ description  outcome unknown: GitHub may have made this change, or a part of it; run plan to check (interrupted)
      ○ topics       not applied: interrupted
      ○ INTERNAL.md  not applied: interrupted

Apply interrupted: 1 applied, 1 failed, 2 not applied

Interrupted.
```

- A change that had finished is applied, or failed if GitHub refused it.
- A change that was being sent has an [unknown outcome](#outcome-unknown), and counts as failed. `apply` does not ask GitHub what became of it: run `plan` to see. For a pull request, run `apply` again: it finds the branch and the pull request, or makes them.
- A change that nothing was sent for is not applied, and is still in the next `plan`.

Run `apply` again for the rest, with the same flags, as after a [failure](#after-a-failure).

The list above is what CI shows. In a terminal, the changes that were not applied are counted in one line per reason (`○ 2 changes  not applied: interrupted`), and the repositories whose row already shows that everything was applied are left out. [`-o json`](../json-output/) prints its document as well, with `"interrupted": true`.

`apply` exits with `130` for SIGINT and Ctrl+C, or `143` for SIGTERM, as a shell reports a process the signal ended (128 plus the signal number), also when a change failed. A second Ctrl+C ends the process at once, without a report. A signal sent only to the `gh` process that started gh-infra does not reach gh-infra, since `gh` does not pass it on; Ctrl+C in a terminal reaches both.

## Interactive Diff Viewer

After the plan is displayed, the confirmation prompt says how many changes it applies to how many repositories, and offers three keys:

```
> Apply 13 changes to 3 repositories?  y yes   n no   d diff
```

Press `d` to open a full-screen diff viewer before deciding:

| Key | Action |
|-----|--------|
| `↑`/`↓` or `j`/`k` | Select file |
| `Tab` | Toggle apply/skip for the selected file |
| `d`/`u` | Scroll diff pane |
| `q`/`Esc` | Return to confirmation |

Each file defaults to **apply**. Use `Tab` to toggle a file to **skip** if you want to exclude it from the current run. Skipped files are shown dimmed in the viewer. The YAML manifest is not modified — this is a runtime-only decision.

A file [moved with `moved_from`](../../resources/file/reconcile/#moving-a-file) is one entry, listed by its new path with `(moved)`; the right pane shows the old path and what changes in the content. Skipping it skips the whole move: the file stays at its old path.

When you return to the confirmation prompt, any skipped files are listed above it:

```
  Non-default actions:
    go.mod -> skip
    .github/workflows/shared-ci.yml (moved) -> skip

> Apply 13 changes to 3 repositories?  y yes   n no   d diff
```

## Examples

```bash
# Apply all changes
gh infra apply ./repos/

# Apply multiple directories at once
gh infra apply ./repos/ ./files/

# Apply without confirmation (for CI)
gh infra apply ./repos/ --auto-approve

# Force re-set secrets
gh infra apply ./repos/ --force-secrets

# Apply to a specific repository
gh infra apply ./repos/ --repo babarot/my-cli
```
