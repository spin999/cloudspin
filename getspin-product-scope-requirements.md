# getSpin: Product Scope & Requirements

**Document type:** Product and technical scope\
**Product:** getSpin\
**Status:** Individual-developer MVP definition, revision 14\
**Last updated:** 2026-12-27\
**Positioning:** AI-assisted, open-source, multi-cloud deployment platform

In this document, **must** marks a requirement and **should** marks a strong default that needs a reason to break. "The developer" is the person deploying. "The agent" is Claude Code or another AI client. The **deployment branch** is the branch the developer chooses to deploy; `main` is the default.

---

## 1. Product overview

getSpin deploys an application from a developer's machine to the developer's own cloud account. The developer opens a project, asks an AI agent (or runs one command) to deploy it, reviews a short plan, and gets a working HTTPS URL.

> From code to cloud, in one conversation.

It ships as three interfaces over one core runtime:

- A command-line interface (CLI), which works on its own.
- A local Model Context Protocol (MCP) server.
- A Claude Code plugin.

### How a deployment works

1. The CLI fetches the deployment branch and checks the developer's machine for uncommitted or unpushed changes.
2. If it finds local changes, it asks whether to include them. If so, it opens a pull request against the deployment branch, offers to merge it, and continues once it is merged.
3. It resolves one exact commit on the deployment branch and stops early if that commit is already live.
4. It builds that commit in its own sandbox on the developer's machine.
5. It shows a plan, and the developer approves it.
6. It checks the deployment branch once more, just before publishing.
7. It publishes the build, verifies the live site, and restores the previous release if verification fails.

There is no hosted getSpin service and no external CI/CD system in this flow. The developer owns the infrastructure and pays the cloud provider directly.

---

## 2. Goals and non-goals

### 2.1 Goals

1. Deploy an existing application without the developer learning the cloud provider's infrastructure.
2. Detect framework, build command, package manager and output directory automatically.
3. Reuse the developer's existing cloud login, and never handle permanent keys.
4. Build in an isolated sandbox that has no access to cloud credentials.
5. Always know exactly which commit is live.
6. Publish atomically, verify the result, and roll back without rebuilding.
7. Recover safely from an interrupted deployment or two deployments started at once.
8. Offer the same capabilities through the CLI and AI agents.
9. Stay extensible to more clouds, targets and team use.

### 2.2 Non-goals for the MVP

- Integration with GitHub Actions or any other CI/CD service.
- Automatic deployment when code is pushed. A deployment starts only when the developer or their agent runs getSpin.
- A hosted build farm or control plane.
- Merging pull requests without the developer's confirmation, or bypassing reviews and branch protection.
- Deploying uncommitted or unmerged code. Every release corresponds to a commit on the deployment branch.
- Remote or shared state. The MVP manages each project from one machine at a time.
- Preview or staging environments. The MVP has one environment, `production`.
- Containers, server-side rendering, databases, queues or Kubernetes.
- Organization, billing or enterprise identity features.
- Arbitrary cloud changes by an AI agent.

---

## 3. Target user and prerequisites

An individual developer who has an application in Git, has or will create a cloud account, and wants to own the resulting resources.

| Prerequisite | Requirement |
|---|---|
| Operating system | macOS or Linux. Windows through WSL2. |
| Git | A repository with a remote and a branch to deploy. Any Git host works for deployment. |
| Pull requests | A GitHub repository and an existing GitHub CLI login. On other hosts, getSpin pushes the branch and the developer opens the pull request. |
| Container runtime | Docker or a compatible runtime, used for the build sandbox. |
| Cloud login | A working AWS profile, preferably through IAM Identity Center. |
| OpenTofu | None. getSpin downloads a pinned version and verifies it before use. |

`getspin doctor` must check every prerequisite and explain how to fix each failure.

---

## 4. Interfaces

### 4.1 CLI

| Command | Purpose |
|---|---|
| `getspin setup` | Install or start the container runtime, after showing each command and asking. Never uses administrator rights. On Linux and Windows it gives instructions only. |
| `getspin doctor` | Check prerequisites. |
| `getspin init` | Analyze the project and generate `getspin.yaml`. |
| `getspin analyze` | Print the detected project specification. |
| `getspin connect aws` | Verify the login, account and region. |
| `getspin plan` | Resolve the source, build, and show the plan without changing application infrastructure. |
| `getspin deploy` | Run the full deployment flow. `--plan <plan-id>` deploys an existing plan, for example after approving it separately. |
| `getspin approve <request-id>` | Review and approve a pending action at an interactive terminal. |
| `getspin status` | Show the live release, its commit, and any deployment in progress. |
| `getspin history` | List past releases and deployments. |
| `getspin logs <deployment-id>` | Show build and deployment logs. |
| `getspin rollback [release-id]` | Restore an earlier release. |
| `getspin unlock` | Clear a stale deployment lock after checking provider state. |
| `getspin state export` | Write an encrypted backup of the project's state. |
| `getspin state import` | Restore a backup, including on a new machine. |
| `getspin destroy` | Remove the project's cloud resources. |
| `getspin dashboard` | Start the local dashboard in the background and open it. |
| `getspin dashboard stop` | Stop it. |
| `getspin mcp start` | Start the local MCP server. |

The CLI must:

- Provide JSON output, stable documented exit codes and actionable errors.
- Never print credentials or secrets.
- Support a non-interactive mode for the developer's own scripts, with the limits below.

In non-interactive mode the CLI never commits, pushes, opens or merges pull requests, or approves infrastructure changes:

| Situation | Non-interactive behaviour |
|---|---|
| Local changes found | Fail, unless `--local-changes=ignore` is given. |
| The deployment branch moved during the build | Fail and report the new commit. |
| Plan changes infrastructure | Fail and print the approval request ID to approve interactively. |
| Plan only publishes a new release | Proceed only when `--approve-release` is given. |

### 4.2 Local MCP server

The server runs over stdio and is an adapter over the core runtime. It must not contain deployment logic.

