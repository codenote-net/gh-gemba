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

### API verification

Section 9 records the official references, live observations, and checks still blocked by permissions or missing fixtures. Use those results when implementing the shared client and collectors.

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
  [--out <dir>] [--force] [--dry-run] [--strict] \
  [--audit-include-workflows] [--verbose] [--help]
```

| Flag | Default | Description |
|---|---|---|
| `--user` | Required | GitHub login of the user whose activity to collect. Specify a login even when collecting your own activity. The active GitHub CLI credential determines what API requests can see |
| `--from` / `--to` | Required | Half-open interval `[from, to)`. Accepts `YYYY-MM-DD` and RFC3339. RFC3339 can include an offset, for example `2017-10-01T00:00:00+09:00`, and values are converted to UTC internally. A date alone means 00:00:00 UTC. To use day boundaries in Japan Standard Time, specify the offset. `from >= to` is an error |
| `--enterprise` | None | Enterprise slug. Expands to the enterprise's organizations at run time and includes the enterprise audit log when audit is selected |
| `--org` | None | Organization login. Can be specified multiple times |
| `--repo` | None | Repository in `owner/repo` format. Can be specified multiple times |
| `--types` | `pr,issue,review,comment,commit,discussion,audit` | Comma-separated activity types to collect |
| `--out` | `./gh-gemba-out` | Output root directory |
| `--force` | false | Discards checkpoints and collects the data again |
| `--dry-run` | false | Displays planned tasks, estimated minimum requests, and expected output files without fetching data |
| `--audit-include-workflows` | false | Includes actions in the `workflows.` audit category |
| `--strict` | false | Exits 3 for skipped sources, partial results due to missing GitHub SSO authorization, or a failed collection task |
| `--verbose` | false | Shows additional task progress on stderr |
| `-h`, `--help` | false | Shows command help |

At least one scope is required. When multiple scopes are specified, take their union and deduplicate by ID.

### Exit codes

| Code | Meaning |
|---|---|
| 0 | Completed or printed a valid dry run. By default, skips and partial SSO results also exit 0 |
| 1 | Argument or authentication error, or collection could not start |
| 2 | Collection was interrupted, a task failed without `--strict`, or output could not be published |
| 3 | With `--strict`, a skipped source, partial results due to missing SSO, or a failed collection task. Authentication, interruption, and output errors keep the exit codes above |

Exit 3 still publishes the usual output files and prints the output directory to stdout. Stderr describes the skip or failure. Skips include failed enterprise expansion when collection can continue with an explicit organization or repository. Ordinary coverage caveats alone allow exit 0. Strict mode uses the same collection checkpoints and output directory as a default run.

## 4. Data sources

### 4.1 How to retrieve each activity type

| Type | Retrieval method | Notes |
|---|---|---|
| PR creation | GraphQL search `type:pr author:U <scope> created:A..B` | |
| Issue creation | GraphQL search `type:issue author:U <scope> created:A..B` | |
| Review | Find candidates with GraphQL search `type:pr reviewed-by:U <scope> updated:>=from`, fetch each PR's reviews, and filter by author and timestamp | |
| Comment | Find candidates with open-ended `commenter:` and `reviewed-by:` searches, fetch conversation and inline review comments, and filter by author and timestamp | |
| Commit | Identify the target repositories, then page `GET /repos/{o}/{r}/commits?author=U&since=A&until=B` and filter by committer timestamp locally | See 4.3 |
| Discussion | GraphQL search `type: DISCUSSION` (`author:` / `commenter:`) | |
| Audit log | `GET /enterprises/{e}/audit-log` and `GET /orgs/{o}/audit-log` (`phrase=actor:U created:A..B`) | See 4.4 |

`<scope>` is `org:O` or `repo:O/R`. Plan searches separately for each organization and repository.

### 4.2 Handling search

- **1,000-result limit**. Bisect GraphQL search windows when the reported or paginated result count exceeds the cap, or pagination indicates more results at the cap. A saturated one-second window fails the task. REST commit discovery also splits windows when `total_count` exceeds the cap or `incomplete_results` is true. If an unsplittable day still exceeds available coverage, keep the repositories already found and record the gap in the manifest.
- **Creation versus update windows**. For creations, partition by `created:`. For comments and reviews, use `updated:>=from` as a candidate heuristic and fetch activity to check the actual actor and event timestamp. When splitting by `updated:`, cover candidate updates after `to` through the start of the run as well. An item with in-period activity can be updated after the requested interval. Search indexing and candidate selection can leave gaps, so treat these results as best effort.
- **Time boundaries**. Normalize query bounds to UTC and round outward when an endpoint supports only whole seconds or dates. Search ranges may include their endpoints. Apply the exact half-open `[from, to)` interval to retrieved activity and deduplicate overlapping boundary results.
- **Duplicate candidates**. Results from author, commenter, and reviewed-by searches overlap. Merge them by PR or issue node ID, then fetch details once per item.

### 4.3 Commits

Search alone misses some commits, so use the union of the following sources to identify target repositories.

1. Repositories explicitly specified with `--repo`.
2. Repositories returned by GraphQL `contributionsCollection(from, to, organizationID).commitContributionsByRepository(maxRepositories: 100)`. Query windows no longer than one year and apply `organizationID` where appropriate. Compare the returned repository count with `totalRepositoriesWithContributedCommits`. Split time windows further when the 100-repository cap truncates the list, and record any unresolved gap. The list has no repository cursor. Restricted contribution counts cannot identify hidden repositories.
3. Repositories of authored PRs found by the creation search in 4.1 or by the commit collector's candidate search.
4. Repositories found by commit search `author:U org:O committer-date:A..B` (default branches only, with a 1,000-result limit).

List commits for each repository and add the user's commits from PRs they opened that were updated on or after the period start. Filter commits by committer time using the exact half-open interval and deduplicate by repository and SHA. The REST listing starts at the default branch. Its date bounds use committer time, which is also the activity timestamp. Round API bounds outward and apply the exact interval locally. Commit statistics missing from REST listings are retrieved in batches using GraphQL metadata fields. PR commit pagination uses GraphQL. Actual request counts can exceed the dry-run minimum because the candidate search includes PRs updated after the period ends. An explicit repository scope already fixes the repository set, so organization-wide discovery is unnecessary for that scope.

Document these limitations in the manifest.

- The planned discovery paths can miss commits reachable only from non-default branches and absent from the PRs inspected.
- Account-based author filtering can miss commits whose author identity GitHub cannot associate with the requested login. The list endpoint also accepts an email address, while the CLI collects by user login.
- A squash merge can expose both the original PR commits and the merged commit under distinct SHAs.

### 4.4 Audit log

- **Permissions**. The enterprise REST endpoint requires enterprise administrator access. The organization endpoint requires organization owner access for classic/OAuth credentials. GitHub documents `read:audit_log` for these scoped tokens. When the active GitHub CLI token lacks the scope, suggest `gh auth refresh --hostname github.com -s read:audit_log` for users with the necessary role. Supported fine-grained credentials for the organization endpoint need Administration read permission. GitHub excludes fine-grained and GitHub App tokens from the enterprise endpoint.
- **Missing permissions**. Classify quota and SSO responses before interpreting a 403 or 404 as an access failure. Record the actual evidence and any applicable remediation when skipping a source. A generic denial alone cannot distinguish a missing role from a missing scope.
- **Scope**. When `--enterprise` is specified, use the enterprise audit log as the source for its organizations. Use an explicitly requested organization's audit endpoint if enterprise expansion does not cover it. Repository scopes have no audit endpoint.
- **Filtering and pagination**. Send an encoded `phrase` such as `actor:octocat created:2026-12-01T00:00:00Z..2026-12-06T00:00:00Z`, with whole-second UTC bounds rounded outward. Use `include=web` and `per_page=100`. Follow `Link` entries with `rel="next"` and preserve opaque cursors. Convert `@timestamp` from epoch milliseconds and apply the exact half-open interval after retrieval. Use `_document_id` for deduplication.
- **Workflow filtering**. Append `-action:workflows` to the REST `phrase` by default. Read-only requests to both the enterprise and organization endpoints confirmed that the [category exclusion](https://docs.github.com/en/enterprise-cloud@latest/admin/monitoring-activity-in-your-enterprise/reviewing-audit-logs-for-your-enterprise/searching-the-audit-log-for-your-enterprise#search-based-on-the-action-performed) returns the remaining actions. The collector also drops any `workflows.` records returned despite the filter. With `--audit-include-workflows`, omit the qualifier and keep workflow events. GitHub does not supply a count of filtered events, so the manifest reports it as unavailable.
- **Retention**. Record a coverage caveat when the requested interval starts before the documented 180-day web-event window. Include the oldest retrieved timestamp when available. A sparse or empty result does not establish the retention boundary. Always send a date filter because the unfiltered API defaults to three months. See [Deferred](#deferred) for audit Git events.
- **Rate limit**. Pace audit requests using the documented limit of 1,750 requests per hour per endpoint and user/IP pair. Honor the observed rate-limit resource and reset headers.
- **Overlap**. Some audit log events describe the same actions as activities such as PR creation. Keep them as a separate type (`type: "audit"`) in `audit.jsonl`. The manifest explains that audit events can survive repository deletion or loss of access even when GitHub search cannot retrieve the corresponding pull requests, issues, and comments.

### 4.5 Expanding an enterprise to its organizations

- Page GraphQL `enterprise(slug: E).organizations` using `pageInfo.hasNextPage` and `endCursor`. A scoped enterprise read worked in live verification. Treat visibility and the minimum non-owner role as unresolved.
- If enumeration fails, for example because of insufficient permissions, return an error asking for an explicit `--org`. If `--org` or `--repo` was also given, continue with explicit scopes and record the failed expansion in the manifest. Attempt the independently authorized enterprise audit endpoint when audit collection is selected.
- For REST responses, distinguish an `X-GitHub-SSO` authorization URL from a `partial-results` list of organization IDs. Record skipped scopes and the reason in the manifest. Show the authorization URL to the operator on stderr and in the skipped source hint when provided. Record partial coverage in the manifest when the API reports `partial-results`.

## 5. Output specification

### 5.1 Directory layout

```
<out>/github.com/<user>/<from>_<to>_<params-hash>/
  manifest.json
  activities.jsonl
  index.jsonl
  audit.jsonl                    # When audit is selected
  SCHEMA.md
  state/tasks.jsonl               # Checkpoints
  state/enterprise.json           # After successful enterprise expansion
  state/spool/<spool-key>.jsonl    # Normalized intermediate data for each task
