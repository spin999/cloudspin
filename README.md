# getSpin

From code to cloud, in one conversation. getSpin builds an application in a sandbox on your machine and deploys it to your own cloud account.

**Status:** Early development. `getspin setup`, `getspin doctor`, `getspin init` and project analysis work. `getspin deploy` checks your local changes against the deployment branch, can open and merge a pull request for them on GitHub, builds the newest commit in the sandbox, shows a plan, and after your approval creates the AWS resources and publishes the site. `rollback`, `destroy`, `unlock` and `state` also work on real resources, which can cost money. The [Claude Code plugin](plugins/claude-code/README.md) and its MCP server offer the same, except `unlock` and `state`. A [second plugin](plugins/agents/README.md) is for other AI tools.

- [Requirements](getspin-product-scope-requirements.md), including the two-person work split
- [Architecture](docs/architecture.md) and coding rules
- [Threat model](docs/threat-model.md)
- [Releasing](docs/releasing.md)

## Install

There is no release yet, so build it from source for now: see [Develop](#develop). From the first release on, this installs getSpin on macOS and Linux:

```bash
curl -fsSL https://github.com/spin999/cloudspin/releases/latest/download/install.sh | sh
```

It checks the download, puts `getspin` in `~/.local/bin`, and needs no administrator rights.

## Dashboard

`getspin deploy` prints a link to a page that shows the stages, logs and past deployments. It can also be used on its own:

```bash
getspin dashboard          # start it, or show the link again
getspin dashboard stop
```

It uses port 7746, or the next free one. It runs in the background and stops by itself after an hour without visitors. When a plan waits for approval, you can review it there. On a Mac, you can also approve it, with Touch ID or your password.

To never start it automatically, set `GETSPIN_DASHBOARD=off`.

## Develop

Requires Go 1.27 or later.

```bash
make build     # creates bin/getspin
make check     # format, vet, static analysis, and tests with the race detector
```

To try the commands without Git or AWS, set `GETSPIN_SIMULATE` to `success`, `release`, `local-changes`, `branch-moved` or `verification-fails`:

```bash
GETSPIN_SIMULATE=local-changes bin/getspin deploy
```

Simulated runs always say so. They are recorded in `~/.getspin-simulation`, apart from real deployments, so that the dashboard can show them. Without the variable, commands use your real AWS account.

To work on the dashboard page, run `make dashboard-preview` and open http://127.0.0.1:7750. It shows every state of the page with invented data, and reloads when a file in `internal/dashboard/page` is saved.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success, or waiting for a pull request the developer chose to merge themselves |
| 1 | Internal error |
| 2 | Invalid input or configuration |
| 3 | Missing prerequisite |
| 4 | Cloud login or permissions |
| 5 | Source control |
| 6 | Build |
| 7 | Approval needed |
| 8 | Deployment failed |
| 9 | Local state or lock |
| 10 | Outcome unknown, needs attention |
| 130 | Cancelled by the developer |

## Shared contracts

Both people review every change to these.

| ID | Contract | Files in `internal/` | Sample or fake |
|---|---|---|---|
| S1 | Configuration and project specification | `domain/config.go`, `domain/project.go` | `testdata/config/` |
| S2 | Build artifact | `domain/artifact.go` | `testdata/artifact/` |
| S3 | Core functions | `engine/` | `simulation.New()` |
| S4 | Plan and approval | `domain/plan.go`, `domain/approval.go` | `testdata/plan.json`, `testdata/approval.json` |
| S5 | Source checks | `domain/source.go`, `engine.SourceChecks` | `simulation.Source` |
| S6 | Lifecycle and errors | `domain/lifecycle.go`, `domain/errors.go` | |

After a deliberate contract change, run `make samples`.

**Person A** can build the CLI and MCP server against `simulation.New()`. **Person B** can publish `testdata/artifact` and build the orchestrator against `simulation.Source`.

## License

[Apache License 2.0](LICENSE)
