# ADR-015: Secret references are checked by plan and resolved by apply

## Status

Accepted

## Context

A manifest gives a secret's value as a reference to an environment variable,
so that the value stays out of the YAML. The references were expanded with Go's
`os.Expand`, in place, by apply only. That had three effects:

- The repositories of a RepositorySet share what they inherit from its
  defaults, so an inherited value was expanded once per repository. A real
  secret that holds a `$` was then read as a reference: apply either printed
  part of it in an error, or set a corrupted value on every repository and
  reported success.
- `os.Expand` drops a `${` that is not closed without saying so, and the rest
  of the text was set as the secret.
- Plan said nothing about a reference that apply was going to reject.

GitHub does not return secret values, so nothing shows later that a wrong one
was set.

## Decision

1. A reference is `${ENV_NAME}`. `$ENV_NAME` is expanded too, because
   manifests that use it work; the documentation shows only the form with
   braces. Text after a `$` that is any other reference is an error, never a
   literal and never dropped. A `$` that starts no reference is a literal.
2. Only variables whose name starts with `ENV_` can be referenced, so that a
   manifest cannot copy another variable of the apply environment, such as
   the token, into a secret.
3. What a variable holds is data. It is not searched for references, and it
   does not appear in an error. An error about a `$` without braces does not
   show the text after it either, since that may be part of a secret written
   in the manifest.
4. Validate and plan check the form of the references. Only apply reads the
   variables and fails when one is unset or empty. Plan and apply check the
   same repositories, so that plan does not fail for a reference that apply
   would accept.
   [`internal/manifest/secret_refs_test.go`](../../internal/manifest/secret_refs_test.go)
   and [`internal/infra/secret_refs_test.go`](../../internal/infra/secret_refs_test.go)
   guard these rules.

## Alternatives

- Rejecting `$ENV_NAME`: one form is simpler, but manifests that work would
  have to be rewritten for no gain in safety.
- Taking every `$` without braces as a literal: a manifest that uses
  `$ENV_NAME` would start to set that text as the secret, without an error.
- Failing or warning in plan when a variable is unset: plan runs on pull
  requests, where the secrets are not given to the job.
- Checking the references while a manifest is parsed: `import --into` parses
  manifests too, never expands a secret, and would stop working for a
  manifest that it can edit today.

## Consequences

- A plan that passes does not say that apply has the variables it needs.
- A new place that takes a secret's value goes through the same check and the
  same expansion, once per repository, and does not write to what the
  repositories share.
- A literal `$NAME` cannot be written in a secret's value. It has to come
  from a variable.