```

`spool-key` is the task ID when it is portable, lowercase, and at most 120 characters. Otherwise it is the SHA-256 hash of the ID in lowercase hex, prefixed with `~`.

`params-hash` is a short hash of the user, period, scope, activity types, and workflow inclusion setting. The displayed UTC bounds use second precision, for example `20261031T150000Z_20261130T150000Z_<hash>`. The hash preserves the exact input times and includes an internal collection version. A change to the spooled data can start a new run directory while the published schema version stays the same.

### 5.2 activities.jsonl

Write one non-audit activity per line. Sort by `occurred_at`, then `id`. Audit events use the same record format and ordering in `audit.jsonl`.

```json
{
  "schema_version": 1,
  "id": "pr_review:EXAMPLE_NODE_ID",
  "type": "pr_review",
  "occurred_at": "2025-06-03T10:30:00Z",
  "actor": "octocat",
  "host": "github.com",
  "org": "acme",
  "repo": "acme/api",
  "url": "https://github.com/acme/api/pull/2#pullrequestreview-1",
  "subject": {"kind": "pull_request", "number": 2, "title": "Add retry", "author": "example-author", "state": "MERGED"},
  "data": {"state": "APPROVED", "body": "LGTM", "submitted_at": "2025-06-03T10:30:00Z"},
  "sources": ["graphql.pull_request.reviews"]
}
```

| `type` | Main fields in `data` |
|---|---|
| `pr_opened` | title, body, state, merged_at, closed_at, is_draft, additions, deletions, changed_files, base, head, labels, commits_count, reviews_count, comments_count, files, files_truncated when applicable |
| `issue_opened` | title, body, state, closed_at, labels, comments_count |
| `pr_review` | state, body, submitted_at |
| `pr_review_comment` | body, path, line, review_id |
| `issue_comment` | body (use `subject.kind` to distinguish PRs from issues) |
| `commit` | sha, message, authored_at, committed_at, additions, deletions, pr_number (when retrieved through a PR), on_default_branch, merge_pr_number, merge_pr_commits_in_output when applicable |
| `discussion_opened` | title, body, category, has_answer, comments_count |
| `discussion_comment` | body, is_reply, is_answer; parent discussion in subject |
| `audit` | action, document ID, timestamp, and event fields with credential and personal information keys removed |

IDs use `type + ":" + node ID`. Audit IDs use `audit:<_document_id>`. Commit IDs use `commit:<owner/repo>@<sha>` with a lowercase repository part. Commit `repo` and `org` fields use GitHub's spelling when available and fall back to lowercase. See the [output schema](../cmd/SCHEMA.md) for field definitions.

### 5.3 manifest.json

This example uses fictional activity and illustrative file sizes.

```json
{
  "schema_version": 1,
  "tool_version": "v0.1.0",
  "params": {"user": "octocat", "from": "2025-06-01T00:00:00Z", "to": "2025-06-08T00:00:00Z",
             "enterprise": "acme-inc", "orgs": ["acme"], "repos": [], "types": ["audit", "pr", "review"],
             "audit_include_workflows": false},
  "started_at": "2025-06-08T10:00:00Z", "finished_at": "2025-06-08T10:00:02Z", "status": "complete",
  "expanded_organizations": ["acme"],
  "audit_action_counts": {},
  "counts": {"audit": 0, "pr_opened": 2, "pr_review": 3},
  "tasks": [
    {"id": "pr:org:acme:8596ff31340ed71ffa33211d", "status": "done", "requests": 3, "items": 2},
    {"id": "review:org:acme:cab818e4c259e4c75751d91f", "status": "done", "requests": 2, "items": 3},
    {"id": "audit:enterprise:acme-inc:9a236813974d12b7f08a5c37", "status": "skipped", "requests": 1, "items": 0,
     "reason": "GitHub API resource unavailable (HTTP 403)",
     "hint": "Use a credential with the enterprise owner role and read:audit_log. For GitHub CLI OAuth, run gh auth refresh -s read:audit_log."}
  ],
  "skipped": [{"source": "audit:enterprise:acme-inc:9a236813974d12b7f08a5c37",
               "reason": "GitHub API resource unavailable (HTTP 403)",
               "hint": "Use a credential with the enterprise owner role and read:audit_log. For GitHub CLI OAuth, run gh auth refresh -s read:audit_log."}],
  "caveats": [
    "GitHub search indexing and repository visibility can affect coverage.",
    "Git events are outside the audit collection scope.",
    "Pull requests, issues, and comments in deleted or inaccessible repositories may appear only in audit events because GitHub search cannot retrieve them. Audit counts such as pull_request.create can exceed pr_opened.",
    "GitHub filters out workflows.* audit events. The number excluded is unavailable.",
    "Reviews and comments depend on GitHub candidate search coverage."
  ],
  "rate_limit": {"rest_remaining": null, "search_remaining": null, "graphql_remaining": 4990,
                 "audit_remaining": 1749, "requests_by_bucket": {"audit_log": 1, "graphql": 6}, "waited_seconds": 0},
  "files": {
    "activities.jsonl": {"records": 5, "bytes": 2800},
    "index.jsonl": {"records": 5, "bytes": 1500},
    "audit.jsonl": {"records": 0, "bytes": 0},
    "SCHEMA.md": {"records": 0, "bytes": 8192},
    "manifest.json": {"records": 1, "bytes": 3072}
  }
}
```

`tool_version` records the version that fetched the data. When no API client is opened and the task list matches the previous complete manifest, a checkpoint-only rerun preserves that version, the timestamps, and the rate-limit observations. An empty previous `tool_version` falls back to the running version. The manifest records discovered organizations, audit action counts, and source-specific skip remedies.

### 5.4 SCHEMA.md

Embed the schema in the binary and write it out on every collection run. Explain how to check the manifest, scan the index, then use `jq` to retrieve individual full records by ID. Include field definitions, coverage caveats, and a commit-count example.

### 5.5 index.jsonl

Write a compact record for every non-audit activity in final output order using the data already collected. Include common identifiers, the subject when present, and the fields listed in the schema for the event type. Store body lengths in Unicode code points, omit changed-file lists, and keep only the first line of a commit message.

Keep `pr_number` for commits from PR commit lists. For default-branch commits without statistics from a PR commit list, use the existing GraphQL statistics batch to look up associated merged PRs. Prefer a unique exact `mergeCommit` match on the same repository and default branch. Earlier rebase SHAs can use an unambiguous GitHub association. Leave the merge link unset for incomplete or ambiguous results. During assembly, use the entire deduplicated output to indicate whether a linked PR's own commits are present.

### 5.6 audit.jsonl

Publish audit events in this separate file, with their existing record format,
IDs, and sorting. Publish an empty file if audit was selected and no events
were collected. Omit the file if audit was outside the selected types.
The manifest includes audit records in its counts, action counts, and file statistics.
Remove credential-related keys and the personal information fields listed in
the schema before storing events in the spool.

## 6. Reliability design

### 6.1 Rate limits

- **Sequential execution**. Send one request at a time and pace requests even when running sequentially. Secondary limits also account for per-endpoint points, CPU time, and other server-side factors.
- **Throttling per bucket**. Track `core`, REST `search`, `graphql`, and `audit_log` by the response's `x-ratelimit-resource`. GraphQL search uses GraphQL points and is separate from the REST search quota.
- **Proactive waiting**. Read `x-ratelimit-remaining` and `x-ratelimit-reset` from responses and wait when the applicable budget approaches exhaustion. Use `rateLimit { cost remaining resetAt }` in GraphQL queries when the operation's cost is needed. Read quota state from response headers when available and avoid polling `/rate_limit`.
- **Search spacing**. Pace authenticated non-code REST search below 30 requests per minute. Budget GraphQL by points and adjust pacing using response cost and secondary-limit signals.
- **Transport and classification**. Inject the shared transport through `api.ClientOptions.Transport` to observe rate and SSO headers. Keep retry decisions at the client wrapper, where REST and GraphQL `DoWithContext` errors can be classified alongside HTTP status and any decoded partial data. Detect GraphQL rate-limit errors even on HTTP 200.
- **Wait visibility**. When waiting begins, report the reason and the planned resume time on stderr.

### 6.2 Retries

| Condition | Response |
|---|---|
| Rate limit with `retry-after` | Wait at least that many seconds before retrying |
| Primary quota exhausted with `x-ratelimit-remaining: 0` | Wait until `x-ratelimit-reset` and retry, including when GraphQL reports the failure in an HTTP 200 body |
| Secondary rate limit without timing headers | Wait at least 60 seconds and use bounded exponential backoff with jitter for repeated failures |
| 500 / 502 / 503 / 504, network error, or timeout | Use exponential backoff with jitter, with up to five retries |
| GraphQL resource-limit error or timeout | Retry within the retry budget and halve the page size for paginated requests, down to a minimum of one |
| 401 | Stop further collection tasks, publish completed results, and exit 1. Enterprise discovery can continue with an explicit fallback scope as described in 4.5. In that case, `--strict` reports the authentication error with exit 1 after publishing results |
| 403 or 404 indicating a permission or SSO failure | Skip the task and record it in the manifest after classifying any rate-limit evidence |
| 422 | Fail the request without retrying. Search splitting uses the results described in 4.2 |

Mark tasks that exhaust their retries as `failed` and continue with the remaining tasks. After publishing, task failures exit 2 by default or 3 with `--strict`, subject to the authentication and interruption rules in section 3. Reruns retry every unfinished task, including skipped tasks.

### 6.3 Idempotency and resumption

- **Task boundaries**. Divide collection into tasks by source × scope × time window. Each task ID is `<type>:<scope>:<hash>`. The hash uses the type, user, scope, and exact UTC time window.
- **Two phases**. During collection, write normalized data for each task to `state/spool/`. During assembly, read the entire spool, deduplicate and sort the records, and create `activities.jsonl`.
- **Atomic writes**. Write all files to temporary files and then rename them. Mark a task as `done` only after renaming its spool file.
- **Resumption**. Skip tasks marked `done` when rerunning. Restart tasks that failed partway through pagination from the beginning. Tasks are small, so little work is lost.
- **Merge duplicates**. If the same ID comes from multiple sources, merge it into one record and retain both sources in `sources`.
- **Guarantee**. A checkpoint-only rerun with the same implementation produces byte-identical `activities.jsonl` and `index.jsonl` output. Use `--force` to fetch current upstream data.

## 7. Repository layout

```
gh-gemba/
  main.go
  cmd/
    root.go
    activity.go            # Activity commands
    activity_collect.go
    SCHEMA.md             # Embedded in the binary
  internal/
    ghclient/              # Transport (throttling, retries), REST and GraphQL wrappers, pagination
    activity/
      plan.go              # Build the task list from arguments
      collect/             # Collectors by source (search, commits, discussions, audit)
      normalize/           # Convert API responses to Activity records
        testdata/          # Normalized record fixtures
      model.go             # Activity and Manifest types
    store/                 # Checkpoints, spool, atomic writes, final output assembly
      testdata/            # Output fixtures
  docs/
    activity.md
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

