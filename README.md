# gh-gemba

gh-gemba is a GitHub CLI extension with subcommands for everyday GitHub workflows.

## Installation

Once a release is available, install the extension with GitHub CLI.

```sh
gh extension install codenote-net/gh-gemba
gh gemba --help
```

## Activity collection

`gh gemba activity collect` collects a GitHub user's authored pull requests, issues, reviews, conversation and inline review comments, and commits. Repeat `--repo` or `--org` to collect from several scopes. The command takes their union and deduplicates the output.

```sh
gh gemba activity collect \
  --user octocat --org acme --repo acme/api \
  --from 2026-10-01 --to 2026-11-01
```

The start is inclusive and the end is exclusive. Date-only values use UTC midnight. Use `--types` with a comma-separated selection of `pr,issue,review,comment,commit`. All five are enabled by default. Add `--dry-run` to print the planned tasks and minimum request estimates without opening the API client or creating output.

A collection prints the output directory. Start with the counts, coverage caveats, and file sizes in `manifest.json`, then browse `index.jsonl` for activity IDs and metadata. Use `jq` to retrieve selected records and bodies from `activities.jsonl`. The embedded [output schema](cmd/SCHEMA.md) explains the fields and shows how to count commits with merge linkage.

Progress goes to stderr. Rerun with the same arguments to resume incomplete tasks, or add `--force` to collect again.

Enterprise scopes, discussions, audit logs, raw responses, body truncation, and strict mode are planned for later milestones. The command reports an error when it receives an unsupported flag or type. See the [implementation plan](docs/implementation-plan.md).

Use this command within your permissions and follow your organization's rules. Output can include content from private repositories you can access. The default output directory, `gh-gemba-out/`, is ignored by Git.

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
