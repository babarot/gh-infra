# Changelog

## [v0.28.0](https://github.com/babarot/gh-infra/compare/v0.27.1...v0.28.0) - 2027-01-02

### New Features
- Manage CodeQL default setup with spec.security by @natescherer in https://github.com/babarot/gh-infra/pull/449
### Bug fixes
- Apply changes to the objects that plan read by @babarot in https://github.com/babarot/gh-infra/pull/460
- Skip a moved file as a whole in the diff viewer by @babarot in https://github.com/babarot/gh-infra/pull/461
- Fail import when a repository could not be imported by @babarot in https://github.com/babarot/gh-infra/pull/462
- Keep apply from resetting a branch somebody works on by @babarot in https://github.com/babarot/gh-infra/pull/463
- Limit how long a gh call may take, and report lost answers as unknown by @babarot in https://github.com/babarot/gh-infra/pull/464

## [v0.27.1](https://github.com/babarot/gh-infra/compare/v0.27.0...v0.27.1) - 2026-12-29

### Bug fixes
- Fix releases not reaching Homebrew and Nix when a token has expired by @babarot in https://github.com/babarot/gh-infra/pull/446

## [v0.27.0](https://github.com/babarot/gh-infra/compare/v0.26.1...v0.27.0) - 2026-12-29

### New Features
- Support `do_not_enforce_on_create` in the `required_status_checks` rule of a ruleset by @natescherer in https://github.com/babarot/gh-infra/pull/429
### Bug fixes
- Check a repository to create as an existing one by @babarot in https://github.com/babarot/gh-infra/pull/443
### Improvements
- Let import export only selected fields by @vmvarela in https://github.com/babarot/gh-infra/pull/444
- Warn only about selected fields in import --fields by @babarot in https://github.com/babarot/gh-infra/pull/445

## [v0.26.1](https://github.com/babarot/gh-infra/compare/v0.26.0...v0.26.1) - 2026-12-27

### Bug fixes
- Expand references in inherited secrets only once by @babarot in https://github.com/babarot/gh-infra/pull/417
- Show values in plan -o markdown as they are in the manifest by @babarot in https://github.com/babarot/gh-infra/pull/418
- Pass secret values to gh on stdin by @babarot in https://github.com/babarot/gh-infra/pull/420
- Do not turn on required pull requests without showing it in the plan by @babarot in https://github.com/babarot/gh-infra/pull/421
- Fail when --repo matches no repository in the manifests by @babarot in https://github.com/babarot/gh-infra/pull/422
- Read back manifests edited by import --into before writing them by @babarot in https://github.com/babarot/gh-infra/pull/423
- Show how each FileSet is delivered in plan and apply results by @babarot in https://github.com/babarot/gh-infra/pull/424
- Do not send a write again when GitHub may have made it by @babarot in https://github.com/babarot/gh-infra/pull/425
- Check manifest values and duplicate repositories before apply by @babarot in https://github.com/babarot/gh-infra/pull/426
- Keep import --into from changing other repositories' files by @babarot in https://github.com/babarot/gh-infra/pull/427
- Wait once for a rate limit and judge gh errors by GitHub's answer by @babarot in https://github.com/babarot/gh-infra/pull/428
- Stop applying to a repository after one of its changes fails by @babarot in https://github.com/babarot/gh-infra/pull/430
- Update rulesets by the ID that plan read by @babarot in https://github.com/babarot/gh-infra/pull/431
- Stop on file entries that would not take effect as written by @babarot in https://github.com/babarot/gh-infra/pull/432
- Import settings turned off on GitHub into RepositorySet entries by @babarot in https://github.com/babarot/gh-infra/pull/433
- Catch mistakes in rulesets at plan instead of apply by @babarot in https://github.com/babarot/gh-infra/pull/434
- Read files over 1 MB instead of taking them for empty by @babarot in https://github.com/babarot/gh-infra/pull/435
- Let import --into write to files with empty documents by @babarot in https://github.com/babarot/gh-infra/pull/436
- Report what an interrupted apply did by @babarot in https://github.com/babarot/gh-infra/pull/437
- Fix labels whose name starts with a hyphen by @babarot in https://github.com/babarot/gh-infra/pull/438
- Send pull request and topic settings as plan shows them by @babarot in https://github.com/babarot/gh-infra/pull/439
- Fix names with ":owner" or "{repo}" being sent to the wrong place by @babarot in https://github.com/babarot/gh-infra/pull/440

## [v0.26.0](https://github.com/babarot/gh-infra/compare/v0.25.0...v0.26.0) - 2026-12-25

