---
name: herdr-workers
description: Read before delegating coding work or reviewing a worker's result.
---

Check `herdr-bots work list` first. Contact an existing worker with `hc send T "message"` if it is already doing this work.
Check `ws -C PROJECT ls` and prepare the task with `ws -C PROJECT up TASK`. If the project has no suitable Task agent, use `-agent KEY` with the worker role from `ws agent ls -json`.
Pi may ask the owner to trust the project in its terminal. No usage checks or automatic resume. If the assignment did not start, check the terminal before sending it again.
Write a spec file with the goal, scope, acceptance criteria, checks and explicit permissions. Forbid further delegation.
Neither you nor the worker may commit project changes, publish or open a PR unless the owner explicitly asks. Whoever opens a PR follows it through to readiness.
Run `herdr-bots work start -item N -cwd DIR -spec-file F`. Keep the job ID, tell the owner and end your turn.
The report arrives automatically. Check the diff, tests and PR against the criteria. Give your verdict as the final answer. Herdr posts it on the item.
Stop your worker with `herdr-bots work stop T`. Only after merge and with all work saved, run `ws -C PROJECT rm TASK`.
