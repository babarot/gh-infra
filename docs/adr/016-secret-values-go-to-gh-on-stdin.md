# ADR-016: Secret values go to gh on stdin

## Status

Accepted

## Context

gh-infra sets secrets with `gh secret set`. The value used to be an argument
(`--body`). Other users of the machine can read the arguments of a process,
and gh-infra writes the commands it runs to its log, so with `--verbose`, or
when a command failed, the log held the value.

Without `--body`, `gh secret set` and `gh variable set` read the value from
stdin and drop every newline at its end. A private key without its last
newline may not load, and plan cannot tell, since GitHub never returns a
secret's value. The one other form gh reads from stdin is a dotenv file
(`--env-file -`), which keeps the newline when it is escaped. Before gh
2.23.0 the dotenv parser takes a `#` inside quotes for a comment and can drop
a part of the value without an error.

## Decision

1. The value of a secret is never an argument of a command. It goes to gh on
   stdin, for the repository and for its environments. The fake GitHub of the
   [property tests](../../internal/repository/fakegithub_test.go) refuses a
   secret in the arguments.
2. The value arrives as the manifest has it. One that ends in a newline goes
   as a dotenv line. With a gh older than 2.23.0 that secret fails and
   nothing is sent.
3. A command is written to a log or an error only with the value of `--body`
   masked, whatever the command is
   ([`internal/gh/redact.go`](../../internal/gh/redact.go)). This is the
   second line of defense, for a value a later change passes there.
4. The values of variables stay in `--body`. They are not secret: GitHub
   returns them and plan shows them. On stdin a newline at the end would be
   lost, and plan would show the difference after every apply.

Rejected:

- Plain stdin for every secret: it changes a value without saying so.
- A dotenv line for every secret: the parser drops a quote at the end of a
  quoted value.
- `--body` for the values that end in a newline: those are mostly private
  keys.
- Encrypting the value here and sending it through the REST API: gh-infra
  would own cryptography that gh already has.
- Masking the log alone: the process list still shows the value.
- Replacing known secret values wherever they appear in the log: a short
  value matches unrelated text, and the runner would have to hold them all.

## Consequences

- The dotenv form depends on how gh parses it. The tests read it with the
  parser gh uses, a dependency of the tests only, kept at gh's version.
- A secret's name that gh would take for a flag must not reach gh: it can
  change how gh reads stdin, and gh prints what it cannot parse.
- A new command that carries a secret must take it on stdin. A new flag that
  carries a value not to be logged must be added to the masking.
- The log does not show the value of a variable or the body of a pull
  request.
