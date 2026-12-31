# getSpin for other AI tools

One plugin in the open [Agent Plugins](https://github.com/agentplugins/agent-plugins-spec) format, for tools other than Claude Code. Claude Code has [its own](../claude-code/README.md).

**Status:** Made from the documentation of these tools, and not tried in them yet.

## Install

First [install](../../README.md#install) the `getspin` command, and run `getspin doctor` in your project. Then:

| Tool | How |
|---|---|
| GitHub Copilot CLI | `copilot plugin marketplace add spin999/cloudspin`, then `copilot plugin install getspin@getspin` |
| VS Code | Run "Chat: Install Plugin from Source" and give this repository |
| Codex | `codex plugin marketplace add spin999/cloudspin`, then install getspin from `/plugins` |
| Antigravity CLI | In a copy of this repository: `agy plugin install ./plugins/agents` |
| Cursor | Add this repository as a marketplace |

Any other tool with MCP support can start the server itself: `getspin mcp start --project <folder>`, or `getspin mcp start --any-project` when it cannot fill in the folder.

## What is different from Claude Code

- **The project:** these tools do not tell a plugin which project is open. The agent names the folder in every call, and you see it in every approval in the tool. Check it.
- **Approval:** a tool that can show questions of an MCP server asks you there. Otherwise the agent gives you a `getspin approve` command for your own terminal. On a Mac, you can also approve a plan on the dashboard.
- **No guard:** in Claude Code, a hook blocks shell commands that would approve an action for you. The common format has no hooks. Do not let the agent run `getspin approve`, and do not allow all shell commands automatically.
