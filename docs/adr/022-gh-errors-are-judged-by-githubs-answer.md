# ADR-022: gh errors are judged by GitHub's answer, not by words in the output

## Status

Accepted
Partly replaced by ADR-028

## Context

What gh-infra does after a failed `gh` command depends on why it failed: a
rate limit is waited for, a short network error is tried again, a 404 can mean
that a setting is off. `gh` tells the reason only in its output, and in several
forms: GraphQL reports a rate limit with HTTP 200, and most commands print no
JSON.

gh-infra used to search the whole output for words. The output also holds the
names of repositories, branches and labels, and URLs made of them, so a missing
repository named `rate_limited` was waited for as a rate limit, and one named
`http-timeout` was tried five times. A write taken for one a rate limit refused
is sent again, which
[ADR-019](019-a-write-is-sent-again-only-if-github-accepts-it-twice.md) allows
only when it is certain that GitHub did not make the change.

A 5xx, which says that GitHub failed for a moment, was not tried again at all,
so one of them left a whole repository out of a plan.

## Decision

1. GitHub's answer (its status and its message) is read from the forms in which
   `gh` prints it, in [one place](../../internal/gh/answer.go). An output in
   none of these forms is not an answer: the request got none, or the message
   is `gh`'s own.
2. Rate limits, statuses and retries are judged by that answer. Words are
   compared with the start of GitHub's message, never searched for in the whole
   output. Only an output without an answer is searched for the words of a
   network error, with quoted strings and URLs taken out first. Two checks
   still look at the whole of stderr, as they compare with whole phrases: the
   sentences with which GraphQL reports its own timeouts, and `gh` asking to log
   in.
3. A 429 is a rate limit whatever its message says.
4. A 5xx counts as no answer. A command that may be sent again after a lost
   answer is sent again after a 5xx too, reads and writes alike; a `RunOnce`
   write is not.

Rejected:

- Taking the names out and searching the rest: GitHub's messages hold names in
  single quotes or in none.
- Reading the response headers with `gh api --include`: other `gh` commands
  have no such option.
- Trying only reads again after a 5xx: the runner cannot tell a read from a
  write (ADR-019), and the writes it may send again are those whose second
  answer is a success.

## Consequences

- A new form or message has to be seen in the output of `gh`, and gets a case in
  [the test](../../internal/gh/answer_test.go) next to names that hold the same
  words.
- When GitHub or `gh` changes its words, a rate limit is no longer recognized
  and the command fails, unless the status is 429. That is the safe side: the
  other one sends a write again.
- A lasting server error is reported only after the last try.