### New Features
- Add a skill command that prints the bundled agent skills by @babarot in https://github.com/babarot/gh-infra/pull/405
- Add allow_update_branch to merge_strategy by @kiki-ki in https://github.com/babarot/gh-infra/pull/411
### Bug fixes
- Do not read merge settings as off for a token that cannot push by @babarot in https://github.com/babarot/gh-infra/pull/413
- Do not read branch protection as absent for a token without admin access by @babarot in https://github.com/babarot/gh-infra/pull/414
- Do not read ruleset bypass actors as none for a read-only token by @babarot in https://github.com/babarot/gh-infra/pull/415
### Improvements
- Bring back "Explain the workflow in the command help" by @babarot in https://github.com/babarot/gh-infra/pull/407

## [v0.25.0](https://github.com/babarot/gh-infra/compare/v0.24.0...v0.25.0) - 2026-12-20

### New Features
- Add a command to print the manifest JSON Schema by @babarot in https://github.com/babarot/gh-infra/pull/384
### Bug fixes
- Validate that a label has a name and a color by @babarot in https://github.com/babarot/gh-infra/pull/389
- Reject a fraction in an integer field by @babarot in https://github.com/babarot/gh-infra/pull/390
- Validate RepositorySet defaults on their own by @babarot in https://github.com/babarot/gh-infra/pull/391
- Reject a duplicate key in a RepositorySet entry by @babarot in https://github.com/babarot/gh-infra/pull/392
- Mark label_sync as deprecated in the schema by @babarot in https://github.com/babarot/gh-infra/pull/394

## [v0.24.0](https://github.com/babarot/gh-infra/compare/v0.23.0...v0.24.0) - 2026-12-18
### Breaking Changes
- Switch to babarot/go-yaml, a fork of goccy/go-yaml by @babarot in https://github.com/babarot/gh-infra/pull/375
### New Features
- Manage autolink references by @babarot in https://github.com/babarot/gh-infra/pull/377
- Move a file with moved_from by @wpfleger96 in https://github.com/babarot/gh-infra/pull/378
### Bug fixes
- Find inline content where the YAML parser reports the wrong column by @babarot in https://github.com/babarot/gh-infra/pull/374
- Fail FileSet changes to an archived repository at plan by @babarot in https://github.com/babarot/gh-infra/pull/376

## [v0.23.0](https://github.com/babarot/gh-infra/compare/v0.22.2...v0.23.0) - 2026-12-07
### New Features
- Manage Actions policies (workflow execution protections) by @yagihash in https://github.com/babarot/gh-infra/pull/359
- Support allowed_merge_methods in the pull_request rule of a ruleset by @babarot in https://github.com/babarot/gh-infra/pull/367
### Improvements
- Delete undeclared default labels in the apply that creates a repository by @babarot in https://github.com/babarot/gh-infra/pull/369
### Refactorings
- Make the fake GitHub refuse a workflow_path without include or exclude by @babarot in https://github.com/babarot/gh-infra/pull/365
- Share the handling of local-only fields between import kinds by @babarot in https://github.com/babarot/gh-infra/pull/366

## [v0.22.2](https://github.com/babarot/gh-infra/compare/v0.22.1...v0.22.2) - 2026-12-06
### Bug fixes
- Retry writes to a repository GitHub has just created by @babarot in https://github.com/babarot/gh-infra/pull/360

## [v0.22.1](https://github.com/babarot/gh-infra/compare/v0.22.0...v0.22.1) - 2026-12-03
### Bug fixes
- fix(fileset): retry on GitHub's current stale-head commit error by @wpfleger96 in https://github.com/babarot/gh-infra/pull/349
- Read Dependabot settings as disabled on 404 only for an admin's token by @babarot in https://github.com/babarot/gh-infra/pull/353
- Apply the FileSets for one repository one at a time by @babarot in https://github.com/babarot/gh-infra/pull/354
- Tie FileSets to repositories whatever the case of their names by @babarot in https://github.com/babarot/gh-infra/pull/357
- Skip the repository when two FileSets leave one file different by @babarot in https://github.com/babarot/gh-infra/pull/358
### Refactorings
- Test the HEAD conflict retry with GitHub's current error wording by @babarot in https://github.com/babarot/gh-infra/pull/352

## [v0.22.0](https://github.com/babarot/gh-infra/compare/v0.21.0...v0.22.0) - 2026-11-28
### New Features
- Manage fork PR workflow settings of private and internal repositories by @yagihash in https://github.com/babarot/gh-infra/pull/335
### Bug fixes
- Tell a GitHub App token from one without access for secret scanning by @yagihash in https://github.com/babarot/gh-infra/pull/333
- Read a fork PR setting as absent only by the repository's visibility by @babarot in https://github.com/babarot/gh-infra/pull/347
### Refactorings
- Expect only run to change when fork PR workflows are turned off by @babarot in https://github.com/babarot/gh-infra/pull/346

