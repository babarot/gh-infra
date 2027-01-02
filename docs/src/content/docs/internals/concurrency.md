---
title: Concurrency Model
---

gh-infra parallelizes API calls across repositories to minimize execution time, while maintaining sequential ordering where correctness requires it. This page documents the concurrency design in detail.

## Design Principles

1. **Repositories are independent** — operations on different repos never conflict, so they can run in parallel
2. **Settings within a repo are ordered** — creating a repo must precede setting its description, branch protection, etc.
3. **Output order is deterministic** — even though work runs in parallel, plan/apply results are always printed in a consistent order
4. **Concurrency is bounded**: a worker pool limits how many repositories are processed at once (10), and the gh runner limits how many `gh` processes run at once across the whole command (8 by default, `--concurrency`), to avoid GitHub's secondary rate limit

## Phase Overview

Every `plan` and `apply` execution follows the same phases:

```mermaid
flowchart LR
    A[Parse YAML] --> B[Fetch current state]
    B --> C[Diff]
    C --> D[Display plan]
    D --> E[Apply]

    style B fill:#4dabf7,stroke:#339af0,color:#fff
    style E fill:#4dabf7,stroke:#339af0,color:#fff
    style C fill:#868e96,stroke:#495057,color:#fff
    style A fill:#868e96,stroke:#495057,color:#fff
    style D fill:#868e96,stroke:#495057,color:#fff
```

Blue = parallelized (per repo), Gray = sequential.

## Fetch Phase (plan + apply)

### Repository Fetch — `Processor.Plan`

Fetches the current state of all repositories from GitHub API in parallel.

```mermaid
flowchart TB
    subgraph pool["Worker Pool (max 10 concurrent)"]
        direction TB
        subgraph g1["worker: repo-A"]
            direction LR
            a1[gh repo view] --> a2[branches]
            a1 --> a3[rulesets]
            a1 --> a4[secrets]
            a1 --> a5[variables]
        end
        subgraph g2["worker: repo-B"]
            direction LR
            b1[gh repo view] --> b2[branches]
            b1 --> b3[rulesets]
            b1 --> b4[secrets]
            b1 --> b5[variables]
        end
    end

    pool --> results["Collect results by index"]
```

**Implementation:** `internal/repository/plan.go` `Plan()` via `parallel.Map`

- `parallel.Map` spawns a fixed pool of 10 worker goroutines that pull jobs from a channel
- Each worker calls `Fetcher.FetchRepository()`, which internally uses `errgroup` to parallelize sub-fetches (branch protection, rulesets, secrets, variables, actions, merge settings, pull request settings, release immutability, security endpoints)
- Within `fetchBranchProtection` and `fetchRulesets`, per-branch and per-ruleset detail fetches are themselves parallelized with `parallel.Map` (capped at `DefaultConcurrency`)
- Spinner display via `ui.RunRefresh` shows per-repo progress (✓/✗)
- Results are written to a pre-allocated slice by index — no mutex needed for the result array itself
- Errors are non-fatal: failed repos are skipped and reported after all fetches complete

### FileSet Fetch — `Processor.Plan`

Fetches current file content for each (fileset, repository) pair.

```mermaid
flowchart TB
    subgraph units["Goroutines (one per plan unit)"]
        direction TB
        subgraph u0["fileset=ci, repo=org/repo-a"]
            f1[fetch ci.yml] --> d1[diff]
            f2[fetch lint.yml] --> d1
        end
        subgraph u1["fileset=ci, repo=org/repo-b"]
            f3[fetch ci.yml] --> d2[diff]
        end
    end
    units --> collect["Collect in order"]
```

**Implementation:** `internal/fileset/plan.go` `Plan()`

- One goroutine per (fileset × target repo) pair
- Spinner display via `ui.RunRefresh` per target repo
- Results collected in order-preserving indexed slice

## Diff Phase

