# ADR-017: required_reviews requires a pull request, even at zero

## Status

Accepted

## Context

Classic branch protection has "Require a pull request before merging", which
is on or off apart from the number of approvals. In the REST API it is the
`required_pull_request_reviews` object: with the object a direct push to the
branch is rejected (an admin's too with `enforce_admins`), also when it asks
for 0 approvals, and without it (`null`, or no key in the response) pull
requests are not required. GitHub stores a
rule with 0 approvals and returns it as such (measured in 2026-12).

The manifest has no field for the object, only three of its settings:
`required_reviews`, `dismiss_stale_reviews` and `require_code_owner_reviews`.
gh-infra read a branch without the object as one with 0 approvals. Import
wrote `required_reviews: 0` for it, plan showed no change, and the next apply
that changed anything else in the rule sent the object: the branch started to
refuse direct pushes, and no plan had said so.

## Decision

1. The current state keeps whether a branch requires pull requests apart from
   the number of approvals. A branch that does not is never read as one with
   0 approvals.
2. `required_reviews` requires a pull request whatever its value, 0 included.
   So do `dismiss_stale_reviews` and `require_code_owner_reviews` when `true`.
   When they are `false`, they ask for nothing on a branch that does not
   require pull requests. Plan, apply and import share this one rule
   (`RequiresPullRequest` in [`internal/manifest`](../../internal/manifest)).
3. When a change makes a branch require pull requests, the plan says so on a
   line of its own, not only through the settings.
4. Import leaves the three fields out for a branch that does not require pull
   requests.
5. The manifest has no way to say that a branch must not require pull
   requests. Leaving the fields out leaves GitHub as it is.

## Alternatives

- Read `required_reviews: 0` as satisfied by a branch that does not require
  pull requests, so that manifests an older import wrote plan nothing.
  Rejected: a protected branch could not be made to require pull requests
  without approvals, and the same line would mean one thing on a new
  protection and another on an existing one.
- Let any of the three fields require a pull request, `false` included, as
  apply did. Rejected: nothing in `dismiss_stale_reviews: false` tells its
  reader that direct pushes will be refused.
- Print a hint for the values an older import wrote. Rejected: it cannot be
  told from the same values written by hand, and it would stay after the
  manifests are fixed.
- `required_reviews: null` to turn the requirement off. Rejected as a deletion
  marker, for the reasons of [ADR-003](003-nullable-deletion-markers.md).

## Consequences

- A manifest that an older import wrote for a branch without the requirement
  now plans to turn it on. Its three lines have to be removed, by hand or with
  `import --into`.
- gh-infra cannot turn the requirement off, and an entry of a `RepositorySet`
  cannot take back the `required_reviews` of the defaults. Import warns about
  the second, since it cannot write what GitHub has.
- A setting of the pull request rule added to the manifest later must decide
  whether it requires a pull request, in the same place as the others.

## Not decided here

- A field that turns the requirement on and off (such as
  `require_pull_request`). It can be added without changing the meaning of the
  three.