## [v0.21.0](https://github.com/babarot/gh-infra/compare/v0.20.0...v0.21.0) - 2026-11-28
### New Features
- Manage secret scanning and push protection with spec.security by @wpfleger96 in https://github.com/babarot/gh-infra/pull/321
### Bug fixes
- Work around empty gh label list output for repositories with no labels by @mono0x in https://github.com/babarot/gh-infra/pull/322
- Fix the spinner's ending on a signal or a non-terminal stdin by @babarot in https://github.com/babarot/gh-infra/pull/325
- Quote label colors in import output by @yagihash in https://github.com/babarot/gh-infra/pull/329
- Reject a pull request branch over GitHub's ref limit by @yagihash in https://github.com/babarot/gh-infra/pull/330
- Require both secret scanning fields for a new repository by @babarot in https://github.com/babarot/gh-infra/pull/331
### Improvements
- Exit with 128 plus the signal number when interrupted by @babarot in https://github.com/babarot/gh-infra/pull/326
- Keep the compact view's heading in place while the rows run by @babarot in https://github.com/babarot/gh-infra/pull/328

## [v0.20.0](https://github.com/babarot/gh-infra/compare/v0.19.0...v0.20.0) - 2026-11-03
### New Features
- Manage GitHub Pages with spec.pages by @babarot in https://github.com/babarot/gh-infra/pull/317
### Bug fixes
- Apply FileSet overrides to directory entries by @babarot in https://github.com/babarot/gh-infra/pull/312
- Write import --into inline content back to the right entry by @babarot in https://github.com/babarot/gh-infra/pull/313
- Write import --into changes back to the entry as written by @babarot in https://github.com/babarot/gh-infra/pull/315
- Retry the PR branch of a repository whose visibility the apply changed by @babarot in https://github.com/babarot/gh-infra/pull/316
### Improvements
- Color the confirm prompt with the terminal's magenta by @babarot in https://github.com/babarot/gh-infra/pull/319

## [v0.19.0](https://github.com/babarot/gh-infra/compare/v0.18.0...v0.19.0) - 2026-11-03
### New Features
- Describe FileSet pull requests by the files they change by @babarot in https://github.com/babarot/gh-infra/pull/311
### Bug fixes
- Fail plan on managed lists that cannot be read by @babarot in https://github.com/babarot/gh-infra/pull/306
- Keep what import cannot read in the manifest by @babarot in https://github.com/babarot/gh-infra/pull/308
- Keep single settings that import could not read in the manifest by @babarot in https://github.com/babarot/gh-infra/pull/310
### Improvements
- Show the name of an environment or ruleset in apply results by @babarot in https://github.com/babarot/gh-infra/pull/304

## [v0.18.0](https://github.com/babarot/gh-infra/compare/v0.17.5...v0.18.0) - 2026-11-01
### New Features
- Manage deployment environments and their branch policies by @babarot in https://github.com/babarot/gh-infra/pull/294
- Manage variables and secrets of deployment environments by @babarot in https://github.com/babarot/gh-infra/pull/295
- Import deployment environments by @babarot in https://github.com/babarot/gh-infra/pull/296
### Bug fixes
- Reject a FileSet that lists a repository twice by @babarot in https://github.com/babarot/gh-infra/pull/300
### Improvements
- Test before releasing, and check tidiness and vulnerabilities by @babarot in https://github.com/babarot/gh-infra/pull/297

## [v0.17.5](https://github.com/babarot/gh-infra/compare/v0.17.4...v0.17.5) - 2026-10-25
### Improvements
- Put a settings group with a single child on one line by @babarot in https://github.com/babarot/gh-infra/pull/283
- Print repositories with the same changes once by @babarot in https://github.com/babarot/gh-infra/pull/284
- Say what the spinner heading counts while it runs by @babarot in https://github.com/babarot/gh-infra/pull/286
- Line up the arrows of settings change lines by @babarot in https://github.com/babarot/gh-infra/pull/291
- Retry transient archive failures while a new repository initializes by @jihtsan in https://github.com/babarot/gh-infra/pull/287
### Refactorings
- Build the plan body as blocks before printing it by @babarot in https://github.com/babarot/gh-infra/pull/281
- Check that an apply reports as many steps as the spinner counts by @babarot in https://github.com/babarot/gh-infra/pull/285
- Lay out a settings change line in one function by @babarot in https://github.com/babarot/gh-infra/pull/290
- Replace the archive retry wait in tests by @babarot in https://github.com/babarot/gh-infra/pull/292

