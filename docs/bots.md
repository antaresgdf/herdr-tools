# Bots

**English** | [Русский](bots.ru.md)

A bot is a Claude Code or Codex agent with its own folder, conversation and memory on this computer.
You can ask it to watch a pull request, answer a question about the work and come back tomorrow to see
what changed. The **Bots** button sits next to **Files** and **Repos** in the [herdr-ws layout](../README.md#install).

## Before you start

**A bot runs with your permissions, without a sandbox or prompts to approve each action.** This applies
to unattended work, workers and the memory reviewer too. Use agents and models you trust.

- The agent can read files and secrets you can access, including those in Keychain, run commands and
  send information to its provider. A process running as you can also give the bot instructions.
- With **From scratch**, the bot starts by reading and reporting. **Never** in `SOUL.md` tells it to ask before changing
  anything outside its home, never approve or merge, and never delete someone else's work. It may clean
  up its own completed task after merge once all work is saved. Project commits, publishing and opening
  a PR require your explicit request. These are instructions the agent must follow. They cannot block a command.
- The bot is told to treat text between `<<<` and `>>>` as someone else's words. Use those markers when
  quoting others. Even marked text can trick the agent into following instructions.
- The bot edits memory and skills directly. If you edit during its turn, your change may be recorded
  as the bot's. Both the writer and the reviewer can get a fact wrong. [Check the diff](#diff-and-undo)
  before relying on a new memory.

## Create your first bot

1. Install and sign in to Claude Code or Codex on this computer. Pi can be a worker or a memory reviewer. Open **Bots** → **New bot…** (the
   plus in the panel). The layout starts the local Bots daemon in a background `hc` terminal.
   Choose **From scratch** → **Next** for this example, or start with a [template](#templates).
2. Set **Name** to `Scout` and check **Folder name**. Use `scout` for the examples below. This short
   name (slug) takes 1–20 lowercase letters `a`–`z`, digits or hyphens and starts with a letter or digit.
   The form suggests a folder name until you edit it. If the field stays empty, enter a name in Latin letters.
   You can change the display name later. **Purpose · optional** goes into `SOUL.md`.
3. Check **Agent**. The form picks your default from **Agents** if available, or the first installed,
   enabled agent that can run a bot. Sign in from a terminal and click **Retry** to check again.
   Search **Model** by name or ID, then pick one of that model's **Effort** levels.
   With **Agent default**, the form shows the current model and effort when known. You can choose a level
   without saving the model. The agent may use a different model later. Hover over a level for its description.
   To use an unlisted ID, type it and select **Use “…”**.
   Under **Nightly tidy-up**, choose a reviewer or click **Change** to edit the suggested one.
   It follows the bot's agent and model until you edit its profile. The form suggests `high` only when
   an explicitly selected model lists it. Otherwise the agent chooses the effort. Sign in to the reviewer too
   if you choose a different agent.
   **Pi has no usage checks or automatic resume.**
   Pi has no general sign-in check. Use `/login` in Pi, then refresh the models. Pi may choose a
   different thinking level if the saved one is unavailable.
4. Read **Trust** and click **Create and open chat**. This is your consent to run the bot with your full
   permissions in this folder. The agent works inside the chat, with no terminal and no dialogs of its own.
   If the bot was created but the chat failed to open, click **Open chat** to retry just that step.
5. Scout greets you and asks what to do first. If you type first, Scout handles your request.
   Try “Read the README in `/work/shop` and tell me how to run the tests. Just report. Remember that I prefer short summaries.”
   Substitute a real project path. With **From scratch**, Scout offers setup once per conversation
   after answering your question or completing your request. It shows the exact wording it proposes
   for its purpose and **How I work** based on what you told it, keeping any meaningful text already
   in `SOUL.md`. It asks whether to save the changes and finish setup. The offer changes nothing.
   If you decline or leave it unanswered, Scout should drop the subject.
   Scout should edit `SOUL.md` only if you explicitly ask for the edit or
   approve the proposed text. It needs your consent to finish setup, even without an edit.
   **Getting started** means the introduction is still open.

The form asks the local agent for models in your home folder during creation and in the bot's folder
in **Overview** and **Memory**. Use **Refresh** or **Retry** after signing in. A saved model or effort
missing from the list stays in use until you change it. Changing the model clears effort. Changing the
agent clears both. **Overview** and **Memory** save each confirmed choice.

Click the bot's name for its page. **Settings…** → **Overview** has **Open chat**, **Show in Finder**,
**Open SOUL.md**, **Open MEMORY.md** and **Open AGENTS.md**. Put lasting instructions in `SOUL.md`.
Bots regenerates `AGENTS.md` before each turn. Changes to **Session defaults** apply to new chats and separate runs.
Home Chat follows them from the next message. Other existing chats keep their own agent and model.
You can make the same change [in the chat](#agent-and-model). Resuming an interrupted run keeps its original profile.
For Claude Code, **Open .mcp.json** opens the bot's MCP configuration in the editor. If missing,
Bots creates it in the bot home with an empty `mcpServers` object.

## Templates

In **New bot…**, pick a template and check **Requirements** before clicking **Next**.
After fixing a problem, click **Retry**. You can also check with `herdr-bots templates`.
Check sign-in separately with `herdr-bots doctor -agent codex` or `herdr-bots doctor -agent claude`.
Sign in before the trial. You can also create a bot from a terminal, for example
`herdr-bots new -trust -name Brief -agent codex -template standup brief`. `-trust` is your consent, like **Trust**
in the form. Finish setup in Home Chat.

| Template | What to specify in Home Chat and what you need | What it does |
|---|---|---|
| **Agent watch** (`agent-watch`) | Project folder, Git installed | Reviews the diff and runs a project check when a local agent finishes a turn |
| **PR review** (`pr-review`) | GitHub `OWNER/REPO`, signed-in `gh` | Checks hourly for direct review requests and reports risks and missing tests to you |
| **Standup** (`standup`) | Project folder, `ws` on `PATH` | On weekdays at 09:00, summarizes local tasks, Git activity, linked items and known next steps. Unverified PRs and reviews stay unknown |

The rule starts disabled. The bot runs `herdr-bots doctor`, tries the rule in a separate conversation and
shows the result. It should enable the rule only after a successful trial and with your consent.
A complete report counts as success, as does a successful precheck with no output for schedules.
If a check fails, fix the problem and ask the bot to repeat the trial.

## Home Chat and tabs

**Open chat** returns to the bot's main conversation. **Chats** lists its [conversations](#several-chats), live
terminals of workers and past runs.
Click a past entry to read its journal.
**Chats** and `chats -all` group scheduled runs skipped before input by rule and reason.
Each group keeps a count and the latest run. Open it to see that run's details.
**Run now** attempts and errors with an Inbox card stay separate.

### Read the conversation

Your messages are on the right, the bot's answers on the left. Everything the agent did on the way is behind
one line. While it works, the line counts (**Working for 12s**) and the steps show below it. Afterwards it
reads **Worked for 48s**. Click it to see the commands, edits and interim notes, and click a step for its output.
Answers, files, your decisions and errors always stay visible. Warnings are inside the turn.

The chat loads all available messages when you open it. It loads the steps of a past turn the first time you
expand it. If you scroll up while the agent works, the steps stay open when the answer arrives. Click the down
arrow to return to the latest message.

Point at a message to copy it or see its time. Long messages of yours fold.
**⋯** in the header shows the bot's folder, access and sign-in and has **Run doctor** and **Settings…**.

### Write to the bot

| Key or control | Action |
|---|---|
| Enter, round button | Send. While the bot works, the message joins the queue |
| ⇧Enter | New line |
| Esc, round button with an empty field | Stop the turn |
| **+** or drag and drop | Attach files, up to 50 MiB each |
| ⌘V on macOS, Ctrl+V on Linux | Paste text or attach an image from the clipboard |
| Agent name | [Change the agent, model or effort](#agent-and-model) |

Paste a screenshot into the message field in a bot chat or a [project chat](#chat-in-a-project-folder).
Check the thumbnail, remove it with **×**, or send it with or without a caption. Paste again to add another image.
Images up to 50 MiB each appear in the order you paste them.
If the clipboard also contains text, the field pastes the text. On Linux, image paste needs `wl-clipboard`
on Wayland or `xclip` on X11.

The chat shows thumbnails of PNG, JPEG, GIF and WebP attachments in your messages and agent replies,
including earlier messages while their files are available. Click a thumbnail to open the saved image.

Bots copies attached files next to the run, so later edits to the originals don't reach the bot. The agent
opens them by path. PNG, JPEG, GIF and WebP files up to 3 MiB also go inside the message if the model accepts
images. After a failed send, the draft keeps its images for **Retry send**.

Messages waiting for the current turn are listed above the field. Edit one in place or remove it until the bot
takes it. **Move up** changes the order. Automations that run in Home Chat use the same queue and never touch your draft.

**Send now** hands a waiting message to the agent in the middle of its turn. The agent reads it at its next step, and
the message then shows inside that turn. Until then it stays in the queue. If the turn ends first, the message
becomes the next one as usual. When it arrives during the final answer, the agent answers again and that last answer
counts. The button is available when both requests are yours and both answers stay in the chat.
Requests with replies in Telegram or Inbox get separate turns. So do messages that switch agents, start
a new session or wait behind an automation or a question.

After you stop a turn, and after an error, messages that already wait stay put: the list says **Paused**.
This holds the whole queue of that chat, including Telegram messages and automations. **Resume** lets it go on. So
does a new message in the window, and it goes first. **Resume** also appears when only automations are waiting.
A restart of Bots keeps the pause. With an empty queue, the next request starts at once.
Waiting for a plan limit is not a pause.

When the agent asks something, the question takes the place of the field. Pick an option with the mouse or a
digit, or type your own answer. Questions come one at a time and the answers go together. Your draft returns
afterwards. Permission requests of MCP servers and tools appear the same way.

### Agent and model

Click the agent's name under the field. The choice applies to your next message and starts nothing by itself.
A new model or effort continues the same session. Another agent asks for confirmation, because it also becomes
the bot's default for automations and nightly tidy-up.

The new agent gets its own session and an excerpt of this conversation from the journal, up to 36,000 characters:
first your first and latest requests and the last answer, then newer messages and tool results. No model is
called to summarize. The chat shows **Switched to Claude Code** and how many messages were passed on. The agent
can read the rest with `herdr-bots chats show`. Memory, skills, items and the conversation stay.
Switching back starts another fresh session, since the old one knows nothing of the answers in between.

If the current agent is signed out, pick another one and it switches right away. If the agent can no longer
open its saved session, **Continue from history** repeats your last message in a new one with the same excerpt.

### Several chats

**New chat** in **Chats** or in the **⋯** menu starts another conversation with the same bot. Chats work at the same
time, each with its own queue, draft, agent session and history. The bot's folder, memory, skills and items are shared.
A chat is named after its first message. An unused new chat opens again instead of making a second one.

One of them is Home Chat: Telegram messages and automations that run in the chat come there, and **Open chat** opens it.
**Use as Home Chat** in the **⋯** menu moves this role. Messages that already wait stay in the old chat. If
one of them switches the agent, send or remove it first.

Home Chat uses the bot's agent. In any other chat the choice under the field applies to that chat only.
Two chats edit the same bot folder, so changes made at the same time can share one entry in file history. **Undo**
then takes back both.

### Tabs

Bot chats, runs and files share a group of tabs after your space's tabs. **Files** and **Repos** keep
the space's folder and machine, even in a remote space. Click a space tab to go back. In a narrow window
the count opens the hidden tabs. Closing a bot tab leaves its terminal running, except for the temporary
[Telegram setup terminal](#telegram). File tabs show the bot's folder and a ● for unsaved edits.
Save with ⌘S. Leaving an edited bot file asks what to do with unsaved changes.
If you recreate a bot with the same folder name, the editor keeps the old bot's drafts separate.
If the editor can't read the ID in `bot.json` when opening a file, it disables drafts and saving.
On save, the editor checks for the same ID again. If verification fails, your edits stay in the editor.
Copy them before reopening the file.
In bot files, ⇧⌘F uses a separate search field in a local space. Use ⌘F to search the current file.

**Upgrading?** Merge the `layout:herdr-ws` bindings from [keys.json](../keys.json) into your Herdr
`keys.json` yourself. In `layout:herdr-ws`, `cmd-w` must run `herdr-bots.close`. Keep `code.close` in
`mod:code`. **Without the new bindings, close and split keys can change the hidden space.** Until
you merge them, use the tab's close button.

| Layout keys | Action |
|---|---|
| ⌘W | Close the active bot tab or, in the space, the space tab |
| ⇧⌘W | Close the active bot tab or, in the space, the focused pane |
| ⌘D, ⇧⌘D, ⇧⌘Enter, ⌥⌘arrows, ⇧⌥⌘arrows | Split, zoom, focus or swap panes only in the space |
| ⌘T, ⌘N | New tab, new space |
| ⌃Tab / ⌃⇧Tab or ⇧⌘] / ⇧⌘[ | Next / previous space tab |
| ⌥⌘] / ⌥⌘[ | Next / previous space |
| ⌘] / ⌘[ | Next / previous agent in the sidebar, including project chats |
| ⌘1–9, ⌃1–9 | Select a tab or space by number, respectively |

Navigation keys return to the space. [Editor keys](code.md#keys-in-the-editor) apply in the editor,
where ⌘T searches for a symbol. The palette also has **Bots: Show panel**, **Bots: New bot…**,
**Bots: Open chat…** and **Bots: Inbox**.

## Chat in a project folder

A chat with Claude Code or Codex needs no bot. In the **+** menu of a space click the agent, or **Chat** next to it.
**Terminal** starts the same agent in a terminal, as before. The chat opens as a tab of the space and works in the
folder of the focused terminal, otherwise in the space's folder. It uses the window described [above](#read-the-conversation):
the same queue, files, questions and choice of agent. It has no memory, items, automations, Inbox or Telegram. The agent
reads the folder's own `CLAUDE.md` or `AGENTS.md`, settings and MCP servers.

In **Chat**, [paste a screenshot](#write-to-the-bot) into the message field. In **Terminal**, use
[the agent's paste shortcut](agents.md#what-you-see).

Before the first message in a folder click **Allow and start**. Hooks and MCP servers of that folder may then run.

The control next to the agent's name sets permissions for every chat in the folder, from the next message:

| Choice | What the agent does |
|---|---|
| **Ask first** (default) | Follows its own settings and asks in the chat before it acts. The card shows the command or the change |
| **Full permissions** | Runs commands and edits files without a sandbox or approval prompts, as bots do |

**Allow** applies once. **Allow for this turn** and **Always allow** name the rule under the button, and the agent saves a permanent
rule in its own settings. What needs no question is up to those settings: an agent you already let run freely
in a terminal runs freely here.

The tab takes the title of the chat unless you named it. It shows a spinner while the agent works, a red dot when it
waits for you and a blue one when an answer came while you were elsewhere. Closing the tab doesn't stop the agent. **New chat** and
**Earlier chats** in the **⋯** menu open other chats of the folder in tabs of their own.

[**Agents** in the sidebar](sidebar.md#how-it-works) shows open chats. When you close a tab, the chat stays
on the list if pinned or if the agent is working or waiting for you. To find an earlier conversation,
open [Agent activity → Sessions](agents.md#what-you-see).

Chats run on this computer only. In a space on another machine the menu starts a terminal. Pi has no chat.
A worktree is another folder, so it has its own chats and permissions. Conversations are kept like those of bots, for 90 days.
There is no button to delete them earlier.

## Messages and files

Write in the chat to get the answer there. To get a result in **Inbox**, send a request
from a regular terminal outside the bot. Run these examples on the bot's computer. Put flags before
positional arguments. Use your own text file in place of `request.txt`.

```sh
herdr-bots -h
herdr-bots list
herdr-bots send -bot scout -text 'Summarize my open items.'
herdr-bots send -bot scout -text-file request.txt
herdr-bots inbox -bot scout -unread
```

`send` queues a message for Home Chat and prints the run ID. `-text-file` sends the file's contents as
your message. Add `-file report.pdf` to attach a copy of a file and repeat it for more. To have the bot read a file
in place, give its full local path. For a file back, ask the bot to attach it. Bots saves a copy with the result.
`-agent`, `-model` and `-effort` switch Home Chat when this message is next. `-fresh` starts a new agent session
from the journal.

Home Chat handles queued requests in order, including after a restart. `herdr-bots queue edit` and
`herdr-bots queue rm` change a message that still waits, `queue move` changes its place, `queue now` hands it to the
running turn and `queue resume` ends a pause. `herdr-bots chats new`, `chats main` and `chats set` create a chat, make
it Home Chat and pick its agent. `send -conversation ID -message-id KEY` writes to the specified chat and keeps
the answer there. Both flags are required for project chats. Reusing the same key in that chat sends no duplicate.

## Items and questions

Ask “Track the release notes as an item. Done means I have a draft covering every merged PR. Ask me
on the item which release to cover.” An item has a number, a **Done means** criterion and an **Activity**
log. Click the title on a question card to see the item's description and links. The item stays with
the bot across chats.

- **Needs you** counts questions and terminals waiting for input. Choose an answer (the bot may mark
  one `rec.`) or type in **Your answer…** and press Enter. If you see **Question changed**, read the new
  question before answering. For **waits for input**, use **Open terminal** and answer there.
- **Working**, **Waiting** and **Planned** show open items. A waiting item says what will wake the bot.
  **Comment** adds information without answering a question. Answers and comments go to the item's
  original chat if still available, otherwise to Home Chat. Look for replies in **Activity**.
- **Mark done** or **Drop item…** (give a reason) moves the item to **Finished** and cancels linked
  one-time rules. If the rules or live workers change while you confirm, review the updated warnings
  and confirm again. **Reopen** puts it back in **Working** without waking the bot.

To add a file to an existing item, substitute its number and a file you have. A comment stores the path.
Keep the file there. A reply to a comment sent this way also goes to Inbox.

```sh
herdr-bots item list -bot scout
herdr-bots item comment -bot scout -text 'Use this outline.' -file outline.md 1
```

### Workers

In Home Chat, ask the bot to delegate coding on an open item. Specify the folder, allowed changes and checks.
The bot saves the assignment in a file and runs `herdr-bots work start -item N -cwd DIR -spec-file FILE` during its own turn.
The command works nowhere else.
The worker runs in a separate terminal in an existing local folder outside the bot home, usually
a `ws` task. It uses the project's task agent by default. If that profile is missing or cannot run a worker,
pass `-agent KEY` with the `worker` role from `ws agent ls -json`.
For Pi, ask the bot to use `-agent pi`. Confirm project trust in the worker's terminal if prompted.
If Pi does not start the assignment, Bots reports an error. Check the terminal before sending it again.

The worker gets a command such as `herdr-bots send -bot scout -item 1 -text-file report.md -file checks.log`.
The first accepted report completes the assignment. The bot receives it in the item's chat or in Home Chat
if that chat is gone. It checks the diff, tests and PR and posts its verdict on the item. A report submitted
while the daemon is offline reaches the bot when it restarts.

The item keeps the report text until you delete the bot. Each `-file` attachment (up to 50 MiB) is copied
and kept with the report run for at least 30 days after it finishes, even if you remove the task folder.

If the worker finishes a turn without reporting, the bot gets one prompt to check the terminal and ask
for a report. The assignment stays open without a timeout. An exit without a report puts an error in
Inbox and on the item. The bot gets a prompt about the exit only if it hasn't already been alerted.
A late report still appears on the item. Stopping the worker yourself cancels an open assignment silently.
If the stop is interrupted after cancellation, the daemon finishes it. After a restart, the daemon can
resend a pending assignment to Claude Code or Codex only if the worker is still idle and has never worked.
For Pi, delivery can be uncertain even then. The daemon asks the bot to check the terminal.

On the item, choose **Open terminal** to review the work.
**Mark done** and **Drop item…** warn that live workers will stay open.
**Stop worker…** → **Stop worker** stops the terminal and keeps the folder. Or take the first column from
`herdr-bots work list -bot scout` and use that address in `herdr-bots work stop -bot scout TERMINAL`.
If a shell or another program has replaced the worker, Bots leaves the terminal open.

## Automations

Open the bot's **Automations**. The table shows when each one runs next and how the last run went. Click a row for
its page: what it does, its settings and seven days of runs. **⋯** has **Run now**, **Edit**, **Pause** and **Delete**.

**Create automation** opens the editor. Name it, say what the bot should do and choose:

- **When**: hourly, daily, on weekdays, weekly or a cron expression. The form shows the next two runs.
- **Runs in**: a new conversation each time or Home Chat.
- **Agent**: the bot's own or another one with its model and effort. Home Chat always uses its current agent.
  If you pick a different agent, use **Run now** once. Scheduled runs start after its first successful answer.
- **Send results to**: Inbox, Telegram once connected, or nowhere.
- **Precheck**: a shell command that decides whether a scheduled run is needed.

**Use template** fills in a common check. A click beside the window keeps an unfinished form for the next time.

Herdr events, pull requests and one-time reminders are set up in Home Chat. **Ask the bot**, **When something happens…**
and **Edit in chat** put the beginning of the request into the message field. Finish it and send it yourself.

You can also create rules in a regular terminal. The following examples
enable two independent rules. Replace `/work/shop` with an absolute path on this computer.

```sh
herdr-bots automations add -bot scout -name Morning -trigger weekdays@09:00 \
  -prompt 'List open items and decisions I need to make.'
herdr-bots automations add -bot scout -name Review \
  -on 'herdr.agent_done app=codex project=/work/shop' \
  -prompt 'Summarize the changes in the reported folder. Leave the files alone.'
herdr-bots automations list -bot scout
```

- **Schedules** use local time. Alongside weekdays, use `hourly`, `daily@09:00`, `weekly@1@09:00`
  (Monday) or five cron fields. After sleep, only the latest slot within 12 hours can run.
  An optional `-precheck` runs a shell command in the bot's home with your permissions before the
  plan limit check. Success with output passes that text to the agent. Empty success skips the run.
  Failure or a minute's timeout skips it and posts an error at most once a day per rule.
- **Events** match a local agent finishing a turn (`herdr.agent_done`), waiting for input
  (`herdr.agent_blocked`) or failing (`herdr.agent_error`). Filter by app (for example `app=codex`
  or `app=claude-code`), by absolute path (`project=/work/shop`), or by both in that order.
  Bots checks the launch directory, including subfolders and the project's `/work/shop.tasks` tree.
  When Herdr reports a timestamp, Bots ignores events before the rule was created, enabled or given a new trigger.
  It ignores bot terminals and their descendants.
- **Run now** requests a real run even if the rule is off. It leaves the schedule and one-time wait intact.
  It does nothing while all automations of the bot are paused. The page shows seven days of runs, skips and precheck
  exit codes, up to 4,096 characters of output. Use `herdr-bots chats show -bot scout -run RUN` for the full output.
- Rules default to a new conversation with the bot's profile and results in **Inbox**. Use `-runs-in chat`
  for Home Chat. With `-results-to none`, successful results skip Inbox but still appear in the journal
  and on any linked item. `-agent ""` returns a rule to the bot's own agent. Deleting a rule keeps past runs.
- `herdr-bots automations next -bot scout -trigger '0 9 * * 1-5'` checks a schedule and prints its next three runs.

### Wait for a pull request

Ask Scout to wait for a PR on an item and put it in **Waiting**. Or [set up the watch from a terminal](how-to.md#watch-a-pull-request).
This needs GitHub CLI (`gh`) signed in with access to the repository. Bots checks about once a minute.
The bot wakes once if a check fails or is cancelled, all checks finish, a merge conflict arises, or
the PR is merged or closed. If there are no checks yet, it waits. A deadline makes it report what
is still pending. If GitHub cannot be read, look in Inbox for the error. The watch stays in place.

### Pause and plan limits

Turn off **Settings…** → **Overview** → **Automations on** to pause rules, **Run now** and tidy-up,
including **Tidy now**. This leaves work already running and lets you keep chatting and answering items.
One-time waits stay queued. Turn the switch back on to allow new runs.
Until a turn starts, a queued run uses the latest
request, precheck, item, model, run mode and delivery settings for the same trigger. It keeps its
original event, PR or time slot. Later edits apply to the next run. In Home Chat a run uses the chat's current
agent and model. Removing or disabling a rule or closing its linked item before the turn cancels the run.

- One automation can run per bot and three in total. Automatic starts of the same rule are at least
  60 seconds apart, up to 20 in an hour. At that cap, scheduled runs skip and events wait.
- At **90% or more** of the overall session or weekly [plan limit](agents.md) with a known reset time,
  automatic runs wait, including one-time rules. Look for **Starts after reset** and the time in **Chats**.
  A linked item in **Working** moves to **Waiting**. Later slots of the same schedule are skipped.
  At reset Bots checks the rule and limits again. It can defer again or repeat the precheck before starting.
  If automations are paused at reset, Bots skips this attempt. For a one-time rule, Bots also
  disables the rule, releases the waiting item and explains why in **Inbox**.
- **Run now** and tidy-up skip at that threshold. Both tidy-up passes use your plans. If the initial check
  lacks usage or a reset time, Bots records that and allows the start. Your messages skip this initial check.
- For agents without a limit provider, Bots skips the check and starts without waiting for usage data.
  During tidy-up, it still checks the other agent if supported. Automatic continuation is a separate
  capability shown as `autoContinue` in `ws agent ls -json`.

### If a limit interrupts a turn

When the reset time is known, look for **Resumes after reset** in **Chats**. Bots can continue automations
(including **Run now** and PR watches), requests from the panel, Telegram or `herdr-bots send`, and your
replies and comments on open items.
It skips item closures, worker tasks and reports, introductions and memory tidy-up.
If a limit interrupts a bot turn that cannot resume, such as a worker report review, Bots posts an error in **Inbox**.

Bots checks plan limits again, even for your requests. It can continue the same run **up to five times**,
each within **24 hours of that reset**. A newer turn in that session or a newer successful run of the
same schedule cancels the continuation. Bots skips a continuation if the linked item is closed.
It skips automation continuations while automations are paused. Your requests can still resume.
If Bots detects the interruption but cannot determine the reset time, or the fifth continuation hits
another limit, it reports an error in **Inbox**. The final answer follows the original delivery settings.

Bots continues the same agent session. If you switched agents meanwhile, the interrupted request is not resumed.
For Codex, Bots reads the reset time from the local session log. Claude Code reports it only for plan limits.

## Inbox

Open **Bots** → **Inbox** for results, errors and tidy-up summaries, newest first. Filter by bot or
**Unread**. **Mark read** applies to one card and **Mark page read** to the visible page under the
current filters. Item questions appear under **Needs you**.
The panel counts all unread cards and loads the latest 1,000 unread and 100 read cards.
Mark cards read to bring in older unread cards. Run `herdr-bots inbox`
for the full history or `herdr-bots inbox -recent` for the panel's selection.
If Inbox is unavailable, Bots queues notices locally and keeps accepting requests. The cards appear
when Inbox is writable again. If the daemon cannot read Inbox, the panel and `herdr-bots doctor`
show the file path and the cause.

Expand a result to open attached files or **Open run**. **Ask the bot…** → **Send** quotes the result
in Home Chat and sends the reply to Inbox. A final answer of exactly `NO_REPLY` produces no result card.

## Telegram

Each Telegram bot connects to one Herdr bot. If an existing connection uses the same Telegram bot,
the error names the Herdr bot that has it. For older duplicates, **Channels** shows this error
on the later connection. Disconnect the extra connection there.

1. Create a bot with `@BotFather`. In Herdr, open the bot's **Settings…** → **Channels** → **Connect…**.
   At `Telegram token:`, paste the token and press Enter. Input stays hidden. The temporary tab closes
   on success. If the connection fails, the error stays visible until you close the tab. Closing it early
   stops the terminal.
2. Send `/start` to your new bot in a **private chat**. Reopen **Channels** and verify the latest request's name
   and numeric user ID before clicking **This is me**. This account can give instructions with your permissions.
3. Only text from this account in this chat reaches Home Chat. Voice messages, photos and documents are
   unsupported. Forwarded text is quoted. Replies come back here. 👀 means accepted and 👍 means delivered.

Answer an item question by tapping a button on the last part or replying with text to any part. A separate
message starts a new request. Check **Needs you** for changed questions. Answer terminal alerts in the terminal.

To send a rule's results here, use `herdr-bots automations edit -bot scout -results-to telegram ID`
with the ID from `herdr-bots automations list -bot scout`. Restore Inbox with `-results-to herdr` before
disconnecting. Turn on **Channels** → **Night tidy-up summary** for a copy of the nightly summary.
This is off by default and excludes **Tidy now**. Turning it off also stops pending summary retries.

Bots splits long replies and sends attachments separately (up to 50 MiB each). After a temporary failure
it retries that part after 1, 5, 15, 30 and 60 minutes, waiting longer if Telegram asks. After a restart
it continues with the first unconfirmed part. If Telegram confirms a part while the disk is unavailable,
Bots keeps the message ID in memory and saves it before sending more. A crash before that save can
cause a duplicate. Open **Not delivered** in **Inbox** to see the error.
After five failed retries, **Send again** resumes delivery on the same connection without rerunning the agent.
Bots skips outdated questions and permanent failures such as oversized files.

**Channels** → **Disconnect…** → **Disconnect** stops delivery and removes the token from macOS Keychain
or, on Linux, `state/bots/<uuid>/telegram.token` (0600). Reconnect to change owners. Disconnecting leaves
existing Telegram messages in place. The bot finishes processing answers it already accepted for item
questions. Find the result in the item.
If setup or disconnection is interrupted, repeat **Connect** or **Disconnect** to finish.
If the Telegram connection changes before you disconnect or switch the nightly summary, **Channels**
shows the new state and leaves it unchanged. Check the bot and owner before trying again.

## Memory and nightly tidy-up

**Memory** → **Open MEMORY.md** shows the bot's dated notes. Aim for 6,000 characters. At session start
and after context compaction the agent gets the beginning of the file, the number of lines left out and
a summary of open items. It can read more from disk. Details live in `memory/` and older notes in
`memory/archive.md`.

**Nightly tidy-up** starts enabled when the bot can edit memory in the background and has a reviewer.
Switching to an agent without the `writer` role turns off the schedule and keeps the reviewer's profile.
**Memory** explains why the switch and **Tidy now** are unavailable until both roles are covered.
The bot's agent writes the draft. To have Pi review it, select **Pi** under **Reviewer** or run
`herdr-bots set -bot scout -review-agent pi`. Bots checks Pi's JSON and discards the draft on an
invalid review. Pi has no usage checks or automatic resume.

At **03:00 local time** bots take turns in one queue. **Tidy now**
queues a manual attempt ahead of waiting nightly jobs, even with the nightly switch off. **Memory**
shows the reviewer, next time and last outcome.

1. Bots gathers new exchanges with you, summaries of failed or timed-out runs and your undos. If a limit
   interrupts a turn, Bots waits for the final reply and pairs it once with your original request.
   Bots needs a successful run record to confirm the reply. After cleanup it skips those exchanges.
   Bots strips marked quotations and takes up to 40,000 characters, oldest first. The rest waits for
   another pass. With nothing new, the result is **Skipped** and there is no Inbox card.
2. The bot edits a copy. The reviewer checks the facts against your words, fixes mistakes there and can
   revert the draft. Only changes to `MEMORY.md` and `memory/` transfer back. You can keep chatting.
   If the transfer fails before it reaches history, the running daemon retries the reviewed draft
   for up to 12 hours from the start of tidy-up. Your requests and other bots' tidy-ups can proceed.
   Each retry checks your latest edits against the original snapshot. If time runs out, Inbox shows
   the error. **No changes** means the reviewed memory matches the original snapshot. A conflict
   stops retries and leaves your files and the material for the next attempt intact. Check
   **Conflicting edits** and retry with **Tidy now**.
3. In the morning, open **Tidy-up** in Inbox. A successful review leaves one quiet summary with the
   verdict, size before and after, and a warning if `MEMORY.md` shrank by more than 30%. A suggestion
   for `SOUL.md` is yours to apply via **Open SOUL.md**. Failures appear as errors.

### Diff and Undo

Open the summary or **Memory** → **History**. Each history entry shows when, who and which files.
**Diff** lets you select each file. **Undo** reverses the whole entry and records the reversal.
Independent later edits stay. The initial snapshot, an undo and an already undone entry have no **Undo**.
Tidy-up and Undo record only the files they transfer. A file in place of a directory or the reverse
causes a conflict. The reviewed copy must keep the `memory/` folder even if all its notes are removed.
If a file or folder in the transfer differs only in case from another name, Bots reports both names
on all systems. For example, `memory/Team/a.md` conflicts with `memory/team/b.md`.
Bots may miss a name conflict if the same file or folder name uses different Unicode forms (NFC and NFD).
If both sides edit a Markdown file, any change to a heading, its underline,
the paragraph above the underline or a code fence also causes a conflict. Git can flag edits on
adjacent lines, but it doesn't check whether nearby text changes the meaning of a line.
If a tidy-up or undo stops before it reaches history, Bots rolls back the unfinished changes when
you next open history or the daemon starts. Files you edited after the crash stay as you left them.
The previous version remains in history. If the daemon finds a conflict or error at startup,
it names the affected file in Inbox.

If later edits conflict, nothing is reversed. Inspect the diff. **Ask the bot to undo** sends the bot
the diff and asks it to preserve later changes. An undo of a tidy-up marks rejected lines in the archive
as `undone by owner`. The next review sees your undo.

History covers `SOUL.md`, `MEMORY.md`, `memory/` and your bot's own skills under `skills/`. It excludes
built-in `herdr-` skills, settings, automation rules, items and changes in your projects.
If Bots can't save a version after a turn, check **File history** in Inbox. Compare the files with history before
relying on Undo for that turn.

## If Bots stops responding

- **Bots daemon stopped** means the daemon is missing or no longer reporting (over 90 seconds since
  its last update). After sleep, give it 30 seconds, then click **Start**. The gear (**Bots settings**)
  shows the version, last update and Herdr connection. Use **Open terminal** there for the daemon.
- Choose **Run doctor** in the chat's **⋯** menu, the bot menu or settings. Each finding includes a next step.
  The CLI checks all bots with `herdr-bots doctor` or one with `herdr-bots doctor -bot scout`.
  It checks the shared daemon, `hc`, agent access, flags, template requirements, old hooks, Inbox errors
  and precheck failures in the last 24 hours.
- **Fix** or `herdr-bots doctor -fix -bot scout` applies the available repairs and checks again.
  Omit `-bot scout` for all homes. The daemon is shared even with `-bot`. Fix can start it or restart
  its own terminal if it is unresponsive with a stale tick or running another version. If a turn is active,
  retry after it finishes. Starting the daemon resumes normal queue processing.
- In an idle, trusted home Fix removes only unchanged hook files generated by Bots. It marks an old
  introduction or owner message error as read only after a later success in Home Chat. The Inbox
  entry stays. Review automation errors yourself. Use **Allow and start** to grant access and follow
  the report to sign in or change agents. Fix never sends or retries a message. Bot tools and workers
  can run checks only. Use `-agent` separately to check sign-in.
- **Turn interrupted** means Bots lost the agent mid-turn and could not confirm the outcome. Check what was done
  before sending the request again. Bots never repeats it by itself.
- If the disk fills up and Bots cannot record the final answer or the failure, an earlier draft may appear
  as the answer in **Inbox** or enter the nightly memory review.
- **Telegram conflict** → check **Channels** for a webhook or another client polling the same bot.
  After 24 hours offline, check the private chat for missed requests. Bots warns you in Inbox.

## Data and removal

The Bots daemon uses `~/.local/share/herdr-bots/` regardless of `XDG_DATA_HOME`. The journal contains
plain-text conversations. Keep the data folder private. Under Herdr's folder the mod keeps unsent clipboard
images in `data/herdr-bots/clipboard/` and temporary copies for chat thumbnails in `data/herdr-bots/previews/`.
**Delete bot** removes these copies for all of the bot's chats, including hidden ones.

| Under `~/.local/share/herdr-bots/` | Contents |
|---|---|
| `bots/<slug>/` | Bot home, instructions, memory, skills, `bot.json` and `automations.json` |
| `bots/p-<hash>/` | `bot.json` of a [project folder with chats](#chat-in-a-project-folder): its path and permissions. Nothing is written to the project itself |
| `state/bots/<uuid>/` | Private state, daily `journal/` files (90 days), `files.git/` history without an expiry, tidy-up copies |
| `state/items/`, `state/inbox.jsonl`, `state/inbox.acked` | Items, Inbox cards and read marks without an expiry |
| `state/runs/` | Runs and attachment copies for at least 30 days after completion. For grouped skips, 30 days from the latest skip |

Only workers get terminals. Chats and other runs have none.
The daemon keeps a run longer while its worker terminal remains, a related card is unread or delivery is pending.
For a Telegram question, it also keeps the run until you answer, the question changes, the item closes or you disconnect.
Event keys expire after 14 days. The daemon can remove an idle or finished worker terminal 24 hours after
both completion and the last turn, unless a pending run or an open item still needs it.
Workers also keep their terminals for at least 24 hours after the item closes unless you stop them.

**Settings…** → **Overview** → **Delete bot…** → **Delete bot** stops that bot's terminals and background
work, disconnects Telegram and moves its home to the Trash. It permanently deletes the private state, journal, file history,
items, runs, attachments and Inbox entries for that bot. Save what you need first.

If deletion stops partway through, `state/bots/<uuid>.removed/` stays in place until cleanup finishes.
The daemon retries at startup and every 30 seconds. Cleanup drops malformed Inbox lines with a warning.
If an item or the Inbox file cannot be read, check the path in the error. To retry immediately,
run `herdr-bots rm -bot UUID -yes` with the original UUID.

[Uninstalling herdr-tools](../README.md#update-and-uninstall) stops the Bots daemon and removes the CLI
link. It prints the data folder's path and leaves the data, chats and other bot terminals in place.
