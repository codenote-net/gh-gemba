# Collecting GitHub activity

`gh gemba activity collect` collects activity for one GitHub user over a period. It prepares structured records for you or an AI agent to analyze after collection.

All seven activity types are enabled by default. Use `--types` to select a comma-separated subset.

| Type | Activity collected |
| --- | --- |
| `pr` | Pull requests the user opened |
| `issue` | Issues the user opened |
| `review` | Pull request reviews the user submitted |
| `comment` | Issue and pull request conversation comments, and inline review comments |
| `commit` | Commits attributed to the user, filtered by committer time |
| `discussion` | Discussions the user opened, and their discussion comments and replies |
| `audit` | Web audit events attributed to the user |

## Prerequisites

- Install GitHub CLI and the extension. See the [installation instructions](../README.md#installation).
- Sign in with `gh auth login --hostname github.com` and check the session with `gh auth status --hostname github.com`. Collection targets `github.com`, including GitHub Enterprise Cloud on that host. Requests use your active GitHub CLI credential, so visibility depends on its access. Supply `--user` even when collecting your own activity.
- For audit collection with GitHub CLI OAuth, use an organization owner credential for an organization audit log or an enterprise owner credential for an enterprise audit log. The credential needs the `read:audit_log` scope. For enterprise organization expansion, use a credential with access to the enterprise and the `read:enterprise` scope. For an existing GitHub CLI OAuth login, request the scopes you need with `gh auth refresh --hostname github.com -s read:audit_log` or `gh auth refresh --hostname github.com -s read:enterprise`. See the [organization audit log guide](https://docs.github.com/en/enterprise-cloud%40latest/organizations/keeping-your-organization-secure/managing-security-settings-for-your-organization/reviewing-the-audit-log-for-your-organization) and [enterprise audit log guide](https://docs.github.com/en/enterprise-cloud%40latest/admin/monitoring-activity-in-your-enterprise/reviewing-audit-logs-for-your-enterprise/accessing-the-audit-log-for-your-enterprise).
- Install `jq` if you want to use the output-reading examples.

## Quick start

1. Preview the tasks, minimum request estimate, and expected files. A dry run uses no API requests and creates no output directory.

   ```sh
   gh gemba activity collect \
     --user octocat --repo acme/api \
     --from 2026-06-01 --to 2026-06-08 \
     --types pr,issue,review,comment --dry-run
   ```

2. Run the same collection.

   ```sh
   gh gemba activity collect \
     --user octocat --repo acme/api \
     --from 2026-06-01 --to 2026-06-08 \
     --types pr,issue,review,comment
   ```

3. Open the directory printed to stdout and inspect `manifest.json` for counts, caveats, and skipped sources. Then follow the [reading order](#reading-the-output).

## Choose a scope

- Use `--repo acme/api` for a single repository. Repeat `--repo` for more repositories. Audit collection requires an organization or enterprise scope.
- Use `--org acme` for repositories visible to the credential within an organization. Repeat `--org` for more organizations. If audit is selected, this also requests the organization log.
- Use `--enterprise acme-inc` to discover visible member organizations at run time. If audit is selected, the enterprise audit log covers those organizations. An explicitly requested organization outside the expanded scope gets its own audit task.

At least one scope is required. Combined scopes form a union, and the collector deduplicates overlapping events by ID. If enterprise discovery fails, explicit organization or repository scopes can still run. The manifest records the skipped expansion. With an enterprise scope alone, a discovery failure stops the run.

Dry runs show the enterprise discovery estimate. Tasks for discovered organizations appear only during collection.

## Choose a period

`--from` is inclusive and `--to` is exclusive. Supply both, with `--from` earlier than `--to`. A date such as `2026-06-01` means midnight UTC. Use RFC3339 timestamps with an offset for local calendar boundaries.

To preview the full month of June in Japan Standard Time, use midnight on June 1 and midnight on July 1 with `+09:00`. Then remove `--dry-run` to collect.

```sh
gh gemba activity collect \
  --user octocat --org acme \
  --from 2026-06-01T00:00:00+09:00 --to 2026-07-01T00:00:00+09:00 \
  --types pr,review,commit --dry-run
```

## Flag reference

Run `gh gemba activity collect --help` for the CLI reference.

| Flag | Default | Use |
| --- | --- | --- |
| `--user` | Required | GitHub login whose activity to collect |
| `--from`, `--to` | Required | Inclusive start and exclusive end as UTC dates or RFC3339 timestamps |
| `--repo` | Unset | Repository in `owner/repo` format. Repeatable |
| `--org` | Unset | Organization login. Repeatable |
| `--enterprise` | Unset | Enterprise slug to expand into organizations |
| `--types` | `pr,issue,review,comment,commit,discussion,audit` | Comma-separated activity types |
| `--out` | `./gh-gemba-out` | Output root directory |
| `--dry-run` | Off | Show the plan, estimated minimum requests, and expected files |
| `--force` | Off | Discard checkpoints for this collection and fetch again |
| `--strict` | Off | Exit 3 for a skipped source, partial results due to missing SSO, or a failed task |
| `--audit-include-workflows` | Off | Include `workflows.*` audit events |
| `--verbose` | Off | Show additional task progress on stderr |
| `-h`, `--help` | Off | Show command help |

Audit collection covers web events. Git events are outside its scope. See the [implementation plan](implementation-plan.md#deferred).

## Reading the output

The run directory contains the UTC period bounds and a hash of the collection parameters. The displayed UTC bounds use second precision. The command prints the run directory to stdout.

```text
<out>/github.com/<user>/<from>_<to>_<params-hash>/
  manifest.json
  index.jsonl
  activities.jsonl
  audit.jsonl
  SCHEMA.md
  state/
```

1. Start with `manifest.json`. Check the run status, counts, file sizes, caveats, and skipped sources before drawing conclusions. The manifest also breaks down audit counts by action.
2. Scan `index.jsonl` for matching activity IDs and metadata. Use this compact file for grouping and selecting records.
3. Use `jq` to fetch only the selected records from `activities.jsonl`, which contains the full non-audit activity, including bodies.

From the run directory, a review lookup can use the following commands. Replace the example ID with one from the index.

```sh
jq '{status, counts, caveats, skipped, files}' manifest.json
jq -r 'select(.type == "pr_review") | [.id, .repo, .url] | @tsv' index.jsonl
jq --arg id 'pr_review:EXAMPLE_NODE_ID' 'select(.id == $id)' activities.jsonl
```

`audit.jsonl` is separate from the index and full activity file. Read it directly for audit evidence. It is empty when audit was selected and yielded no records, and absent when audit was omitted.

`SCHEMA.md` is the output field reference embedded in the binary and written into the run directory. See the [source copy of the schema](../cmd/SCHEMA.md). Keep `state/` with the run directory to preserve checkpoints.

## Resume or recollect

1. Rerun with the same collection arguments to reuse completed tasks and retry unfinished or skipped tasks. A task interrupted during pagination starts again from its first page.
2. Add `--force` to discard those checkpoints and recollect into the same run directory. Use this when you want a fresh view of data that may have changed since the previous run.

A checkpoint-only rerun keeps the timestamps, quota observations, and recorded `tool_version` when the previous manifest is complete and its task list matches. If the previous manifest has an empty `tool_version`, the rerun records the running version.

Duration depends on scope, activity volume, pagination, and GitHub quotas. Broad organization or enterprise runs can take minutes or longer. A historical commit collection can fetch PRs updated after the end of the period to recover their in-period commits. The dry-run estimate is a minimum before results and checkpoint reuse. Progress goes to stderr. During rate-limit or pacing waits, a `Waiting for … until …` line gives the reason and planned resume time in UTC.

## Exit codes and strict mode

| Code | Meaning |
| --- | --- |
| `0` | Completed or printed a valid dry run. Skips and partial SSO results also exit 0 by default |
| `1` | Argument or authentication error, or collection could not start |
| `2` | Collection was interrupted, a task failed in default mode, or output could not be published |
| `3` | Strict mode found a skipped source, partial results from missing SSO authorization, or a failed collection task |

Strict mode still writes the usual files, prints the output directory, and explains the problem on stderr. The same checkpoints and output directory apply in either mode. This includes a strict rerun that makes no requests. Ordinary coverage caveats on their own allow exit 0.

In CI or a scheduled shell step, run the command directly so the step receives its exit status. Retain the printed directory as an artifact according to your organization's rules.

```sh
gh gemba activity collect \
  --user octocat --org acme \
  --from 2026-09-01 --to 2026-09-08 \
  --types pr,issue,audit --strict
```

## Coverage and limitations

- GitHub search indexing and repository visibility can affect coverage. Reviews and comments depend on GitHub candidate search coverage. A zero count with a relevant caveat can reflect a gap.
- Commits reachable only from non-default branches can be missed when they lack a pull request or are absent from the PRs found by candidate search. Commits whose author email is unlinked from the GitHub account can also be missed.
- Squash and rebase merges can produce different SHAs for the same work. Use the [commit-linkage counting example](../cmd/SCHEMA.md#commit-linkage) before counting commit rows. Unlinked commits can still overlap.
- Activity in deleted or inaccessible repositories may survive only in audit events. This can also happen when a transfer takes a repository outside the selected or visible scope. An audit action count such as `pull_request.create` can exceed `pr_opened` for the same period.
- The collector flags periods that start before the 180-day web audit retention window and reports the oldest retrieved event when available. Git events are outside the collection scope. The collector asks GitHub to filter out `workflows.*` audit events by default. The excluded count is unavailable. Use `--audit-include-workflows` to include them.
- Missing GitHub SSO authorization can leave tasks or enterprise expansion partial. Check `skipped` for sources and remedies and `caveats` for partial results. An SSO authorization link may also appear on stderr and in the manifest.
- Commit records use lowercase repository names. Other records can preserve the spelling GitHub returned. Normalize repository names to lowercase on both sides when grouping or joining records. Use the repository and PR number together for PR joins.

## Prompts for an AI agent

Give the agent access to the run directory under the handling rules below. Copy a prompt and ask the agent to work from that directory.

### Summarize the period by repository and activity type

```text
First check counts, caveats, and skipped in manifest.json. State any coverage gaps that affect the summary. Start from index.jsonl and group the period's activity by repository and type. Compare repository names in lowercase. Use jq against activities.jsonl to retrieve only the selected IDs that need more context. Keep the full activity file out of your context. Report counts and a few significant items with links.
```

### Review code review activity

```text
First check counts, caveats, and skipped in manifest.json. Start from index.jsonl and find submitted PR reviews and inline review comments. Group them by repository and PR number. Use jq against activities.jsonl to retrieve only the records for relevant review or comment IDs. Keep the full activity file out of your context. Summarize recurring review themes, approvals, and requested changes, with links and coverage caveats.
```

### Summarize delivered work

```text
First check counts, caveats, and skipped in manifest.json. Start from index.jsonl and use the commit-to-PR linkage described in SCHEMA.md. Group by lowercase repository name and PR number. Use jq against activities.jsonl to retrieve only the selected commits and PRs you need. Keep the full activity file out of your context. Summarize changes with evidence that they landed and identify work whose delivery is unclear. Avoid double-counting PR-only commits when a linked landed commit represents the same work.
```

### Find activity visible only in audit logs

```text
First check counts, caveats, and skipped in manifest.json. Start from index.jsonl to identify available PR, issue, and comment records. Compare them with relevant actions in audit.jsonl using jq. Use jq against activities.jsonl to retrieve only the selected IDs needed to confirm a match. Keep the full activity file out of your context. Report audit events with no matching collected activity and distinguish confirmed matches from possible matches. Note access, retention, and workflow exclusions that affect the comparison.
```

## Privacy and handling

Use the command within your permissions and your organization's rules. Output can include private repository content and audit data. Share it only with people and tools authorized to see it, including any agent that reads it. Do not commit collection output to a repository. The default `gh-gemba-out/` directory is ignored by Git in the gh-gemba checkout.
