# gh-gemba implementation plan

Created on 2026-12-06

## 1. Overview

`gh-gemba` is a public repository (`codenote-net/gh-gemba`) for commands that make GitHub CLI more useful in day-to-day work. It will be a single extension with subcommands.

The first feature is `gh gemba activity collect`. It collects a target user's activity over a specified period at the enterprise, organization, or repository scope and outputs structured data that can be passed to AI agents such as Claude Code and Codex.

| Item | Decision |
|---|---|
| Repository name | `gh-gemba` (confirmed on 2026-12-06 that there was no repository with the same name) |
| License | MIT |
| Natural language | Write all repository content in English (see Language policy below) |
| Programming language | Go (precompiled extension) |
| Main libraries | `github.com/cli/go-gh/v2` and `github.com/spf13/cobra` |
| Target host | GitHub Enterprise Cloud (github.com). Defer GHES and ghe.com support |
| Authentication | Use the existing `gh auth` token |
| Audit log | Collect it when permissions allow. Otherwise, skip it and record the reason |

### Language policy

Write all content that goes into the repository in English. This includes:

- The repository description and topics.
- The README, documentation under `docs/`, and `SCHEMA.md`.
- Code comments, identifiers, and test names.
- CLI help, error messages, stderr warnings, and manifest fields such as `hint` and `caveats`.
- Commit messages, pull requests, issues, and release notes.
- Names and descriptions in CI and release workflows.

This plan was drafted in Japanese and is to be translated into English when added to the repository.

### Assumptions about the API

The API details in this plan, such as limits, retention periods, and scope names, were written from memory and have yet to be verified against the live API. At the start of M1, verify the items in section 9, “What to verify before implementation.”

### Prior implementation

The `activity` command in `srz-zumix/gh-my-kit` provides similar functionality (MIT, Go). Refer to its output layout and guide for agents (`AGENTS.md`). Scope selection, audit logs, and resumable collection are the reasons to build a separate implementation.

## 2. Goals and non-goals

### Goals

- Collect all activity for a specified user, period, and scope (enterprise, organization, or repository).
- Output normalized JSONL and a manifest that documents gaps explicitly.
- Run requests sequentially and wait proactively to avoid hitting rate limits.
- Resume after an interruption and produce the same output when rerun with the same parameters.
- Complete collection with whatever data is available when some sources require additional permissions.

### Initial non-goals

- Analyze or summarize collected data. That is the agent's job.
- Support GHES or ghe.com.
- Collect data for multiple users in a single invocation. A shell loop can handle this.
- Speed up collection through parallel execution.

## 3. CLI specification

```
gh gemba activity collect \
  --user <login> \
  --from <YYYY-MM-DD|RFC3339> --to <YYYY-MM-DD|RFC3339> \
  [--enterprise <slug>] [--org <org> ...] [--repo <owner/repo> ...] \
  [--types pr,issue,review,comment,commit,discussion,audit] \
  [--out <dir>] [--raw] [--force] [--dry-run] [--strict] \
  [--body-max-bytes <n>] [--verbose]
```

| Flag | Default | Description |
|---|---|---|
| `--user` | Required | Login of the user whose activity to collect. There is no default. Specify a login even when collecting your own activity. API requests always use the token of the person running the command (the user signed in to GitHub CLI), so collection is limited to what that person can see |
| `--from` / `--to` | Required | Half-open interval `[from, to)`. Accepts `YYYY-MM-DD` and RFC3339. RFC3339 can include an offset, for example `2017-10-01T00:00:00+09:00`, and values are converted to UTC internally. A date alone means 00:00:00 UTC. To use day boundaries in Japan Standard Time, specify the offset. `from >= to` is an error |
| `--enterprise` | None | Enterprise slug. Expands to the enterprise's organizations and includes the enterprise audit log |
| `--org` | None | Can be specified multiple times |
| `--repo` | None | Can be specified multiple times |
| `--types` | All types | Restricts the activity types to collect |
| `--out` | `./gh-gemba-out` | Output root directory |
| `--raw` | false | Also saves the original API responses |
| `--force` | false | Discards checkpoints and collects the data again |
| `--dry-run` | false | Only displays the planned tasks and estimated request counts |
| `--strict` | false | Returns a nonzero exit code if anything is skipped or fails |
| `--body-max-bytes` | Unlimited | Maximum size of a body in bytes. Adds `truncated: true` when truncation occurs |

At least one scope is required. When multiple scopes are specified, take their union and deduplicate by ID.

### Exit codes

