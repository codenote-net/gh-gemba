# gh-gemba

gh-gemba is a GitHub CLI extension with subcommands for everyday GitHub workflows.

## Installation

Once a release is available, install the extension with GitHub CLI.

```sh
gh extension install codenote-net/gh-gemba
gh gemba --help
```

## Activity collection

`gh gemba activity collect` collects pull requests and issues opened by a GitHub user within a time range. Repeat `--repo` to collect from several repositories. Both types are enabled by default.

```sh
gh gemba activity collect \
  --user octocat --repo acme/api --repo acme/web \
  --from 2026-10-01 --to 2026-11-01
```

The start is inclusive and the end is exclusive. Date-only values use UTC midnight. Use `--types pr` or `--types issue` to select one type. The command prints the output directory, which contains `activities.jsonl`, `manifest.json`, and `SCHEMA.md`. Progress goes to stderr. Rerun with the same arguments to resume incomplete tasks, or add `--force` to collect again.

Organization and enterprise scopes, other activity types, dry runs, raw responses, body truncation, and strict mode are planned for later milestones. The command reports an error when it receives a flag or type it does not support. See the [implementation plan](docs/implementation-plan.md).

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