| Tool | Type | Responsibility |
|---|---|---|
| `analyze_project` | Read | Return the project specification. |
| `list_cloud_providers` | Read | Return supported providers and capabilities. |
| `check_cloud_auth` | Read | Return the authenticated account and session status. |
| `check_source` | Read | Report local changes, unpushed commits, and the deployment branch versus the live commit. |
| `create_deployment_plan` | Local write | Start a build in the sandbox and return a deployment ID to poll until the plan is ready. |
| `get_deployment_plan` | Read | Return a finished plan. |
| `open_pull_request` | Write | Commit developer-approved files to a source branch and open a pull request against the deployment branch. |
| `get_pull_request_status` | Read | Return whether the pull request is open, blocked, merged or closed. |
| `merge_pull_request` | Write | Merge a pull request that getSpin opened or updated, after developer confirmation. |
| `start_deployment` | Write | Execute an approved plan and return a deployment ID immediately. |
| `resolve_branch_move` | Write | Rebuild, publish the approved build, or cancel when the branch moved. Publishing needs approval. |
| `get_deployment_status` | Read | Return stage, progress and outcome. |
| `get_deployment_logs` | Read | Return sanitized, size-limited logs. |
| `list_releases` | Read | Return release history. |
| `rollback_deployment` | Write | Restore an earlier release. |
| `destroy_project_resources` | Destructive | Plan and execute cleanup. |

Every tool must have typed inputs, outputs and errors, validated in the runtime. Long operations must return an ID to poll instead of blocking the agent.

Cost estimates are part of the plan, not a separate tool.

### 4.3 Claude Code plugin

The plugin bundles a manifest, skills, commands, optional agents and the MCP configuration. It teaches the agent the correct workflow and contains no deployment logic. It must declare which CLI versions it supports and stop with upgrade instructions on a mismatch.

### 4.4 Human approval

An agent must not be able to approve its own plan through getSpin tools. Opening a pull request, merging it, applying a plan, rolling back and destroying resources all require confirmation from the developer.

1. **In the client:** where the MCP client supports elicitation, the runtime requests confirmation and the client shows it to the developer. Clients may cut long text, so the question starts with the action, the target and every risk, and says where the full text is.
2. **In the terminal:** otherwise the write tool returns `APPROVAL_REQUIRED` with a request ID, and the developer runs `getspin approve <request-id>`. The agent then calls the same tool again.

No MCP tool accepts an "approved" flag from the agent. Each plan approval must be:

- Bound to a hash of the saved infrastructure plan, account, region, commit and artifact checksum.
- Valid once and for a limited time (default: one hour).
- Invalidated if any bound value changes.

**Known limit:** an agent with unrestricted shell access runs as the developer and could operate the CLI directly. The plugin should ship a rule blocking agent calls to approval commands, and the documentation must state this limit plainly.

---

### 4.5 Dashboard

One page on `http://localhost:7746` shows every project on this computer: the stages of the running deployment, its log, plan and failure, plus releases and past deployments.

- `deploy`, `plan`, `rollback`, `destroy` and the MCP tool `create_deployment_plan` start it when it is not running, and give its link. Scripts do not start it. `--no-dashboard` or `GETSPIN_DASHBOARD=off` turns this off.
- It runs in its own process, so it outlives the command that started it. It ends with `getspin dashboard stop`, or after an hour in which nobody looks at it.
- It only reads the saved records. It cannot approve, start or change anything, and never takes the deployment lock. Actions may be added later, but approval stays in the terminal and the MCP client.
- It listens on this computer only. Its link contains a key, because other users of the computer can reach the port but must not see the logs.
- It loads nothing from the internet.

### 4.6 Answering from the dashboard (proposed)

**Status: parked until Person B (Asmit) confirms. Nothing here is built, and the read-only rule in 4.5 applies until then.**

Today the developer sees on the dashboard that a deployment waits, but must go back to the terminal or Claude to answer. This proposal lets them answer on the page.

**What can be answered**

| Question | On the dashboard |
|---|---|
| Approve or cancel a plan | First version |
| The branch moved: rebuild, publish the approved build or cancel (7.4) | Next |
| Merge the pull request (7.2) | Next |
| Which local files to include (7.2) | Later: the page must show the changes first |
| Roll back, destroy | Later: with a stricter confirmation, such as typing the project name |
| Setup, AWS sign-in, secrets | Never: these stay in the terminal |

**How it works**

1. The page shows the full plan: account, region, commit, every resource change, warnings and cost. Then it offers "Approve" and "Cancel".
2. The answer goes to the getSpin process that is waiting. That process still makes every check in 4.4. The dashboard itself never deploys, and never takes the deployment lock.
3. The developer can answer in any place that asks. The first answer counts, and later ones are refused with a clear message.
4. When no process waits any more, the page offers no answer and says which command to run.
5. The record names the new approval method, `dashboard`.

**Keeping agents out**

An agent that controls the browser could press "Approve", so a click alone is not enough. Cancelling needs no proof. Approving also needs one of these:

- **Confirmation by the operating system,** such as Touch ID. Preferred. The waiting process asks for it, not the page.
- **A short code shown in the terminal,** where the first is not available. It is valid once, for one plan. It must never appear in an MCP answer, a log or the saved records, because an agent could read it there.

A deployment started from Claude has no terminal to show a code in. Without confirmation by the operating system, it is still approved in Claude. The known limit in 4.4 stays: an agent with unrestricted shell access runs as the developer.

**What Person B needs to confirm**

1. `dashboard` becomes an approval method in the shared contract (S4), and the state records accept it. An older getSpin must refuse such a record clearly.
2. The approval checks of B5 accept it for the same plans as the terminal.
3. How the answer reaches the waiting process. The branch `b5-b9-deploy` saves approval requests and approvals in the project records, so there are two ways:
   - The waiting process checks the records for an approval while it asks. Simple, but the proof must then be checked before the approval is saved.
   - A private local socket in the project's state folder passes the answer on, and only the waiting process saves it. More work, but one process stays in charge of the proof.
4. Whether the first version is part of the MVP or follows it.

**To find out before building**

- Whether Claude closes its own question when the developer answers on the dashboard, or leaves it open.
- Which confirmation to use on Windows and Linux.

