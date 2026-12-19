---
title: schema
sidebar:
  order: 4
---

Print the JSON Schema of the manifests.

```bash
gh infra schema > gh-infra.schema.json
```

The schema covers the four kinds (`Repository`, `RepositorySet`, `File`, `FileSet`) and is generated from the manifest types of the installed gh-infra, so it always matches that version. Write it again after upgrading gh-infra.

Use it to get completion and checks in an editor, or give it to an AI agent that writes manifests. It takes no arguments and does not contact GitHub.

## Editor setup

Editors that use [yaml-language-server](https://github.com/redhat-developer/yaml-language-server) (VS Code with the YAML extension, Neovim, Helix, Zed and others) read the schema from their settings. Map it to the files that hold manifests:

```json
{
  "yaml.schemas": {
    "./gh-infra.schema.json": ["repos/*.yaml", "files/*.yaml"]
  }
}
```

A modeline at the top of a file works too:

```yaml
# yaml-language-server: $schema=./gh-infra.schema.json
apiVersion: gh-infra/v1
kind: Repository
```

A modeline applies only to the first document of a file. In a file with several documents separated by `---`, use the settings, or write a modeline at the top of each document.

## What the schema checks

- The fields of each kind, their types, and the values of fields that take a fixed set (`visibility`, `via`, `enforcement`, ...)
- Fields that do not exist, such as a misspelled one
- `actions.enabled` when other `actions` fields are set, `actions.selected_actions` only with `allowed_actions: selected`, and `pages.source` only with `build_type: legacy`. These are checked in a `Repository` only: a `RepositorySet` entry can get the rest from `defaults`

[`validate`](../validate/) checks everything else, such as checks that span fields or manifests, and is the final word. A manifest that the schema accepts can still fail `validate`.

The schema does not reject a manifest that gh-infra accepts, with these exceptions:

| Written | gh-infra | Schema |
|---|---|---|
| A key with no value (`description:`) | Mostly accepts it, as if left out | Rejects it |
| A quoted number or boolean in a number or boolean field (`required_reviews: "1"`) | Accepts it | Rejects it |
| A `kind` other than the four | Skips the document | Rejects it |

The schema also rejects some mistakes that `validate` does not catch yet, such as a value in a `RepositorySet`'s `defaults` that every entry overrides.

An unquoted number or boolean in a string field (`color: 0e8216`, `value: 1`) is accepted by both. gh-infra may warn about it: see [Values That Look Like Numbers](../../resources/overview/#values-that-look-like-numbers).
