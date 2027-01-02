# ADR-028: A gh command without a readable answer in time has lost it

## Status

Accepted

## Context

[ADR-019](019-a-write-is-sent-again-only-if-github-accepts-it-twice.md) and
[ADR-022](022-gh-errors-are-judged-by-githubs-answer.md) say what follows when
GitHub's answer to a `gh` command is lost. Three cases were left out.

- `gh` waits without end for a server that takes the request and never
  answers, and so did gh-infra. In CI the run ended with the job, with no report.
- When the body of an error is not the JSON it says it is, such as the HTML page
  of a proxy, `gh api` prints only that it could not parse it, not the status. A
  5xx of this kind was a plain failure: not tried again, and for a create or a
  delete reported as not made.
- A write that is sent again and never answered failed without a word that GitHub
  may have made it.

ADR-022 also left one search of the whole stderr: the words with which `gh` asks
to log in. A label can hold them, and `gh` adds them to GitHub's own 401.

## Decision

1. Every `gh` process has a time limit. Only the time it runs counts, not the
   waits of gh-infra. The limit is a constant and not a setting: it is set by the
   largest request GitHub takes, over a slow line.
2. A process the limit ended has lost its answer, as in ADR-019: a `RunOnce`
   write is not sent again and is `gh.ErrOutcomeUnknown`. Any other command is
   sent again, but fewer times than after other lost answers, as each try takes
   as long as the limit.
3. An answer `gh` cannot parse is a lost answer. It is recognized by the form of
   the whole message, as ADR-022 asks, never by a search for words.
4. A write that may be sent again and that ends without an answer is
   `gh.ErrOutcomeUnknown` too, when any of its tries may have reached GitHub. An
   answer to a later try, such as a 422, is reported as it is.
5. The [runner](../../internal/gh/runner.go) only marks that the answer was lost.
   Who knows what is a write decides that the outcome is unknown: the
   [`WriteWatch`](../../internal/gh/interrupt.go) each change is applied through.
6. That there is no token is told by the exit code of `gh`. This replaces, in
   decision 2 of ADR-022, the check of the whole of stderr for `gh` asking to log
   in. A token GitHub refuses is a 401, like any other answer.

Rejected:

- A limit for the whole run: its right length depends on the number of
  repositories and on the rate limit.
- A limit on the time without progress: `gh` does not show whether it is still
  sending.
- A setting for the limit: almost nobody would need it, and it can be added later
  but not taken away.
- Deciding in the runner that a write has an unknown outcome: a Git object that
  no branch points to is a write that does not show on GitHub, which only
  FileSets know.
- Reading the status with `gh api --include`, as in ADR-022.

## Consequences

- A request that takes longer than the limit can never succeed, such as a very
  large FileSet over a slow line.
- A new write of `apply` has to go through the `WriteWatch`, as for ADR-025, or a
  lost answer to it is reported as a plain failure.
- A command that reads before it writes, such as `gh secret set`, is reported as
  unknown when its read gets no answer to the end. That is the safe side.
- When `gh` words its parse errors in another way, such an answer is a plain
  failure again. The forms are in [the test](../../internal/gh/run_once_test.go).
