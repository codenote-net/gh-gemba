# GitHub activity output

1. Check `counts`, `caveats`, and `files` in `manifest.json` for coverage and output size.
2. Read `index.jsonl` to identify activity and the IDs that need more detail.
3. Use `jq` to retrieve just those records from `activities.jsonl`. Keep the full activity file out of the agent's context.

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
| `commit` | `sha`, `message`, UTC `authored_at` and `committed_at`, `additions`, `deletions`, optional `pr_number`, and the commit linkage fields below |

Pull request `base` and `head` are ref names. Open and unmerged items have null
close or merge timestamps, respectively. `labels` is a sorted list of names.
Each entry in `files` has `path`, `additions`, `deletions`, and GitHub
`change_type`. A true `files_truncated` means GitHub returned fewer files
than the PR's reported total.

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

```sh
jq -s '
  map(select(.type == "commit")) as $commits
  | (reduce ($commits[] | select(.merge_pr_commits_in_output == true)) as $landed
      ({}; .[([$landed.repo, $landed.merge_pr_number] | tojson)] = true)) as $merged
  | [$commits[] | select(
      .on_default_branch == true or .pr_number == null or
      $merged[([.repo, .pr_number] | tojson)] != true)]
  | length
' index.jsonl
```

## Manifest

`manifest.json` includes the input `params`, tool and schema versions, UTC
`started_at` and `finished_at` times, overall `status`, and deduplicated
`counts`. Each entry in `tasks` has an `id`, `status`, number of API
`requests`, number of `items`, and a `reason` when available. The
`skipped` entries explain unavailable sources, and `caveats` describe
known coverage gaps such as search indexing, commit visibility, or squash
merges. An interrupted or failed run can contain records from completed tasks.
A zero count with a relevant caveat may reflect a coverage gap. `files`
reports `records` and `bytes` for every published output file. The manifest
is one JSON record, and this Markdown document has zero records.

`rate_limit.rest_remaining`, `search_remaining`, and `graphql_remaining`
are the last observed core, REST search, and GraphQL quotas during the
invocation. Unobserved quotas are null. `waited_seconds` is elapsed API wait time.

```sh
jq '{status, counts, caveats, files}' manifest.json
jq -r 'select(.type == "pr_review") | [.id, .subject.number, .state, .url] | @tsv' index.jsonl
jq -r --arg id 'pr_review:EXAMPLE_NODE_ID' 'select(.id == $id) | .data.body' activities.jsonl
```
