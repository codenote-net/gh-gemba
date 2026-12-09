# gh-gemba

gh-gemba is a GitHub CLI extension with subcommands for everyday GitHub workflows.

## Installation

Once a release is available, install the extension with GitHub CLI.

```sh
gh extension install codenote-net/gh-gemba
gh gemba --help
```

## Activity collection

`gh gemba activity collect` collects a GitHub user's authored pull requests, issues, reviews, conversation and inline review comments, commits, discussions and their comments, and web audit events. Repeat `--repo` or `--org` to combine scopes. Use `--enterprise` to expand a GitHub Enterprise Cloud account into its member organizations. The command takes the union of the scopes and deduplicates the output.

```sh
gh gemba activity collect \
  --user octocat --org acme --repo acme/api \
  --from 2026-10-01 --to 2026-11-01
```

The start is inclusive and the end is exclusive. Date-only values use UTC midnight. Use `--types` with a comma-separated selection of `pr,issue,review,comment,commit,discussion,audit`. All types are enabled by default. Add `--dry-run` to print the planned tasks, minimum request estimates, and expected files without opening the API client or creating output.

A collection prints the output directory. Start with the counts, coverage caveats, and file sizes in `manifest.json`, then browse `index.jsonl` for activity IDs and metadata. Use `jq` to retrieve selected records and bodies from `activities.jsonl`. When audit is selected, its records go in the separate `audit.jsonl` file. The embedded [output schema](cmd/SCHEMA.md) explains the fields and shows how to count commits with merge linkage.

Progress goes to stderr. Rerun with the same arguments to resume incomplete tasks, or add `--force` to collect again.

Use `--strict` in CI or scheduled runs to exit 3 if a source is skipped, collection is partial because of missing GitHub SSO authorization, or a task fails. The command still writes the output and prints its directory. Successful runs and valid dry runs exit 0. By default, skips also exit 0 and task failures exit 2. Interruptions exit 2 in either mode. Argument and authentication errors exit 1.

Audit logs require an enterprise or organization scope and an appropriately authorized owner credential. For GitHub CLI OAuth, the audit log scope is `read:audit_log`, and enterprise expansion uses `read:enterprise`. Check `skipped` and `caveats` in the manifest for access, SSO, and retention issues. The manifest breaks audit counts down by action. Workflow events are excluded by default. Use `--audit-include-workflows` to include them.

Raw responses, body truncation, and audit Git events are planned for later milestones. See the [implementation plan](docs/implementation-plan.md).

Use this command within your permissions and follow your organization's rules. Output can include content from private repositories and audit logs you can access. The default output directory, `gh-gemba-out/`, is ignored by Git.

## Development

With GitHub CLI and mise installed, run these commands from the repository root to install Go, check the code, build the binary, and install the extension locally.

```sh
mise install
mise exec -- go vet ./...
mise exec -- go test ./...
mise exec -- go build -o gh-gemba .
gh extension install .
gh gemba --help
gh gemba activity collect --help
```

The local installation uses the binary in this checkout. Rebuild it to try changes.
