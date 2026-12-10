# GitHub activity output

1. Check `counts`, `caveats`, and `files` in `manifest.json` for coverage and output size.
2. Read `index.jsonl` to identify activity and the IDs that need more detail.
3. Use `jq` to retrieve just those records from `activities.jsonl`. Keep the full activity file out of the agent's context.

`activities.jsonl` contains one JSON object per non-audit event. Audit events
are written separately to `audit.jsonl`. Each file is sorted by UTC
`occurred_at` and then by `id`. Events fall in the half-open UTC interval
`[params.from, params.to)`. Pull request and issue state, counts, labels, and
file metadata reflect the API response at collection time.

| Field | Meaning |
| --- | --- |
| `schema_version` | Format version, currently 1 |
| `id` | Event type followed by a colon and the GitHub node ID. Commits use `commit:<owner/repo>@<sha>` with a lowercase `owner/repo`. Audit events use `audit:<_document_id>` |
| `type` | The activity kind from the table below |
| `occurred_at` | Creation time, review submission time, commit committer time, or audit event `@timestamp` |
| `actor` | GitHub login of the user who performed the activity |
| `host`, `org`, `repo`, `url` | GitHub host, organization or repository owner, full repository name, and URL of the event. Names use GitHub's spelling when available. Audit events take `org` and `repo` from the API and have an empty `url` |
| `subject` | The item itself for opening events, or the parent issue, pull request, or discussion for reviews and comments. Commits and audit events omit it |
| `data` | Type-specific fields below |
| `sources` | Sorted list of API sources that produced the record |

`subject.kind` is `issue`, `pull_request`, or `discussion`. Discussion state is `OPEN` or `CLOSED`. The remaining fields are
`number`, `title`, `author` (the original opener), and `state`. Metadata
that GitHub does not supply can be omitted.

| Event type | Fields in `data` |
| --- | --- |
| `pr_opened` | `title`, Markdown `body`, `state`, `labels`, `closed_at`, `merged_at`, `is_draft`, `additions`, `deletions`, `changed_files`, `base`, `head`, `commits_count`, `reviews_count`, `comments_count`, `files`, optional `files_truncated` |
| `issue_opened` | `title`, Markdown `body`, `state`, `labels`, `closed_at`, `comments_count` |
| `pr_review` | Review `state`, Markdown `body`, and UTC `submitted_at` |
| `pr_review_comment` | Markdown `body`, file `path`, diff `line`, and numeric `review_id`. Line and review ID can be null |
| `issue_comment` | Markdown `body`. Use `subject.kind` to distinguish PR conversation comments from issue comments |
| `discussion_opened` | `title`, Markdown `body`, category name in `category`, boolean `has_answer`, and `comments_count` |
| `discussion_comment` | Markdown `body`, boolean `is_reply` for a reply to a comment, and boolean `is_answer` for a comment marked as the answer |
| `audit` | `action`, `_document_id`, numeric epoch milliseconds in `@timestamp`, and additional event fields that vary by action |
| `commit` | `sha`, `message`, UTC `authored_at` and `committed_at`, `additions`, `deletions`, optional `pr_number`, and the commit linkage fields below |

Pull request `base` and `head` are ref names. Open and unmerged items have null
close or merge timestamps, respectively. `labels` is a sorted list of names.
Each entry in `files` has `path`, `additions`, `deletions`, and GitHub
`change_type`. A true `files_truncated` means GitHub returned fewer files
than the PR's reported total.

## Audit events

The collector writes web audit events to `audit.jsonl` and keeps them out of
`activities.jsonl` and `index.jsonl`. When audit is selected but yields zero
records, `audit.jsonl` is empty. When `--types` omits audit, the file is absent.
Audit data can contain sensitive operational details. Keep the output within
the audience authorized to see it.

The collector asks GitHub to filter out actions beginning with `workflows.` by default. Use
`--audit-include-workflows` to include them. The manifest records the setting
in `params.audit_include_workflows`. Its caveats explain the exclusion and why
the excluded count is unavailable.

Audit records omit credential-related keys recursively. Examples include
`hashed_token`, `token_id`, `token_scopes`, and
`request_access_security_header`. Keys containing token, password, secret,
credential, authorization, cookie, private key, or security header are removed
regardless of case and punctuation. The same recursive filter removes
`external_identity_nameid`, `external_identity_username`, `user_agent`,
`request_id`, and `actor_location`.

Read audit action counts from the manifest or select actions from the audit file.

```sh
jq '.audit_action_counts' manifest.json
jq 'select(.data.action == "pull_request.create")' audit.jsonl
```

## Activity index

`index.jsonl` has one line per activity in the same order as `activities.jsonl`.
Each line has `id`, `type`, `occurred_at`, `repo`, `url`, and the original
`subject` when present. The index flattens the following fields onto the record.

