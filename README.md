# gh-gemba

gh-gemba is a GitHub CLI extension with subcommands for everyday GitHub workflows.

## Installation

Once a release is available, install the extension with GitHub CLI.

```sh
gh extension install codenote-net/gh-gemba
gh gemba --help
```

## Activity collection

`gh gemba activity collect` prepares structured GitHub activity for a user and period.

```sh
gh gemba activity collect \
  --user octocat --repo acme/api \
  --from 2026-06-01 --to 2026-06-08
```

Add `--dry-run` to preview the collection. See the [activity collection guide](docs/activity.md) for scopes, flags, output files, coverage limits, and prompts for an AI agent.

Use this command within your permissions and follow your organization's rules. Output can contain private repository content and audit logs. Keep it out of version control.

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