## [v0.17.4](https://github.com/babarot/gh-infra/compare/v0.17.3...v0.17.4) - 2026-10-19
### Bug fixes
- Leave an already archived repository alone by @babarot in https://github.com/babarot/gh-infra/pull/264
- Plan a pull request FileSet for a repository with no commits as a push by @babarot in https://github.com/babarot/gh-infra/pull/266
- Print one blank line between the body and the summary by @babarot in https://github.com/babarot/gh-infra/pull/270
### Improvements
- Make the plan body, prompt and summary easier to read by @babarot in https://github.com/babarot/gh-infra/pull/268
- Show each spinner row's result, elapsed time and how to cancel by @babarot in https://github.com/babarot/gh-infra/pull/271
- Show the spinner's progress, queued rows and gh usage in its heading by @babarot in https://github.com/babarot/gh-infra/pull/272
- Keep the spinner within the terminal when there are many repositories by @babarot in https://github.com/babarot/gh-infra/pull/274
- Show how each change ended on apply rows and the heading by @babarot in https://github.com/babarot/gh-infra/pull/276
- Line up the pull request links after an apply by @babarot in https://github.com/babarot/gh-infra/pull/278

## [v0.17.3](https://github.com/babarot/gh-infra/compare/v0.17.2...v0.17.3) - 2026-10-12
### Bug fixes
- Report files import --into cannot read by @babarot in https://github.com/babarot/gh-infra/pull/255
- Finish a spinner row that fails more than once by @babarot in https://github.com/babarot/gh-infra/pull/258
- Archive a repository after its other changes by @babarot in https://github.com/babarot/gh-infra/pull/257
- Apply a new repository in one run, as planned by @babarot in https://github.com/babarot/gh-infra/pull/260

## [v0.17.2](https://github.com/babarot/gh-infra/compare/v0.17.1...v0.17.2) - 2026-10-12
### Bug fixes
- Apply FileSets after the repository changes they depend on by @babarot in https://github.com/babarot/gh-infra/pull/246
- Cancel every command from one context by @babarot in https://github.com/babarot/gh-infra/pull/247
- Apply in one flow in every output mode by @babarot in https://github.com/babarot/gh-infra/pull/249
- Show a plan error once by @babarot in https://github.com/babarot/gh-infra/pull/254

## [v0.17.1](https://github.com/babarot/gh-infra/compare/v0.17.0...v0.17.1) - 2026-10-12
### Bug fixes
- Resolve ruleset names against each repository's owner by @babarot in https://github.com/babarot/gh-infra/pull/233
- Fix import writing values that plan rejects or always reports as changed by @babarot in https://github.com/babarot/gh-infra/pull/237
- Import security, release immutability and milestones into manifests by @babarot in https://github.com/babarot/gh-infra/pull/238
- Import into RepositorySet entries without defaults by @babarot in https://github.com/babarot/gh-infra/pull/239
- Plan selected actions the manifest sets before they can be read by @babarot in https://github.com/babarot/gh-infra/pull/240
- Send the required status check parameters a manifest leaves out by @babarot in https://github.com/babarot/gh-infra/pull/242
### Improvements
- Test that apply converges against a fake GitHub by @babarot in https://github.com/babarot/gh-infra/pull/241
- Test branch protection and rulesets against the fake GitHub by @babarot in https://github.com/babarot/gh-infra/pull/243

## [v0.17.0](https://github.com/babarot/gh-infra/compare/v0.16.0...v0.17.0) - 2026-10-11
### New Features
- Limit concurrent gh processes and add --concurrency by @babarot in https://github.com/babarot/gh-infra/pull/223
- Report GitHub API usage at the end of plan, apply and import by @babarot in https://github.com/babarot/gh-infra/pull/225
### Bug fixes
- Wait on rate limits instead of failing, and retry network errors longer by @babarot in https://github.com/babarot/gh-infra/pull/224
- Fetch only the settings a manifest manages, and fail on unreadable ones by @babarot in https://github.com/babarot/gh-infra/pull/231
- Report what import --into wrote and skipped by @babarot in https://github.com/babarot/gh-infra/pull/232
### Improvements
- Show what --changed-since selected in JSON and Markdown output by @babarot in https://github.com/babarot/gh-infra/pull/219

## [v0.16.0](https://github.com/babarot/gh-infra/compare/v0.15.2...v0.16.0) - 2026-10-11
### New Features
- feat: support template expressions in commit messages by @wpfleger96 in https://github.com/babarot/gh-infra/pull/164
- Add --changed-since to plan and apply by @babarot in https://github.com/babarot/gh-infra/pull/216
- Add plan --detailed-exitcode and deprecate --ci by @babarot in https://github.com/babarot/gh-infra/pull/217
- Add import --into --auto-approve by @babarot in https://github.com/babarot/gh-infra/pull/218

