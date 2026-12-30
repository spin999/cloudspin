# getSpin for Claude Code

Lets Claude deploy your project to your own AWS account with [getSpin](../../README.md). Claude can prepare everything, and you approve each change.

## Install

1. [Install](../../README.md#install) the `getspin` command, and run `getspin doctor` in your project.
2. In Claude Code:

```text
/plugin marketplace add spin999/cloudspin
/plugin install getspin@getspin
```

Then ask Claude to deploy, or use `/getspin:deploy` and `/getspin:rollback`.

This plugin needs a `getspin` with plugin API 1. If the versions do not fit, the tools are switched off, and Claude tells you what to update.

## What needs your approval

Opening a pull request, merging it, deploying, publishing after the branch moved, rolling back and deleting resources. Claude Code shows a dialog with the full details, and no tool lets Claude give the answer. On a Mac, you can also approve a plan on the dashboard, with Touch ID or your password. The dialog in Claude stays open then: close it with any answer, because the first one counts.

## Watch it

Claude gives you a link to the local dashboard when a deployment begins. `getspin dashboard stop` ends it.

## Known limit

Claude runs commands with your rights. The plugin blocks shell commands that would approve an action for you, but it cannot recognize every way to do that. Hooks that answer MCP dialogs automatically (`Elicitation`) also answer these. Do not set one up for getSpin, and review commands before you allow them.
