# Commands

## Global Flags

- `-V`, `--verbose`: shorthand for debug logging
- `--log-level <trace|debug|info|warn|error>`: explicit log level
- `--concurrency <n>` (or env `GH_INFRA_CONCURRENCY`): max `gh` processes at once across the whole command, default 8; lower it (even 1) on secondary rate limits or network timeouts
- plan/apply/import end with a stderr line `GitHub API: N calls; remaining core X/5,000, graphql Y/5,000` (JSON: `api: {calls, waited_seconds, remaining: {core, graphql}}`); use it to see what a full plan costs
- rate limits are waited for, not failed on: secondary 1, 2, 4, 8 min; primary until the reset from `gh api rate_limit`; shared across all calls; at most 15 min per call, else `GitHub API rate limit exceeded; resets at ...`. Network errors, HTTP 5xx and answers `gh` cannot read are tried up to 5 times (1-8s backoff); a `gh` process is stopped after 5 minutes (`no answer from GitHub within 5 minutes`, not configurable) and tried once more; except a create, delete, security setting or immutable releases turned off, visibility change, label rename or FileSet commit/branch/pull request that GitHub may have received (see `apply`)

## import

```bash
gh infra import <owner/repo> [owner/repo ...]
gh infra import <owner/repo> --into=<path>
gh infra import --into=<path> --auto-approve   # no prompt (CI, agents)
```

Use plain `import` to bootstrap manifests. `--fields actions.enabled,actions.sha_pinning_required,security.vulnerability_alerts` exports only those `spec` paths. A parent includes its whole block. Collections and `pages.source` are selected whole. Absent values stay omitted. `secrets` and `label_sync` are never exported and are rejected. Required companions are not added, and `validate` fails without them: `actions.enabled` with any other `actions` field, `actions.allowed_actions` with `actions.selected_actions`, `pages.build_type` with `pages.source` (legacy sites). Output only; cannot be combined with `--into`.

Use `--into` to pull live GitHub state back into existing manifests and local file sources. This is not the normal day-to-day workflow; use it when local YAML drifted behind GitHub and you want to reconcile local artifacts.

What `--into` cannot write into a manifest correctly is left as it was and named in the plan (`could not be written`); see the `import-into` skill.

- exits 1 if any repository could not be imported (not on GitHub, no permission, server error), with or without `--into`; the others are still exported or written. Last lines on stderr: `Import finished with errors: 1 exported, 1 failed.` and `Error: could not import 1 repository: owner/repo`
- a repository declared in the manifests but not created on GitHub yet counts: `import --into=<path>` exits 1 until `apply` creates it. To skip it, name the repositories to import
- a setting or file left out with a warning (`could not be read`, `could not be written`) does not fail it: exit 0, so read stderr and the plan output. The same for a name that no manifest has (`not found in manifests, skipping`)
- plain `import` prints only YAML on stdout; errors and warnings go to stderr
- repository names match without case; one given twice is imported once

## validate

```bash
gh infra validate [path...]
```

- Checks YAML syntax and schema, values GitHub refuses (label colors, dates, topics, names of secrets and variables, file paths), and checks across manifests (a repository declared twice, two `pull_request` FileSets sharing a branch on one repo)
- Renders files as `plan` does (templates, patches): a patch that does not apply, has no change or changes several files is an error, and so is a `files` entry without `content` or `source` or a source directory without files
- Does not read the repositories on GitHub; only `github://` file sources are fetched
- Checks the form of the `${ENV_*}` references in secret values, not whether the variables are set
- Exits nonzero on validation failure
- Accepts multiple paths: `gh infra validate ./repos/ ./files/`

## schema

```bash
gh infra schema > gh-infra.schema.json
```

- Prints the JSON Schema (draft-07) of all four kinds, generated from the installed version's types
- Read it to learn the exact fields, types and allowed values before writing a manifest; run `validate` after, since the schema does not check everything (rules across fields or manifests, anything in a `RepositorySet` that depends on `defaults`)
- Rejects a few things gh-infra accepts: a key with no value (`description:`), a quoted number in a number field, an unknown `kind`

## skill

```bash
gh infra skill [name] [reference]
gh infra skill --all
```

- Prints these skills as built into the installed binary, so they match its version even when the installed skills are older or missing
- No argument: each skill, its description and its references. `<name>`: that `SKILL.md`, then how to read its references. `<name> <reference>`: one reference; the link in `SKILL.md` (`./references/labels.md`) works as the argument
- `--all` prints everything, each file after a `==> <path> <==` line
- Only prints; installing for an agent is `gh skill install babarot/gh-infra`

## plan

```bash
gh infra plan [path...]
```

Flags:

