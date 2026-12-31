# getSpin threat model

**Status:** Reviewed by both people (contract S7), 2026-12-27.

- [x] Reviewed by Person A
- [x] Reviewed by Person B

## What we protect

1. The developer's cloud account and login.
2. The live site: what it serves, and whether it is up.
3. The developer's source code, Git history and working files.
4. Local state, which is needed to manage the infrastructure safely.
5. The developer's approval, which must mean what they saw.

## Who and what we trust

| Actor or input | Trust |
|---|---|
| The developer at a terminal or client prompt | Trusted to approve |
| getSpin core and its pinned tools | Trusted |
| AI agent | May request actions. Never trusted to approve them |
| Repository content, dependencies and build scripts | Untrusted |
| Build logs, commit messages, branch names and pull request text | Untrusted text |
| Git host and AWS APIs | Trusted for their own data over TLS |
| Other software running as the developer | Out of scope: it already has the developer's access |

## Threats and controls

"Contract" means `internal/domain` or `internal/engine` already enforces the rule. A package name means that package enforces it, with tests. Everything else is still to be built by the owner shown.

| # | Threat | Control | Where |
|---|---|---|---|
| 1 | Agent approves its own action | No operation accepts an approval as input. Unknown fields are rejected | Contract |
| 2 | Agent obtains the approval interface | `ApprovalAuthority` is never exposed as an MCP tool. Only the answer to a question of the client records an approval | `mcpserver` |
| 3 | Plan changes after approval | Approval covers a hash of every plan field | Contract |
| 4 | Approval is reused or kept for later | Single use, at most one hour. Marking it used must be atomic | Contract, B5 |
| 5 | Files change after a pull request is approved | Approval covers the diff hash, and the merge covers the head commit. A commit that a hook changed is not pushed | Contract, `pullrequest` |
| 6 | Script flag approves something risky | The flag works only for routine releases | Contract |
| 7 | Approval prompt hides or fakes content | Show the full subject. Strip control characters from untrusted text. Clients that cut long text, such as Claude Code, still show a two-line summary with every kind of risk, and where the full text is | `present`, `mcpserver`, A7 |
| 8 | Prompt injection through logs or repository text | Mark as untrusted, limit size, and keep approvals outside the agent | `mcpserver` |
| 9 | Build script steals credentials | Sandbox without host files, environment, metadata access or cloud login. Its firewall blocks private networks | `sandbox` |
| 10 | Build output escapes its directory | Path rules in the manifest. Reject symbolic links on disk | Contract, `sandbox`, `artifact` |
| 11 | Branch or remote name acts as a Git option | Names starting with `-` are rejected. Run Git without a shell | Contract, `source`, `pullrequest` |
| 12 | Secret is committed or published | Scan before publishing. Before committing, the approval request names likely secrets, and the developer decides | `artifact`, `pullrequest` |
| 13 | Deployment goes to the wrong account | Pinned account ID is checked before planning and applying | B2 |
| 14 | Artifact is altered between build and upload | Checksums are verified before upload and after | B4 |
| 15 | Two deployments collide | Local lock, plus a conditional change of the live release ID | B1, B4 |
| 16 | State is stolen or lost | Owner-only permissions, set by getSpin on every state file because OpenTofu does not, and encrypted export | B1, B8 |
| 17 | Tampered OpenTofu, provider or builder image | Pinned versions with verified checksums | A3, B3 |
| 18 | Errors leak secrets | Redact before creating an error or log line | A and B |
| 19 | A hashed file is overwritten with different content, which breaks every release that shares it | Every object is written only if it does not exist, and an existing one must match its checksum | B4 |
| 20 | The live release points to an incomplete release | The manifest is written last, and publish and rollback refuse a release without one | B4, B7 |
| 21 | An administrator's login merges past branch protection | Merge only what GitHub reports as ready, checked right before merging. A rule that changes in the moment between is not noticed | `pullrequest` |
| 22 | Another user or a website reads logs through the dashboard port | Loopback only, a random key in an owner-only file, other host names refused, and the key is sent only to a server that proves it knows it | `dashboard` |
| 23 | An agent that controls the browser approves on the dashboard | The waiting process, not the page, asks the operating system to confirm a person. The answer names the hash of the plan that was shown, and the page cannot be put in a frame | `answer`, `presence`, `dashboard` |

## Accepted risks

- An agent with unrestricted shell access can run the CLI as the developer, including `getspin approve`. The plugin blocks the obvious ways, but cannot guarantee it. The same holds for starting an MCP server of its own, and for Claude Code hooks that answer dialogs automatically. The plugin for other AI tools has no such guard.
- With `--any-project`, the agent chooses the project folder. A question in the AI tool shows the folder, and the approval counts only for the exact plan or action.
- A dependency's install script has network access and can read a package registry token supplied for installation.
- The sandbox trusts Docker Hub, Debian and npm when it creates the builder image. The Node.js base is pinned by digest for versions 22, 24 and 26 only, and Debian packages are not pinned. The finished image's digest is part of the build fingerprint.
- The configuration comes from the repository and may ask for any environment variable except AWS credentials, through `from_env` or `install_secrets`. Review it before deploying a repository you do not trust.
- Downloaded packages are kept between builds of one project, so a bad dependency can tamper with later builds of that project. Projects never share a cache.
- The secret scan knows common kinds of secrets only.
- Submodules and Git LFS files are fetched on the host with the developer's Git login, over https or ssh only.
- A build may look up names through the local resolver while the network is on, which could carry data out.
- Containers share a kernel with their host or VM. They reduce the risk from hostile code but do not remove it.
- The dashboard link contains its key. Whoever gets the link and can use this computer can read deployments and cancel a plan that waits for approval, but approve nothing. With the MCP server, the link is also in the conversation.
- The local audit record can be edited by the developer.
- Another machine with its own copy of the state is detected only when the live release differs.
