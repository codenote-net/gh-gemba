# GitHub activity output

`activities.jsonl` contains one JSON object per event, sorted by UTC
`occurred_at` and then by `id`. Events fall in the half-open UTC interval
`[params.from, params.to)`. Pull request and issue state, counts, labels, and
file metadata reflect the API response at collection time.

| Field | Meaning |
| --- | --- |
| `schema_version` | Format version, currently 1 |
| `id` | Event type followed by a colon and the GitHub node ID. Commits use `commit:<owner/repo>@<sha>` |
| `type` | The activity kind from the table below |
| `occurred_at` | Creation time, review submission time, or commit committer time |
| `actor` | GitHub login of the user who performed the activity |
| `host`, `org`, `repo`, `url` | GitHub host, repository owner, full repository name, and URL of the event |
| `subject` | The item itself for opening events, or the parent issue or pull request for reviews and comments. Commit records omit it |
| `data` | Type-specific fields below |
| `sources` | Sorted list of API sources that produced the record |

`subject.kind` is `issue` or `pull_request`. The remaining fields are
`number`, `title`, `author` (the original opener), and `state`. Metadata
that GitHub does not supply can be omitted.

| Event type | Fields in `data` |
| --- | --- |
| `pr_opened` | `title`, Markdown `body`, `state`, `labels`, `closed_at`, `merged_at`, `is_draft`, `additions`, `deletions`, `changed_files`, `base`, `head`, `commits_count`, `reviews_count`, `comments_count`, `files`, optional `files_truncated` |
| `issue_opened` | `title`, Markdown `body`, `state`, `labels`, `closed_at`, `comments_count` |
| `pr_review` | Review `state`, Markdown `body`, and UTC `submitted_at` |
| `pr_review_comment` | Markdown `body`, file `path`, diff `line`, and numeric `review_id`. Line and review ID can be null |
| `issue_comment` | Markdown `body`. Use `subject.kind` to distinguish PR conversation comments from issue comments |
| `commit` | `sha`, `message`, UTC `authored_at` and `committed_at`, `additions`, `deletions`, and optional `pr_number` when the commit is reached through a pull request |

Pull request `base` and `head` are ref names. Open and unmerged items have null
close or merge timestamps, respectively. `labels` is a sorted list of names.
Each entry in `files` has `path`, `additions`, `deletions`, and GitHub
`change_type`. A true `files_truncated` means GitHub returned fewer files
than the PR's reported total.

`manifest.json` includes the input `params`, tool and schema versions, UTC
`started_at` and `finished_at` times, overall `status`, and deduplicated
`counts`. Each entry in `tasks` has an `id`, `status`, number of API
`requests`, number of `items`, and a `reason` when available. The
`skipped` entries explain unavailable sources, and `caveats` describe
known coverage gaps such as search indexing, commit visibility, or squash
merges. An interrupted or failed run can contain records from completed tasks.
A zero count with a relevant caveat may reflect a coverage gap.

`rate_limit.rest_remaining`, `search_remaining`, and `graphql_remaining`
are the last observed core, REST search, and GraphQL quotas during the
invocation. Unobserved quotas are null. `waited_seconds` is elapsed API wait time.

```sh
jq -r 'select(.type == "pr_review") | [.subject.number, .data.state, .url] | @tsv' activities.jsonl
jq -r 'select(.type == "commit") | [.repo, .data.sha, .data.committed_at] | @tsv' activities.jsonl
jq '{status, counts, skipped, caveats, rate_limit}' manifest.json
```
