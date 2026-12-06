# Authored activity output

`activities.jsonl` contains one JSON record per activity, sorted by UTC
`occurred_at` and then by `id`. The collection interval includes `params.from`
and excludes `params.to`.

| Field | Meaning |
| --- | --- |
| `schema_version` | Version of the output format, currently 1 |
| `id` | Activity type followed by a colon and the GitHub node ID |
| `type` | `pr_opened` or `issue_opened` |
| `occurred_at` | UTC creation timestamp |
| `actor`, `host`, `org`, `repo`, `url` | Author login and the location of the item |
| `subject` | Object kind, number, title, author, and state |
| `data` | Type-specific details |
| `sources` | Sorted list of sources that produced the record |

Both types include `title`, Markdown `body`, `state`, and `labels` in `data`.
Pull requests also include `merged_at`, `additions`, `deletions`,
`changed_files`, `base`, and `head`. Issues include `closed_at`.
An unset merge or close timestamp is JSON null. State, labels, and item
details reflect the API response at collection time.

`manifest.json` describes the input parameters, output counts, and individual
task checkpoints. A `failed` or `interrupted` run can contain records from
completed tasks. Check `skipped` and `caveats` before interpreting missing
records. Rate-limit counters are null when that bucket was never observed
during the invocation.

```sh
jq -r 'select(.type == "pr_opened") | .url' activities.jsonl
jq '{status, counts, skipped, caveats}' manifest.json
```
