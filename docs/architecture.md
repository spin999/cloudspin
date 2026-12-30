# Architecture

getSpin is one Go program. Business rules sit in the middle and know nothing about the outside world. Everything that touches files, Git, Docker, AWS or a terminal sits at the edge.

```text
cmd/getspin          starts the program
   │
   ├── cli           commands, questions, text and JSON output
   │      └── mcpserver     the same operations as tools for an AI agent
   ├── bootstrap     chooses the implementation behind each contract
   │      └── analyzer, approval, build, sandbox, artifact, pullrequest, simulation, source, state, awscloud, infrastructure, planner and orchestrator
   │
   └── engine        what an interface can ask for, and what the engine needs
          │
        domain       types and rules, with no I/O
```

## Packages

| Package | Job | Owner |
|---|---|---|
| `domain` | Configuration, artifact, plan, approval, lifecycle and error rules | Both |
| `engine` | Interfaces and inputs shared by the CLI, MCP server and engine | Both |
| `simulation` | In-memory engine that uses the real rules, plus samples | Both |
| `bootstrap` | The only place that knows what is real or simulated | Both |
| `cli`, `terminal`, `doctor` | The `getspin` command | A |
| `dashboard` | The local page. Reads `state` in a process of its own, and passes answers on | A |
| `answer` | A private socket on which a waiting process takes the answer of the dashboard | A |
| `presence` | Asks the operating system to confirm that a person approves | A |
| `mcpserver` | Tools for an AI agent, and approval through its client | A |
| `present` | Plans and approval requests in words, for the terminal and the MCP client | A |
| `setup` | Proposes how to get a container runtime | A |
| `sandbox` | Builds a commit in a disposable container | A |
| `artifact` | Checks build output, and stores it with checksums | A |
| `build` | Joins the two: from a commit and its configuration to a stored artifact | A |
| `source` | Finds the commit to deploy, and local work that is not on the branch | A |
| `pullrequest` | Commits, pushes, opens and merges what the developer approved, through `git` and `gh` | A |
| `git` | Runs Git commands in the developer's repository | A |
| `approval` | Approvals kept in memory, for simulations and for projects without a configuration yet. `orchestrator` saves all others | Both |
| `secrets` | Recognizes secrets in text | A |
| `analyzer`, `config`, `workspace` | Reading a project and `getspin.yaml` | A |
| `command` | Running other programs without a shell | A |
| `state` | Records, approvals, plans and the lock on this machine. | B |
| `awscloud` | Everything that is specific to AWS | B |
| `infrastructure` | Runs OpenTofu | B |
| `planner` | Turns the facts about a build into a plan with a cost estimate | B |
| `publish`, `verify` | Switch the live release, and check that the site serves it | B |
| `orchestrator` | Carries out deployments, rollbacks and deletions, and recovers interrupted ones | B |

Provider-specific code stays inside `awscloud`.

## Rules

1. **Dependencies point inwards.** `internal/architecture_test.go` lists what each package may import, and fails on anything else. `domain` uses only the standard library.
2. **Accept the smallest interface that is enough**, such as `engine.ProjectAnalyzer` instead of `engine.Engine`.
3. **No global state.** `main` builds every dependency and passes it in, including the environment and the program runner. Tests replace them without patching.
4. **Everything that can wait takes a `context.Context`.** Ctrl+C cancels it. Cleanup that must still run uses `context.WithoutCancel`.
5. **Errors shown to people are `*domain.Error`**, with a stable code and a next step where there is one. Any other error is treated as unexpected: its text may contain secrets, so it appears only with `GETSPIN_DEBUG=1`.
6. **No operation takes an approval as input.** An operation that needs one returns a request. The interface asks the developer, records the answer, and calls the operation again. A test keeps approval fields and tools out of the agent's reach.
7. **Text from outside is untrusted.** Commit messages, file names, logs and project files are cleaned before display. Rendering goes through `page`, which cleans every line.
8. **Unknown is not a guess.** The analyzer asks a question or states an assumption.

## Conventions

- Distinct types for identifiers, so a plan ID cannot be passed as a release ID.
- An empty value means "none". JSON output omits it, and lists are never null.
- Validation returns every problem at once, each with its path.
- Hashes cover the RFC 8785 canonical JSON of a value. Changing a field in `domain` changes the samples, and a test then asks for `make samples`.
- Few dependencies: Cobra, a YAML parser, the official MCP SDK and `golang.org/x/term`. Add one only when writing it ourselves would be worse.