**Done when**

- A plan approved on the dashboard deploys, and a changed, expired or used one is refused.
- Two answers at the same time lead to exactly one result.
- A request with the dashboard key but without the proof is refused.
- A cancelled operating-system confirmation approves nothing.

## 5. Architecture

```text
Claude Code plugin
       |
       v
Local MCP server ----+      +---- CLI
                     v      v
                 getSpin core
                        |
     +------------+-----+------+----------------+
     v            v            v                v
Source manager  Build       State and      Cloud provider
(Git)           sandbox     release store  contracts
                                                |
                                        AWS | GCP | Azure
                                                |
                                                v
                                Developer-owned cloud account
```

| Core module | Responsibility |
|---|---|
| Project analyzer | Detect framework and build settings. |
| Configuration manager | Read, validate and migrate `getspin.yaml`. |
| Source manager | Inspect local changes, open pull requests with approval, resolve commits. |
| Build engine | Run builds in the sandbox. |
| Artifact manager | Validate, checksum and store build output. |
| Authentication manager | Verify cloud identity and permissions. |
| Planner | Produce the reviewable plan. |
| Approval manager | Record and verify developer approval. |
| Infrastructure engine | Run OpenTofu. |
| Orchestrator | Drive the lifecycle, locking and recovery. |
| Release manager | Publish, roll back and clean up releases. |
| Verifier | Check the live deployment. |
| State manager | Maintain and back up state and records on the developer's machine. |
| Diagnostics | Logs, redaction and error reporting. |

The core depends on provider-neutral contracts. Adapters declare their capabilities, and the core must not assume that providers behave identically.

---

## 6. Project analysis and configuration

### 6.1 Project analysis

The analyzer identifies framework, language, package manager, lock file, runtime version, build command, output directory, application type, routing style and referenced environment variables.

| Framework | MVP support |
|---|---|
| React with Vite | Yes; the reference workflow |
| Vue, Angular (client-side) | Yes |
| Static HTML/CSS/JavaScript | Yes |
| Next.js static export | Yes, when static export is configured |
| Next.js server-side rendering | No; requires container support |

The analyzer must:

- Read files deterministically, using AI only to resolve ambiguity.
- Never run project code.
- Report assumptions and never invent production settings.
- Stop with a clear explanation if the application needs a server.
- Support applications in a subdirectory of a repository.

### 6.2 Configuration file

`getspin init` generates `getspin.yaml`:

```yaml
version: 1

project:
  name: my-frontend
  root: .
  framework: vite

source:
  remote: origin
  branch: main
  local_changes: ask        # ask | ignore | fail

build:
  runtime: node@22
  install: pnpm install --frozen-lockfile
  command: pnpm build
  output: dist
  network: install_only     # install_only | full
  install_secrets: [NPM_TOKEN]   # optional, for private packages
  env:
    VITE_API_URL:
      value: https://api.example.com
    VITE_RELEASE_CHANNEL:
      from_env: RELEASE_CHANNEL

target:
  provider: aws
  account_id: "123456789012"
  region: ap-south-1
  service: s3-cloudfront
  routing: spa              # spa | multi_page

releases:
  retain: 10
```

- The file lives at the repository root. `project.root` points to the application, and commands work from any subdirectory.
- The file is validated against a versioned schema. Provider-specific options live only under `target`.
- It must be committed, because each deployment uses the version in the commit being deployed. On first setup it is therefore a local change, and getSpin offers to open and merge a pull request for it. The first deployment continues after that merge.
- If the deployed commit has no `getspin.yaml`, deployment stops with an explanation.
- `account_id` prevents accidental deployment to the wrong account. A mismatch stops the deployment.
- Secrets and credentials must never appear in it. It may name environment variables, but never AWS credentials.
- Existing configuration must not be overwritten without approval.

### 6.3 Build-time environment variables

Static frameworks embed variables such as `VITE_*` in files that anyone can download. getSpin must:

- Treat every static build variable as public, and say so during setup.
- Warn and require confirmation when a name or value looks like a secret.
- Take values from `getspin.yaml` or, with `from_env`, from the environment of the deploying machine.
- Stop before building if a declared variable has no value.
- Tell the developer that ignored files such as `.env.production` are not in the clean checkout, and offer to declare their public values.
- Include a hash of the resolved values in the build fingerprint, so changing a value triggers a new build.

---

## 7. Source control

### 7.1 Principles

- The developer chooses the deployment branch during `init` and can change it in `getspin.yaml` or for one deployment with `--branch`.
- Production always comes from an exact commit on that branch in the configured remote.
- There is one production environment. Deploying a different branch replaces the live site, and the plan must say so.
- Local changes reach the deployment branch only through a pull request. getSpin must never commit or push directly to the deployment branch.
- getSpin uses the developer's existing Git authentication, identity, hooks and commit signing. It never stores Git host tokens.
- It must never force-push, amend, reset, rebase, stash, skip hooks or run a local merge. Pull requests are merged only through the Git host.
- It must never switch branches, commit, push, or open or merge a pull request without explicit confirmation.

### 7.2 Local change check

At the start of a deployment, getSpin fetches the deployment branch and checks for staged, unstaged, untracked and unpushed changes. If it finds any, it asks:

```text
You have local changes that are not on main:

  Uncommitted   M src/App.tsx
                ? src/components/Banner.tsx
  Unpushed      a1b2c3d Fix header spacing

What would you like to do?
  1. Open a pull request to main with these changes, then deploy once it is merged
  2. Deploy main as it is, without these changes
  3. Cancel
```

The prompt names the actual deployment branch.

**If the developer chooses a pull request**, getSpin must:

1. Show the files, unpushed commits and a diff summary, and let the developer choose which uncommitted files to include.
2. Flag likely secrets, credential files and unusually large files.
3. Propose an editable commit message, source branch name, and pull request title and description.
4. Ask for one final confirmation that states every action it will take.
5. Prepare the source branch. If the developer is on the deployment branch, create and switch to a new `getspin/<short-description>` branch, which carries their changes across. If they are on another branch, use that branch.
6. Commit only the selected files, push the source branch, and open the pull request against the deployment branch.
7. Return the pull request URL and state which branch the developer is now on.