| Code | Meaning |
|---|---|
| 0 | Completed. Skips still produce exit code 0, with warnings in both the manifest and stderr |
| 1 | Could not start, for example because of an argument or authentication error |
| 2 | Some tasks failed and collection was interrupted. Rerunning can resume from where it stopped |
| 3 | A skip or failure occurred with `--strict` enabled |

## 4. Data sources

### 4.1 How to retrieve each activity type

| Type | Retrieval method | Notes |
|---|---|---|
| PR creation | GraphQL search `type:pr author:U <scope> created:A..B` | |
| Issue creation | GraphQL search `type:issue author:U <scope> created:A..B` | |
| Review | Find candidates with GraphQL search `type:pr reviewed-by:U <scope> updated:>=from`, fetch each PR's reviews, and filter by author and timestamp | |
| Comment | Find candidates with GraphQL search `commenter:U <scope> updated:>=from`, fetch issue comments and review comments, and filter them | |
| Commit | Identify the target repositories, then call `GET /repos/{o}/{r}/commits?author=U&since=&until=` | See 4.3 |
| Discussion | GraphQL search `type: DISCUSSION` (`author:` / `commenter:`) | |
| Audit log | `GET /enterprises/{e}/audit-log` and `GET /orgs/{o}/audit-log` (`phrase=actor:U created:A..B`) | See 4.4 |

`<scope>` is `org:O` or `repo:O/R`. Issue one query per organization and per repository to avoid limits on query length and the number of operators.

### 4.2 Handling search

- **1,000-result limit**. Check `issueCount` first. If it exceeds 1,000, split the date window in two. Repeat until each window has at most 1,000 results.
- **Why use `updated:>=from`**. `commenter:` and `reviewed-by:` have no filter for when the activity occurred. When an item has activity during the period, `updated_at >= from` is always true. Use only the lower bound to find candidates, then filter their activity by timestamp. Adding `updated:<to` would miss in-period activity on items updated after the period ended.
- **Duplicate candidates**. Results from author, commenter, and reviewed-by searches overlap. Merge them by PR or issue node ID, then fetch details once per item.

### 4.3 Commits

Search alone misses some commits, so use the union of the following sources to identify target repositories.

1. Repositories explicitly specified with `--repo`.
2. Repositories returned by GraphQL `contributionsCollection(from, to, organizationID).commitContributionsByRepository` (a maximum range of one year and a limit on the number of repositories).
3. Repositories of PRs found in 4.1.
4. Repositories found by commit search `author:U org:O author-date:A..B` (default branches only, with a 1,000-result limit).

Then list commits for each repository, add commits from PRs opened by the user, and deduplicate by SHA.

Document these limitations in the manifest.

- Commits on non-default branches that are outside a PR cannot be retrieved.
- Commits whose email address is unlinked from the account do not match `author=U`.

### 4.4 Audit log

- **Permissions**. Enterprise audit logs require an enterprise owner, and organization audit logs require an organization owner. The token needs the `read:audit_log` scope. If the scope is missing, suggest `gh auth refresh -s read:audit_log`.
- **Missing permissions**. On a 403 or 404, skip the source, record the reason and how to resolve it in the manifest, and continue.
- **Scope**. When `--enterprise` is specified, query the enterprise audit log once. It includes the enterprise's organizations. When only `--org` is specified, query each organization's audit log.
- **Retention**. If the requested period extends beyond the retention window, record the oldest retrieved timestamp in the manifest.
- **Rate limit**. The audit log API has its own limit, so give it a dedicated throttle.
- **Overlap**. Some audit log events describe the same actions as activities such as PR creation. Keep them as a separate type (`type: "audit"`) without merging them.

### 4.5 Expanding an enterprise to its organizations

- List organizations with GraphQL `enterprise(slug: E).organizations`.
- If enumeration fails, for example because of insufficient permissions, return an error asking for an explicit `--org`. If `--org` was also given, continue with just those organizations and record the fallback in the manifest.
- Detect organizations lacking SAML SSO authorization from response headers, skip them, and print the authorization URL in the manifest and stderr.

## 5. Output specification

### 5.1 Directory layout

```
<out>/github.com/<user>/<from>_<to>_<params-hash>/
  manifest.json
  activities.jsonl
  SCHEMA.md
  raw/<task-id>/page-0001.json    # When --raw is specified
  state/tasks.jsonl               # Checkpoints
  state/spool/<task-id>.jsonl     # Normalized intermediate data for each task
```

`params-hash` is a short hash of the user, period, scope, and activity types. Different parameters produce different directories, keeping checkpoints separate.

### 5.2 activities.jsonl

Write one activity per line. Sort by `occurred_at`, then `id`.

