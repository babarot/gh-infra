# ADR-009: The creating apply deletes undeclared default labels

## Status

Accepted

## Context

GitHub creates default labels in a new repository (`bug`, `documentation`
and others; an organization can change them, and a user account has its
own). With `reconcile.labels: authoritative`, the ones a manifest does not
declare are to be deleted. Which ones GitHub creates is not known before the
repository exists, so the plan of a repository to create could not list them,
and since #228 they were left to the next plan, with a note under the create.

gh-infra is built for apply on merge. The next plan comes only when the
manifest changes again, so the default labels stayed until something else
was merged (#327). That breaks the principle that one `apply` converges.

Checked on GitHub (2026-12, a user account and an organization): the default
labels do not exist when `gh repo create` returns; GitHub makes them a few
seconds later. When a label with the name of a default label was created
right after the create, GitHub made none of the defaults (seen once; a label
with another name was not tried).
GraphQL (`gh label list`) was seen returning only some of them while REST
returned all.

## Decision

1. The plan of a repository to create, with authoritative label reconcile,
   has one change that deletes GitHub's default labels the manifest does not
   declare. It is a `Label` delete that names no label, after the other label
   changes of the repository.
2. This is the only change whose targets `apply` reads at apply: what kind of
   change it is (a deletion) and what it covers (the labels the manifest does
   not declare, compared without case) are fixed by the plan; which labels
   those are is read after the create. `apply` still does not read the state
   back and plan again for anything else.
3. `apply` runs it only in a repository the same `apply` created, and fails
   it without reading or deleting anything otherwise. It deletes every
   undeclared label, so it must never reach a repository whose labels the
   plan did not see as empty.
4. `apply` waits for GitHub: it reads the labels through REST until the
   undeclared ones are the same over a few reads, judged on the undeclared
   labels only, since the labels this run created are there before GitHub's
   defaults. It then deletes them and reads once more to delete any that came
   in meanwhile. The interval and the limit of the wait are constants, not
   settings: they follow what GitHub was seen to do, which a user cannot tune
   better.
5. Finding no undeclared label within the wait is a success that deletes
   nothing: an owner can have no default labels, and the manifest can declare
   all of them. Undeclared labels that are still changing when the wait ends
   are deleted as read, and the change fails, so that the run is red and
   `apply` is run again rather than reporting success with labels GitHub is
   still making.
6. The result is one result for the change, carrying each label it deleted
   or failed to delete; one failed deletion fails the change. The progress
   and the apply summary count it as one change, as the plan does.

The guarantees are checked by
[apply_property_new_test.go](../../internal/repository/apply_property_new_test.go)
against a fake GitHub that makes the default labels late, and by
[default_labels_test.go](../../internal/repository/default_labels_test.go).

## Alternatives

- Keep leaving the deletion to the next plan (the decision of #228). With
  apply on merge, it does not come by itself.
- Plan again after the create and apply what the new plan shows. `apply`
  would make changes no plan showed, against the principle that `apply` does
  what `plan` shows.
- Read the owner's default labels at plan. GitHub has no API for an
  organization's default labels, and a user account's are fixed by GitHub.
- Read them through GraphQL, as the state is read. It was seen lagging
  behind REST for a new repository.
- Settle on the whole list of labels. The labels the same run created would
  settle it before GitHub's defaults arrive, and nothing would be deleted.
- Report success when the wait ends with labels still changing. The run would
  look done with labels GitHub makes afterwards, and apply on merge would not
  come back to them.

## Consequences

- An `apply` that creates a repository with authoritative label reconcile can
  wait for GitHub, and waits the whole limit when there is nothing to delete:
  an owner with no default labels, a manifest that declares all of them, or a
  declared label created before GitHub makes its defaults, when GitHub then
  makes none (as seen above).
- A new kind of change whose targets are read at apply needs its own
  decision; this ADR does not open the way for others.
- The fake GitHub has to keep making default labels late, as GitHub does, so
  that the property tests cover the wait.

## Not decided here

- Whether a declared label with the name of a default label, created before
  GitHub makes its defaults, can be overwritten by them. It was not seen
  (GitHub made no defaults), and the update of such a label is #228's
  behavior, unchanged.