## [v0.15.2](https://github.com/babarot/gh-infra/compare/v0.15.1...v0.15.2) - 2026-10-10
### Bug fixes
- Match label names case-insensitively, as GitHub does by @babarot in https://github.com/babarot/gh-infra/pull/211
- Write [] on import for a RepositorySet entry with none of a default collection by @babarot in https://github.com/babarot/gh-infra/pull/213
- fix: send only enabled when disabling Actions by @wpfleger96 in https://github.com/babarot/gh-infra/pull/210
- fix: apply each FileSet's changes under its own settings by @wpfleger96 in https://github.com/babarot/gh-infra/pull/203

## [v0.15.1](https://github.com/babarot/gh-infra/compare/v0.15.0...v0.15.1) - 2026-10-10
### Bug fixes
- Keep what the manifest leaves out when updating a ruleset by @babarot in https://github.com/babarot/gh-infra/pull/204
- Keep what the manifest leaves out when updating branch protection by @babarot in https://github.com/babarot/gh-infra/pull/206
- Make plan converge for milestones and selected actions by @babarot in https://github.com/babarot/gh-infra/pull/207
- Make [] in a RepositorySet entry mean none instead of inheriting by @babarot in https://github.com/babarot/gh-infra/pull/208
- Leave a label's description alone when the manifest omits it by @babarot in https://github.com/babarot/gh-infra/pull/209

## [v0.15.0](https://github.com/babarot/gh-infra/compare/v0.14.1...v0.15.0) - 2026-10-10
### New Features
- Add JSON output to plan and apply by @babarot in https://github.com/babarot/gh-infra/pull/201
- Add Markdown output to plan for PR comments by @babarot in https://github.com/babarot/gh-infra/pull/202
### Bug fixes
- Make plan match apply for unset topics and pull_request rule parameters by @babarot in https://github.com/babarot/gh-infra/pull/199
### Improvements
- Show API error details and drop hyperlinks outside terminals by @babarot in https://github.com/babarot/gh-infra/pull/200
### Others
- feat: support executable file mode in FileSet by @wpfleger96 in https://github.com/babarot/gh-infra/pull/167
- Add `--diff` flag to plan for inline FileSet diffs by @wpfleger96 in https://github.com/babarot/gh-infra/pull/161

## [v0.14.1](https://github.com/babarot/gh-infra/compare/v0.14.0...v0.14.1) - 2026-10-09
### Bug fixes
- Fail plan when repository state cannot be fetched by @babarot in https://github.com/babarot/gh-infra/pull/180

## [v0.14.0](https://github.com/babarot/gh-infra/compare/v0.13.1...v0.14.0) - 2026-09-29
### New Features
- Support ruleset update restrictions by @Songmu in https://github.com/babarot/gh-infra/pull/172
### Bug fixes
- fix: fail on unresolvable secret references instead of storing them silently by @wpfleger96 in https://github.com/babarot/gh-infra/pull/170
- Detect silent-accept when GitHub API ignores settings by @wpfleger96 in https://github.com/babarot/gh-infra/pull/159
- fix: skip allows_fetch_and_merge drift when GitHub omits the parameter by @babarot in https://github.com/babarot/gh-infra/pull/175
- fix(manifest): carry allow_auto_merge through merge_strategy overrides by @wpfleger96 in https://github.com/babarot/gh-infra/pull/176
- fix: retry on HEAD conflict in createCommitOnBranch by @wpfleger96 in https://github.com/babarot/gh-infra/pull/163
- fix: send merge commit title/message pairs together and validate combinations by @babarot in https://github.com/babarot/gh-infra/pull/177
- fix: skip FileSet commits that would not change the HEAD tree by @babarot in https://github.com/babarot/gh-infra/pull/178

## [v0.13.1](https://github.com/babarot/gh-infra/compare/v0.13.0...v0.13.1) - 2026-09-27
### Bug fixes
- Fix FileSet per-repo override source resolution by @wpfleger96 in https://github.com/babarot/gh-infra/pull/152
### Improvements
- Merge secrets and variables by key in RepositorySet by @wpfleger96 in https://github.com/babarot/gh-infra/pull/158
### Refactorings
- fix: address golangci-lint v2.12 govet and modernize issues by @babarot in https://github.com/babarot/gh-infra/pull/156
- refactor: extract mergeByKey generic and polish #158 follow-ups by @babarot in https://github.com/babarot/gh-infra/pull/162

