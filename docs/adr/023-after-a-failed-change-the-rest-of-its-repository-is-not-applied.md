# ADR-023: After a failed change, the rest of its repository is not applied

## Status

Accepted

## Context

`apply` changes a repository in the order the plan shows: its settings one at a
time, then its FileSets, then its archiving. It used to go on after a failure.
Only a failed create stopped the changes after it, and any failure stopped the
archiving.

The order is there because later changes count on earlier ones. When a manifest
makes a public repository private and a FileSet adds internal files to it, and
an organization's policy refuses the change of visibility, going on pushes the
files to a repository that is still public. The report then says that one change
failed, and the files are out. `apply` runs on merge with nobody watching, so
nobody stops it in between.

Which later change counts on which earlier one is not in the manifest, and
gh-infra cannot tell in general: a workflow file can need a secret, a ruleset a
label, a file the visibility.

## Decision

1. After a change to a repository fails, nothing else is applied to that
   repository in the same run: not its later settings, not its FileSets, by push
   or by pull request, and not its archiving. Other repositories go on.
2. A change whose outcome is not known (ADR-019) counts as failed here, since
   the later changes cannot count on it. The reason given for them says that it
   is not known, not that it failed.
3. A FileSet that fails stops only the archiving. FileSets for one repository
   stay independent of each other (ADR-008).
4. A change left out this way is reported on its own, with the change that
   stopped it. It is neither applied nor failed: it has its own symbol, its own
   count, and the status `not_applied` in the JSON document. It never counts as
   applied.
5. A change that GitHub is bound to refuse must not be in the plan, since it
   would now stop what comes after it in every run. So what needs a branch
   (branch protection, enabling Pages) is left out of the plan of a repository
   without commits, whether the run creates it or it exists, and the plan notes
   it. Otherwise the branch protection would keep back the files that make the
   branch, and no number of runs would converge.

The rule is checked for a failure at every position of a plan by
[apply_property_failure_test.go](../../internal/repository/apply_property_failure_test.go),
and for the FileSets by
[apply_held_test.go](../../internal/infra/apply_held_test.go).

## Alternatives

- Stop only after some changes, such as the visibility. The list would have to
  know every dependency, and a missing entry shows only when something has leaked
  or broken.
- Let the manifest say what depends on what. It is one more thing to get wrong,
  and the default without it would still have to be chosen.
- Stop the whole run. Repositories do not count on each other, and one refused
  setting would keep every other repository from being applied.
- Undo what was applied before the failure. Some changes cannot be undone, and
  the undoing can fail too.
- Count the changes left out as failed. The one failure that needs a fix would be
  lost among the ones that only follow from it.

## Consequences

- A setting that fails for good keeps everything after it in its repository from
  being applied until it is fixed or taken out of the manifest. Before, the rest
  was applied and the failure stood alone.
- One run shows at most one failed setting per repository. A second one shows
  only after the first is fixed.
- A new setting that GitHub refuses in a state `plan` can see needs a check or a
  note at plan, not a failure at apply.
- What was left out is in the next plan, except what a plan does not compare: an
  existing secret is set again only by a run with `--force-secrets`.
- A new step of `apply` has to follow the rule, and report what it leaves out.
