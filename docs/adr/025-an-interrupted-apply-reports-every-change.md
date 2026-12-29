# ADR-025: An interrupted apply reports every change, and says so when it cannot know

## Status

Accepted

## Context

Ctrl+C, SIGINT or SIGTERM ends `apply` between two changes or in the middle of
one. What was applied by then stays on GitHub. `apply` used to exit without
saying what that was: `-o json` printed nothing at all, and the text output no
results and no summary. A canceled CI job left no record of what it had changed.

For a change that was being applied, gh-infra cannot tell what happened. The
interrupt kills the running `gh`, which then prints nothing, whether it had not
connected yet or GitHub had already made the change. A change can also take
several requests, of which some were answered.

A person who presses Ctrl+C, and a CI system that is about to kill the job, both
expect the process to end soon.

## Decision

1. An interrupted `apply` gives every change of the plan a result, in every form
   of output, including the changes of repositories it had not begun. The exit
   status stays that of the signal.
2. A change is reported as applied only when GitHub's answer arrived. A change
   whose command had failed on its own by then keeps that error, as in any other
   run.
3. A change of which a write may have reached GitHub has an unknown outcome
   (ADR-019) and counts as failed. This holds as well when GitHub would accept
   the write a second time, and when an earlier request of the same change
   succeeded.
4. A change is reported as not applied only when no write of it can have reached
   GitHub. The reason is the interrupt, also for the changes after one that is
   unknown: they were left out because the run ended, not because of that change.
   This adds a reason to the not applied of ADR-023 and changes nothing else
   there.
5. After an interrupt nothing more is sent to GitHub, reads included.
6. A failure is read as an interrupt only when the run was interrupted. The same
   failure in any other run is reported as before.

An interrupt at every command of an apply is checked against a fake GitHub by
[apply_property_interrupt_test.go](../../internal/repository/apply_property_interrupt_test.go),
and the forms of output by
[apply_interrupt_test.go](../../internal/infra/apply_interrupt_test.go).

## Alternatives

- Let the running writes finish before ending. The outcome would be known more
  often, but a write can take as long as its retries and rate limit waits, and a
  CI system kills the job before that, with no report at all.
- Read the state back to find out what was made. It takes requests after the
  person asked to stop, can itself be interrupted, and `plan` does the same.
- Report every change that did not finish as unknown. Most of them were never
  sent, and the few that need a check would be lost among them.
- Report every change that did not finish as not applied. It is false when
  GitHub made the change, which is the case the report is for.
- A status of its own for an unknown outcome. ADR-019 counts it as failed for a
  lost answer, and a reader of the JSON document would have to handle the same
  uncertainty in two ways.
- Exit with 1 when a change is unknown or failed. Callers tell an interrupted
  run from a failed one by the exit status, and the document has the rest.

## Consequences

- A new step of `apply` has to report its changes after an interrupt too, instead
  of returning early.
- A write that does not go through the runner that `apply` watches would be
  reported as not applied although it may have been made. A new kind of command
  has to be recognized as a write or a read. As in ADR-019, a command that reads
  after it has written could be taken for one that sent nothing.
- Some changes are reported as unknown that never reached GitHub, since a killed
  `gh` does not tell. `plan` settles it.
- A second Ctrl+C, or a kill, still ends the process without a report.