If an open pull request already exists for that source and deployment branch, update it instead of opening another. If the new branch name is taken, add a unique suffix and report it.

**Merging the pull request.** Once the pull request is open, getSpin checks whether the Git host allows it to be merged and asks:

```text
Pull request #42 is ready to merge into main.
https://github.com/owner/my-frontend/pull/42

  1. Merge it now and continue deploying
  2. I'll review and merge it myself
  3. Cancel the deployment and leave the pull request open
```

- Opening and merging are separate confirmations. Agreeing to open a pull request does not authorize merging it.
- The confirmation shows the pull request, deployment branch, merge method and exact head commit. If the head commit changes before the merge, getSpin must ask again.
- Offer the merge only for a pull request that getSpin opened or updated in this flow, and only when required checks and reviews have passed.
- If required checks are still running, wait within a time limit, then offer the merge. If a review is required or a check fails, report what is needed and leave the pull request open.
- Use a merge method the repository allows. If several are allowed, let the developer choose.
- Never use administrator override, bypass branch protection or approve the pull request.
- Do not delete the source branch unless the developer asks.
- If the merge request times out, check the pull request's actual status before retrying.

If the developer merges it themselves, the CLI may wait and continue, or they can run `deploy` again later. Nothing is built or published from the pull request while it is open.

After either kind of merge, getSpin fetches the deployment branch again and resolves its new commit, which may differ from the pull request's commit if it was squashed or rebased. Changes whose pull request has been merged must not be reported again as undeployed. Merging does not approve the deployment: the plan still needs its own approval.

**If the developer declines**, their files remain untouched, and the output states which changes are not in the release.

| Local situation | Behaviour |
|---|---|
| On the deployment branch, uncommitted or unpushed changes | Offer a pull request from a new branch. |
| On the deployment branch, behind or diverged from the remote | Same, with a warning that the pull request may have conflicts. |
| On another branch | Offer a pull request from that branch. |
| Merge or rebase in progress, or detached HEAD | Explain. Offer to deploy the remote branch as is, or cancel. |
| A hook rejects the commit | Stop, show the hook output, and state the current branch. |
| Push is rejected | Stop. State that the commit exists only locally, and explain the next step. |
| Branch is pushed but the pull request cannot be created | Stop. Report the pushed branch and how to open the pull request manually. |
| Pull request has conflicts, failed checks or missing reviews | Report what blocks it. Do not offer to merge or bypass it. |
| Developer lacks permission to merge | Report it and leave the pull request open. |
| Pull request is closed without merging | Report it. Offer to deploy the branch without those changes. |
| Remote unreachable or deployment branch missing | Stop. Never fall back to a local or stale commit. |

### 7.3 Choosing the commit

1. Resolve the remote deployment branch to an exact commit SHA.
2. Compute the **build fingerprint** from the SHA, resolved build settings, build variable values and sandbox image digest.
3. Compare it with the live release.
4. If the fingerprints match and the infrastructure needs no change, report "already live" and stop.
5. If a retained release has the same fingerprint, reuse its verified artifact instead of rebuilding.
6. Otherwise, build that exact commit.

### 7.4 Final check before publishing

Immediately before publishing, getSpin fetches the deployment branch again. If it has moved since the build, it asks:

```text
main has 2 new commits since this build started.
  1. Rebuild with the latest main (recommended)
  2. Publish the build I already approved
  3. Cancel
```

Rebuilding produces a new plan and needs new approval. Whatever the choice, the release is recorded against the commit that was actually built.

It also reports any local changes made since the first check. These are never included in the build already produced.

---

## 8. Build sandbox

The CLI creates the build in its own sandbox: a disposable container on the developer's machine. The project's working directory and the developer's `node_modules` are not used.

### 8.1 Build process

1. Create a clean checkout of the resolved commit in a temporary directory, including submodules and Git LFS files when used.
2. Start a container from a getSpin builder image pinned by digest.
3. Install dependencies from the lock file, with network access.
4. Run the build command, without network access by default.
5. Copy out only the configured output directory.
6. Validate, checksum and store the artifact.
7. Delete the container and temporary checkout.

### 8.2 Isolation requirements

- Run as a non-root user, with no added privileges and no access to the container runtime socket.
- Mount only the temporary checkout and dedicated caches. Never mount the home directory, SSH keys, cloud configuration or Git credentials.
- Pass only declared build variables, not the host environment.
- Block access to cloud metadata endpoints.
- Apply CPU, memory, process, disk and time limits.
- Provide private package registry tokens, named in `build.install_secrets`, only during dependency installation, and keep them out of layers, caches, logs and artifacts. Install scripts can read such a token, so it should be read-only.
- Allow `network: full` only as an explicit setting shown in the plan.
- If the sandbox is unavailable, stop with setup instructions. Never fall back to building directly on the host.

Containers reduce risk but share a kernel with their host or VM. The documentation must not claim that they safely contain deliberately hostile code.

### 8.3 Artifact requirements

- The output directory must exist, contain files, and include an entry page.
- Reject symbolic links or paths that escape the output directory.
- Scan for likely secrets, and stop when one is found. Leave source map files and repository files such as `getspin.yaml` out of the artifact, and list them. Warn about source maps inside other files.
- Record a manifest with each file's path, size, checksum and content type, and whether the file's name contains a content hash.
- Store the artifact with its commit SHA and build fingerprint.

---

## 9. State and reliability

### 9.1 Where state lives

State is kept on the developer's laptop, so no extra cloud resources are needed to store it.

| Data | Location |
|---|---|
| OpenTofu state | Laptop |
| Release, deployment and audit records | Laptop (SQLite) |
| Deployment lock | Laptop |
| Build logs and saved plans | Laptop |
| Release files, release manifests and live release ID | Developer's cloud account, because the website is served from them. Files with content hashes in their names are shared between releases (section 11.3) |
| Project configuration | `getspin.yaml` in Git |