## [v0.13.0](https://github.com/babarot/gh-infra/compare/v0.12.0...v0.13.0) - 2026-04-20
### New Features
- Add collection reconciliation policy (additive/authoritative modes) by @babarot in https://github.com/babarot/gh-infra/pull/143
### Bug fixes
- fix: add --accept-visibility-change-consequences flag when editing visibility by @yagihash in https://github.com/babarot/gh-infra/pull/140
### Deprecated features
- Migrate label_sync into reconcile block and relax validation by @babarot in https://github.com/babarot/gh-infra/pull/145
- Unify file reconcile naming with repository conventions by @babarot in https://github.com/babarot/gh-infra/pull/146
### Improvements
- feat: make file distribution commits verified by @yagihash in https://github.com/babarot/gh-infra/pull/139
### Refactorings
- Split Change.Details from Change.Children by @babarot in https://github.com/babarot/gh-infra/pull/144

## [v0.12.0](https://github.com/babarot/gh-infra/compare/v0.11.1...v0.12.0) - 2026-04-18
### New Features
- Add pull_requests feature field with bool-or-object YAML support by @babarot in https://github.com/babarot/gh-infra/pull/137
### Bug fixes
- Fix progress tracker completion and handle missing RepositorySet spec by @babarot in https://github.com/babarot/gh-infra/pull/133
### Improvements
- Key-based merge for collection fields in RepositorySet defaults by @babarot in https://github.com/babarot/gh-infra/pull/128
- Parallelize repository fetch in import --into by @babarot in https://github.com/babarot/gh-infra/pull/130
- Improve import --into: display fix and optional repo arguments by @babarot in https://github.com/babarot/gh-infra/pull/131
- Add checkpoint status and done-label to refresh tracker by @babarot in https://github.com/babarot/gh-infra/pull/134
- Improve plan and import display for rulesets and branch protection by @babarot in https://github.com/babarot/gh-infra/pull/135
- Reject fork_pr_approval for private repos and fix ruleset condition comparison by @babarot in https://github.com/babarot/gh-infra/pull/136
### Refactorings
- Unify plan and import --into display with shared DiffGroup model by @babarot in https://github.com/babarot/gh-infra/pull/132

## [v0.11.1](https://github.com/babarot/gh-infra/compare/v0.11.0...v0.11.1) - 2026-04-17
### Improvements
- feat: add allow_auto_merge to merge_strategy by @babarot in https://github.com/babarot/gh-infra/pull/125

## [v0.11.0](https://github.com/babarot/gh-infra/compare/v0.10.0...v0.11.0) - 2026-04-14
### New Features
- Add security section for Dependabot/Advanced Security settings by @babarot in https://github.com/babarot/gh-infra/pull/118
### Bug fixes
- fix: inherit content/source for per-repo overrides by @nekrassov01 in https://github.com/babarot/gh-infra/pull/121
- fix: handle null topics as empty array via jq by @nekrassov01 in https://github.com/babarot/gh-infra/pull/122
- Eliminate triple-printed errors and align plan/apply/import output by @babarot in https://github.com/babarot/gh-infra/pull/123
### Improvements
- Parallelize per-repo subresource fetches by @babarot in https://github.com/babarot/gh-infra/pull/120

## [v0.10.0](https://github.com/babarot/gh-infra/compare/v0.9.1...v0.10.0) - 2026-04-11
### New Features
- Add milestone management and improve plan display grouping by @babarot in https://github.com/babarot/gh-infra/pull/104
### Bug fixes
- Propagate unexpected errors from sub-resource fetching by @babarot in https://github.com/babarot/gh-infra/pull/109
- fix: resolve false-positive merge strategy diffs when GitHub returns null by @yagihash in https://github.com/babarot/gh-infra/pull/116
### Improvements
- Add clickable terminal hyperlinks for repository names by @babarot in https://github.com/babarot/gh-infra/pull/107
- Sort sub-resources for deterministic export output by @babarot in https://github.com/babarot/gh-infra/pull/114
- Suppress ANSI color codes in CI and NO_COLOR environments by @babarot in https://github.com/babarot/gh-infra/pull/115
### Refactorings
- Replace hardcoded indent magic numbers with IndentLevel system by @babarot in https://github.com/babarot/gh-infra/pull/106
- Drop huh dependency in favor of inline bubbletea confirm model by @babarot in https://github.com/babarot/gh-infra/pull/108
- Replace global DefaultResolver with explicit SourceResolver injection by @babarot in https://github.com/babarot/gh-infra/pull/110
- Replace long positional parameter lists with typed option structs by @babarot in https://github.com/babarot/gh-infra/pull/111

## [v0.9.1](https://github.com/babarot/gh-infra/compare/v0.9.0...v0.9.1) - 2026-04-08
### Bug fixes
- Replace DiffEntry.Skip bool with Action-based model by @babarot in https://github.com/babarot/gh-infra/pull/97
- Fix literal block scalar corruption in yamledit by @babarot in https://github.com/babarot/gh-infra/pull/100
### Improvements
- Support multiple paths in plan/apply/validate commands by @babarot in https://github.com/babarot/gh-infra/pull/103

