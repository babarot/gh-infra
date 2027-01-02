---
title: Autolinks
sidebar:
  order: 11
---

Manage the repository's autolink references: text that starts with a prefix in an issue, pull request, commit message or release turns into a link to an external system, such as an issue tracker. Autolinks declared in the manifest are created or changed on GitHub. Existing autolinks not listed in the manifest are left untouched by default.

```yaml
spec:
  autolinks:
    - key_prefix: JIRA-
      url_template: https://jira.example.com/browse/JIRA-<num>
    - key_prefix: TICKET-
      url_template: https://tickets.example.com/?id=<num>
      is_alphanumeric: false
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `key_prefix` | string | yes | The prefix that starts a reference: 1 to 32 letters, numbers or `.-_+=:/#`. Quote one that starts with `#` (`"#1"`): YAML reads an unquoted `#` as the start of a comment |
| `url_template` | string | yes | An absolute URL with `<num>`, which stands for what follows the prefix |
| `is_alphanumeric` | bool | no | `true` lets `<num>` match letters, digits and `-`; `false`, digits only. Left out, it is not compared, and a new autolink takes GitHub's default, `true` |

GitHub matches prefixes without case, and refuses two prefixes where one starts with the other (`TICK` and `TICKET`), since both would match `TICKET123`. Validation rejects such prefixes in a manifest. `plan` fails when a declared prefix overlaps an autolink on GitHub that the manifest leaves alone; declare that autolink, or delete it with `authoritative` reconcile.

A prefix that differs from GitHub's only in case is a change of that autolink.

## How a change is applied

GitHub has no API to change an autolink, so `apply` deletes it and creates it again with the declared values, keeping its current `is_alphanumeric` when the manifest leaves it out. `plan` says so under the repository:

```
  ~ org/my-repo
      ~ autolinks
          ~ JIRA-.url_template  https://old.example.com/<num> → https://jira.example.com/browse/JIRA-<num>
      autolink "JIRA-" is changed by deleting it and creating it again, since GitHub cannot change one; if the create fails, it is missing until the next apply
```

If the create fails after the delete, the autolink is missing until the next `apply`, which plans it as new.

`apply` changes or deletes the autolink that `plan` read, by its ID. If it was deleted or created again on GitHub after the plan, the change fails and nothing is written; run the plan again.

## Reconcile Mode

By default, gh-infra only creates and changes autolinks. To delete autolinks that are not in the manifest, set `reconcile.autolinks` to `authoritative`:

```yaml
reconcile:
  autolinks: authoritative  # additive (default) | authoritative

spec:
  autolinks:
    - key_prefix: JIRA-
      url_template: https://jira.example.com/browse/JIRA-<num>
```

| Value | Behavior |
|-------|----------|
| `additive` | Create and change only. Autolinks not in the manifest are left in place. This is the default when `reconcile.autolinks` is omitted. |
| `authoritative` | Create, change, and **delete**. Autolinks on GitHub that are not in the manifest are removed. |

`apply` deletes autolinks before it creates others, so an authoritative manifest can replace one prefix with an overlapping one (`TICK` with `TICKET`) in one run.

To delete all autolinks, use `authoritative` with an empty list:

```yaml
reconcile:
  autolinks: authoritative
spec:
  autolinks: []
```

Reading and changing autolinks needs the `Administration` permission on the repository.
