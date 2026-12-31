# Security

Fields under this section correspond to GitHub's **Advanced Security** settings page.

All Advanced Security fields live under the `security` map.

```yaml
spec:
  security:
    vulnerability_alerts: true
    automated_security_fixes: true
    private_vulnerability_reporting: true
    secret_scanning: true
    secret_scanning_push_protection: true
    code_scanning_default_setup: true
```

| Field | Endpoint | Notes |
|---|---|---|
| `vulnerability_alerts` | `vulnerability-alerts` | 204 = enabled / 404 = disabled, but only for a token that administers the repo (see below) |
| `automated_security_fixes` | `automated-security-fixes` | Requires `vulnerability_alerts: true` (server-side check) |
| `private_vulnerability_reporting` | `private-vulnerability-reporting` | |
| `secret_scanning` | `security_and_analysis.secret_scanning` | Free on public repos; org-owned private/internal repos need GitHub Secret Protection (paid, GitHub Team or Enterprise Cloud); user-owned private repos only on Enterprise Cloud with Enterprise Managed Users |
| `secret_scanning_push_protection` | `security_and_analysis.secret_scanning_push_protection` | Repository-level push protection only (not push protection for users). Requires secret scanning |
| `code_scanning_default_setup` | `code-scanning/default-setup` | CodeQL default setup, GitHub's query suite and detected languages. Free on public repos; private/internal need GitHub Code Security (paid) enabled on the repo, which gh-infra does not enable. Requires GitHub Actions |

The first three use PUT to enable, DELETE to disable on `/repos/{owner}/{repo}/<endpoint>`. The secret scanning fields are read from `GET /repos/{owner}/{repo}` and set with `PATCH /repos/{owner}/{repo}` (`{"security_and_analysis": {"<field>": {"status": "enabled" | "disabled"}}}`). `code_scanning_default_setup` is read from `GET /repos/{owner}/{repo}/code-scanning/default-setup` (`state`: `configured` | `not-configured`) and set with `PATCH` on it (`{"state": "configured" | "not-configured"}`; 202 with the CodeQL Setup run for an enable, 200 for a disable).

Validation traps:
- `automated_security_fixes` requires `vulnerability_alerts` to be effectively true. Checked at `plan` (NOT `validate` — the check needs current GitHub state). Effective state = manifest value if set, else current remote value (omission = unmanaged).
- `vulnerability_alerts: false` + `automated_security_fixes: true` → plan fails with explicit error.
- `automated_security_fixes: true` alone (alerts omitted) → plan succeeds only if remote alerts already true; otherwise fails with same error. New repository: always fails, as whether the owner has alerts on for new repositories is not known; set `vulnerability_alerts: true` too.
- `vulnerability_alerts` and `automated_security_fixes` answer 404 both when off and to a token that does not administer the repo. A 404 is read as off only when the token can read `GET /repos/{owner}/{repo}/actions/permissions` (200: admin user token, or installation token with Administration, whose `permissions.admin` is always false); on 403/404 there the setting is unreadable: `plan` fails the repository (cannot read), `import` leaves the field out (unread) and `import --into` keeps the manifest's value with a warning. The probe is asked at most once per repository, shared with secret scanning and branch protection.
- Apply order: when both are set true in one manifest, `vulnerability_alerts` is sent before `automated_security_fixes` (guaranteed by `diffSecurity` child order and `applyAllSettings` for new repos).
- `secret_scanning_push_protection` requires `secret_scanning` to be effectively true. GitHub answers 200 either way: it does not save push protection while scanning is off, and disabling scanning also disables push protection. So:
  - `secret_scanning_push_protection: true` + `secret_scanning: false` → `validate` fails.
  - `secret_scanning_push_protection: true` alone → plan succeeds only if remote scanning is on (new repository: always fails, as how it starts is not known; the same goes for the next case, so a new repository sets both fields).
  - `secret_scanning: false` alone while remote push protection is on → plan fails; add `secret_scanning_push_protection: false`.
  - Apply enables `secret_scanning` first and disables `secret_scanning_push_protection` first (`diffSecurity` child order). A new repository gets them after the Actions settings (`applyAllSettings`): a public one every value set, `false` included, as GitHub creates it with both on; one that is not public only the `true` values, as it is taken to have both off.