- `internal/ghclient` uses go-gh to build the authenticated HTTP client and inject the shared transport. The wrapper decodes REST and GraphQL responses directly so retries use the same response headers and can distinguish GraphQL partial data from HTTP errors. Requests are serialized through response consumption. REST pagination follows same-origin links, and GraphQL pagination reduces the page size after a resource limit or timeout.
- The client starts with 2.1-second spacing for REST search and audit requests, a ten-unit primary quota reserve, and five retries. When a GraphQL query reports its cost, the client also uses that cost as a minimum for the next GraphQL request. Spacing, reserve, and retry timing are configurable. Secondary backoff, the SSO header name, GraphQL error codes, and timeout statuses are also configurable because the corresponding behaviors were only documented or not reproduced live. The current GraphQL timeout defaults use the documented HTTP 502 and 504 responses. [GraphQL request timeouts](https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api#timeouts)
- `internal/store` provides parameter-derived run paths, task checkpoints, per-task JSONL, reset, and atomic output assembly. Keep one writer process per run directory and share one store instance within that process. Assembly includes only spools whose checkpoints are done, so an interruption between the spool and checkpoint renames reschedules that task. Task IDs that cannot be used as portable filenames are hashed for spool paths while retaining the original IDs in checkpoints.
- When duplicate activities disagree, assembly prefers commits with `pr_number`, then commits with `merge_pr_number`, then records without PR linkage. At equal priority, it selects the lexicographically lowest encoded payload after UTC timestamp normalization and before adding sources. It emits the sorted union of sources and sorts records by timestamp and ID.
- `internal/activity` defines the activity, manifest, and task checkpoint models. The tests exercise transport behavior with `httptest` and a replaceable clock, as well as interruption recovery and deterministic output on disk. M1 left the M0 command as argument validation only.

### M2a: Authored pull requests and issues

- Plan one task per authored type and repository for the requested time window. Accept repeatable `--repo` and default to `pr,issue`. Reject unsupported scopes, activity types, and flags explicitly.
- Query GraphQL search with inclusive whole-second bounds and apply the exact half-open interval after retrieval. Bisect oversized windows into adjacent whole-second ranges without overlapping endpoints. Adaptive splits belong to their original task checkpoint. If a single second still exceeds 1,000 results, fail the task and record the gap in the manifest.
- Publish `activities.jsonl`, `manifest.json`, and the embedded `SCHEMA.md` using atomic file replacement. Manifest counts describe deduplicated output, request counts include retry attempts, and unobserved rate-limit buckets are null. A resumed run uses completed task spools and starts incomplete tasks from the beginning. `--force` resets the checkpoints. A run interrupted by Ctrl-C publishes completed tasks and an interrupted manifest and exits with code 2.
- **Completion criteria**. Collect authored PRs and issues using `--repo`, reproduce identical activity output when upstream data is unchanged, and finish an interrupted run by rerunning the same command.

### M2b: Remaining core collection

- Plan separate tasks for repeatable organization and repository scopes. Accept `pr,issue,review,comment,commit` and select all five by default. Dry runs display per-task minimum estimates before authentication or file creation.
- Search review and comment candidates with an open-ended update lower bound. Split saturated windows and keep the newest partition open-ended. Merge parent node IDs across overlapping searches and scopes, batch their GraphQL review and conversation details, and fetch inline comments only when the PR has review threads. Resume discovery from completed opening spools.
- Discover organization commit repositories from contributions, search, and authored PRs. Split contributions into windows of at most 365 days and split capped searches further where possible. Commit search and output use committer time to align with verified REST filtering. Fetch PR commit metadata through GraphQL and merge duplicate SHAs per repository.
- Include richer opening metadata, paginate changed-file metadata, and flag incomplete file lists. Record commit coverage caveats and REST search quota in the manifest. Use second-precision run directory names while preserving exact timestamps in the hash. Existing directories need no migration.
- **Completion criteria**. Collect all core event types with repository and organization scopes, retain deterministic output when upstream data is unchanged, and resume interrupted tasks.

### Analysis-friendly output

- Publish a body-free index in activity order and record file counts and byte sizes in the manifest.
- Enrich default-branch commits with clear merged-PR associations in the existing statistics requests. Derive PR overlap from the assembled output and describe a default-branch-first count in the schema.
- Version collection checkpoints separately from the output schema so earlier spools stay isolated.

### M3: Enterprise, audit logs, and discussions

- Expand the enterprise scope with paginated GraphQL organization discovery and checkpoint successful discovery. Combine the result with explicit scopes and allow explicit scopes to continue if discovery fails.
- Collect web audit events using the enterprise endpoint and any independently requested organization endpoints outside the expanded scope. Normalize by document ID and epoch-millisecond event time, strip credential-related fields recursively, and count events by action. See [Deferred](#deferred) for audit Git events.
- Detect SSO authorization errors and partial results from the documented response header. Record unavailable sources and remedies while allowing other tasks to complete. Exercise missing permission and SSO responses with local HTTP fixtures.
- Collect authored discussions with `author:` and discover discussion comments with `commenter:` and an open-ended `updated:` range. Paginate comments and their replies, and filter by the exact actor and interval. Discussions disabled or absent in a scope yield an empty result.
- Version collection checkpoints so older runs retain their original state and resume semantics. Keep the published schema at version 1.

### Audit output refinement

- Publish audit events separately from the activity and index files and update the dry-run file list.
- Exclude the workflow category in GitHub's audit-log query by default. Add a flag to include it and record the setting and coverage caveats in the manifest.
- Strip SSO identity, user-agent, request ID, and actor location fields recursively. Increment the internal collection version and keep the public schema at version 1.

### M4: Finishing touches

- Implemented `--strict` as an exit-code policy that also applies when completed checkpoints are reused.
- Published a concise README example and the [activity collection guide](activity.md) with usage, limitations, and example prompts for an agent.
- Released v0.1.0.
- Preserved `tool_version` with the timestamps and rate-limit observations on checkpoint-only reruns of completed collections.
- Preserved GitHub's spelling in commit `repo` and `org` fields while keeping commit IDs lowercase. Older checkpoint records retain their spelling until recollected with `--force`.

### Deferred

- Saving raw API responses. Handling of sensitive fields stripped from normalized audit records still needs a design.
- Body truncation. Readers can start with `index.jsonl` and use `jq` to retrieve only the full records they need.
- Audit Git events have seven-day retention, which limits their value for retrospective weekly or monthly collection. The existing `commit` type covers delivered work, while collecting audit Git events requires `include=git` or `include=all` and design work for event shape, volume, rate limits, normalization, and sensitive-field removal.
- GHES and ghe.com support (`--hostname`).
- Collect timeline events such as PR merges and issue closures.
- Use conditional requests with ETags to reduce the cost of recollecting data.
- Collect data for multiple users in a single invocation.

## 9. API verification before implementation

Live checks used read-only calls on github.com. Public data supplied the controls for search, contributions, and commits. The status applies to the specific behavior in each row. **Verified** means a live call or the pinned library source confirmed the stated result. **Documented only** means the behavior is documented and the live exercise did not reproduce it. **Unverified** means a required credential, role, or fixture was unavailable.

| Item | Official documentation or pinned source | Live observation or source result | Checked | Status |
|---|---|---|---|---|
| REST search rate and cap | Authenticated non-code search is limited to 30 requests per minute. A search query exposes at most 1,000 results. [REST search](https://docs.github.com/en/rest/search/search) | Issue and commit search responses reported `x-ratelimit-resource: search` and `x-ratelimit-limit: 30`. An issue search requesting results beyond 1,000 returned HTTP 422. | 2026-12-06 | Verified |
| GraphQL search cost and cap | GraphQL search uses the GraphQL primary point budget. Estimate the cost from the requests needed for each unique connection, divide by 100, round to the nearest integer, and apply a minimum of one point. Search exposes up to 1,000 nodes. [GraphQL limits](https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api), [GraphQL search](https://docs.github.com/en/graphql/reference/search) | Eight aliased one-node searches in one operation reported `rateLimit.cost: 1` and the `graphql` resource. Some `issueCount` values exceeded 1,000. The pagination cutoff itself was checked on REST. | 2026-12-06 | Verified for cost and count. GraphQL pagination cutoff documented only |
| Issue and PR search qualifiers | `author:`, `commenter:`, and `reviewed-by:` select candidates. Search supports scope qualifiers, creation and update dates, date ranges, and ISO 8601 offsets. [Issue and PR search](https://docs.github.com/en/search-github/searching-on-github/searching-issues-and-pull-requests), [Search syntax](https://docs.github.com/en/search-github/getting-started-with-searching-on-github/understanding-the-search-syntax) | Six public control searches returned results with the expected `Issue` or `PullRequest` node type. The author searches used `created:` and the commenter and reviewer searches used `updated:`, each tested with `org:` and `repo:`. Equivalent UTC and `+09:00` ranges each returned 14 matches. This exercise checked search behavior on public data. | 2026-12-06 | Verified |
| Discussion search | GraphQL has a `DISCUSSION` search type and `discussionCount`. GitHub documents `author:` and `commenter:` for discussion search. [GraphQL search](https://docs.github.com/en/graphql/reference/search), [Discussion search](https://docs.github.com/en/search-github/searching-on-github/searching-discussions) | Public repository queries returned authored discussions for `author:` and discussion candidates with matching comments for `commenter:`. | 2026-12-08 | Verified for result shape and actor qualifiers |
| Contribution time and repository limits | `from` and `to` are inclusive. `organizationID` narrows the collection to an organization. `maxRepositories` defaults to 25. [GraphQL users](https://docs.github.com/en/graphql/reference/users#object-contributionscollection) | A range longer than one year returned HTTP 200 with a GraphQL `VALIDATION` error. The default returned 25 of 26 visible repositories, `maxRepositories: 100` returned all 26, and `101` returned `ARGUMENT_LIMIT`. The organization filter returned three repositories, all owned by the requested organization. | 2026-12-06 | Verified |
| Private contributions | `restrictedContributionsCount` counts contributions inaccessible to the viewer when the user shares private contribution counts. [GraphQL users](https://docs.github.com/en/graphql/reference/users#object-contributionscollection) | A public profile returned a nonzero restricted count while the returned repository entries were public. The behavior for a repository visible through a private grant was outside the public control. | 2026-12-06 | Verified for restricted counts. Authorized private repository case unverified |
| REST commit listing | `author` takes a GitHub login or email address. `sha` selects a starting branch or SHA and defaults to the default branch. `since` and `until` take UTC timestamps with a documented supported range from 1970 through 2099. [List commits](https://docs.github.com/en/rest/commits/commits#list-commits) | A public list request with all three filters returned ten commits attributed to the requested login and a pagination `Link` header. A separate public commit with different author and committer timestamps was returned when both bounds equaled its committer timestamp. It was absent when both equaled its author timestamp. | 2026-12-06 | Verified for filter acceptance and committer-time equality on the sampled commit |
| Commit search | REST commit search searches the default branch. The 1,000-result REST search cap also applies. [Commit search](https://docs.github.com/en/rest/search/search#search-commits), [Commit search qualifiers](https://docs.github.com/en/search-github/searching-on-github/searching-commits) | The public `author:`, `repo:`, and `author-date:` query returned 56 matches, `incomplete_results: false`, and one result on the requested page. Branch exclusion and the cap were not tested separately for commit search. | 2026-12-06 | Verified for qualifier acceptance. Branch exclusion and commit-specific cap documented only |
| Audit log access | The enterprise endpoint requires an enterprise administrator and documents `read:audit_log` for classic/OAuth scopes. Its reference excludes fine-grained and GitHub App tokens. The organization endpoint requires organization-owner access and documents `read:audit_log` for classic/OAuth tokens, or organization Administration read permission for supported fine-grained token types. [Enterprise endpoint](https://docs.github.com/en/enterprise-cloud@latest/rest/enterprise-admin/audit-log#get-the-audit-log-for-an-enterprise), [Organization endpoint](https://docs.github.com/en/enterprise-cloud@latest/rest/orgs/orgs#get-the-audit-log-for-an-organization) | An owner credential with `read:audit_log` returned HTTP 200 from both endpoints. An earlier enterprise probe without the scope returned HTTP 403. | 2026-12-08 | Verified for owner access with the documented scope |
| Audit log filters, pagination, and retention | Use an encoded `phrase` with `actor:` and a `created:` interval, and follow the `Link` header's cursor URLs (`after` / `before`). Web events are available for 180 days and Git events for seven days. The default query window is three months. Git events require `include=git` or `include=all`. [Enterprise audit log API guide](https://docs.github.com/en/enterprise-cloud@latest/admin/monitoring-activity-in-your-enterprise/reviewing-audit-logs-for-your-enterprise/using-the-audit-log-api-for-your-enterprise), [Organization audit log guide](https://docs.github.com/en/enterprise-cloud@latest/organizations/keeping-your-organization-secure/managing-security-settings-for-your-organization/reviewing-the-audit-log-for-your-organization) | Date-only and UTC time-of-day ranges returned events. The equivalent offset-bearing range returned no results in a live probe. Pagination followed the next-link `after` cursor. Retention was not measured. | 2026-12-08 | Verified for date-only and UTC filtering and pagination. Retention documented only |
| Audit event shape | Event fields vary by action. The catalog includes credential metadata such as `hashed_token`, `token_id`, `token_scopes`, and `request_access_security_header`. [Audit event catalog](https://docs.github.com/en/organizations/keeping-your-organization-secure/managing-security-settings-for-your-organization/audit-log-events-for-your-organization) | The API returned numeric milliseconds in `@timestamp` and a document identifier in `_document_id`. Observed actions included workflow events. | 2026-12-08 | Verified for timestamp and identity fields |
| Audit log rate | Each endpoint is limited to 1,750 requests per hour per user and IP pair. [Enterprise audit log API guide](https://docs.github.com/en/enterprise-cloud@latest/admin/monitoring-activity-in-your-enterprise/reviewing-audit-logs-for-your-enterprise/using-the-audit-log-api-for-your-enterprise) | Successful and denied probes reported `x-ratelimit-resource: audit_log` and `x-ratelimit-limit: 1750`. | 2026-12-08 | Verified for bucket and limit |
| Enterprise organization enumeration | `enterprise(slug:).organizations` is a paginated `OrganizationConnection`. `read:enterprise` covers enterprise profile reads. The explicit owner restriction in the schema applies to `ownerInfo`. [Enterprise schema](https://docs.github.com/en/graphql/reference/enterprise-admin#object-enterprise), [Enterprise authentication guide](https://docs.github.com/en/enterprise-cloud@latest/graphql/guides/managing-enterprise-accounts) | A token with `read:enterprise` returned HTTP 200, an `Organization` node, `totalCount`, and `pageInfo.hasNextPage: true`. The minimum role and the result for a non-owner were not determined. | 2026-12-06 | Verified for response shape and working scope. Minimum role unverified |
| Missing SAML SSO authorization | A classic PAT missing organization authorization can receive 403 or 404. A 403 can carry an authorization URL in `X-GitHub-SSO`. Multi-organization requests can return partial results with `X-GitHub-SSO: partial-results; organizations=…`. [REST authentication](https://docs.github.com/en/rest/authentication/authenticating-to-the-rest-api#personal-access-tokens-and-saml-sso) | No unauthorized SSO fixture was available. | 2026-12-06 | Documented only |
| Secondary rate limits | GitHub documents a shared ceiling of 100 concurrent requests, 900 REST points per minute per endpoint, and 2,000 GraphQL points per minute. A typical REST GET or GraphQL query costs one secondary point. CPU and undisclosed limits also apply. GitHub recommends serial calls, honoring `retry-after` and exhausted primary reset times, then waiting at least one minute for a headerless secondary limit. [REST rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#about-secondary-rate-limits), [REST best practices](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api#avoid-concurrent-requests) | The low-volume probes did not reproduce secondary throttling. They do not establish that serial requests alone are sufficient. | 2026-12-06 | Documented only |
| `go-gh` transport and errors | [v2.17.1 client options](https://github.com/cli/go-gh/blob/v2.17.1/pkg/api/client_options.go), [HTTP transport](https://github.com/cli/go-gh/blob/v2.17.1/pkg/api/http_client.go), [GraphQL client](https://github.com/cli/go-gh/blob/v2.17.1/pkg/api/graphql_client.go), [Error types](https://github.com/cli/go-gh/blob/v2.17.1/pkg/api/errors.go) | The version in `go.mod` accepts an `http.RoundTripper` in `api.ClientOptions.Transport` for both clients. REST and GraphQL `DoWithContext` return `*api.HTTPError` for HTTP failures. GraphQL execution errors return `*api.GraphQLError`, and `DoWithContext` decodes partial `data` before returning the error. The struct-based `QueryWithContext` translates GraphQL errors and leaves other errors to the underlying client. | 2026-12-06 | Verified from pinned source |

## 10. Security and privacy

- Output may include private repository content and audit logs. Add the default output directory to `.gitignore` and include a warning in the README.
- Never write tokens to output, logs, or the manifest. Redact the Authorization header even with `--verbose`.
- Use fictional data in test fixtures and keep real data out of the repository.
- Because the feature collects other people's activity, state in the README that users should stay within their permissions and follow their organization's rules.
