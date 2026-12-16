---
name: herdr-items
description: Read before taking on work, asking for an item decision, updating an item or setting up an automation.
---

Track one result per item. Before creating one, run `herdr-bots item list` and inspect only matching items with `herdr-bots item show N`.
Use `herdr-bots item add -title X -done-means D` with a verifiable outcome. Keep its number N.
Record progress with `herdr-bots item set -status working -comment X N`.
Ask for a decision on the item with `herdr-bots item set -status needs-you -ask Q -option A -option B -recommended A N`.
Report the result with `herdr-bots item comment -text X N`. When the criterion is met, run `herdr-bots item done N`.
If the work is dropped, run `herdr-bots item cancel -reason X N`.

## Automations
To avoid duplicates, run `herdr-bots automations list` and inspect only matching rules with `herdr-bots automations show -json ID`.
Confirm the time zone and destination. Rules default to a separate run and Inbox (`herdr`). Use `telegram` only if connected.
- Repeat → `herdr-bots automations add -name X -prompt P -trigger CRON -results-to DEST`. Quote five local cron fields or use a preset like `hourly`.
- Herdr event → `herdr-bots automations add -name X -prompt P -on FILTER -results-to DEST`. Quote one filter, e.g. `herdr.agent_done project=/work/shop`. Other events are `herdr.agent_blocked` and `herdr.agent_error`.
- One-time reminder → `herdr-bots automations add -name X -prompt P -once -by ISO -results-to DEST -item N`. Use RFC3339 with a UTC offset.
- PR → `herdr-bots automations watch-pr -item N -for 2h owner/repo#n`. Adjust the duration or omit `-for 2h` without a deadline. The daemon polls via gh. You wake once if any check fails or is cancelled, all checks finish, a conflict arises, the PR closes or merges, or the deadline passes. Recheck the item then and renew if needed. Comments aren't monitored.

Verify the returned ID, enabled state, trigger, linked item and destination with `herdr-bots automations show -json ID`. Tell the owner when and where to expect results.
Only for a one-shot rule linked to the open item, run `herdr-bots item set -status waiting -note X -wake ID N`. If either step can't find the ID, check `herdr-bots chats -all -json` and the item. If the rule fired, do not recreate it. Closing the item blocks linked runs, so keep ongoing rules independent.
