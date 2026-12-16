---
name: standup
description: Summarize current ws tasks using local Git history and this bot's items.
---

Use the ws task list from the precheck. Flag incomplete data if the list is truncated, a task has `errors > 0` or a repository is inaccessible.
For each task, check local Git status and recent commits against the base recorded in `.ws-task.json` for each repository. Give dates, repositories and commit IDs. Date uncommitted changes as observations.
Read `herdr-bots item list -all -json` and `herdr-bots item show -json N`. Match only links with `kind=task` and `ref` equal to the task's `dir`.
Report known next steps. List only linked items with `status=done` as completed, citing their numbers and `closedAt` dates. Never infer completion from a clean worktree.
On a separate line per task, cite local PR links and evidence of review for the relevant revision. Mark each unconfirmed status or next step as unknown. Never infer absence from missing evidence.