## [v0.9.0](https://github.com/babarot/gh-infra/compare/v0.8.0...v0.9.0) - 2026-04-07
### New Features
- Add label management support for repositories by @babarot in https://github.com/babarot/gh-infra/pull/91
- Add label sync mode (additive/mirror) by @babarot in https://github.com/babarot/gh-infra/pull/93
### Improvements
- Import action selector: write / patch / skip per file by @babarot in https://github.com/babarot/gh-infra/pull/83
- Extract withTrackerCancelContext and propagate context through Diff by @babarot in https://github.com/babarot/gh-infra/pull/84
- Default create_only files to skip in import with soft/hard skip distinction by @babarot in https://github.com/babarot/gh-infra/pull/85
- Add per-file status callback to DiffFiles for granular progress reporting by @babarot in https://github.com/babarot/gh-infra/pull/86
- Reverse-map template placeholders during import by @babarot in https://github.com/babarot/gh-infra/pull/87
### Refactorings
- Introduce local interfaces to decouple fileset/repository from ui package by @babarot in https://github.com/babarot/gh-infra/pull/81
- Consolidate formatImportValue into shared FormatValue by @babarot in https://github.com/babarot/gh-infra/pull/90

## [v0.8.0](https://github.com/babarot/gh-infra/compare/v0.7.0...v0.8.0) - 2026-04-05
### New Features
- Add `import --into` command for pulling GitHub state into local manifests by @babarot in https://github.com/babarot/gh-infra/pull/68
### Bug fixes
- Fix FileSet identity collision causing duplicate apply by @babarot in https://github.com/babarot/gh-infra/pull/70
### Improvements
- Show step-level progress during apply and parallelize FileSets by @babarot in https://github.com/babarot/gh-infra/pull/71
- Truncate spinner errors to one line and show detailed summary after by @babarot in https://github.com/babarot/gh-infra/pull/72
- Auto-generate patches for shared templates during import by @babarot in https://github.com/babarot/gh-infra/pull/75
- Patch only changed fields in YAML instead of replacing entire spec by @babarot in https://github.com/babarot/gh-infra/pull/76
### Refactorings
- fix: batch repo settings into single PATCH to fix create validation error by @babarot in https://github.com/babarot/gh-infra/pull/73
- Refactor: simplify yamledit API with shorter names and shared pathContext by @babarot in https://github.com/babarot/gh-infra/pull/77
- Refactor: replace switch-case with descriptor-based field dispatch in patchRepositorySpec by @babarot in https://github.com/babarot/gh-infra/pull/78
- Introduce editOp abstraction for unified YAML edit operations by @babarot in https://github.com/babarot/gh-infra/pull/79

## [v0.7.0](https://github.com/babarot/gh-infra/compare/v0.6.2...v0.7.0) - 2026-04-03
### New Features
- feat: add release_immutability support for repositories by @yagihash in https://github.com/babarot/gh-infra/pull/63
### Improvements
- fix: harden type assertions, fetch error handling, and add release_immutability docs by @babarot in https://github.com/babarot/gh-infra/pull/64

## [v0.6.2](https://github.com/babarot/gh-infra/compare/v0.6.1...v0.6.2) - 2026-03-30
### Bug fixes
- fix: replace --body with --input - for gh api calls by @yagihash in https://github.com/babarot/gh-infra/pull/61
### Improvements
- Separate column width calculation per section for independent alignment by @babarot in https://github.com/babarot/gh-infra/pull/56
- Add Ctrl+C cancellation support with graceful context propagation by @babarot in https://github.com/babarot/gh-infra/pull/57
- Unify spinner display with Docker-like live status per repository by @babarot in https://github.com/babarot/gh-infra/pull/58
- Group diff viewer file list by repository by @babarot in https://github.com/babarot/gh-infra/pull/59
### Refactorings
- Refactor: clean architecture, DRY, and scalable design by @babarot in https://github.com/babarot/gh-infra/pull/53

## [v0.6.1](https://github.com/babarot/gh-infra/compare/v0.6.0...v0.6.1) - 2026-03-27
### Improvements
- Improve gh CLI error parsing with HTTP status codes and stdout fallback by @babarot in https://github.com/babarot/gh-infra/pull/52