Local data lives in a getSpin directory in the developer's home folder, outside the repository, with a separate area for each project, cloud account and environment. It must be readable only by the developer. Saved plans can contain sensitive values and must be deleted after use or expiry.

### 9.2 Protecting and moving state

This state is not a cache. Losing it does not take the website down, but getSpin can no longer safely update or destroy its infrastructure.

- Write state atomically, and keep previous versions locally before every infrastructure change.
- Provide `state export` and `state import` for encrypted backups containing OpenTofu state and records. The passphrase is never stored in the backup or repository.
- Recommend an export after the first deployment and after each infrastructure change, and show in `status` when the backup is missing or out of date.
- Refuse to write a backup inside the Git repository.
- Explain that a backup on the same disk does not protect against losing the laptop.
- On import, compare the backup with the real cloud resources and report differences before allowing changes.
- When a project moves to a new machine, warn that the old machine must stop managing it.

**Missing state.** Before creating infrastructure, getSpin must look for existing resources tagged for the same project. If it finds them without matching local state, it must stop, list them, and ask the developer to import a backup. It must never create a duplicate set. Without a backup, the MVP provides the resource list and manual recovery instructions; automatic recovery is not included.

### 9.3 Deployment lock

- One deployment, rollback or destroy may run per project and environment on the machine. OpenTofu's own state locking stays enabled as well.
- The lock records the process, deployment ID and start time. A second deployment stops and reports it.
- A lock left by a stopped process may be cleared only after checking the actual provider state.
- A local lock cannot see other machines. Before publishing, getSpin must therefore check that the live release ID in the cloud matches its local record, and change it with a conditional write. On a mismatch it stops and explains that another machine may have deployed.

This check prevents silently overwriting another machine's release. It does not make managing one project from several machines safe, which remains unsupported in the MVP.

### 9.4 Deployment lifecycle

```text
CHECKING_SOURCE -> BUILDING -> PLANNED -> APPROVED -> PROVISIONING
                -> UPLOADING -> PUBLISHING -> VERIFYING -> SUCCEEDED
```

If the deployment branch moved during the build, the deployment pauses in `AWAITING_DECISION` between uploading and publishing. Once publishing starts, a deployment can no longer be cancelled, only completed or reverted. `internal/domain` defines every allowed transition.

Cloud identity and permissions are checked before building, so a login problem does not waste a build. Building happens before provisioning, so a broken build creates no cloud resources.

| Other outcome | Meaning |
|---|---|
| `AWAITING_MERGE` | A pull request is open and has not been merged. Nothing has been built; deployment starts again from the source check after the merge. |
| `NO_CHANGE` | The commit is already live. |
| `CANCELLED` | The developer stopped before publishing. |
| `FAILED` | A stage failed; the previous release is still live, if there was one. |
| `REVERTED` | Verification failed and the previous release was restored. |
| `NEEDS_ATTENTION` | The outcome is unknown or automatic recovery failed. |

### 9.5 Failure handling

| Failure | Required behaviour |
|---|---|
| Build fails | Stop. Nothing in the cloud changes. |
| Cloud session expires | Pause, ask the developer to log in, then resume from the last safe stage. |
| Provisioning partly fails | Keep the state, report what exists, and produce a new plan on retry. |
| Upload is interrupted | Resume using checksums: objects that already match are kept, and nothing is overwritten. The live site is unaffected. |
| Publish request times out or fails | Read the actual live pointer before deciding what happened. If it is the new release, publishing succeeded. If it is neither the new nor the expected release, stop as in section 9.3. Otherwise retry. |
| Verification fails | Restore the previous release and verify it. |
| First deployment fails verification | Mark it failed, keep the resources, and offer retry or destroy. |
| Machine shuts down mid-deployment | On the next run, reconcile with provider state, then resume or clean up. |
| Laptop is lost or state is deleted | The site stays up. Restore from a backup, following section 9.2. |
| Infrastructure was changed outside getSpin | Show the drift in the plan. Never overwrite it silently. |

### 9.6 Deployment records

Each record contains the deployment and release IDs, project, environment, cloud account and region, repository, branch, commit SHA, previous live release, build fingerprint, artifact checksum, plan hash, approval method and time, CLI, module and OpenTofu versions, stage timestamps, outcome and verification result.

It also contains the pull request URL when local changes were included. The local record of the last successful release advances only after verification succeeds.

---

## 10. Planning and infrastructure

### 10.1 The plan

The plan is shown before any application infrastructure changes and contains:

- Account, region, project and environment.
- Branch and commit to deploy, commits since the live release, and local changes not included.
- Resources to create, update, replace or delete.
- Destructive operations, highlighted separately.
- Required permissions and any that appear to be missing.
- Build summary, including network mode and artifact size.
- A cost estimate, with its assumptions, or a statement that none is available.

If only a new release is being published, the plan should be a short summary with one confirmation.

### 10.2 OpenTofu

- Modules must be versioned, provider-specific and shipped with the CLI.
- getSpin applies the exact saved plan that was approved.
- The OpenTofu binary and provider versions are pinned and verified.
- Managed resources are tagged with project, environment and `managed-by: getspin`.
- Existing resources that getSpin did not create must never be adopted or changed implicitly.
- OpenTofu manages infrastructure only. Uploading files and switching releases are release operations and must not appear as infrastructure drift.

### 10.3 Destroy

`destroy` shows every resource and release that will be removed and requires the developer to type the project name. It deletes only resources recorded in state, including every release, its manifest and the shared files of section 11.3. Local state is archived after a successful destroy, and the audit record is kept.

---

## 11. AWS static hosting

This is the only cloud target in the MVP.

### 11.1 Resources

```text
Visitor --HTTPS--> CloudFront --> CloudFront Function --> S3 (private)
                                        |
                                        v
                                CloudFront KeyValueStore
                                (live release ID)
```

- A private S3 bucket with blocked public access and encryption, readable only by its CloudFront distribution through origin access control.
- A CloudFront distribution with HTTPS redirect, compression and security headers.
- A CloudFront Function that maps each request to the live release and handles routing.
- A CloudFront KeyValueStore holding only the live release ID. Its version check covers the whole store, so any other key would weaken the conditional write in section 11.2.

