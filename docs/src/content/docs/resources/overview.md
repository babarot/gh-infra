---
title: Overview
sidebar:
  order: 0
---

gh-infra manages GitHub infrastructure through four resource kinds, organized in two pairs:

| | 1 repo | N repos |
|---|---|---|
| **Repository settings** | [Repository](../repository/) | [RepositorySet](../repository-set/) |
| **File management** | [File](../file/) | [FileSet](../fileset/) |

The single-repo resource (`Repository`, `File`) manages one repository in detail. The set resource (`RepositorySet`, `FileSet`) applies shared configuration across multiple repositories — each entry can override specific values.

## Common Structure

All resources share the same top-level structure:

```yaml
apiVersion: gh-infra/v1
kind: <Repository | RepositorySet | File | FileSet>
metadata:
  owner: <github-owner>
  name: <repo-name>       # single-repo resources; optional label for FileSet

spec:
  # Resource-specific fields
```

### Metadata

| Resource | `metadata.owner` | `metadata.name` | Identifies |
|---|---|---|---|
| **Repository** | required | required | A single repo (`owner/name`) |
| **File** | required | required | A single repo (`owner/name`) |
| **RepositorySet** | required | — | All repos listed in `repositories` |
| **FileSet** | required | optional | All repos listed in `repositories` |

A FileSet's `metadata.name` does not select repositories. It names the FileSet in plan output and in the defaults for its commit message, pull request branch (`gh-infra/sync-<owner>-<name>`), and pull request body. Without it, the FileSet is named `<owner>/<repo-a>+<repo-b>` after its sorted repository names (see [Delivery Method](../file/delivery/#pull-request-branch)).

### Values That Look Like Numbers

A text field (a description, a topic, a label name, a variable value, a template variable) takes an unquoted value as it is written:

```yaml
spec:
  variables:
    - name: GO_VERSION
      value: 1.20     # "1.20"
    - name: ZIP_CODE
      value: 08542    # "08542" (other YAML tools read 8542)
```

gh-infra v0.23.0 and earlier read such a value as a number or a boolean first and used its string form: `1.20` became `"1.2"`, `010` became `"8"`, and `True` became `"true"`. A manifest that relied on that now plans a change to the value as written. `validate` and `plan` warn about each unquoted value in a text field that YAML reads as a number or a boolean; quote it with the string you mean: `"1.20"` for the value as written, or `"1.2"` for the value gh-infra used before.

In a number field, an integer with leading zeros is decimal: `wait_timer: 010` is 10 minutes, where v0.23.0 and earlier read it as octal 8.

## File Organization

You can organize YAML files however you like. gh-infra accepts a file or directory path:

```bash
gh infra plan ./repos/           # All YAML files in the directory
gh infra plan ./repos/my-cli.yaml  # A single file
```

Multiple resource kinds can coexist in the same directory. gh-infra processes each file based on its `kind`.

### Multi-Document YAML

A single YAML file can contain multiple documents separated by `---`. This lets you group related resources together without creating separate files:

```yaml
apiVersion: gh-infra/v1
kind: Repository
metadata:
  name: my-app
  owner: my-org
spec:
  description: "Application repository"
  visibility: public
---
apiVersion: gh-infra/v1
kind: File
metadata:
  name: my-app
  owner: my-org
spec:
  files:
    - path: .github/CODEOWNERS
      content: |
        * @my-org/platform
  via: push
```

You can mix any resource kinds within a single file. Each document is parsed independently, so they do not share YAML anchors or other state.

A block scalar (`|` or `>`) reads the same whether or not another document follows: its value ends with a line break, also at the end of a document. Write `|-` or `>-` for a value without it.

:::tip
Multi-document YAML works well for pairing a Repository with its File resource — everything about a single repo lives in one place.
:::