```json
{
  "schema_version": 1,
  "id": "pr_review:PRR_kwDOxxxx",
  "type": "pr_review",
  "occurred_at": "2026-11-02T03:04:05Z",
  "actor": "octocat",
  "host": "github.com",
  "org": "acme",
  "repo": "acme/api",
  "url": "https://github.com/acme/api/pull/123#pullrequestreview-1",
  "subject": {"kind": "pull_request", "number": 123, "title": "Add retry", "author": "hubot", "state": "MERGED"},
  "data": {"state": "APPROVED", "body": "LGTM"},
  "sources": ["graphql.search.reviewed-by"]
}
```

| `type` | Main fields in `data` |
|---|---|
| `pr_opened` | title, body, state, merged_at, additions, deletions, changed_files, base, head, labels |
| `issue_opened` | title, body, state, closed_at, labels |
| `pr_review` | state, body |
| `pr_review_comment` | body, path, line, review_id |
| `issue_comment` | body (use `subject.kind` to distinguish PRs from issues) |
| `commit` | sha, message, additions, deletions, branch (when known), pr_number (when retrieved through a PR) |
| `discussion_opened` / `discussion_comment` | title, body, category |
| `audit` | action and other raw audit log fields |

IDs use `type + ":" + node ID`. Commits use `repo + "@" + sha`, and audit events use `_document_id`.

### 5.3 manifest.json

```json
{
  "schema_version": 1,
  "tool_version": "v0.1.0",
  "params": {"user": "octocat", "from": "2026-10-01T00:00:00Z", "to": "2026-12-01T00:00:00Z",
             "enterprise": "acme-inc", "orgs": ["acme"], "repos": [], "types": ["pr", "..."]},
  "started_at": "...", "finished_at": "...", "status": "complete",
  "counts": {"pr_opened": 42, "pr_review": 118},
  "tasks": [{"id": "search.pr.author:acme:2026-10-01..2026-12-01", "status": "done", "requests": 3, "items": 42}],
  "skipped": [{"source": "audit.enterprise", "reason": "403 forbidden",
               "hint": "Requires enterprise owner role and the read:audit_log scope"}],
  "caveats": ["Commits on non-default branches without a pull request are not included"],
  "rate_limit": {"rest_remaining": 4321, "graphql_remaining": 4010, "waited_seconds": 95}
}
```

Keep per-run values, such as execution timestamps, exclusively in the manifest so they do not appear in `activities.jsonl`.

### 5.4 SCHEMA.md

This is the first file the agent should read. Document field meanings, the list of `type` values, how to interpret `skipped` and `caveats`, and jq examples. Embed the file in the binary and write it out on every collection run.

## 6. Reliability design

### 6.1 Rate limits

- **Sequential execution**. Send only one request at a time. Avoid concurrent access, a primary cause of secondary rate limits.
- **Throttling per bucket**. Manage core, search, graphql, and audit_log separately.
- **Proactive waiting**. Record `x-ratelimit-remaining` and `x-ratelimit-reset` from responses. When the remaining quota drops below the threshold, wait until reset. Include `rateLimit { cost remaining resetAt }` in every GraphQL query.
- **Search spacing**. Apply the minimum delay between requests needed to stay within the per-minute limit.
- **Wait visibility**. When waiting begins, report the reason and the planned resume time on stderr.

### 6.2 Retries

| Condition | Response |
|---|---|
| 403 / 429 with `retry-after` | Wait that many seconds and retry |
| 403 / 429 with `x-ratelimit-remaining: 0` | Wait until `x-ratelimit-reset` and retry |
| Secondary rate limit (no header) | Use exponential backoff with jitter, starting at 60 seconds |
| 500 / 502 / 503 / 504, network error, or timeout | Use exponential backoff with jitter, with up to five retries |
| Partial GraphQL error or timeout | Halve the page size and retry |
| 401 | Exit immediately with an authentication error |
| 403 (insufficient permission or missing SSO authorization), or 404 | Skip the task and record it in the manifest |
| 422 | Mark the query as faulty and fail the task without retrying |

Mark tasks that exhaust their retries as `failed`, continue with the rest, and finish with exit code 2. On rerun, retry only the failed tasks.

### 6.3 Idempotency and resumption

- **Task boundaries**. Divide collection into tasks by source × scope × time window. Derive each task ID deterministically from its contents.
- **Two phases**. During collection, write normalized data for each task to `state/spool/`. During assembly, read the entire spool, deduplicate and sort the records, and create `activities.jsonl`.
- **Atomic writes**. Write all files to temporary files and then rename them. Mark a task as `done` only after renaming its spool file.
- **Resumption**. Skip tasks marked `done` when rerunning. Restart tasks that failed partway through pagination from the beginning. Tasks are small, so little work is lost.
- **Merge duplicates**. If the same ID comes from multiple sources, merge it into one record and retain both sources in `sources`.
- **Guarantee**. If upstream data is unchanged, reruns produce byte-identical `activities.jsonl` output. If upstream data has been edited, recollecting with `--force` will reflect the changes.

