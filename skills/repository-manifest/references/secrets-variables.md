# Secrets And Variables

## Secrets

```yaml
spec:
  secrets:
    - name: DEPLOY_TOKEN
      value: "${ENV_DEPLOY_TOKEN}"
```

Rules:

- never put literal secret values in YAML
- use `${ENV_*}` references only
- `validate`, `plan` and `apply` fail for a reference without the `ENV_` prefix or a malformed one (`${ENV_X` unclosed, `${}`); only `apply` fails for a variable that is unset or empty, so `plan` passing does not mean the variables are set. With `--repo`, `plan` and `apply` look only at that repository's references
- the variable's value is used as it is; `$` or `${...}` in it is not expanded
- `plan` cannot diff existing secret values
- use `gh infra apply --force-secrets` after secret rotation
- a value that ends in a newline (a private key) keeps it; setting it needs `gh` 2.23.0 or later

Environment secrets and variables go under `spec.environments[].secrets` / `variables`: see [environments.md](./environments.md).

## Variables

```yaml
spec:
  variables:
    - name: APP_ENV
      value: production
```

Variables are plain text and fully diffable in `plan`.

- an empty `value` fails validation (GitHub has no empty variables); in a RepositorySet it is checked after the merge, so `defaults` may leave it empty if every entry sets it

## Names

For secrets and variables, of the repository and of environments:

- letters, digits and `_` only; not starting with a digit or `GITHUB_` (any case); anything else fails validation
- case-insensitive, stored in uppercase by GitHub: `foo` is read and shown as `FOO`; `foo` and `FOO` in one list fail validation