The CloudFront domain provides HTTPS immediately. Its default certificate fixes the minimum TLS version at 1.0; a modern minimum TLS policy needs the certificate of a custom domain (section 11.7). Access logs and a web application firewall are optional because they add cost.

### 11.2 Publishing

1. Upload files with content hashes in their names to `shared/<path>`, and every other file to a new `releases/<release-id>/` directory. Every object is written only if it does not exist yet. If it exists with the same checksum it is kept; if it exists with a different checksum, publishing stops. Existing releases and shared files are never modified.
2. Verify that every uploaded object matches the manifest.
3. Write the release manifest to `manifests/<release-id>.json`, last. A release without a manifest is incomplete and must never become live.
4. Change the live release ID with a conditional write. This single change publishes the release.
5. Verify through the public URL.

CloudFront locations take a short time to see the change, so visitors can briefly receive either release. In the phase 0 prototype this took 18 to 56 seconds. Each response must come from a complete release.

### 11.3 Caching and open browser tabs

- Entry pages are revalidated by browsers on each visit.
- Files with content hashes in their names are cached long-term.
- The release directory is part of the CDN cache key, so publishing and rollback need no cache invalidation.
- A browser tab opened before a deployment may still request older hashed files. These live in `shared/<path>`, and the CloudFront Function sends every hashed path there, so they stay available for as long as any retained release lists them. A file whose name contains a content hash never changes content, so one copy serves every release.
- The function must decide which paths are hashed exactly as the artifact manifest does (section 8.3). The rule is generated from one source for the project's framework, never copied by hand.
- An old tab receives only its hashed files from its own release. Other files, such as those from `public/`, come from the live release.

### 11.4 Routing

- `spa`: page paths return the entry page; missing files with an extension return 404.
- `multi_page`: directory paths return that directory's index page; missing pages return 404.

### 11.5 Verification

getSpin verifies through the public URL that the site responds over HTTPS, the served release ID is the expected one, the entry page and its main assets load with the correct content types, and routing works. It polls until the expected release is served consistently, within a time limit, because propagation takes up to about a minute. Verification runs from the developer's machine and does not prove availability in every region.

### 11.6 Permissions

| Permission set | Used for |
|---|---|
| Setup | Creating, changing or destroying infrastructure |
| Release | Uploading, publishing, verifying and rolling back |

Both sets must be documented as least-privilege policies. Routine deployments must work with the release set plus read access for planning. Permission checks before provisioning are best effort, because AWS cannot always predict the result.

### 11.7 Custom domains

Custom domains follow the MVP. They require proof of domain ownership, a certificate and DNS changes. getSpin must show DNS changes in the plan and never alter records it did not create without approval.

---

## 12. Rollback and retention

- Rollback restores a retained, previously verified release by changing the live release ID. It does not rebuild, change Git or change infrastructure. A release without a manifest in the cloud cannot be restored.
- The default target is the previous successful release. The developer may choose any retained one.
- Rollback requires confirmation, takes the deployment lock, and is verified and recorded like a deployment.
- The release being replaced is marked `rolled_back`.
- If the deployment branch still points to a rolled-back commit, the next `deploy` must warn that this commit was rolled back and require explicit confirmation. A newer commit deploys normally.
- `status` must show when the live release is older than the deployment branch because of a rollback.
- The newest 10 successful releases are kept by default. The live release and its predecessor are never deleted.
- Cleanup runs only after a successful deployment. A cleanup failure does not fail the deployment.
- Cleanup deletes a shared file only when no retained release's manifest lists it, and holds the deployment lock, because a publish may reuse a shared file that no retained release lists yet.

---

## 13. Security

| Risk | Required control |
|---|---|
| Stolen cloud credentials | Use the developer's existing short-lived login. Never request, store or log keys. Warn when a profile uses permanent keys. |
| Malicious dependency or build script | Sandbox without cloud credentials, host files or host environment. |
| Agent exceeds its authority | Typed tools, runtime validation, and human approval bound to the exact plan. |
| Prompt injection through project files or logs | Treat repository content and logs as untrusted data. They can never satisfy an approval. |
| Secret committed or published | Scan before committing and before publishing. |
| Local state exposed or lost | Owner-only file permissions, storage outside the repository, and encrypted backups. |
| Unreviewed code reaches production | Local changes go through a pull request. Merging needs the developer's confirmation, and branch protection is never bypassed. |
| Wrong account or resource | Check the pinned account ID, resource tags and recorded state. |
| Tampered tools | Pin and verify OpenTofu, providers and builder images. Sign CLI releases. |
| Path traversal | Resolve and validate every path against its allowed root. |
| Leaked logs | Redact known secret values and common credential patterns. |
| Disputed changes | Record every cloud-changing operation. The developer can modify this record, so it is not tamper-proof. |

getSpin must not send telemetry unless the developer opts in.

---

## 14. Quality requirements

The numbers below are initial targets to validate during Phase 2.

| Area | Target |
|---|---|
| "Already live" check | Under 10 seconds |
| Rollback, including verification | Under 2 minutes |
| Repeat deployment, excluding build time | Under 3 minutes for a 50 MB site |
| Publishing downtime | None |
| Repeat deployment with unchanged infrastructure | Zero resource changes |
| Recovery on a new machine | Full control from repository, cloud login and a current state backup |

First-time provisioning depends on CloudFront and must show progress instead of promising a duration.

### Test requirements

- Unit tests for analysis, configuration, source decisions and lifecycle transitions.
- Tests against real temporary Git repositories for every situation in section 7.2.
- Sandbox tests proving that host files, credentials and blocked networks are unreachable.
- Contract tests that every provider adapter must pass.
- End-to-end tests in a dedicated AWS account, including destroy.
- Fault tests that interrupt each lifecycle stage and confirm safe recovery.
- Concurrency tests with two simultaneous deployments, and with a release changed by another machine.
- State tests covering export, import on a new machine, missing state and corrupted state.
- Pull request tests covering merge, squash, rebase, conflict, closure, pending checks, required reviews, a changed head commit and permission failure.

---