## [v0.6.0](https://github.com/babarot/gh-infra/compare/v0.5.1...v0.6.0) - 2026-03-26
### New Features
- Add `patches` support for applying unified diffs to file content by @babarot in https://github.com/babarot/gh-infra/pull/48
### Bug fixes
- Fix phantom diff for private GitHub App bypass actors by @babarot in https://github.com/babarot/gh-infra/pull/43
- Add ErrValidation sentinel for HTTP 422 errors by @babarot in https://github.com/babarot/gh-infra/pull/45
- Handle HTTP 403 gracefully when fetching rulesets on Free plan by @babarot in https://github.com/babarot/gh-infra/pull/49
### Improvements
- Error on importing non-existent repository by @babarot in https://github.com/babarot/gh-infra/pull/38
- Support multi-document YAML files in manifest parser by @babarot in https://github.com/babarot/gh-infra/pull/39
- Disable spinners when logging is active by @babarot in https://github.com/babarot/gh-infra/pull/46

## [v0.5.1](https://github.com/babarot/gh-infra/compare/v0.5.0...v0.5.1) - 2026-03-26
### Improvements
- Add sha_pinning_required, fix validation, and improve docs/tests by @babarot in https://github.com/babarot/gh-infra/pull/35

## [v0.5.0](https://github.com/babarot/gh-infra/compare/v0.4.0...v0.5.0) - 2026-03-26
### New Features
- Add GitHub Actions settings management by @babarot in https://github.com/babarot/gh-infra/pull/34
### Refactorings
- Add custom struct tag validator for manifest types by @babarot in https://github.com/babarot/gh-infra/pull/32

## [v0.4.0](https://github.com/babarot/gh-infra/compare/v0.3.0...v0.4.0) - 2026-03-25
### Bug fixes
- fix: support exempt bypass mode in rulesets validation by @yagihash in https://github.com/babarot/gh-infra/pull/29
### Deprecated features
- Rename sync_mode to reconcile and commit_strategy to on_apply by @babarot in https://github.com/babarot/gh-infra/pull/24
- Deprecate on_drift and simplify file change handling by @babarot in https://github.com/babarot/gh-infra/pull/25
- Rename on_apply to via and improve docs by @babarot in https://github.com/babarot/gh-infra/pull/26
### Improvements
- Show diff stat in file change plan output by @babarot in https://github.com/babarot/gh-infra/pull/27
- Highlight delivery method in plan output by @babarot in https://github.com/babarot/gh-infra/pull/30

## [v0.3.0](https://github.com/babarot/gh-infra/compare/v0.2.0...v0.3.0) - 2026-03-25
### New Features
- Add interactive diff viewer with on_drift toggle to apply flow by @babarot in https://github.com/babarot/gh-infra/pull/17
### Bug fixes
- Fix invalid YAML output from gh infra import by @babarot in https://github.com/babarot/gh-infra/pull/21
### Improvements
- FileSet improvements, error handling fixes, and bubbletea escape leak workaround by @babarot in https://github.com/babarot/gh-infra/pull/16
- Add sync_mode: create_only for seed files by @babarot in https://github.com/babarot/gh-infra/pull/18
- Improve resource type labels and show commit strategy in output by @babarot in https://github.com/babarot/gh-infra/pull/19
### Refactorings
- Refactor concurrency with generics and adopt Go 1.26 features by @babarot in https://github.com/babarot/gh-infra/pull/14

## [v0.2.0](https://github.com/babarot/gh-infra/compare/v0.1.3...v0.2.0) - 2026-03-24
### New Features
- Add sync_mode: mirror for directory-level file sync by @babarot in https://github.com/babarot/gh-infra/pull/11
### Improvements
- Silently skip unknown YAML kinds by default by @babarot in https://github.com/babarot/gh-infra/pull/5
- Unify spinner tracker across repository and fileset processing by @babarot in https://github.com/babarot/gh-infra/pull/7
- Unified plan output for repository and fileset changes by @babarot in https://github.com/babarot/gh-infra/pull/8
- Unified apply results and spinner label improvements by @babarot in https://github.com/babarot/gh-infra/pull/12
- Terraform-style plan output and ProgressReporter interface by @babarot in https://github.com/babarot/gh-infra/pull/13
### Refactorings
- Fix separation of concerns across packages by @babarot in https://github.com/babarot/gh-infra/pull/9
- Rename strategy to commit_strategy and direct to push by @babarot in https://github.com/babarot/gh-infra/pull/10

## [v0.1.3](https://github.com/babarot/gh-infra/compare/v0.1.2...v0.1.3) - 2026-03-24

## [v0.1.2](https://github.com/babarot/gh-infra/compare/v0.1.1...v0.1.2) - 2026-03-24

## [v0.1.1](https://github.com/babarot/gh-infra/compare/v0.1.0...v0.1.1) - 2026-03-24

## [v0.1.0](https://github.com/babarot/gh-infra/commits/v0.1.0) - 2026-03-24