Diffing is **purely sequential and CPU-bound** — no API calls. Each repo's desired state is compared against its fetched current state to produce a list of `Change` entries.

The diff runs immediately after each repo fetch completes (within the same goroutine), before the fetch goroutine signals done.

## Apply Phase

Repository changes are applied first, then FileSet changes, so a FileSet can write to a repository that the same apply creates. Archiving a repository comes last, after FileSets, since an archived repository is read-only; a repository with a failed change or FileSet is not archived. After a failed repository change, the rest of that repository is not applied: its later changes, its FileSets and its archiving (see [ADR-023](https://github.com/babarot/gh-infra/blob/main/docs/adr/023-after-a-failed-change-the-rest-of-its-repository-is-not-applied.md)). Within each step, repositories run in parallel. FileSets for different repositories run in parallel too, but the FileSets for one repository run one at a time, in manifest order: two commits to the same branch at once conflict, and the Contents API used for a repository with no commits does not retry (see [ADR-008](https://github.com/babarot/gh-infra/blob/main/docs/adr/008-fileset-writes-to-a-repository-one-at-a-time.md)). Repository names are compared without case, as GitHub does. The steps and their concurrency are the same with the spinner and with `GH_INFRA_OUTPUT=stream`; only how progress is shown differs. Results are listed in a fixed order: repositories as planned, then FileSets in manifest order, each by target repository name.

### Repository Apply — `Processor.Apply`

```mermaid
flowchart TB
    subgraph pool["Worker Pool (max 10 concurrent)"]
        direction TB
        subgraph ga["worker: repo-A"]
            direction TB
            a1[create repo] --> a2[set description]
            a2 --> a3[set visibility]
            a3 --> a4[set topics]
            a4 --> a5[create branch protection]
            a5 --> a6[create ruleset]
        end
        subgraph gb["worker: repo-B"]
            direction TB
            b1[update description] --> b2[update merge_strategy]
            b2 --> b3[update branch protection]
        end
    end

    pool --> flat["Flatten results in order"]
```

**Implementation:** `internal/repository/apply.go` `Apply()` via `parallel.Map`

- Changes are grouped by repo name using `groupByName()`
- **Repo groups run in parallel** — bounded by worker pool (max 10)
- **Changes within a repo run sequentially** — this is critical because:
  - `create repo` must complete before any settings can be applied
  - Branch protection requires the branch to exist
  - Rulesets reference conditions that assume repo state
- **A failed change ends its repo**: the changes after it are not tried
- Spinner display shows per-repo progress
- Results are collected in a pre-allocated `[][]ApplyResult` by group index, then flattened in order

### FileSet Apply — `Processor.Apply`

```mermaid
flowchart TB
    subgraph pool["Worker Pool (max 10 concurrent)"]
        direction TB
        subgraph ga["worker: repo-A (direct push)"]
            direction TB
            a1[get HEAD SHA] --> a2[createCommitOnBranch]
        end
        subgraph gb["worker: repo-B (pull request)"]
            direction TB
            b1[get HEAD SHA] --> b2[create branch] --> b3[createCommitOnBranch] --> b4[open pull request]
        end
    end
    pool --> flat["Flatten results in order"]
```

**Implementation:** `internal/fileset/apply.go` `Apply()` via `parallel.Map`

- Changes are grouped by target repo using `groupChangesByTarget()`
- **Repos run in parallel** — bounded by worker pool (max 10)
- **Within each repo, all operations are sequential** — the GraphQL `createCommitOnBranch` mutation requires:
  1. Get HEAD SHA (base commit)
  2. Send mutation with all file additions/deletions (direct push), or create branch first then send mutation and open PR (pull request)
- A single verified commit bundles all file changes for one repo
- An empty repository (no commits yet) has no branch for a pull request, so its files are pushed through the Contents API whatever `via` says, and the result reports `push`
- Spinner display shows per-repo progress
- `infra` calls it once per FileSet and repository, so that the FileSets for one repository run one at a time (see Apply Phase)

### Import — `infra.Import`

```mermaid
flowchart TB
    subgraph pool["Worker Pool (max 10 concurrent)"]
        direction TB
        subgraph ga["worker: repo-A"]
            a1[FetchRepository] --> a2[ToManifest + Marshal]
        end
        subgraph gb["worker: repo-B"]
            b1[FetchRepository] --> b2[ToManifest + Marshal]
        end
    end
    pool --> ordered["Output YAML to stdout in argument order"]
```

**Implementation:** `internal/infra/import.go` `Import()` via `parallel.Map`

- Each repo is fetched and marshaled to YAML in parallel
- Results stored in indexed slice, output in order after all goroutines complete
- Ensures piped output (`gh infra import a/b c/d > repos.yaml`) is deterministic

## Synchronization Points

| Point | Mechanism | Why |
|-------|-----------|-----|
| Bounded parallelism | `parallel.Map` with worker pool (10 goroutines) | Bound how many repositories are in flight |
| API concurrency limit | One `gh.GHRunner` per command with a slot per running `gh` process (8 by default, `--concurrency` / `GH_INFRA_CONCURRENCY`) | A repository fetches about a dozen settings at once, so without it close to 100 `gh` processes could run together, which triggers the secondary rate limit and network timeouts. A slot is held only while `gh` runs, not during retry delays |
| Wait for all fetches | `parallel.Map` blocks until all workers finish | Plan cannot proceed until all repos are fetched |
| Sub-fetch parallelism | `errgroup.Group` | Branch protection, rulesets, secrets, variables fetched concurrently within a single repo |
| Result ordering | Pre-allocated `[]T` by index | Goroutines write to their own slot; no mutex needed |
| Spinner display | `bubbletea.Program` + `p.Send()` | Thread-safe message passing from goroutines to TUI model |
| Spinner → plan output | `tracker.Wait()` | Blocks until all spinners complete before printing plan |

## Error Handling

- **Fetch errors are non-fatal**: a failed repo is skipped and reported; other repos continue
- **Apply errors are per-repo**: if a change to repo-A fails, what is left of repo-A is reported as not applied, and repo-B still applies; errors are collected and reported at the end
- **Import errors are per-repo**: failed repos are listed with ⚠ warnings; successful repos are still output

## API Call Budget

GitHub enforces two types of rate limits for authenticated requests:

| Limit | Threshold | Scope |
|-------|-----------|-------|
| **Primary** | 5,000 requests / hour | Per authentication token |
| **Secondary** | Undisclosed | Short-burst abuse detection per token |

The `gh` concurrency limit (8 by default) is what keeps bursts of concurrent requests below the secondary rate limit; lower it with `--concurrency` (1 runs every call in turn) if you still hit it. The primary limit is a hard ceiling on total requests regardless of concurrency.

### Usage report

At the end of `plan`, `apply` and `import`, a dim line on stderr shows what the run used and what is left:

```
GitHub API: 412 calls; remaining core 4,588/5,000, graphql 4,990/5,000
```

`calls` counts `gh` processes, retries included; a `--paginate` call can make several HTTP requests. The remaining numbers come from `gh api rate_limit`, which does not count against the limit, and include requests made by anything else using the same token. The JSON output has the same in its `api` field.

### Waiting on rate limits

When a call hits a rate limit, gh-infra waits and tries again instead of failing the run:

- **Secondary rate limit**: it waits 1 minute, then 2, 4 and 8 minutes while the limit keeps being hit, as GitHub asks to wait at least a minute. Calls that hit the limit at the same time count as one.
- **Primary rate limit**: it reads when the exhausted limit (REST or GraphQL) resets from `gh api rate_limit`, which does not count against the limit, and waits until then.
- The wait is shared: once one call hits a limit, every other call of the command waits too before starting another `gh` process, also one that was waiting for its turn (`--concurrency`), so concurrent calls do not keep hitting it.
- A call waits at most 15 minutes in total. If the limit resets later than that, the call fails at once with `GitHub API rate limit exceeded; resets at 10:42 (in 38m)`.
- While waiting, the spinner shows `Waiting for the GitHub API rate limit until 10:42:00 ...`. Without the spinner (in CI, or with `GH_INFRA_OUTPUT=stream`), the same message is printed as one line when the wait starts, however many calls wait. Ctrl+C stops the wait.

Rate limits are recognized by what GitHub answered: a 429, or a 403 or a GraphQL error (which comes with HTTP 200) whose message starts with GitHub's words for a rate limit. A repository, branch or label with such words in its name does not matter. See [ADR-022](https://github.com/babarot/gh-infra/blob/main/docs/adr/022-gh-errors-are-judged-by-githubs-answer.md).

### Retrying network errors

Transient network errors (timeouts, connection resets) and server errors (HTTP 5xx) are retried: a command is tried up to 5 times, after 1, 2, 4 and 8 seconds. Waits for a rate limit do not count as tries. Other API errors are not retried, and neither is a DNS failure.

One `gh` process may run for 5 minutes, all of its requests included; the waits for its turn, for a rate limit and before a retry do not count. Then gh-infra stops it, and the error is `no answer from GitHub within 5 minutes`. Such a command is retried once, not 4 times. The limit cannot be changed. It is long enough for a FileSet of 100 MB at an upload speed of about 4 Mbps.

An answer that `gh` cannot read, such as the HTML error page of a proxy sent as JSON, is treated as a lost answer too: `gh` does not print its status.

A timeout, a closed connection or a 5xx does not tell whether GitHub finished the request, so it may have made the change already. Which commands are sent again depends on that:

- Reads, and writes that GitHub accepts a second time, such as setting the same value again, are sent again. A write that still has no answer after the last try fails with `outcome unknown`, since any of the tries may have made the change.
- A write whose second answer would be a failure is sent once: creating and deleting, turning a security setting or immutable releases off, changing the visibility, renaming a label, and a FileSet's branch, pull request and commit (except a commit made through the Git Data API, which can be sent again). When its answer is lost, the change fails with `outcome unknown`. So does one GitHub answers with a 5xx, since it can still finish the request. If the connection was never made, the write is retried like the others. See [ADR-019](https://github.com/babarot/gh-infra/blob/main/docs/adr/019-a-write-is-sent-again-only-if-github-accepts-it-twice.md) and [ADR-028](https://github.com/babarot/gh-infra/blob/main/docs/adr/028-a-gh-command-without-a-readable-answer-in-time-has-lost-it.md).

:::note
Each authentication token has its own independent quota. A personal access token (PAT) created separately from `gh auth login` counts as a different token with its own 5,000/hr budget. GitHub App installation tokens are also independent.
:::

### API Calls Per Repository (Plan)

During `plan`, each repository triggers the following API calls:

| API Call | Count | Notes |
|----------|-------|-------|
| `gh repo view` (GraphQL) | 1 | General settings, topics, merge strategy |
| `gh api graphql` | 1 | Auto-merge, branch update suggestions, merge and squash commit title and message (the REST API returns these only to a token that can push) |
| `GET /repos/{owner}/{repo}` | 1 | Pull request feature and creation policy |
| `GET /repos/{owner}/{repo}/immutable-releases` | 1 | Release immutability |
| `GET /repos/{owner}/{repo}/vulnerability-alerts` | 1 | Dependabot vulnerability alerts |
| `GET /repos/{owner}/{repo}/automated-security-fixes` | 1 | Dependabot security updates |
| `GET /repos/{owner}/{repo}/private-vulnerability-reporting` | 1 | Private vulnerability reporting |
| `GET /repos/{owner}/{repo}` | 0–1 | Only if the manifest sets a secret scanning field |
| `GET /repos/{owner}/{repo}/actions/permissions` | 0–1 | Only for a secret scanning field GitHub leaves out of a repository that is not public, when `permissions.admin` is false (an installation token), or for a 403 of code scanning default setup on a repository that is not public: whether the token is an admin's |
| `GET /repos/{owner}/{repo}/code-scanning/default-setup` | 0–1 | Only if the manifest sets `code_scanning_default_setup` |
| `GET /repos/{owner}/{repo}/actions/permissions` | 0–1 | Only when code scanning default setup is not configured: whether Actions is disabled, which hides it |
| `GET /repos/{owner}/{repo}/branches` | 1 | List protected branches |
| `GET /repos/{owner}/{repo}/branches/{branch}/protection` | N | One per protected branch (fetched in parallel) |
| `GET /repos/{owner}/{repo}/rulesets` | 1 | List rulesets (paginated) |
| `GET /repos/{owner}/{repo}/rulesets/{id}` | M | One per ruleset (fetched in parallel) |
| `GET /repos/{owner}/{repo}/labels` | 1 | List labels (paginated) |
| `GET /repos/{owner}/{repo}/milestones` | 1 | List milestones (paginated) |
| `gh secret list` | 1 | List repository secrets |
| `gh variable list` | 1 | List repository variables |
| `GET /repos/{owner}/{repo}/actions/permissions` | 1 | Actions enabled/disabled |
| `GET /repos/{owner}/{repo}/actions/permissions/workflow` | 1 | Default workflow permissions |
| `GET /repos/{owner}/{repo}/actions/permissions/selected-actions` | 0–1 | Only if allowed_actions = "selected" |
| `GET /repos/{owner}/{repo}/actions/permissions/fork-pr-contributor-approval` | 1 | Fork PR approval setting |
| `GET /repos/{owner}/{repo}/actions/permissions/fork-pr-workflows-private-repos` | 0–1 | Only if the manifest declares `actions.fork_pr_workflows` |
| `GET /repos/{owner}/{repo}/pages` | 0–1 | Only if the manifest declares `pages` |
| `GET /repos/{owner}/{repo}/branches/{branch}` | 0–1 | Only with `pages.build_type: legacy`: whether its source branch exists |
| `GET /repos/{owner}/{repo}/contents/{path}` | F | One per file (FileSet) |

**Fixed cost per repo:** ~16 calls
**Variable cost:** N (protected branches) + M (rulesets) + F (files)

### Budget Estimates

Assuming 1 protected branch, 1 ruleset per repo:

| Files per repo | Calls per repo | Repos for 5,000 budget |
|----------------|---------------|----------------------|
| 1 | ~19 | ~263 |
| 5 | ~23 | ~217 |
| 10 | ~28 | ~178 |
| 20 | ~38 | ~131 |

:::caution
These estimates cover the **plan phase only**. An `apply` run executes the plan fetch first, then makes additional API calls to mutate state (create/update settings, GraphQL commit mutation for file commits, etc.). Budget accordingly.
:::

### Strategies for Large-Scale Usage

If you manage hundreds of repositories and approach the 5,000/hr limit:

- **Use a dedicated PAT or GitHub App token** — each token has an independent 5,000/hr quota
- **Split runs across multiple manifest files** — run `plan` on subsets to spread load over time
- **Reduce file count per fileset** — fewer files means fewer `contents` API calls

## What Is NOT Parallelized

| Operation | Reason |
|-----------|--------|
| YAML parsing | CPU-bound, fast, no benefit from parallelism |
| Diff computation | CPU-bound, runs within fetch goroutine |
| Plan output rendering | Must be sequential for readable terminal output |
| Confirm prompt | Blocks on user input |
| Settings within a repo | API ordering dependencies (create → configure) |
| GraphQL commit within a repo | Mutation requires HEAD SHA; for PRs the branch must be created first |