## 15. Technology and repository structure

| Area | Choice |
|---|---|
| Language | Go, built as a single program that needs no language runtime |
| Agent interface | Official MCP Go SDK |
| Validation | Go types with explicit rules, and strict parsing of `getspin.yaml` |
| Infrastructure | OpenTofu with a local state file and locking |
| AWS integration | AWS SDK for Go v2 |
| Local records | SQLite |
| CLI framework | Cobra |
| Tests | Go's test tool with the race detector, and Staticcheck |
| Pull requests | GitHub through the developer's GitHub CLI login |
| Build sandbox | Docker-compatible container runtime |

```text
getspin/
├── cmd/getspin/              # Starts the program
├── internal/
│   ├── domain/               # Types and rules, no I/O
│   ├── engine/               # Contracts between interfaces and engine
│   ├── bootstrap/            # Chooses real, unfinished or simulated parts
│   ├── simulation/           # In-memory engine and samples
│   ├── cli/  terminal/  doctor/
│   ├── analyzer/  config/  workspace/  command/
│   ├── setup/  sandbox/                  # Container runtime, build sandbox and its image
│   ├── build/  artifact/  secrets/       # From a commit to a checked, stored artifact
│   ├── source/                           # Commit to deploy and local changes
│   ├── pullrequest/  git/  approval/     # Pull requests, Git commands, approvals in memory
│   ├── mcpserver/  present/              # Tools for AI agents, approval texts
│   ├── dashboard/                        # Local page with stages, logs and releases
│   ├── state/  planner/  orchestrator/   # Planned: B1, B5, B6
│   └── awscloud/  infrastructure/        # Planned: B2 to B4
├── .claude-plugin/           # Lets Claude Code install the plugin from this repository
├── plugins/claude-code/      # Claude Code plugin
├── prototype/aws-release/    # Phase 0 AWS prototype; findings in docs/aws-prototype.md
├── testdata/                 # Samples both people build against
└── docs/
```

`docs/architecture.md` has the dependency and coding rules. A test enforces which packages may import which.

---

## 16. MVP acceptance criteria

The MVP is complete when an individual developer can:

**Set up**

1. Install the CLI and Claude Code plugin, and pass `getspin doctor`.
2. Open a React/Vite project and have its settings detected.
3. Connect an AWS account without creating a permanent access key.

**Deploy**

4. Ask Claude to deploy and approve a plan that Claude cannot approve through getSpin tools.
5. Be asked what to do with uncommitted or unpushed changes, with nothing committed, pushed or opened without confirmation.
6. Open a pull request with selected changes against the chosen deployment branch, confirm its merge through getSpin or merge it themselves, and continue deploying; or deploy the branch without them.
7. Have the exact commit built in a sandbox that cannot read cloud credentials.
8. Be told if the deployment branch changed during the build, before anything is published.
9. Receive a working, verified HTTPS URL.

**Operate**

10. Re-run a deployment and see "already live", with no duplicate resources.
11. See which commit is live, along with history and logs.
12. Roll back without rebuilding, and be warned before redeploying the rolled-back commit.
13. Have a release that fails verification replaced automatically by the previous one.
14. Have a second simultaneous deployment refused safely.
15. Export state and continue from a different machine, and be stopped from creating duplicates when state is missing.
16. Remove all project resources with `getspin destroy`.

All of this must work without a hosted getSpin service or external CI/CD.

---

## 17. Roadmap

| Phase | Scope | Complete when |
|---|---|---|
| 0. Contracts | Schemas, provider contracts, lifecycle, state layout, approval model, threat model | Contracts are reviewed, and a prototype proves release switching on AWS and local state recovery |
| 1. Local foundation | CLI, `doctor`, analyzer, configuration, source checks, pull requests, build sandbox | Any supported project builds from an exact commit |
| 2. AWS deployment | Local state and backup, planning, approval, provisioning, publishing, verification, rollback, recovery, destroy | CLI meets the non-agent acceptance criteria |
| 3. Claude Code | MCP server, plugin, approval through the client | All acceptance criteria pass |
| 4. Release readiness | Fault and security testing, documentation, signed releases | **MVP: first public open-source release** |
| 5. Custom domains | Certificates and DNS | A custom domain can be added safely |
| 6. Multi-cloud | GCP and Azure static hosting | Adapters pass the contract tests |
| 7. Containers | ECS Fargate, Cloud Run, Azure Container Apps, runtime secrets, health checks | A server application deploys and rolls back |

Candidate static targets for Phase 6 are Cloud Storage with an HTTPS load balancer and CDN on GCP, and Azure Static Web Apps or Blob Storage with a CDN on Azure.

### Work split for two people

This split covers the MVP (phases 0 to 4). Person A takes the developer's code to a verified build. Person B takes that build to a live site. After phase 0, both work in parallel, so parts of phases 1 to 3 overlap.

**Shared contracts (phase 0, done together)**

| ID | Contract | Done when |
|---|---|---|
| S1 | `getspin.yaml` schema and project specification | Valid and invalid examples pass schema tests |
| S2 | Build artifact: files, manifest, commit SHA and build fingerprint | A sample artifact is committed to the repository |
| S3 | Core functions called by the CLI and MCP server | Typed interfaces and a fake core exist |
| S4 | Plan and approval format | A sample plan and approval are committed |
| S5 | Source check functions called by the orchestrator | Typed interface and a fake exist, including the final check before publishing |
| S6 | Lifecycle stages and error codes | Allowed transitions are defined and tested |
| S7 | Threat model | Both people have reviewed it |

The contracts are implemented in `internal/domain` and `internal/engine`, and the threat model is in `docs/threat-model.md`. Phase 0 also needs both people's review, the provider contracts, the local state layout and the AWS prototype.

**Person A: code, build and interfaces**