| Event type | Additional index fields |
| --- | --- |
| `pr_opened` | `state`, `is_draft`, `merged_at`, `closed_at`, `additions`, `deletions`, `changed_files`, `commits_count`, `reviews_count`, `comments_count`, `labels`, `body_chars` |
| `issue_opened` | `state`, `closed_at`, `comments_count`, `labels`, `body_chars` |
| `pr_review` | `state`, `body_chars` |
| `pr_review_comment` | `path`, `body_chars` |
| `issue_comment` | `body_chars` |
| `discussion_opened` | `category`, `has_answer`, `comments_count`, `body_chars` |
| `discussion_comment` | `is_reply`, `is_answer`, `body_chars` |
| `commit` | `sha`, `message_subject`, `additions`, `deletions`, optional `pr_number`, and the commit linkage fields |

`body_chars` counts Unicode code points in the original body. `message_subject`
is the first line of the commit message. The index omits bodies and changed-file lists.

## Commit linkage

| Field | Meaning |
| --- | --- |
| `pr_number` | The PR whose commit list supplied this SHA. This field retains its existing meaning. |
| `on_default_branch` | True when the repository's default-branch commit listing returned this SHA. An omitted field means the listing did not establish it. |
| `merge_pr_number` | The merged PR that GitHub associates with this default-branch commit. Set on commits without `pr_number` when attribution is unambiguous. |
| `merge_pr_commits_in_output` | On a linked commit, true when another SHA in the same repository has `pr_number` equal to `merge_pr_number` in this output. False means no such row is present. |

For a squash or merge commit, the PR's merge SHA can match the landed commit
directly. A rebase can produce several new SHAs. The merge SHA identifies
the resulting tip, and earlier SHAs receive a PR link only when GitHub
returns an unambiguous association. The linkage fields are omitted when
there is insufficient evidence. They do not identify the merge method.

The following count prefers recorded default-branch commits and removes
PR-only rows when a linked landed record represents the same PR. It keeps
unmatched PR commits, including work that has not landed. Unresolved
associations can still leave overlap in this count.
The example compares repository names in lowercase because records from older
checkpoints can retain lowercase spelling alongside GitHub's current spelling.

```sh
jq -s '
  map(select(.type == "commit")) as $commits
  | (reduce ($commits[] | select(.merge_pr_commits_in_output == true)) as $landed
      ({}; .[([($landed.repo | ascii_downcase), $landed.merge_pr_number] | tojson)] = true)) as $merged
  | [$commits[] | select(
      .on_default_branch == true or .pr_number == null or
      $merged[([(.repo | ascii_downcase), .pr_number] | tojson)] != true)]
  | length
' index.jsonl
```

## Manifest

`manifest.json` includes the input `params`, schema version, UTC
`started_at` and `finished_at` times, overall `status`, and deduplicated
`counts` across both event files. `tool_version` records the version that
fetched the data. A checkpoint-only rerun with the same tasks as the previous
complete manifest keeps the recorded tool version, timestamps, and quota observations.
If the previous tool version is empty, the manifest records the running version.
A forced recollection records fresh invocation metadata.
`expanded_organizations` lists enterprise member organizations visible at
discovery time. `audit_action_counts` counts deduplicated audit records by
action. Deleted or inaccessible repositories can leave audit events without
corresponding pull requests, issues, or comments in GitHub search. In these
cases, `pull_request.create` can exceed `pr_opened`. Each entry in `tasks`
has an `id`, `status`, number of API
`requests`, number of `items`, and a `reason` when available. The
`skipped` entries report unavailable sources, reasons, and applicable remedies in `hint`.
With `--strict`, skipped entries, partial results due to missing GitHub SSO authorization, or a failed task cause exit 3 after output is written. Authentication errors still exit 1 and interruptions still exit 2. A run can exit 3 with status `complete`. Task-level partial results appear as `partial_sso` in `tasks` and are also described in `caveats`. Partial enterprise expansion is described in `caveats`.
An SSO hint may include GitHub’s temporary authorization URL. `caveats` describe
known coverage gaps such as search indexing, commit visibility, partial SSO results,
and audit retention. When a requested audit period starts before the retention
window, the caveat includes the oldest retrieved event time if available. An interrupted or failed run can contain records from completed tasks.
A zero count with a relevant caveat may reflect a coverage gap. `files`
reports `records` and `bytes` for every published output file. The manifest
is one JSON record, and this Markdown document has zero records.

`rate_limit.rest_remaining`, `search_remaining`, `graphql_remaining`, and
`audit_remaining` are the last observed core, REST search, GraphQL, and audit
quotas during the invocation. Unobserved quotas are null. `requests_by_bucket`
counts API requests sent in the invocation. `waited_seconds` is elapsed API wait time.

```sh
jq '{status, counts, caveats, files}' manifest.json
jq -r 'select(.type == "pr_review") | [.id, .subject.number, .state, .url] | @tsv' index.jsonl
jq -r --arg id 'pr_review:EXAMPLE_NODE_ID' 'select(.id == $id) | .data.body' activities.jsonl
```