- Both fields are read from one `GET /repos/{owner}/{repo}` (`security_and_analysis` and `.permissions.admin`) whenever either is managed. GitHub returns `security_and_analysis` only to repo admins, org owners and security managers, and on a repo that is not public leaves out what it does not offer:
  - Admin, repo not public, field or whole key missing → not offered = off. `plan`: `false` is no change, `true` fails (`ValidateDependencies`; when the same plan makes the repo public, the error says to apply the visibility change first). `import` leaves the fields out without a warning; `import --into` keeps `false`, removes `true`, and in a RepositorySet entry whose defaults enable them writes `false`.
  - Not admin, or public repo, field or key missing → unreadable. `plan` fails the repository (cannot read); `import` leaves the fields out (unread) and `import --into` keeps the manifest's values with a warning.
  - A status other than `enabled`/`disabled` → unreadable, as above.
  - New non-public repo with `secret_scanning: true` → plan note (`CreateNotes`): apply fails if GitHub does not offer it there. With either field `false` → plan note: the disable is not sent, so an owner's security configuration that turns scanning on shows in the next plan.
- Visibility changes: public → private/internal with either field `true` → plan fails (`ValidateDependencies`): whether GitHub offers scanning afterwards depends on Secret Protection, which plan cannot see. Leave both fields out for the visibility change, then set them again. Disabling them in the same plan works: the security changes are planned and applied before the visibility change (`Diff`), while the repo is still public.
- `code_scanning_default_setup: true` requires Actions to be effectively enabled (GitHub answers 422 otherwise):
  - `code_scanning_default_setup: true` + `actions.enabled: false` → `validate` fails.
  - `actions.enabled` omitted → plan succeeds only if remote Actions is enabled. New repository: Actions is enabled.
  - Apply sends it after Actions: `diffSecurity` comes after `diffActions` in `Diff` (except when the plan makes the repo not public, where an enable is rejected, or sends a disable while enabling Actions), and `applyAllSettings` sends it after the Actions settings, last.
- Code scanning reads: `GET .../code-scanning/default-setup` answers 403 where code scanning is not offered (repo not public, GitHub Code Security not enabled on the repo; gh-infra does not enable it), on an archived repo (public too), and to a non-admin token. A 403 means something only when the admin probe (`actions/permissions`, shared) answers 200: archived → unknown (see below), else repo not public → not offered = off; otherwise unreadable (`plan` fails the repository, `import` leaves it out, `import --into` keeps the manifest's value with a warning). A `state` other than `configured`/`not-configured` → unreadable. Not offered behaves like secret scanning: `false` no change, `true` fails; `import --into` keeps `false`, removes `true`, and writes `false` in a RepositorySet entry whose defaults enable it.
- Code scanning hidden state: GitHub keeps the setting where it does not offer code scanning, and while Actions is disabled reports `not-configured` whatever it is. Both come back later (repo made public, Actions enabled). So:
  - Not offered + the plan makes the repo public → plan fails for either value; apply the visibility change first.
  - Public → private/internal with `true` → plan fails (depends on Code Security). `false` works: sent before the visibility change.
  - `false` while the plan enables Actions that are disabled now → planned as a set (`+`) whatever GitHub reports, and sent before Actions is enabled (`Diff` puts security first). A disable sent while Actions is disabled is saved. To know this, `plan` reads `actions/permissions` `.enabled` when default setup is `not-configured` (`import` does not).
  - Archived repo: GitHub keeps the setting and reports it again after unarchive. `false` on a repo that stays archived → no change. `true` with `archived: true` on a repo not archived yet → plan fails (`ValidateDependencies`). Repo archived already: `true`, or either value with `archived: false` → that repo is left out with an error (`archivedCodeScanningError`, like `archivedChangesError`), the run goes on; unarchive first, then set it. `import` leaves it out (unread); `import --into` keeps the manifest's value with a warning.
  - New non-public repo: `true` → plan note, apply fails unless Code Security is enabled on it; `false` → plan note, the disable is not sent.
- Advanced setup: enabling default setup on a repo with a CodeQL workflow sets that workflow to `disabled_manually` (as the UI does), and GitHub then rejects uploads from it ("CodeQL analyses from advanced configurations cannot be processed when the default setup is enabled"). Disabling default setup does not enable the workflow again. Plan does not show this; check before enabling, above all in RepositorySet `defaults`.
- `private_vulnerability_reporting` is independent — no dependency.
