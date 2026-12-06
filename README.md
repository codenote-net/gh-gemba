# gh-gemba

gh-gemba is a GitHub CLI extension with subcommands for everyday GitHub workflows.

## Installation

Once a release is available, install the extension with GitHub CLI.

```sh
gh extension install codenote-net/gh-gemba
gh gemba --help
```

## Activity collection

`gh gemba activity collect` is under development. It currently validates its arguments. The planned command will collect a user's activity across GitHub repositories, organizations, or an enterprise and write structured data for AI agents. See the [implementation plan](docs/implementation-plan.md).

When collection becomes available, use it within your permissions and follow your organization's rules. Output may contain private repository contents and audit logs. The default output directory, `gh-gemba-out/`, is ignored by Git.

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