| ID | Task | Sections | Done when |
|---|---|---|---|
| A1 | CLI foundation and `doctor` | 3, 4.1 | Commands run against the fake core with JSON output and stable exit codes |
| A2 | Project analyzer and configuration | 6 | Every supported framework is detected without running project code |
| A3 | Build sandbox and builder image | 8.1, 8.2 | An exact commit builds, and isolation tests pass |
| A4 | Artifact checks, secret scan and checksums | 8.3 | Real builds produce artifacts matching S2 |
| A5 | Local change checks and commit resolution | 7.1 to 7.4 | Every situation in section 7.2 not involving a pull request passes its test |
| A6 | Opening and merging pull requests | 7.2 | All pull request tests in section 14 pass |
| A7 | Terminal approval prompts | 4.4 | Prompts show the exact plan and return the developer's answer |
| A8 | MCP server, Claude Code plugin and in-client approval | 4.2 to 4.4 | Claude can run the full flow but cannot approve through getSpin tools |
| A9 | Local dashboard | 4.5 | Every stage, log line and outcome of a deployment shows up on the page, and other users cannot read it |

**Person B: cloud, state and releases**

| ID | Task | Sections | Done when |
|---|---|---|---|
| B1 | Local state, records and deployment lock | 9.1, 9.3, 9.6 | State survives interruption, and a second deployment is refused |
| B2 | AWS login, account and permission checks | 11.6 | Wrong accounts and expired sessions stop with clear errors |
| B3 | OpenTofu runner and AWS modules | 10.2, 11.1 | Infrastructure is created, and a repeat run changes nothing |
| B4 | Upload, publish, verify and automatic restore | 11.2 to 11.5 | The sample artifact goes live, and a failed check restores the previous release |
| B5 | Deployment plan, cost estimate and approval checks | 4.4, 10.1 | Changed, reused or expired approvals are rejected |
| B6 | Orchestrator and failure recovery | 9.4, 9.5 | Interrupting any stage leads to safe recovery |
| B7 | Rollback and release cleanup | 12 | Rollback works without rebuilding, and protected releases are kept |
| B8 | State export, import and missing-state detection | 9.2 | A project moves to a new machine, and duplicates are prevented |
| B9 | `destroy` | 10.3 | Only recorded resources are removed |

**Order of work**

| Step | Person A | Person B | Roadmap phase |
|---|---|---|---|
| 1 | Together: S1 to S7 | Together: S1 to S7; B leads the AWS and state prototype | 0 |
| 2 | A1, A2 | B1, B2 | 1 and 2 |
| 3 | A3, A4 | B3, B4 | 1 and 2 |
| 4 | A5, A6, A7 | B5, B6, B7 | 1 and 2 |
| 5 | Together: first full deployment through the CLI | Together: first full deployment through the CLI | 2 |
| 6 | A8 | B8, B9, and remaining recovery work from B6 | 2 and 3 |
| 7 | Together: end-to-end, security and release testing | Together: end-to-end, security and release testing | 4 |

**Handoffs**

| Handoff | Stand-in until ready | Real version needed by |
|---|---|---|
| Build artifact, A4 to B4 | Sample artifact from S2 | End of step 3 |
| Plan and approval checks, B5 to A7 | Sample plan from S4 | Step 5 |
| Source checks, A5 to B6 | Fake from S5 | Step 5 |

**Working rules**

- Shared contracts live in `internal/domain` and `internal/engine`. Both people review every change to them, and to `simulation` and `bootstrap`.
- Person A owns the CLI, analyzer, configuration, sandbox, artifact, source, pull request and MCP packages, plus `plugins` and `images`. Person B owns `state`, `planner`, `orchestrator`, `awscloud` and `infrastructure`.
- Each person writes the tests and documentation for their own tasks, and reviews the other's security-sensitive code.
- Test real artifacts from A4 with B4 as soon as they exist, without waiting for step 5.
- If Person B falls behind, B8 or B9 moves to Person A.

### Future team and enterprise use

Possible later capabilities include remote shared state, shared projects, SSO, role-based access, approval workflows, policy enforcement, remote build workers and central audit. None are in the MVP. The deployment engine may be shared later, but individual and team identity, authorization and state ownership must stay separate.

---

## 18. Decisions

### Set by the product owner

1. getSpin does not use GitHub Actions for CI/CD.
2. The CLI creates builds in its own sandbox environment.
3. The sandbox runs on the developer's machine.
4. getSpin checks the deployment branch for changes before publishing a new build.
5. It checks for uncommitted local changes and asks whether to include them.
6. Included changes go through a pull request against the branch the developer wants to deploy, not a direct push.
7. State is kept on the developer's laptop.
8. getSpin offers to merge the pull request when the developer confirms.
9. The product is named getSpin. The command, configuration file and packages use lowercase `getspin`.
10. getSpin is written in Go.

### Proposed, open to change

| Decision | Reason | Trade-off |
|---|---|---|
| The sandbox uses a Docker-compatible container | Widely available isolation | Requires a container runtime |
| Encrypted state export and import | Local state has no other protection against laptop loss | The developer must keep backups somewhere safe |
| Merging has its own confirmation and respects branch protection | Prevents accidental or unreviewed merges | One more prompt; required reviews still pause deployment |
| Automatic pull requests on GitHub first | One integration to make reliable | Other hosts need a manual step |
| Build before provisioning | A broken build creates no resources | The developer waits for the build before seeing the plan |
| No pushes trigger a deployment | Follows from removing external CI/CD | Each deployment must be started by the developer |
| Releases switch through a pointer | Atomic publishing and fast rollback | Adds a CloudFront Function and KeyValueStore |
| Answering from the dashboard (4.6). Parked, waiting for Person B | The developer can approve where they see the plan | A new approval method, and proof that a person approved |
| AWS static hosting only in the MVP | One complete, reliable workflow first | GCP and Azure users wait |

### Open questions

- Which open-source license and contribution model to adopt.
- Which container runtimes to support officially besides Docker.
- How to source pricing data for estimates.
- Whether to add an operating-system confirmation, such as Touch ID, for approvals. The proposal in 4.6 depends on it.

---

## 19. Definition of success

A developer can take an existing application, connect their own cloud account, approve a small plan, and get a verified deployment from one request. They can always tell which commit is live, return to the previous release, and recover from a failed deployment without cloud expertise.

**getSpin: Your code. Your cloud. One deployment workflow.**
