---
paths:
  - "internal/repository/state.go"
  - "internal/repository/state_types.go"
  - "internal/manifest/repository_types.go"
---

# Keep mock-gh and VHS setup scripts in sync with API changes

When adding, removing, or renaming fields fetched from the GitHub API (GraphQL via `gh repo view --json` or REST via `gh api`), you **must** update the following files to match:

1. **`docs/tapes/mock-gh`** — the generic mock script. Update the default JSON fallbacks for both `view.json` (`gh repo view --json` fields) and `commit-settings.json` (the merge and pull request settings `gh repo view` does not return, by their REST names), plus any field-matching patterns and the two answers built from `commit-settings.json` (the merge settings query and the pull request settings).
2. **`docs/tapes/setup*.sh`** — every setup script that generates `view.json`. Each heredoc must include the new/changed field. The same goes for `docs/tapes/playground.sh` (its `view_json` function). No setup script writes `commit-settings.json` today, so its values come from `mock-gh`'s default; a script that starts to write one must include the field too.
3. **`internal/repository/state_test.go`** — mock response map keys contain the full `--json` / `--jq` field list; these must match the production query exactly.

## Important: where a repository field is read

Not every repository field is available in `gh repo view --json`, and the REST API (`gh api repos/{owner}/{repo}`) answers `null` for the merge settings to a token that cannot push, which a token that only plans cannot (ADR-014). Before adding a new field:

1. Check `gh repo view --json` available fields by running `gh repo view --json` with no value
2. If the field is not there, read it from the REST API with a token that has no push access to the repository (a public repository of someone else will do). If the answer is `null`, add the field to the merge settings query (`mergeSettingsQuery`, read with `gh api graphql`); otherwise read it from the REST API (`fetchPullRequestSettings` or a new fetcher)
3. Place mock data in the correct mock response (`view.json` for `gh repo view`, `commit-settings.json` for the others)

## Checklist

- [ ] `mock-gh` default JSON fallbacks include the field in the correct response (`gh repo view`, the merge settings query or REST)
- [ ] For a `view.json` field: every `setup*.sh` heredoc includes it, and so does `playground.sh`'s `view_json`
- [ ] `state_test.go` mock keys match the updated query strings
- [ ] `state_test.go` mock JSON responses include the field with a sensible value
