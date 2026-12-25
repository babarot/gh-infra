# ADR-014: Merge settings are read through GraphQL

## Status

Accepted

## Context

`gh repo view --json` does not return every merge setting. Auto-merge, branch
update suggestions and the title and message of merge and squash commits were
read from the REST API (`GET /repos/{owner}/{repo}`).

The REST API returns these settings only to a token that can push to the
repository (for a fine-grained token, `Contents: write`). To any other token it
answers HTTP 200 with `null` in their place, so nothing in the response tells
a setting that is off from one the token may not see. gh-infra read the
`null` as off, or as GitHub's default. A manifest that turned a setting on
planned a change that was not one, and a manifest that turned it off planned
nothing while GitHub had it on.

The workflow gh-infra is built for plans on a pull request with a token that
only reads. Measured in 2026-12 with a workflow token: with no permissions
and with `contents: read` the REST API answered `null` for all of these
settings, and with `contents: write` their values. GraphQL returned the
values in all three cases, and for a public repository the token had no
access to.

## Decision

1. The merge settings that `gh repo view` does not return are read through
   GraphQL (`gh api graphql`), by plan, apply and import alike. The query
   and what reads it are in
   [`internal/repository/state.go`](../../internal/repository/state.go).
2. A merge setting that GitHub's answer does not hold is not read: one that
   is `null` or left out, or a query GitHub answers with an error. It is
   never taken as off or as a default. Plan fails the repository and says
   what was not returned; import leaves the settings out and reports them.
   [`internal/repository/merge_settings_test.go`](../../internal/repository/merge_settings_test.go)
   guards this.
3. Keeping the REST read and treating `null` as unreadable was rejected. It
   is correct, but a token would then need push access to plan a manifest
   that sets one of these settings, and the token that plans on a pull
   request must stay read-only.
4. The pull request feature and its creation policy stay on the REST API,
   which returns them to any token that can read the repository. Reading
   them in the same GraphQL query was rejected: a server without those
   fields would fail the whole query, and the merge settings with it.

## Consequences

- Before a new repository setting is read from the REST API, check what a
  token without push access gets. If it is `null`, the setting goes into the
  GraphQL query.
- Each of these settings has two names, the REST one that apply sends and
  that manifests and errors use, and the GraphQL one it is read by. The fake
  GitHub of the property tests and the demo mock answer the query as well.
- A GraphQL query fails as a whole. On a server without one of the fields,
  no merge setting of this group can be read: plan fails for a manifest that
  sets one, and import leaves them all out.
- These reads count against the GraphQL rate limit, not the REST one.

## Not decided here

- Whether apply can check what it wrote when its token cannot push. The
  response to the write is checked only for the settings it holds.
- A branch protection rule or a ruleset's bypass actors that GitHub does not
  return to a token that does not administer the repository.
