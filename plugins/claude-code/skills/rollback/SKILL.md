---
name: rollback
description: Restore an earlier release with getSpin. Use when the developer asks to roll back, undo a deployment or go back to an earlier version of the live site.
---

# Roll back with getSpin

1. Call `list_releases`. Show the live release and the ones that can be restored, with their commits and dates.
2. If the developer did not say which one, suggest the previous release and ask.
3. Call `rollback_deployment`. The developer approves it in a dialog.
4. Poll `get_deployment_status` every few seconds. Say that it is restored only at `SUCCEEDED`.
5. Mention that the deployment branch still contains the newer commits, so the next deployment brings them back unless they are reverted.

If the tool returns `APPROVAL_DECLINED`, stop. Never use `destroy_project_resources` to undo a deployment.
