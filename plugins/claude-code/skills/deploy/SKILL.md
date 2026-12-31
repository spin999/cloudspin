---
name: deploy
description: Deploy this project to the developer's own AWS account with getSpin, or check what is live. Use when the developer asks to deploy, publish, ship or release the site, or asks about the state of a deployment.
---

# Deploy with getSpin

Use the getSpin MCP tools. Do not use the AWS CLI, OpenTofu or `git push` to deploy.

If the tools are missing, run `getspin --version`:
- Not found: tell the developer that getSpin is not installed, and stop.
- Found: ask them to check that the getSpin MCP server is running, for example with `/mcp` in Claude Code, and stop.

If the tools ask for `projectDir`, give the absolute path of the project folder that the developer has open. Never use another project unless they ask for it.

## Steps

1. **Check the source** with `check_source`.
   - `CONFIG_MISSING`: ask the developer to run `getspin init` in their own terminal. It asks them questions.
   - Local changes or unpushed commits: list them and ask what to do. Do not decide this yourself.
     - **Include them:** agree on the files, commit message and title, then call `open_pull_request`. Poll `get_pull_request_status` until `mergeability` is `ready`, and ask whether to merge now. Only then call `merge_pull_request`.
     - **Leave them out:** set `ignoreLocalChanges` in the next step.
   - If the pull request is blocked, say why, give its link, and stop. The developer continues on GitHub.
2. **Plan** with `create_deployment_plan`, then poll `get_deployment_status` every few seconds.
   - `PLANNED`: read the plan with `get_deployment_plan`.
   - `NO_CHANGE`: this commit is already live. Say so and stop.
   - `FAILED`: read `get_deployment_logs` and explain the cause.
3. **Summarize the plan**: commit, account and region, resources to create, change or delete, cost, and every warning. Point out anything that is deleted or replaced.
4. **Start** with `start_deployment`. The developer approves it in a dialog. Then poll the status.
   - `AWAITING_DECISION`: the branch got new commits. Show them, ask whether to rebuild, publish the approved build or cancel, and call `resolve_branch_move`. After a rebuild, this deployment ends as `CANCELLED`, and that is expected: continue at step 2 with a new plan.
5. **Report the outcome.** Say that it is live only at `SUCCEEDED`, and give the URL. `REVERTED` means that the check failed and the previous release is live again. `NEEDS_ATTENTION` means that the outcome is unknown: say so, and ask the developer to run `getspin unlock` in their own terminal. It checks AWS and settles the deployment. `OUTCOME_UNKNOWN` from a tool means the same for an earlier deployment.

## Approval

- `APPROVAL_DECLINED`: stop and ask what they want instead. Do not call the tool again on your own.
- `APPROVAL_REQUIRED`: ask the developer to run the `getspin approve` command from the message in their own terminal, or to approve on the dashboard if the message offers it. Wait until they say that they did, then call the same tool again.
- Never run approval commands, answer for the developer, or suggest turning approvals off.
