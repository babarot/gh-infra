---
title: Secrets & Variables
sidebar:
  order: 6
---

## Secrets

Secrets store sensitive values like API tokens, deploy keys, and webhook URLs. Values are referenced via environment variables to keep them out of YAML files.

```yaml
spec:
  secrets:
    - name: DEPLOY_TOKEN
      value: "${ENV_DEPLOY_TOKEN}"
    - name: SLACK_WEBHOOK
      value: "${ENV_SLACK_WEBHOOK}"
```

`${ENV_DEPLOY_TOKEN}` is resolved from the environment where `gh infra apply` runs — your terminal or CI environment.

Only variables with the `ENV_` prefix are expanded, so a manifest cannot copy arbitrary variables (such as `GH_TOKEN`) from the apply environment into a secret. `validate`, `plan` and `apply` fail if a secret references a variable without the `ENV_` prefix, or if a reference is malformed (a `${` without its closing `}`, or an empty `${}`).

Only `apply` looks at the variables themselves: it fails if a referenced `ENV_*` variable is unset or empty. `validate` and `plan` do not need the secrets, so a pull request job can run them without. With `--repo`, `plan` and `apply` look only at the secrets of that repository, so a job that applies one repository needs only its variables.

The value of a variable is used as it is, for every repository that inherits the secret from the `defaults` of a `RepositorySet` too: a `$` or `${...}` in it is not expanded again.

`apply` passes the value to `gh` on stdin, so it is not in the process list or in the [log](../../../internals/logging/). A value that ends in a newline, such as a private key, is set with that newline, which needs `gh` 2.23.0 or later; with an older `gh`, setting that secret fails.

### Limitations

GitHub does not expose secret values via the API. This means:

- **`plan` can detect new secrets** (ones that don't exist yet on GitHub), but it **cannot compare existing values**. Even if the value has changed, `plan` will show no diff.
- **To force-update secrets**, use the `--force-secrets` flag. This re-sets all secrets regardless of whether they've changed.

```bash
gh infra apply ./repos/ --force-secrets
```

This is useful after rotating credentials — without the flag, `apply` would skip existing secrets because it can't tell they've changed.

Secrets of a deployment environment, which only jobs that name the environment can read, are declared under the environment: see [Environments](./environments/#variables-and-secrets).

## Variables

Variables store non-sensitive configuration like environment names or regions.

```yaml
spec:
  variables:
    - name: APP_ENV
      value: production
    - name: REGION
      value: us-central1
```

Unlike secrets, variable values **are visible** via the API. `plan` can show the full diff when a value changes.

GitHub has no empty variables, so a variable with an empty `value` is rejected by validation. In a `RepositorySet` this is checked after the merge: `defaults` may leave a value empty when every repository sets it.

## Names

The names of secrets and variables, of a repository and of an [environment](../environments/), can have only letters, digits and `_`. They cannot start with a digit or with `GITHUB_`. Other names are rejected by validation.

GitHub ignores case in these names and stores them in uppercase, and gh-infra reads them the same way: `deploy_token` in a manifest is `DEPLOY_TOKEN`, and `plan` shows it so. Two names in one list that differ only in case are rejected by validation.