## 7. Repository layout

```
gh-gemba/
  main.go
  cmd/
    root.go
    activity.go            # Activity commands
    activity_collect.go
  internal/
    ghclient/              # Transport (throttling, retries), REST and GraphQL wrappers, pagination
    activity/
      plan.go              # Build the task list from arguments
      collect/             # Collectors by source (search, commits, discussions, audit)
      normalize/           # Convert API responses to Activity records
      model.go             # Activity and Manifest types
    store/                 # Checkpoints, spool, atomic writes, final output assembly
  docs/
    activity.md
    SCHEMA.md              # Embedded in the binary
  testdata/                # API response fixtures and golden files
  .github/workflows/
    ci.yml                 # Lint and test
    release.yml            # cli/gh-extension-precompile
  .gitignore               # Include gh-gemba-out/
  LICENSE
  README.md
```

Future features should only need a new `cmd/<name>.go` and `internal/<name>/`, with `internal/ghclient` as the shared foundation.

## 8. Milestones

### M0: Foundation

- Generate the scaffold with `gh extension create --precompiled=go gh-gemba`, then reorganize it around Cobra.
- LICENSE (MIT), README, and `.gitignore`.
- CI (`go vet`, `golangci-lint`, `go test`) and a release workflow triggered by a tag push.
- **Completion criteria**. `gh extension install .` installs the extension, and `gh gemba --help` displays help.

### M1: Shared client and store

- Verify section 9, “What to verify before implementation,” against the live API and update this plan.
- `internal/ghclient` provides per-bucket throttling, retries, and REST and GraphQL pagination.
- `internal/store` provides task checkpoints, the spool, atomic writes, and final output assembly.
- **Completion criteria**. `httptest` tests pass for rate-limit waiting, the different retry cases, and resumption after interruption.

### M2: Core collection

- Task planning (`plan.go`) and `--dry-run`.
- Collect PRs, issues, reviews, and comments, including splitting search windows.
- Collect commits.
- Output `activities.jsonl`, `manifest.json`, and `SCHEMA.md`.
- **Completion criteria**. Collect real data using `--org` and `--repo`, and get identical `activities.jsonl` output on two runs. If interrupted with Ctrl-C, rerunning still completes collection.

### M3: Enterprise and audit logs

- Expand the `--enterprise` scope to organizations and fall back if expansion fails.
- Collect enterprise and organization audit logs, and skip them when permissions are missing.
- Detect missing SSO authorization.
- Discussions.
- **Completion criteria**. Retrieve audit logs using a token with owner privileges. With `read:audit_log` removed from the token, collection still completes and gives the reason in the manifest's `skipped` entries.

### M4: Finishing touches

- `--raw`, `--body-max-bytes`, and `--strict`.
- README and `docs/activity.md`, covering usage, limitations, and example prompts to pass to an agent.
- Release v0.1.0.

### Deferred

- GHES and ghe.com support (`--hostname`).
- Collect timeline events such as PR merges and issue closures.
- Use conditional requests with ETags to reduce the cost of recollecting data.
- Collect data for multiple users in a single invocation.

## 9. What to verify before implementation

At the start of M1, check these items against the live API and the documentation.

| Item | What to verify |
|---|---|
| Search rate limits | The per-minute limit and how GraphQL search cost is calculated |
| Search queries | Whether `commenter:` and `reviewed-by:` work as expected in combination with `org:` and `updated:` |
| `contributionsCollection` | Maximum time range, maximum number of repositories in `commitContributionsByRepository`, and handling of private repositories |
| Audit log API | Required scopes, `phrase` syntax (`actor:` and range syntax for `created:`), pagination method, the dedicated rate limit, and the retention period |
| Listing an enterprise's organizations | What members without owner privileges can retrieve |
| Missing SSO authorization | The error shape and contents of the `X-GitHub-SSO` header |
| Secondary rate limits | Whether sequential requests are sufficient or additional spacing is necessary |
| `go-gh` | How to insert a custom transport and the types of GraphQL errors |

## 10. Security and privacy

- Output may include private repository content and audit logs. Add the default output directory to `.gitignore` and include a warning in the README.
- Never write tokens to output, logs, or the manifest. Redact the Authorization header even with `--verbose`.
- Use fictional data in test fixtures and keep real data out of the repository.
- Because the feature collects other people's activity, state in the README that users should stay within their permissions and follow their organization's rules.