- `-r`, `--repo <owner/repo>`: limit to one repository (settings and File/FileSet targets; case-insensitive). Error (exit 1) when no manifest at the paths has it, when the owner is missing, or when the value is empty (`--repo "$REPO"` unset); leave the flag out for all. In the manifests but unchanged under `--changed-since` -> exit 0. Only that repo's secret references are checked
- `--detailed-exitcode`: exit 0 no changes, 1 error, 2 changes (prefer this in CI)
- `--ci`: deprecated (warns); exits 1 for changes and errors alike, disables colors. Use `--detailed-exitcode`, and `NO_COLOR=1` for plain output
- `--changed-since <ref>`: only manifests changed since the git ref (merge base to working tree, plus untracked) and File/FileSet docs whose local `source:` files/dirs or `patches:` files changed; no API calls when nothing changed. Needs the ref in the checkout (`fetch-depth: 0` in CI); every path must be inside the git repo; `github://` source changes are not detected. Unchanged File/FileSet docs writing to a selected doc's repositories are still rendered (no GitHub reads, but their `github://` sources are fetched) to report two FileSets leaving one file different. Nothing changed -> exit 0 (also with `--detailed-exitcode`); a bad ref (e.g. an all-zero `github.event.before`) -> exit 1. CI workflows: see the `ci-cd` skill
- `--fail-on-unknown`: fail on YAML that is no gh-infra manifest (another kind, or a root that is not a mapping) instead of skipping
- `--diff`: print a unified diff for each FileSet file change (up to 500 lines per file; none for deletes)
- `-o`, `--output json`: print only a JSON document on stdout (summary, changes, warnings, errors); prefer it over parsing text. With `--changed-since` it adds `changed_since: {ref, selected, total}`; `selected: 0` means nothing was planned (not "no changes"). `no_manifests: true`: the paths hold no manifests, so check the path; also with `apply -o json`
- text output lists the files of a repository under one `~ FileSet: N files, via push|pull_request` header per `File`/`FileSet`, as `apply` delivers them; one repository can have both. The header does not name the FileSet; `-o json` has `fileset` and `via` per file
- text output prints repositories whose changes read the same once, as `~ N repositories ... each` with every name below it; the counts are per repository. A `! differs per repository: ...` line means they differ in what text output does not show (file contents, ruleset actors/rules, secret values, FileSet branch/commit message), so do not read the block as "identical apply". `-o json` lists every repository separately
- `-o`, `--output markdown`: print only a pull request comment (summary, a collapsed table per repository with `via` on each file row, warnings, errors). With `--changed-since`: `Plan: no manifests changed since <ref>` when nothing was selected, otherwise a `Planned N of M resources ...` line. `Plan: no manifests found` when the paths hold none

Exit status:

- exits 1 if any repository's current state could not be fetched (e.g. token lacks permissions, or a managed list answers 404), even with no changes; the failed repos are skipped, never planned as creates; an empty, non-authoritative `labels` / `rulesets` / `branch_protection` / `actions_policies` is not read, so it cannot fail this way
- an already archived repo with changes, FileSet changes included (and no `archived: false`), is reported and skipped the same way
- a skipped repo is skipped whole: a failure in its Repository or its FileSet plan drops both its settings and its file changes
- a repository that does not exist is planned as `+ repository` plus its rulesets, Actions policies, secrets, variables, labels, autolinks and milestones, applied in one run, including deleting undeclared default labels under authoritative label reconcile (one `- GitHub's default labels not declared here` change); branch protection and Pages are left to the next plan (listed as notes / `warnings`), as they are for a repository that exists without commits
- with `--detailed-exitcode`, exits 2 when changes are detected; an error (1) wins over changes; paths with no manifests also exit 1, with or without `--changed-since`; an interrupted plan exits 130/143 with or without the flag
- with the deprecated `--ci`, exits 1 when changes are detected

## apply

```bash
gh infra apply [path...]
```

Flags:

- `-r`, `--repo <owner/repo>`: same selection and errors as `plan`; only the `ENV_*` variables of that repo's secrets have to be set
- `--auto-approve`: skip confirmation prompt
- `--force-secrets`: re-send all declared secrets
- `--changed-since <ref>`: same selection as `plan`; a failed run's changes are not retried by the next push, so keep a periodic full plan/apply
- `--fail-on-unknown`: fail on YAML that is no gh-infra manifest (another kind, or a root that is not a mapping) instead of skipping
- `-o`, `--output json`: print only a JSON document with a `status` per change; requires `--auto-approve`

Exit status: 1 if any change fails or any repository could not be fetched (those repos are skipped; the rest are still applied).

After a failed change, the rest of that repository is not tried: its later settings, its FileSets (push and pull request) and its archiving, shown as `○ ... not applied: <change> failed` (JSON: `status: not_applied`, the reason in `error`, counted in `summary.not_applied`, not in `failed`). Look for the one `failed` change of the repository, fix it, and run `apply` again with the same flags (`--force-secrets` included: without it an existing secret is not planned). A failed FileSet stops only the archiving, not the repository's other FileSets. Other repositories are applied.

A change that fails with `outcome unknown` may have been made: the answer was lost, did not come within 5 minutes, or was a 5xx. `apply` did not send it again (a create, a delete), or sent it again and never got an answer. Run `plan`: what it no longer shows was made. For `the pull request may be open`, run `apply` again instead; it finds the pull request or opens it.

Interrupt (Ctrl+C, SIGINT, SIGTERM; also without a terminal, e.g. a canceled CI job): before applying (planning, prompt), nothing is applied. While applying, no new changes start and every planned change is still reported, with `-o json` too (`interrupted: true`): `applied`; `failed` with `outcome unknown: ... (interrupted)` when it was being sent (run `plan` to check; run `apply` again for a pull request); `not_applied` with `not applied: interrupted` when nothing was sent for it. Run `apply` again for the rest. Every command (plan, apply, import, validate) then prints `Interrupted.` and exits 128 + signal: 130 for SIGINT and Ctrl+C, 143 for SIGTERM. A second Ctrl+C kills at once, without a report. Signal the gh-infra process, not only its parent `gh`, which does not pass signals on.

Interactive diff viewer:

- `d`: open diff viewer from confirm prompt
- `j` / `k` or arrows: move selection
- `Tab`: toggle apply/skip for selected file
- `d` / `u`: scroll diff
- `q` / `Esc`: return to confirmation

Apply/skip choices are runtime-only. They do not rewrite the manifest. A file moved with `moved_from` is one entry, `<new path> (moved)`: skipping it skips the whole move, so the file stays at its old path.
